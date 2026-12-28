package fits

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"

	"github.com/klauspost/pgzip"
)

const (
	// BlockSize is the size of a FITS block.
	BlockSize = 2880
	// CardSize is the size of a FITS card.
	CardSize = 80
)

var (
	// ErrInvalidBlock is returned when a block size is not 2880 bytes.
	ErrInvalidBlock = errors.New("fits: block size is not 2880 bytes")
	// ErrNoPrimaryHDU is returned when a primary HDU is not found.
	ErrNoPrimaryHDU = errors.New("fits: missing primary HDU")
)

// File represents a full FITS dataset containing multiple HDUs.
type File struct {
	HDUs []HDU
}

// Open reads a FITS file from a disk path.
// Transparently handles `.gz` and `.fits.gz` extension streams.
func Open(path string) (_ *File, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("fits: open: %w", err)
	}
	defer func() {
		cerr := f.Close()
		if cerr != nil {
			err = errors.Join(err, cerr)
		}
	}()

	if strings.HasSuffix(strings.ToLower(path), ".gz") {
		gzReader, err := pgzip.NewReader(f)
		if err != nil {
			return nil, fmt.Errorf("fits: gzip reader: %w", err)
		}
		// Notice: pgzip.Reader does not support io.Seeker.
		// The underlying fits.Read loop will gracefully fallback to streaming.
		defer func() {
			cerr := gzReader.Close()
			if cerr != nil {
				err = errors.Join(err, cerr)
			}
		}()

		return Read(gzReader)
	}

	return Read(f)
}

// Read processes a FITS file, decoding table extensions and skipping image
// payloads.
//
// The file ends where r does. An r that fails is an error, also when it fails
// between two HDUs with one that matches [io.ErrUnexpectedEOF], as a transfer
// that was cut off and a truncated gzip stream do.
func Read(r io.Reader) (*File, error) {
	br := NewBlockReader(r)

	f := &File{
		HDUs: make([]HDU, 0),
	}

	// Try to assert seeker for fast skipping
	seeker, canSeek := r.(io.Seeker)

	for {
		header, err := ReadHeader(br)
		if err != nil {
			if len(f.HDUs) > 0 && endOfFile(err) {
				break // Successfully finished reading file
			}

			return nil, err
		}

		// A table extension is decoded rather than skipped. Reading a FITS
		// file for its headers alone makes every table consumer silently
		// empty: ReadBintable was unreachable from here, so a caller asking
		// a BINTABLE for a column got no rows and no error.
		if xtension, err := header.GetString("XTENSION"); err == nil {
			switch strings.TrimSpace(xtension) {
			case "BINTABLE":
				hdu, err := ReadBintable(header, br)
				if err != nil {
					return nil, fmt.Errorf("fits: read BINTABLE: %w", err)
				}

				f.HDUs = append(f.HDUs, hdu)

				continue
			case "TABLE":
				hdu, err := ReadASCIITable(header, br)
				if err != nil {
					return nil, fmt.Errorf("fits: read TABLE: %w", err)
				}

				f.HDUs = append(f.HDUs, hdu)

				continue
			}
		}

		// An image is decoded rather than skipped, for the same reason a table
		// is. Appending a basicHDU and seeking past the payload leaves a
		// caller type-asserting to *ImageHDU with no image and no error, which
		// is exactly how ReadBintable was unreachable from here before.
		//
		// It costs what the image weighs. A caller who wants headers alone
		// pays for pixels they will not read, which is the price of the
		// alternative being a silent empty result. ReadAt reads none until a
		// section is asked for.
		if isImagePayload(header) {
			hdu, err := ReadImage(header, br)
			if err != nil {
				return nil, fmt.Errorf("fits: read image: %w", err)
			}

			f.HDUs = append(f.HDUs, hdu)

			continue
		}

		f.HDUs = append(f.HDUs, &basicHDU{header: header, hType: HDUTypeImage})

		// Calculate data payload and skip it
		size, err := payloadSize(header)
		if err != nil {
			return nil, err
		}

		if size > 0 {
			if canSeek {
				_, err = seeker.Seek(size, io.SeekCurrent)
				if err != nil {
					return nil, fmt.Errorf("fits: seek payload: %w", err)
				}
			} else {
				_, err = io.CopyN(io.Discard, r, size)
				if err != nil {
					return nil, fmt.Errorf("fits: skip payload: %w", err)
				}
			}
		}
	}

	if len(f.HDUs) == 0 {
		return nil, ErrNoPrimaryHDU
	}

	return f, nil
}

