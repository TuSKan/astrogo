package fits_test

import (
	"bytes"
	"errors"
	"math"
	"strconv"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"github.com/apache/arrow-go/v18/arrow/tensor"

	"github.com/TuSKan/astrogo/fits"
)

// samePhysical reports whether got and want hold the same values, NaN
// matching NaN.
func samePhysical(t *testing.T, name string, got, want []float64) {
	t.Helper()

	if len(got) != len(want) {
		t.Fatalf("%s: %d values, want %d", name, len(got), len(want))
	}

	for i := range want {
		if got[i] != want[i] && (!math.IsNaN(got[i]) || !math.IsNaN(want[i])) {
			t.Errorf("%s: pixel %d is %v, want %v", name, i, got[i], want[i])
		}
	}
}

// physicalOfBoth checks the physical values of image i of data, read whole
// and opened lazily, against want.
func physicalOfBoth(t *testing.T, name string, data []byte, want []float64) {
	t.Helper()

	eager, lazy := openBoth(t, data, 0)

	for _, img := range []struct {
		how string
		hdu *fits.ImageHDU
	}{{"Read", eager}, {"ReadAt", lazy}} {
		got, err := img.hdu.PhysicalValues()
		if err != nil {
			t.Fatalf("%s, %s: %v", name, img.how, err)
		}

		samePhysical(t, name+", "+img.how, got, want)
	}
}

// TestPhysicalValues: every BITPIX gives BZERO + BSCALE·stored in storage
// order, an integer image's BLANK gives NaN, and a floating image's BLANK
// card is ignored, its own NaN staying NaN.
func TestPhysicalValues(t *testing.T) {
	t.Parallel()

	nan := math.NaN()

	for _, tc := range []struct {
		name   string
		bitpix int
		stored []float64
		blank  bool
	}{
		{"BITPIX 8", fits.BitpixUint8, []float64{1, 7, 3, 200, 0, 255}, true},
		{"BITPIX 16", fits.BitpixInt16, []float64{-32768, -7, 3, 32767, 5, 0}, true},
		{"BITPIX 32", fits.BitpixInt32, []float64{-2147483648, -7, 3, 2147483647, 5, 0}, true},
		{"BITPIX 64", fits.BitpixInt64, []float64{-(1 << 50), -7, 3, 1 << 50, 5, 0}, true},
		{"BITPIX -32", fits.BitpixFloat32, []float64{1.5, -7, 3.25, 0x1p100, nan, 0}, false},
		{"BITPIX -64", fits.BitpixFloat64, []float64{1.5, -7, 3.25, 1e300, nan, 0}, false},
	} {
		blank := -7
		if tc.bitpix == fits.BitpixUint8 {
			blank = 7
		}

		data := primaryImage(tc.bitpix, []int{3, 2},
			[]string{card("BSCALE", "2"), card("BZERO", "3"), card("BLANK", strconv.Itoa(blank))},
			func(i int) float64 { return tc.stored[i] })

		want := make([]float64, len(tc.stored))
		for i, v := range tc.stored {
			want[i] = 3 + 2*v
			if tc.blank && v == float64(blank) {
				want[i] = nan
			}
		}

		physicalOfBoth(t, tc.name, data, want)
	}
}

