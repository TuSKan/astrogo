package fits_test

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"testing"
	"testing/iotest"

	"github.com/TuSKan/astrogo/fits"
)

// errCutOff is how a remote file says that its transfer was cut off.
var errCutOff = fmt.Errorf("read a.fits: cut off: %w", io.ErrUnexpectedEOF)

// cutOffAt is data, of which nothing can be read from byte cut on.
type cutOffAt struct {
	data []byte
	cut  int
}

func (c cutOffAt) ReadAt(p []byte, off int64) (int, error) {
	n := copy(p, c.data[min(int(off), c.cut):c.cut])
	if n < len(p) {
		return n, errCutOff
	}

	return n, nil
}

// TestATransferCutOffIsNotTheEndOfTheFile: a file whose transfer broke off at
// its second HDU was returned as one of a single HDU, with no error.
func TestATransferCutOffIsNotTheEndOfTheFile(t *testing.T) {
	t.Parallel()

	stored := func(i int) float64 { return float64(i) }

	data := primaryImage(fits.BitpixInt16, []int{30, 20}, nil, stored)
	second := len(data)
	data = append(data, header(append(imageCards("XTENSION= 'IMAGE   '", fits.BitpixInt16, []int{4, 5}),
		card("PCOUNT", "0"), card("GCOUNT", "1"))...)...)
	data = append(data, pixelData(fits.BitpixInt16, 20, stored)...)

	readers := map[string]func(cut int) (*fits.File, error){
		"Read": func(cut int) (*fits.File, error) {
			return fits.Read(io.MultiReader(bytes.NewReader(data[:cut]), iotest.ErrReader(errCutOff)))
		},
		"ReadAt": func(cut int) (*fits.File, error) {
			return fits.ReadAt(cutOffAt{data, cut}, int64(len(data)))
		},
	}

	for name, read := range readers {
		for _, sent := range []int{0, 1, fits.BlockSize - 1} {
			if file, err := read(second + sent); file != nil || !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Errorf("%s of a file cut off %d bytes into its second HDU = %v, %v, want io.ErrUnexpectedEOF",
					name, sent, file, err)
			}
		}
	}

	// A file that really ends there, or a few bytes on, has one HDU.
	for _, more := range []int{0, 1, fits.BlockSize - 1} {
		ended := data[:second+more]

		for name, read := range map[string]func() (*fits.File, error){
			"Read":              func() (*fits.File, error) { return fits.Read(bytes.NewReader(ended)) },
			"Read byte by byte": func() (*fits.File, error) { return fits.Read(iotest.OneByteReader(bytes.NewReader(ended))) },
			"Read to an end that comes with data": func() (*fits.File, error) {
				return fits.Read(iotest.DataErrReader(bytes.NewReader(ended)))
			},
			"ReadAt": func() (*fits.File, error) { return fits.ReadAt(bytes.NewReader(ended), int64(len(ended))) },
		} {
			if file, err := read(); err != nil || len(file.HDUs) != 1 {
				t.Errorf("%s of a file that ends %d bytes after its first HDU = %v, %v, want one HDU", name, more, file, err)
			}
		}
	}
}

// TestABlockWhoseEndComesWithIt is read: a stream may give its end together with
// its last bytes, and another one on its own.
func TestABlockWhoseEndComesWithIt(t *testing.T) {
	t.Parallel()

	want := bytes.Repeat([]byte("END "), fits.BlockSize/4)
	got := make([]byte, fits.BlockSize)

	br := fits.NewBlockReader(iotest.DataErrReader(bytes.NewReader(want)))
	if err := br.ReadBlock(got); err != nil || !bytes.Equal(got, want) {
		t.Errorf("ReadBlock = %v, want the block", err)
	}

	if err := br.ReadBlock(got); !errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("ReadBlock at the end = %v, want io.EOF", err)
	}
}

// TestATruncatedGzipIsNotTheEndOfTheFile: what it holds up to there can end with
// an HDU.
func TestATruncatedGzipIsNotTheEndOfTheFile(t *testing.T) {
	t.Parallel()

	var zipped bytes.Buffer

	z := gzip.NewWriter(&zipped)

	if _, err := z.Write(primaryImage(fits.BitpixInt16, []int{30, 20}, nil, func(i int) float64 { return float64(i) })); err != nil {
		t.Fatal(err)
	}

	// Of a stream that is flushed here and goes on.
	if err := z.Flush(); err != nil {
		t.Fatal(err)
	}

	r, err := gzip.NewReader(&zipped)
	if err != nil {
		t.Fatal(err)
	}

	if file, err := fits.Read(r); file != nil || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("Read of a truncated gzip = %v, %v, want io.ErrUnexpectedEOF", file, err)
	}
}
