package fits

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

// BintableHDU represents a FITS Binary Table extension.
type BintableHDU struct {
	basicHDU

	Batch   arrow.RecordBatch
	Rows    int
	Cols    int
	RowSize int
}

// tformField is one parsed TFORMn: a repeat count and a FITS data-type code.
type tformField struct {
	// null is the column's TNULLn: the stored value that means "undefined".
	// hasNull distinguishes a declared sentinel of zero from no declaration,
	// which are different things.
	null    int64
	repeat  int
	hasNull bool
	code    byte
}

// parseTForm splits a TFORM value such as "1E", "20A" or "J" into its repeat
// count and type code. An absent count means one, per the FITS standard.
func parseTForm(tform string) (tformField, error) {
	t := strings.TrimSpace(tform)

	i := 0
	for i < len(t) && t[i] >= '0' && t[i] <= '9' {
		i++
	}

	repeat := 1

	if i > 0 {
		n, err := strconv.Atoi(t[:i])
		if err != nil {
			return tformField{}, fmt.Errorf("%w: repeat count in %q", ErrBadTForm, tform)
		}

		repeat = n
	}

	if i >= len(t) {
		return tformField{}, fmt.Errorf("%w: no type code in %q", ErrBadTForm, tform)
	}

	return tformField{repeat: repeat, code: t[i]}, nil
}

// width returns the byte width of one element of this field's type.
func (f tformField) width() int {
	switch f.code {
	case 'L', 'B', 'A':
		return 1
	case 'I':
		return 2
	case 'J', 'E':
		return 4
	case 'K', 'D', 'C', 'P':
		return 8
	case 'M', 'Q':
		return 16
	default:
		return 0
	}
}

// size returns the field's total byte width within a row.
func (f tformField) size() int {
	if f.code == 'X' {
		// A bit array: the repeat count is a number of bits.
		return (f.repeat + 7) / 8
	}

	return f.repeat * f.width()
}

// arrowType maps the field to the Arrow type its values are decoded into.
//
// A repeat count above one is a vector per row — a spectrum, a covariance row,
// a per-filter magnitude set — and becomes a fixed-size list of the element
// type. Those columns used to decode as nulls, which discarded the data of
// every table that uses them, and BINTABLEs use them constantly.
//
// A character column is the exception: its repeat count is a width in bytes,
// not a count of values, so "20A" is one twenty-character string rather than
// twenty characters.
func (f tformField) arrowType() arrow.DataType {
	if f.code == 'A' {
		return arrow.BinaryTypes.String
	}

	if f.repeat != 1 {
		elem := f.elementType()

		// A TFORM repeat is bounded by the row width the header declares, so
		// it cannot exceed what an int32 holds; the check is here because that
		// bound lives in the file rather than in the type.
		if elem != arrow.Null && f.repeat > 0 && f.repeat <= math.MaxInt32 {
			n := int32(f.repeat)

			return arrow.FixedSizeListOf(n, elem)
		}

		return arrow.Null
	}

	return f.elementType()
}

// elementType is the Arrow type of one value of this field, ignoring the
// repeat count.
func (f tformField) elementType() arrow.DataType {
	switch f.code {
	case 'L':
		return arrow.FixedWidthTypes.Boolean
	case 'B':
		return arrow.PrimitiveTypes.Uint8
	case 'I':
		return arrow.PrimitiveTypes.Int16
	case 'J':
		return arrow.PrimitiveTypes.Int32
	case 'K':
		return arrow.PrimitiveTypes.Int64
	case 'E':
		return arrow.PrimitiveTypes.Float32
	case 'D':
		return arrow.PrimitiveTypes.Float64
	default:
		return arrow.Null
	}
}