// ReadAt reads the FITS file held in the first size bytes of r as [Read] reads
// one, except that it reads no image's pixels. Each image HDU is an
// [*ImageHDU] whose Tensor is nil and whose [ImageHDU.Section] reads the
// pixels of a box from r when asked, so an image larger than memory can be
// read a part at a time. Tables are decoded as Read decodes them.
//
// r must stay readable for as long as sections are taken: an open file, a
// memory mapping, or a remote.File, whose chunk cache keeps at most a
// mebibyte of an object resident. An HDU declaring more data than r holds is
// an error wrapping [io.ErrUnexpectedEOF].
func ReadAt(r io.ReaderAt, size int64) (*File, error) {
	f := &File{HDUs: make([]HDU, 0)}

	for off := int64(0); off < size; {
		sr := io.NewSectionReader(r, off, size-off)

		header, err := ReadHeader(NewBlockReader(sr))
		if err != nil {
			// As for Read: what follows the last HDU is not one.
			if len(f.HDUs) > 0 && endOfFile(err) {
				break
			}

			return nil, err
		}

		// A SectionReader reports its position without failing.
		headerBytes, _ := sr.Seek(0, io.SeekCurrent)
		dataOff := off + headerBytes

		payload, err := payloadSize(header)
		if err != nil {
			return nil, err
		}

		if payload > size-dataOff {
			return nil, fmt.Errorf("fits: HDU %d: %w: %d bytes of data declared, %d remain",
				len(f.HDUs), io.ErrUnexpectedEOF, payload, size-dataOff)
		}

		hdu, err := readHDUAt(header, r, dataOff, payload)
		if err != nil {
			return nil, err
		}

		f.HDUs = append(f.HDUs, hdu)
		off = dataOff + payload
	}

	if len(f.HDUs) == 0 {
		return nil, ErrNoPrimaryHDU
	}

	return f, nil
}

// errShortBlock is a file that ends within a block.
var errShortBlock = fmt.Errorf("the file ends within a block: %w", io.ErrUnexpectedEOF)

// endOfFile reports whether err, from the header after an HDU, says that there
// is no other: the file ends there, or a few bytes on. A stream that broke off
// has not ended, though its error can match io.ErrUnexpectedEOF as well.
func endOfFile(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, errShortBlock)
}

// readHDUAt returns the HDU header describes, whose data is the size bytes of
// r from off: a table decoded, an image with its pixels left in r.
func readHDUAt(header *Header, r io.ReaderAt, off, size int64) (HDU, error) {
	if xtension, err := header.GetString("XTENSION"); err == nil {
		switch strings.TrimSpace(xtension) {
		case "BINTABLE":
			hdu, err := ReadBintable(header, io.NewSectionReader(r, off, size))
			if err != nil {
				return nil, fmt.Errorf("fits: read BINTABLE: %w", err)
			}

			return hdu, nil
		case "TABLE":
			hdu, err := ReadASCIITable(header, io.NewSectionReader(r, off, size))
			if err != nil {
				return nil, fmt.Errorf("fits: read TABLE: %w", err)
			}

			return hdu, nil
		}
	}

	if isImagePayload(header) {
		hdu, err := openImage(header, r, off)
		if err != nil {
			return nil, fmt.Errorf("fits: read image: %w", err)
		}

		return hdu, nil
	}

	return &basicHDU{header: header, hType: HDUTypeImage}, nil
}

