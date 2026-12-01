package votable

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf16"
)

// ErrMalformedStream reports a BINARY2 stream that does not decode against its
// table's FIELD declarations: a row cut short, a variable-length count larger
// than what remains, an arraysize or datatype this reader does not know, or
// base64 that does not decode.
//
// A stream is a run of rows with no delimiters, so a field read wrong puts
// every value after it out of step. Decoding stops at the first such error
// rather than returning rows that line up with the wrong columns.
var ErrMalformedStream = errors.New("votable: malformed BINARY2 stream")

// binary2Reader follows the first table's FIELDs and BINARY2 stream through
// Read's token walk: it keeps each field's datatype and arraysize, collects the
// stream's base64, and decodes it when the stream ends.
type binary2Reader struct {
	specs []fieldSpec

	// specErr is the first FIELD whose datatype or arraysize did not parse,
	// which matters only if the table turns out to be BINARY2.
	specErr error

	inBinary2, inStream bool
	stream              strings.Builder
}

// field records a FIELD of the first table.
func (b *binary2Reader) field(t xml.StartElement, name string) {
	spec, err := newFieldSpec(attr(t, "datatype"), attr(t, "arraysize"))
	if err != nil && b.specErr == nil {
		b.specErr = fmt.Errorf("field %q: %w", name, err)
	}

	b.specs = append(b.specs, spec)
}

// start handles a BINARY2 or STREAM element; first reports whether it belongs
// to the first table, the result.
func (b *binary2Reader) start(t xml.StartElement, name string, first bool) error {
	switch {
	case name == "binary2" && first:
		b.inBinary2 = true
	case name == "stream" && b.inBinary2:
		// The stream inline, as base64, is what a TAP or DataLink service
		// writes. One fetched from elsewhere (href) or gzipped is not read,
		// and says so rather than reading as an empty table.
		if href := attr(t, "href"); href != "" {
			return fmt.Errorf("%w: a stream fetched from %q", ErrMalformedStream, href)
		}

		if enc := attr(t, "encoding"); !strings.EqualFold(enc, "base64") {
			return fmt.Errorf("%w: stream encoding %q", ErrMalformedStream, enc)
		}

		b.inStream = true

		b.stream.Reset()
	}

	return nil
}

// end handles the end of a STREAM or BINARY2 element: the rows a stream
// decodes to, and whether the table's data has ended.
func (b *binary2Reader) end(name string) (rows [][]string, ended bool, err error) {
	switch {
	case name == "stream" && b.inStream:
		b.inStream = false

		if b.specErr != nil {
			return nil, false, b.specErr
		}

		rows, err = decodeBinary2(b.stream.String(), b.specs)

		return rows, false, err
	case name == "binary2" && b.inBinary2:
		b.inBinary2 = false

		return nil, true, nil
	}

	return nil, false, nil
}

// fieldSpec is what decoding one field of a BINARY2 row needs: its datatype,
// and its arraysize as dimensions, fastest-varying first.
type fieldSpec struct {
	datatype string

	// fixed is the product of the fixed dimensions: the element count of a
	// fixed array, or of each unit a variable array's count multiplies.
	fixed int

	// variable marks an arraysize whose last dimension is "*" or "N*": the
	// row carries a 4-byte count of that dimension before the values.
	variable bool

	// text marks a char or unicodeChar array, read as one string rather
	// than as elements.
	text bool
}