// appendValue decodes one field from a row and appends it to its builder.
//
// FITS binary tables are big-endian regardless of the host, which is why the
// bytes are assembled explicitly rather than cast.
func (f tformField) appendValue(bldr array.Builder, row []byte) {
	// A cell holding the column's declared undefined value is a null, not the
	// number it happens to be stored as. Without this a TNULL of -32768 reads
	// back as the temperature -32768. A vector's elements are checked one by
	// one below, so its first element equal to TNULL leaves the rest of the
	// row defined.
	if f.hasNull && f.repeat == 1 {
		if v, ok := f.storedInt(row); ok && v == f.null {
			bldr.AppendNull()

			return
		}
	}

	switch b := bldr.(type) {
	case *array.NullBuilder:
		b.AppendNull()
	case *array.FixedSizeListBuilder:
		// A vector cell is its elements laid end to end, each at the element
		// width, so the same decoder runs once per element into the list's
		// value builder.
		b.Append(true)

		width := f.width()
		elem := tformField{repeat: 1, code: f.code, null: f.null, hasNull: f.hasNull}

		for i := range f.repeat {
			elem.appendValue(b.ValueBuilder(), row[i*width:(i+1)*width])
		}
	case *array.StringBuilder:
		b.Append(strings.TrimRightFunc(string(row[:f.repeat]), func(r rune) bool {
			return r == ' ' || r == 0
		}))
	case *array.BooleanBuilder:
		b.Append(row[0] == 'T')
	case *array.Uint8Builder:
		b.Append(row[0])
	case *array.Int16Builder:
		// FITS stores signed integers in two's complement, so this is a
		// reinterpretation of the same bits rather than a range conversion.
		b.Append(int16(binary.BigEndian.Uint16(row))) //nolint:gosec // two's-complement reinterpretation
	case *array.Int32Builder:
		b.Append(int32(binary.BigEndian.Uint32(row))) //nolint:gosec // two's-complement reinterpretation
	case *array.Int64Builder:
		b.Append(int64(binary.BigEndian.Uint64(row))) //nolint:gosec // two's-complement reinterpretation
	case *array.Float32Builder:
		// NaN is how a FITS floating-point column says "no value" — it needs
		// no TNULLn because the representation already has room for it. A
		// reader that passed it through would hand a caller a NaN to notice
		// for themselves, in a column where every other absence is a null.
		if v := math.Float32frombits(binary.BigEndian.Uint32(row)); math.IsNaN(float64(v)) {
			b.AppendNull()
		} else {
			b.Append(v)
		}
	case *array.Float64Builder:
		if v := math.Float64frombits(binary.BigEndian.Uint64(row)); math.IsNaN(v) {
			b.AppendNull()
		} else {
			b.Append(v)
		}
	default:
		bldr.AppendNull()
	}
}

// storedInt reads an integer cell at this field's width, for comparison
// against TNULLn. ok is false for a field that is not an integer one.
func (f tformField) storedInt(row []byte) (int64, bool) {
	switch f.code {
	case 'B':
		return int64(row[0]), true
	case 'I':
		return int64(int16(binary.BigEndian.Uint16(row))), true //nolint:gosec // two's-complement reinterpretation
	case 'J':
		return int64(int32(binary.BigEndian.Uint32(row))), true //nolint:gosec // two's-complement reinterpretation
	case 'K':
		return int64(binary.BigEndian.Uint64(row)), true //nolint:gosec // two's-complement reinterpretation
	default:
		return 0, false
	}
}

