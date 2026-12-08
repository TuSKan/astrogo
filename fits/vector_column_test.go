package fits_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"

	"github.com/TuSKan/astrogo/fits"
)

// vectorTable builds a FITS file whose BINTABLE has two rows of: a 2×2
// float image per row (4E, TDIM (2,2)), three integers with TNULL -1 (3J), a
// scalar (D) and two logicals (2L). Row 0's COUNTS starts with its TNULL;
// row 1's IMAGE holds a NaN and its COUNTS a TNULL in the middle.
func vectorTable(t *testing.T) *fits.BintableHDU {
	t.Helper()

	primary := card("SIMPLE", "T") + card("BITPIX", "8") + card("NAXIS", "0") +
		card("EXTEND", "T") + "END"

	header := card("XTENSION", "'BINTABLE'") +
		card("BITPIX", "8") +
		card("NAXIS", "2") +
		card("NAXIS1", "38") + // 4E + 3J + D + 2L
		card("NAXIS2", "2") +
		card("PCOUNT", "0") +
		card("GCOUNT", "1") +
		card("TFIELDS", "4") +
		card("TTYPE1", "'IMAGE   '") + card("TFORM1", "'4E      '") + card("TDIM1", "'(2,2)   '") +
		card("TTYPE2", "'COUNTS  '") + card("TFORM2", "'3J      '") + card("TNULL2", "-1") +
		card("TTYPE3", "'DEPTH   '") + card("TFORM3", "'D       '") +
		card("TTYPE4", "'FLAGS   '") + card("TFORM4", "'2L      '") +
		"END"

	var payload bytes.Buffer

	for _, row := range []struct {
		image  [4]float32
		counts [3]int32
		depth  float64
	}{
		{[4]float32{1, 2, 3, 4}, [3]int32{-1, 20, 30}, 0.5},
		{[4]float32{5, float32(math.NaN()), 7, 8}, [3]int32{10, -1, 30}, 0.25},
	} {
		for _, v := range []any{row.image, row.counts, row.depth} {
			if err := binary.Write(&payload, binary.BigEndian, v); err != nil {
				t.Fatal(err)
			}
		}

		payload.WriteString("TF")
	}

	if payload.Len() != 2*38 {
		t.Fatalf("the payload is %d bytes, the header declares %d", payload.Len(), 2*38)
	}

	raw := pad([]byte(primary))
	raw = append(raw, pad([]byte(header))...)
	raw = append(raw, pad(payload.Bytes())...)

	f, err := fits.Read(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}

	table, ok := f.HDUs[1].(*fits.BintableHDU)
	if !ok {
		t.Fatalf("HDU 1 is %T, want *fits.BintableHDU", f.HDUs[1])
	}

	return table
}

// sameFloats reports whether got and want hold the same values, NaN matching
// NaN.
func sameFloats(got, want []float64) bool {
	if len(got) != len(want) {
		return false
	}

	for i := range want {
		if got[i] != want[i] && !(math.IsNaN(got[i]) && math.IsNaN(want[i])) {
			return false
		}
	}

	return true
}

func TestGetFloatVectorColumn(t *testing.T) {
	t.Parallel()

	table := vectorTable(t)
	nan := math.NaN()

	for _, tc := range []struct {
		name string
		want [][]float64
	}{
		// The case does not matter, and a NaN element is NaN.
		{"image", [][]float64{{1, 2, 3, 4}, {5, nan, 7, 8}}},
		// A TNULL element is NaN by itself, whether it comes first or not.
		{"COUNTS", [][]float64{{nan, 20, 30}, {10, nan, 30}}},
	} {
		got, err := table.GetFloatVectorColumn(tc.name)
		if err != nil {
			t.Fatalf("GetFloatVectorColumn(%q): %v", tc.name, err)
		}

		if len(got) != len(tc.want) {
			t.Fatalf("%s has %d rows, want %d", tc.name, len(got), len(tc.want))
		}

		for i := range tc.want {
			if !sameFloats(got[i], tc.want[i]) {
				t.Errorf("%s row %d = %v, want %v", tc.name, i, got[i], tc.want[i])
			}
		}
	}
}

func TestGetFloatVectorColumnRefusals(t *testing.T) {
	t.Parallel()

	table := vectorTable(t)

	for _, tc := range []struct {
		name string
		want error
	}{
		{"DEPTH", fits.ErrColumnType},       // one value per row
		{"FLAGS", fits.ErrColumnType},       // logicals
		{"MISSING", fits.ErrColumnNotFound}, // no such column
	} {
		if _, err := table.GetFloatVectorColumn(tc.name); !errors.Is(err, tc.want) {
			t.Errorf("GetFloatVectorColumn(%q) = %v, want %v", tc.name, err, tc.want)
		}
	}

	if _, err := (&fits.BintableHDU{}).GetFloatVectorColumn("IMAGE"); !errors.Is(err, fits.ErrUninitBatch) {
		t.Errorf("a table without a batch gave %v, want %v", err, fits.ErrUninitBatch)
	}
}

// TestGetFloatVectorColumnNullRow: a row that is undefined as a whole, which
// a batch built in memory can hold, reads as NaN in every element.
func TestGetFloatVectorColumnNullRow(t *testing.T) {
	t.Parallel()

	schema := arrow.NewSchema([]arrow.Field{
		{Name: "FLUX", Type: arrow.FixedSizeListOf(2, arrow.PrimitiveTypes.Float64), Nullable: true},
	}, nil)

	rb := array.NewRecordBuilder(memory.NewGoAllocator(), schema)
	defer rb.Release()

	flux := builderAs[*array.FixedSizeListBuilder](t, rb, 0)

	values, ok := flux.ValueBuilder().(*array.Float64Builder)
	if !ok {
		t.Fatalf("FLUX value builder is %T", flux.ValueBuilder())
	}

	flux.Append(true)
	values.AppendValues([]float64{1.5, 2.5}, nil)
	flux.AppendNull()

	batch := rb.NewRecordBatch()
	defer batch.Release()

	got, err := (&fits.BintableHDU{Batch: batch}).GetFloatVectorColumn("FLUX")
	if err != nil {
		t.Fatalf("GetFloatVectorColumn: %v", err)
	}

	want := [][]float64{{1.5, 2.5}, {math.NaN(), math.NaN()}}
	if len(got) != len(want) || !sameFloats(got[0], want[0]) || !sameFloats(got[1], want[1]) {
		t.Errorf("FLUX = %v, want %v", got, want)
	}
}