// newFieldSpec parses a FIELD's datatype and arraysize. An absent arraysize is
// one element. "N", "NxM" and so on are fixed; a last dimension of "*" or "N*"
// is variable, its length written into each row.
func newFieldSpec(datatype, arraysize string) (fieldSpec, error) {
	spec := fieldSpec{datatype: datatype, fixed: 1}

	if _, ok := elementSize[datatype]; !ok {
		return fieldSpec{}, fmt.Errorf("%w: datatype %q", ErrMalformedStream, datatype)
	}

	spec.text = datatype == "char" || datatype == "unicodeChar"

	if arraysize = strings.TrimSpace(arraysize); arraysize == "" {
		return spec, nil
	}

	dims := strings.Split(arraysize, "x")

	for i, d := range dims {
		if i == len(dims)-1 && strings.HasSuffix(d, "*") {
			// "*" alone, or "N*" with N the most elements: N bounds nothing
			// the count does not, but must be a number.
			if limit := strings.TrimSuffix(d, "*"); limit != "" {
				if n, err := strconv.Atoi(limit); err != nil || n < 0 {
					return fieldSpec{}, fmt.Errorf("%w: arraysize %q", ErrMalformedStream, arraysize)
				}
			}

			spec.variable = true

			continue
		}

		n, err := strconv.Atoi(d)
		if err != nil || n < 0 {
			return fieldSpec{}, fmt.Errorf("%w: arraysize %q", ErrMalformedStream, arraysize)
		}

		if n > 0 && spec.fixed > math.MaxInt32/n {
			return fieldSpec{}, fmt.Errorf("%w: arraysize %q is too large", ErrMalformedStream, arraysize)
		}

		spec.fixed *= n
	}

	return spec, nil
}

// elementSize is the bytes one element of each datatype takes. A bit array is
// packed eight to a byte and handled apart.
var elementSize = map[string]int{
	"boolean":       1,
	"bit":           1,
	"unsignedByte":  1,
	"short":         2,
	"int":           4,
	"long":          8,
	"char":          1,
	"unicodeChar":   2,
	"float":         4,
	"double":        8,
	"floatComplex":  8,
	"doubleComplex": 16,
}

// decodeBinary2 decodes a base64 BINARY2 stream into rows of strings, in the
// form TABLEDATA gives them: a number in the shortest text that reads back to
// it exactly, an array's elements separated by spaces in the stream's order, a
// string whole, and a null, flagged by the row's null mask, as "".
func decodeBinary2(stream string, specs []fieldSpec) ([][]string, error) {
	data, err := base64.StdEncoding.DecodeString(strings.Map(dropSpace, stream))
	if err != nil {
		return nil, fmt.Errorf("%w: base64: %w", ErrMalformedStream, err)
	}

	if len(data) > 0 && len(specs) == 0 {
		return nil, fmt.Errorf("%w: %d bytes of rows and no fields to read them by", ErrMalformedStream, len(data))
	}

	d := &rowDecoder{data: data}
	maskLen := (len(specs) + 7) / 8

	var rows [][]string

	for d.pos < len(d.data) {
		mask, err := d.take(maskLen)
		if err != nil {
			return nil, fmt.Errorf("row %d: %w", len(rows), err)
		}

		row := make([]string, len(specs))

		for i, spec := range specs {
			v, err := d.field(spec)
			if err != nil {
				return nil, fmt.Errorf("row %d, field %d: %w", len(rows), i, err)
			}

			// The bit is checked after reading: a null field still occupies
			// its bytes, so it must be read to stay in step.
			if mask[i/8]&(0x80>>(i%8)) == 0 {
				row[i] = v
			}
		}

		rows = append(rows, row)
	}

	return rows, nil
}

func dropSpace(r rune) rune {
	switch r {
	case ' ', '\t', '\n', '\r':
		return -1
	default:
		return r
	}
}

// rowDecoder reads values from a decoded stream, never past its end.
type rowDecoder struct {
	data []byte
	pos  int
}

// take returns the next n bytes, or ErrMalformedStream when fewer remain.
func (d *rowDecoder) take(n int) ([]byte, error) {
	if n < 0 || n > len(d.data)-d.pos {
		return nil, fmt.Errorf("%w: %d bytes wanted, %d left", ErrMalformedStream, n, len(d.data)-d.pos)
	}

	b := d.data[d.pos : d.pos+n]
	d.pos += n

	return b, nil
}