// payloadSize is the size of an HDU's data, padded to whole blocks, from the
// structural keywords: BITPIX, NAXIS and NAXISn mandatory, GCOUNT and PCOUNT
// defaulting only when absent (FITS 4.0 §4.4.1).
func payloadSize(h *Header) (int64, error) {
	bitpix, err := requiredInt(h, "BITPIX")
	if err != nil {
		return 0, err
	}

	_, elements, err := dataAxes(h)
	if err != nil {
		return 0, err
	}

	if bitpix < 0 {
		bitpix = -bitpix
	}

	gcount, err := optionalCount(h, "GCOUNT", 1)
	if err != nil {
		return 0, err
	}

	pcount, err := optionalCount(h, "PCOUNT", 0)
	if err != nil {
		return 0, err
	}

	if elements > math.MaxInt64-int64(pcount) {
		return 0, fmt.Errorf("%w: PCOUNT %d + %d elements overflows", errDataSize, pcount, elements)
	}

	bytes, err := mulSize(int64(bitpix)/8*int64(gcount), int64(pcount)+elements)
	if err != nil {
		return 0, err
	}

	remainder := bytes % int64(BlockSize)
	if remainder != 0 {
		if bytes > math.MaxInt64-int64(BlockSize) {
			return 0, fmt.Errorf("%w: %d bytes cannot be padded to a block", errDataSize, bytes)
		}

		bytes += int64(BlockSize) - remainder
	}

	return bytes, nil
}

// maxNAXIS is the most axes an HDU may have: "a non-negative integer no
// greater than 999" (FITS 4.0 §4.4.1.1).
const maxNAXIS = 999

// maxTFIELDS is the most fields a table row may have, ASCII or binary: "The
// maximum permissible value is 999" (FITS 4.0 §7.2.1, §7.3.1).
const maxTFIELDS = 999

// dataAxes reads NAXIS and NAXIS1 … NAXISn, returning the lengths in header
// order and the number of elements they describe: their product, or zero when
// NAXIS is zero.
//
// The product is checked. Unchecked, two axes of 2^32 wrapped to zero, and an
// image declaring them read as empty with no error; a product wrapping negative
// sized a buffer, and panicked (#460).
func dataAxes(h *Header) (axes []int, elements int64, err error) {
	naxis, err := requiredCount(h, "NAXIS", maxNAXIS)
	if err != nil {
		return nil, 0, err
	}

	if naxis == 0 {
		return nil, 0, nil
	}

	axes = make([]int, naxis)
	elements = 1

	for i := range axes {
		axes[i], err = requiredAxis(h, "NAXIS"+strconv.Itoa(i+1))
		if err != nil {
			return nil, 0, err
		}

		elements, err = mulSize(elements, int64(axes[i]))
		if err != nil {
			return nil, 0, err
		}
	}

	return axes, elements, nil
}

// growChunk is the first allocation readDeclared makes for a source that
// cannot say how much it holds. It doubles from there as data arrives.
const growChunk = 1 << 20

// readDeclared reads the n bytes of data a header declares.
//
// A header is not evidence that its data exists. Allocating n up front let a
// file holding nothing but a header take whatever it claimed: FuzzRead's 2880
// byte seed declaring a 9999 × 9999 float32 image allocated 400 MB before
// reaching EOF, on every test run (#461). So memory follows the data rather
// than the claim. When the source can show the data is there, it is read
// into one exact allocation; otherwise the buffer grows as bytes arrive, and
// a claim the source cannot back costs at most twice what it actually sent.
func readDeclared(r io.Reader, n int64) ([]byte, error) {
	remaining, ok, err := remainingBytes(r)
	if err != nil {
		return nil, err
	}

	if ok && remaining >= n {
		buf := make([]byte, n)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err //nolint:wrapcheck // the caller wraps with what it was reading
		}

		return buf, nil
	}

	// Short by the source's own account, or unable to say. Neither is taken
	// as the answer: reading is.
	buf := make([]byte, 0, min(n, growChunk))

	for int64(len(buf)) < n {
		if len(buf) == cap(buf) {
			grown := make([]byte, len(buf), min(n, 2*int64(cap(buf))))
			copy(grown, buf)
			buf = grown
		}

		m, err := r.Read(buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+m]

		switch {
		case int64(len(buf)) == n:
			return buf, nil
		case errors.Is(err, io.EOF):
			return nil, fmt.Errorf("%w: %d of %d declared bytes", io.ErrUnexpectedEOF, len(buf), n)
		case err != nil:
			return nil, err //nolint:wrapcheck // the caller wraps with what it was reading
		}
	}

	return buf, nil
}