// TestPhysicalValuesOfUnsignedImages: an unsigned image, stored signed and
// offset by BZERO = 2^(n-1), has the offset applied once, so the extremes of
// the stored range read as the extremes of the unsigned one. BLANK is a
// stored value, and BSCALE scales the stored value.
func TestPhysicalValuesOfUnsignedImages(t *testing.T) {
	t.Parallel()

	nan := math.NaN()

	for _, tc := range []struct {
		name   string
		bitpix int
		bzero  string
		stored []float64
	}{
		{"BITPIX 16", fits.BitpixInt16, "32768", []float64{-32768, -1, 0, 32767}},
		{"BITPIX 32", fits.BitpixInt32, "2147483648", []float64{-2147483648, -1, 0, 2147483647}},
		{"BITPIX 64", fits.BitpixInt64, "9223372036854775808", []float64{-(1 << 63), -1, 0, 1 << 62}},
	} {
		offset := math.Pow(2, float64(tc.bitpix-1))
		stored := func(i int) float64 { return tc.stored[i] }

		want := make([]float64, len(tc.stored))
		for i, v := range tc.stored {
			want[i] = offset + v
		}

		physicalOfBoth(t, tc.name, primaryImage(tc.bitpix, []int{4}, []string{card("BZERO", tc.bzero)}, stored), want)

		if tc.bitpix == fits.BitpixInt16 {
			if want[0] != 0 || want[3] != 65535 {
				t.Errorf("BITPIX 16: the stored extremes read %v and %v, want 0 and 65535", want[0], want[3])
			}
		}

		want[1] = nan
		physicalOfBoth(t, tc.name+", BLANK -1",
			primaryImage(tc.bitpix, []int{4}, []string{card("BZERO", tc.bzero), card("BLANK", "-1")}, stored), want)

		for i, v := range tc.stored {
			want[i] = offset + 2*v
		}

		physicalOfBoth(t, tc.name+", BSCALE 2",
			primaryImage(tc.bitpix, []int{4}, []string{card("BZERO", tc.bzero), card("BSCALE", "2")}, stored), want)
	}
}

// builtTensor is a one-axis tensor of dt over the bytes of values.
func builtTensor(dt arrow.DataType, n int, raw []byte) tensor.Interface {
	data := array.NewData(dt, n, []*memory.Buffer{nil, memory.NewBufferBytes(raw)}, nil, 0, 0)
	defer data.Release()

	return tensor.New(data, []int64{int64(n)}, nil, nil)
}

// TestPhysicalValuesOfABuiltImage: an image a caller built, with BSCALE
// left 0, reads as the writer would write it: BSCALE 0 is 1, and an
// unsigned tensor without the unsigned BZERO holds physical values.
func TestPhysicalValuesOfABuiltImage(t *testing.T) {
	t.Parallel()

	floats := []float32{1.5, -2, 40000}
	img := &fits.ImageHDU{Tensor: builtTensor(arrow.PrimitiveTypes.Float32, 3, arrow.Float32Traits.CastToBytes(floats)),
		Axes: []int64{3}, BZero: 1}

	got, err := img.PhysicalValues()
	if err != nil {
		t.Fatal(err)
	}

	samePhysical(t, "float32, BSCALE 0, BZERO 1", got, []float64{2.5, -1, 40001})

	unsigned := []uint16{0, 40000, 65535}
	img = &fits.ImageHDU{Tensor: builtTensor(arrow.PrimitiveTypes.Uint16, 3, arrow.Uint16Traits.CastToBytes(unsigned)),
		Axes: []int64{3}}

	if got, err = img.PhysicalValues(); err != nil {
		t.Fatal(err)
	}

	samePhysical(t, "uint16, BZERO 0", got, []float64{0, 40000, 65535})
}

// TestPhysicalValuesRefusals: an image holding no pixels, and a tensor of a
// type no FITS image stores, are ErrInvalidSection.
func TestPhysicalValuesRefusals(t *testing.T) {
	t.Parallel()

	empty, err := fits.Read(bytes.NewReader(header(imageCards(card("SIMPLE", "T"), fits.BitpixInt16, []int{3, 0})...)))
	if err != nil {
		t.Fatal(err)
	}

	int8s := []int8{1, -2}

	for _, tc := range []struct {
		name string
		img  *fits.ImageHDU
	}{
		{"a zero extent", primaryImageOf(t, empty)},
		{"no tensor", &fits.ImageHDU{Axes: []int64{2}}},
		{"int8", &fits.ImageHDU{Tensor: builtTensor(arrow.PrimitiveTypes.Int8, 2, arrow.Int8Traits.CastToBytes(int8s)),
			Axes: []int64{2}}},
	} {
		if _, err := tc.img.PhysicalValues(); !errors.Is(err, fits.ErrInvalidSection) {
			t.Errorf("%s: %v, want ErrInvalidSection", tc.name, err)
		}
	}
}