// ReadBintable reads a FITS BINTABLE extension into an Arrow record batch.
//
// The payload is row-major and big-endian: each row is NAXIS1 bytes holding
// TFIELDS fields laid out consecutively, each sized by its TFORM. Decoding it
// means walking the rows and transposing into per-column builders.
//
// Scaling keywords (TSCALn, TZEROn) and variable-length arrays (the P and Q
// descriptors) are not applied; a column declaring them decodes to its raw
// stored values. Columns whose TFORM has a repeat count above one are vectors
// per row and decode to fixed-size lists rather than being flattened, so a
// caller never receives one column's numbers under another column's name; the
// scalar getters refuse them with [ErrColumnType].
func ReadBintable(h *Header, r io.Reader) (*BintableHDU, error) {
	tfields, err := requiredCount(h, "TFIELDS", maxTFIELDS)
	if err != nil {
		return nil, err
	}

	rows, err := requiredAxis(h, "NAXIS2")
	if err != nil {
		return nil, err
	}

	rowSize, err := requiredAxis(h, "NAXIS1")
	if err != nil {
		return nil, err
	}

	tableBytes, err := mulSize(int64(rowSize), int64(rows))
	if err != nil {
		return nil, err
	}

	// A heap-allocated PCOUNT area follows the table proper, and the whole
	// extension is padded out to a block boundary. A malformed PCOUNT used to
	// read as zero, leaving the heap to be read as the next header (#460).
	pcount, err := optionalCount(h, "PCOUNT", 0)
	if err != nil {
		return nil, err
	}

	if tableBytes > math.MaxInt64-int64(pcount) {
		return nil, fmt.Errorf("%w: %d table bytes + PCOUNT %d overflows", errDataSize, tableBytes, pcount)
	}

	consumed := tableBytes + int64(pcount)

	hdu := &BintableHDU{
		header: h, hType: HDUTypeBinary,
		Rows:    rows,
		Cols:    tfields,
		RowSize: rowSize,
	}

	if rows == 0 || tfields == 0 {
		// Nothing to decode, but the rows, heap and padding are there to step
		// over all the same: returning without them left the next header to
		// be read from this one's data.
		if _, err := io.CopyN(io.Discard, r, consumed); err != nil {
			return nil, fmt.Errorf("fits: skip bintable data: %w", err)
		}

		return hdu, discardPadding(r, consumed)
	}

	fields := make([]arrow.Field, tfields)
	parsed := make([]tformField, tfields)
	offsets := make([]int, tfields)

	offset := 0

	for i := range tfields {
		ttype, _ := h.GetString(fmt.Sprintf("TTYPE%d", i+1))
		tform, _ := h.GetString(fmt.Sprintf("TFORM%d", i+1))

		field, err := parseTForm(tform)
		if err != nil {
			return nil, fmt.Errorf("column %d: %w", i+1, err)
		}

		// FITS pads string values out to the width of their card, so a
		// column arrives as "WAVELENGTH " rather than "WAVELENGTH".
		name := strings.TrimSpace(ttype)
		if name == "" {
			name = fmt.Sprintf("COL%d", i+1)
		}

		parsed[i] = field
		offsets[i] = offset
		fields[i] = arrow.Field{Name: name, Type: field.arrowType(), Nullable: true}

		if v, ok := tnullFor(h, i); ok {
			parsed[i].null, parsed[i].hasNull = v, true
		}

		offset += field.size()
	}

	if offset != rowSize {
		return nil, fmt.Errorf("%w: TFORM widths sum to %d bytes, NAXIS1 declares %d",
			ErrBadTForm, offset, rowSize)
	}

	payload, err := readDeclared(r, tableBytes)
	if err != nil {
		return nil, fmt.Errorf("failed reading bintable payload: %w", err)
	}

	bldr := array.NewRecordBuilder(memory.NewGoAllocator(), arrow.NewSchema(fields, nil))
	defer bldr.Release()

	for row := range rows {
		base := row * rowSize
		for i := range tfields {
			at := base + offsets[i]
			parsed[i].appendValue(bldr.Field(i), payload[at:at+parsed[i].size()])
		}
	}

	hdu.Batch = bldr.NewRecordBatch()

	if _, err := io.CopyN(io.Discard, r, int64(pcount)); err != nil {
		return nil, fmt.Errorf("failed reading bintable heap: %w", err)
	}

	return hdu, discardPadding(r, consumed)
}

// ColumnUnit returns the unit the column named colName declares in its TUNITn
// keyword, such as "deg" or "h", or "" when it declares none. The name matches
// as [BintableHDU.GetFloatColumn] matches it.
//
// A column's values mean nothing without it: a right ascension of 5.92 is
// Betelgeuse in hours and a point 83 degrees away in degrees, and only the
// header says which.
func (hdu *BintableHDU) ColumnUnit(colName string) (string, error) {
	if hdu.Batch == nil {
		return "", ErrUninitBatch
	}

	idx := hdu.columnIndex(colName)
	if idx < 0 {
		return "", fmt.Errorf("%w: %s", ErrColumnNotFound, colName)
	}

	unit, err := hdu.Header().GetString(fmt.Sprintf("TUNIT%d", idx+1))
	if errors.Is(err, ErrKeyNotFound) {
		return "", nil
	}

	if err != nil {
		return "", fmt.Errorf("column %s: TUNIT%d: %w", colName, idx+1, err)
	}

	return strings.TrimSpace(unit), nil
}