// remainingBytes reports how many bytes r holds past its current position,
// when r can say: it is an io.Seeker, or a BlockReader over one, which reads
// through without buffering. ok is false when it cannot. The position is left
// where it was; failing to restore it is the one error.
func remainingBytes(r io.Reader) (remaining int64, ok bool, err error) {
	if br, isBlock := r.(*BlockReader); isBlock {
		r = br.r
	}

	s, isSeeker := r.(io.Seeker)
	if !isSeeker {
		return 0, false, nil
	}

	cur, err := s.Seek(0, io.SeekCurrent)
	if err != nil {
		return 0, false, nil //nolint:nilerr // a seeker that cannot report its position is one that cannot say
	}

	end, err := s.Seek(0, io.SeekEnd)
	if err != nil {
		return 0, false, nil //nolint:nilerr // likewise, and the position has not moved
	}

	if _, err := s.Seek(cur, io.SeekStart); err != nil {
		return 0, false, fmt.Errorf("fits: restore read position: %w", err)
	}

	return end - cur, true, nil
}

// mulSize multiplies two non-negative sizes, refusing a product an int64
// cannot hold rather than wrapping.
func mulSize(a, b int64) (int64, error) {
	if b != 0 && a > math.MaxInt64/b {
		return 0, fmt.Errorf("%w: %d × %d overflows", errDataSize, a, b)
	}

	return a * b, nil
}

// Two failsafes bound [ReadHeader] against a file with no END card, or with an
// END card an absurd distance in.
//
// They count different things on purpose. maxHeaderBlocks bounds what is read
// and thrown away — blank padding is skipped, so a stream of it costs one
// 2880-byte buffer no matter how long it runs. maxHeaderCards bounds what is
// kept, and that is the quantity that actually grows: every non-blank card is
// retained as three strings plus an entry in the header's keyword map.
//
// Bounding only the blocks, which is what this did, bounds the cheap thing.
// 10,000 blocks is 360,000 cards, and 360,000 distinct cards — which is what
// random or hostile bytes look like — was measured at 144 MB resident from a
// 28.8 MB input, a fivefold amplification on a file astrogo did not produce.
// See #185.
const (
	// maxHeaderBlocks caps the header at 28.8 MB of input.
	maxHeaderBlocks = 10000

	// maxHeaderCards caps the header at 20,000 retained cards, which is about
	// 7 MB and 556 blocks of input.
	//
	// The number is a policy choice, so here is where it comes from: a
	// conforming primary header is a few dozen cards, and the largest thing a
	// real pipeline produces is a long HISTORY block, which this clears by
	// orders of magnitude. It is eighteen times below the ceiling the block
	// limit implies. If a legitimate file ever trips it, this constant is the
	// thing to raise — the cost is linear and about 320 bytes a card.
	maxHeaderCards = 20000
)