// field reads one field's value as a string.
func (d *rowDecoder) field(spec fieldSpec) (string, error) {
	count := spec.fixed

	if spec.variable {
		b, err := d.take(4)
		if err != nil {
			return "", err
		}

		n := signed32(b)
		left := int64(len(d.data) - d.pos)

		// Bounded by what is left before anything is sized from it: the
		// count is somebody else's, and a file can claim two billion. No
		// element is smaller than a bit, so a count past eight per byte left
		// is refused before the multiplications below could overflow.
		if n < 0 || n*int64(max(count, 1)) > 8*left || needed(spec.datatype, n*int64(count)) > left {
			return "", fmt.Errorf("%w: a count of %d at byte %d with %d bytes left",
				ErrMalformedStream, n, d.pos-4, left)
		}

		count *= int(n)
	}

	if spec.datatype == "bit" {
		b, err := d.take((count + 7) / 8)
		if err != nil {
			return "", err
		}

		return bits(b, count), nil
	}

	b, err := d.take(count * elementSize[spec.datatype])
	if err != nil {
		return "", err
	}

	if spec.text {
		return text(b, spec.datatype), nil
	}

	size := elementSize[spec.datatype]
	parts := make([]string, count)

	for k := range parts {
		parts[k] = element(b[k*size:(k+1)*size], spec.datatype, count == 1)
	}

	return strings.Join(parts, " "), nil
}

// signed16 and signed32 read a big-endian two's-complement short and int, by
// arithmetic rather than a narrowing conversion.
func signed16(b []byte) int64 {
	v := int64(binary.BigEndian.Uint16(b))
	if v >= 1<<15 {
		v -= 1 << 16
	}

	return v
}

func signed32(b []byte) int64 {
	v := int64(binary.BigEndian.Uint32(b))
	if v >= 1<<31 {
		v -= 1 << 32
	}

	return v
}

// needed is the bytes n elements of datatype dt take.
func needed(dt string, n int64) int64 {
	if dt == "bit" {
		return (n + 7) / 8
	}

	return n * int64(elementSize[dt])
}

// element formats one big-endian element of datatype dt. A boolean with no
// value is "" alone and "?" within an array, as TABLEDATA writes them.
func element(b []byte, dt string, alone bool) string {
	switch dt {
	case "boolean":
		switch b[0] {
		case 'T', 't', '1':
			return "T"
		case 'F', 'f', '0':
			return "F"
		}

		if alone {
			return ""
		}

		return "?"
	case "unsignedByte":
		return strconv.FormatUint(uint64(b[0]), 10)
	case "short":
		return strconv.FormatInt(signed16(b), 10)
	case "int":
		return strconv.FormatInt(signed32(b), 10)
	case "long":
		// The 64 bits are a two's-complement long, which no wider type holds
		// to read them through arithmetic.
		return strconv.FormatInt(int64(binary.BigEndian.Uint64(b)), 10) //nolint:gosec // reinterpreting the bits is the decoding
	case "float":
		return strconv.FormatFloat(float64(math.Float32frombits(binary.BigEndian.Uint32(b))), 'g', -1, 32)
	case "double":
		return strconv.FormatFloat(math.Float64frombits(binary.BigEndian.Uint64(b)), 'g', -1, 64)
	case "floatComplex":
		return element(b[:4], "float", true) + " " + element(b[4:], "float", true)
	default: // doubleComplex, the one size elementSize leaves
		return element(b[:8], "double", true) + " " + element(b[8:], "double", true)
	}
}

// text reads a char or unicodeChar array as a string, ending at the first NUL,
// which pads a fixed-length string.
func text(b []byte, dt string) string {
	if dt == "char" {
		if i := bytes.IndexByte(b, 0); i >= 0 {
			b = b[:i]
		}

		return string(b)
	}

	u := make([]uint16, 0, len(b)/2)

	for k := 0; k+1 < len(b); k += 2 {
		c := binary.BigEndian.Uint16(b[k:])
		if c == 0 {
			break
		}

		u = append(u, c)
	}

	return string(utf16.Decode(u))
}

// bits formats the first n bits of b, most significant first, as "0" and "1"
// separated by spaces.
func bits(b []byte, n int) string {
	parts := make([]string, n)

	for k := range parts {
		parts[k] = "0"
		if b[k/8]&(0x80>>(k%8)) != 0 {
			parts[k] = "1"
		}
	}

	return strings.Join(parts, " ")
}