// GetStringColumn extracts a FITS binary table column and safely converts it
// to a standard Go string slice. The column's name matches without regard to
// case, as the FITS Standard says it should.
func (hdu *BintableHDU) GetStringColumn(colName string) ([]string, error) {
	if hdu.Batch == nil {
		return nil, ErrUninitBatch
	}

	idx := hdu.columnIndex(colName)
	if idx < 0 {
		return nil, fmt.Errorf("%w: %s", ErrColumnNotFound, colName)
	}

	arr := hdu.Batch.Column(idx)

	value, ok := stringReader(arr)
	if !ok {
		return nil, fmt.Errorf("%w: %s holds %s", ErrColumnType, colName, arr.DataType())
	}

	rows := int(hdu.Batch.NumRows())
	res := make([]string, rows)

	for i := range rows {
		if arr.IsNull(i) {
			continue
		}

		res[i] = value(i)
	}

	return res, nil
}

// stringReader returns how to render one row of arr as a string, or false for
// a column that holds no single value per row.
//
// Every scalar type the decoder produces is here. Int16 and Uint8, TFORM I
// and B, used to fall through a switch with no default, so a column of them
// came back as blanks with no error (#769); a logical column is written as
// FITS writes it, T or F.
func stringReader(arr arrow.Array) (func(int) string, bool) {
	switch a := arr.(type) {
	case *array.String:
		return a.Value, true
	case *array.Boolean:
		return func(i int) string {
			if a.Value(i) {
				return "T"
			}

			return "F"
		}, true
	case *array.Uint8:
		return func(i int) string { return strconv.FormatUint(uint64(a.Value(i)), 10) }, true
	case *array.Int16:
		return func(i int) string { return strconv.FormatInt(int64(a.Value(i)), 10) }, true
	case *array.Int32:
		return func(i int) string { return strconv.FormatInt(int64(a.Value(i)), 10) }, true
	case *array.Int64:
		return func(i int) string { return strconv.FormatInt(a.Value(i), 10) }, true
	case *array.Float32:
		return func(i int) string { return strconv.FormatFloat(float64(a.Value(i)), 'f', -1, 32) }, true
	case *array.Float64:
		return func(i int) string { return strconv.FormatFloat(a.Value(i), 'f', -1, 64) }, true
	case *array.Null:
		// A column the decoder could not read is null in every row.
		return func(int) string { return "" }, true
	default:
		return nil, false
	}
}

// GetFloatColumn extracts a FITS binary table column safely into a standard Go
// float64 slice. The column's name matches without regard to case, as the
// FITS Standard says it should.
func (hdu *BintableHDU) GetFloatColumn(colName string) ([]float64, error) {
	if hdu.Batch == nil {
		return nil, ErrUninitBatch
	}

	idx := hdu.columnIndex(colName)
	if idx < 0 {
		return nil, fmt.Errorf("%w: %s", ErrColumnNotFound, colName)
	}

	arr := hdu.Batch.Column(idx)

	value, ok := floatReader(arr)
	if !ok {
		return nil, fmt.Errorf("%w: %s holds %s", ErrColumnType, colName, arr.DataType())
	}

	rows := int(hdu.Batch.NumRows())
	res := make([]float64, rows)

	for i := range rows {
		// A null is NaN, not zero. Zero is a measurement — a flux of nothing,
		// a magnitude of nothing — and returning it for an absent value is how
		// a missing sample becomes a real one that nothing downstream can
		// identify. NaN is what the float world means by "no value", it is
		// what FITS stores for an undefined float, and every consumer of this
		// already screens for it.
		if arr.IsNull(i) {
			res[i] = math.NaN()

			continue
		}

		res[i] = value(i)
	}

	return res, nil
}