// ReadHeader reads a FITS header from a block reader, up to the END card.
//
// A header that reaches neither an END card nor the end of the stream within
// [maxHeaderBlocks] of input or [maxHeaderCards] of retained cards fails with
// [ErrNoEndCard], naming which of the two it exceeded. Both exist because this
// is the one package in astrogo that opens a file astrogo did not write.
func ReadHeader(br *BlockReader) (*Header, error) {
	h := NewHeader()
	buf := make([]byte, BlockSize)
	blocksRead := 0

	for {
		if blocksRead > maxHeaderBlocks {
			return nil, fmt.Errorf("%w: exceeded %d blocks", ErrNoEndCard, maxHeaderBlocks)
		}

		err := br.ReadBlock(buf)
		if err != nil {
			return nil, err
		}

		blocksRead++

		for i := 0; i < BlockSize; i += CardSize {
			rawCard := buf[i : i+CardSize]
			c := ParseCard(rawCard)

			if c.Keyword == "END" {
				return h, nil
			}

			// A CONTINUE card is not a card of its own: it carries the next
			// segment of the string the previous card began. Joining it here
			// is what makes a long value arrive whole rather than truncated
			// at the "&" that marks the split.
			if c.Keyword == continueKeyword && len(h.Cards) > 0 {
				if joinContinuation(&h.Cards[len(h.Cards)-1], c) {
					continue
				}
			}

			// Exclude completely blank cards
			if len(c.Keyword) > 0 || len(c.Value) > 0 || len(c.Comment) > 0 {
				// Checked before the append rather than after, so the limit is
				// the number of cards that can be held and not one more.
				if len(h.Cards) >= maxHeaderCards {
					return nil, fmt.Errorf("%w: exceeded %d cards", ErrNoEndCard, maxHeaderCards)
				}

				h.Append(c)
			}
		}
	}
}

// BlockReader guarantees reading exactly 2880 bytes at a time.
type BlockReader struct {
	r io.Reader
}

// NewBlockReader creates a specialized BlockReader handling 2880 byte frames.
// We DO NOT wrap in bufio anymore so the underlying io.Seeker offset stays exact.
func NewBlockReader(r io.Reader) *BlockReader {
	return &BlockReader{r: r}
}

// Read delegates to the underlying stream, so a BlockReader can be handed
// to a payload decoder that reads byte counts rather than whole blocks.
// Header cards still go through ReadBlock; the two share one position.
func (b *BlockReader) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		return n, fmt.Errorf("fits: read: %w", err)
	}

	return n, err //nolint:wrapcheck // io.EOF must pass through unwrapped
}

// ReadBlock fills the provided buffer with exactly 2880 bytes. The error matches
// [io.EOF] where the stream ends, [io.ErrUnexpectedEOF] where it ends within a
// block, and the stream's own error where that fails.
func (b *BlockReader) ReadBlock(buf []byte) error {
	if len(buf) != BlockSize {
		return ErrInvalidBlock
	}

	// Not io.ReadFull, which makes the end within a block the same error that a
	// stream gives of its own when it was cut off.
	for n := 0; n < BlockSize; {
		m, err := b.r.Read(buf[n:])
		n += m

		switch {
		case err == nil, n == BlockSize:
		case n > 0 && errors.Is(err, io.EOF):
			return fmt.Errorf("fits: read block: %w", errShortBlock)
		default:
			return fmt.Errorf("fits: read block: %w", err)
		}
	}

	return nil
}

// ReadBigEndian is a zero-reflection utility to read binary values from FITS arrays
func ReadBigEndian(r io.Reader, data any) error {
	err := binary.Read(r, binary.BigEndian, data)
	if err != nil {
		return fmt.Errorf("fits: read big-endian: %w", err)
	}

	return nil
}

// isImagePayload reports whether an HDU carries image pixels this package can
// decode.
//
// NAXIS of zero is a header-only HDU — the usual shape of a primary header in
// a file whose data lives in extensions — and has no payload to read. An
// XTENSION this package has no reader for is left to the skip path rather than
// guessed at.
func isImagePayload(header *Header) bool {
	naxis, err := header.GetInt("NAXIS")
	if err != nil || naxis <= 0 {
		return false
	}

	xtension, err := header.GetString("XTENSION")
	if err != nil {
		return true // no XTENSION card: the primary HDU
	}

	return strings.TrimSpace(xtension) == "IMAGE"
}