// GetFloatVectorColumn extracts a FITS binary table column holding a vector
// per row, one whose TFORMn repeat count is above one, into one float64 slice
// per row, with the elements in the order the file stores them: for a TDIMn
// array, the first axis varies fastest. The column's name matches without
// regard to case, as the FITS Standard says it should. An undefined element,
// a NaN or an integer's TNULLn value, is NaN, and so is every element of an
// undefined row.
//
// A column holding one value per row is read with
// [BintableHDU.GetFloatColumn] and refused here with [ErrColumnType], as is a
// vector of logical values.
func (hdu *BintableHDU) GetFloatVectorColumn(colName string) ([][]float64, error) {
	if hdu.Batch == nil {
		return nil, ErrUninitBatch
	}

	idx := hdu.columnIndex(colName)
	if idx < 0 {
		return nil, fmt.Errorf("%w: %s", ErrColumnNotFound, colName)
	}

	arr := hdu.Batch.Column(idx)

	list, ok := arr.(*array.FixedSizeList)
	if !ok {
		return nil, fmt.Errorf("%w: %s holds %s", ErrColumnType, colName, arr.DataType())
	}

	values := list.ListValues()

	value, ok := floatReader(values)
	if !ok {
		return nil, fmt.Errorf("%w: %s holds %s", ErrColumnType, colName, arr.DataType())
	}

	res := make([][]float64, list.Len())

	for i := range res {
		start, end := list.ValueOffsets(i)
		row := make([]float64, end-start)

		for k := range row {
			// As in GetFloatColumn, absence is NaN rather than zero.
			if j := int(start) + k; list.IsNull(i) || values.IsNull(j) {
				row[k] = math.NaN()
			} else {
				row[k] = value(j)
			}
		}

		res[i] = row
	}

	return res, nil
}

// floatReader returns how to read one row of arr as a float64, or false for a
// column that holds no single number per row: a logical one, or a vector.
//
// Int16 and Uint8, TFORM I and B, used to fall to a default that wrote NaN,
// so every row of an ordinary integer column read as missing with no error
// (#769). A column this cannot convert is now refused rather than read as
// NaN throughout.
func floatReader(arr arrow.Array) (func(int) float64, bool) {
	switch a := arr.(type) {
	case *array.Float64:
		return a.Value, true
	case *array.Float32:
		return func(i int) float64 { return float64(a.Value(i)) }, true
	case *array.Uint8:
		return func(i int) float64 { return float64(a.Value(i)) }, true
	case *array.Int16:
		return func(i int) float64 { return float64(a.Value(i)) }, true
	case *array.Int32:
		return func(i int) float64 { return float64(a.Value(i)) }, true
	case *array.Int64:
		return func(i int) float64 { return float64(a.Value(i)) }, true
	case *array.String:
		return func(i int) float64 {
			if v, err := strconv.ParseFloat(a.Value(i), 64); err == nil {
				return v
			}

			return math.NaN()
		}, true
	case *array.Null:
		// A column the decoder could not read is null in every row.
		return func(int) float64 { return math.NaN() }, true
	default:
		return nil, false
	}
}

// Type reports that this is a binary table HDU. See [ImageHDU.Type] for why it
// is declared here rather than left to the embedded basicHDU.
func (*BintableHDU) Type() HDUType { return HDUTypeBinary }

// columnIndex returns the index of the column named name, or -1 if there is
// none.
//
// Names compare without regard to case, as the FITS Standard (4.0, §7.3.2)
// says comparisons with TTYPEn values should: "TIME" and "Time" are one name.
// Services differ in the case they write: ESO's airglow service writes "lam"
// where its documentation says "LAM", and the Gaia archive writes its column
// names in lower case.
//
// The standard strongly recommends names that are unique without regard to
// case, but does not require it, so an exact match is preferred: a table
// holding both "flux" and "FLUX" still returns the one asked for.
func (hdu *BintableHDU) columnIndex(name string) int {
	fields := hdu.Batch.Schema().Fields()

	for i, f := range fields {
		if f.Name == name {
			return i
		}
	}

	for i, f := range fields {
		if strings.EqualFold(f.Name, name) {
			return i
		}
	}

	return -1
}
