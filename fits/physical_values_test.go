package fits_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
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

// pixelBox is the box holding only pixel k, in storage order, of an image of
// extents axes.
func pixelBox(axes []int64, k int) (lower, upper []int64) {
	lower = make([]int64, len(axes))
	upper = make([]int64, len(axes))
	rest := int64(k)

	for i := len(axes) - 1; i >= 0; i-- {
		lower[i] = rest % axes[i]
		upper[i] = lower[i] + 1
		rest /= axes[i]
	}

	return lower, upper
}

// physicalOfBoth checks the physical values of the primary image of data,
// read whole and opened lazily, against want: the whole image, the box past
// the first index of its slowest axis, and each pixel's own box.
func physicalOfBoth(t *testing.T, name string, data []byte, want []float64) {
	t.Helper()

	eager, lazy := openBoth(t, data, 0)

	for _, img := range []struct {
		how string
		hdu *fits.ImageHDU
	}{{"Read", eager}, {"ReadAt", lazy}} {
		axes := img.hdu.Axes
		zero := make([]int64, len(axes))

		got, err := img.hdu.PhysicalValues(zero, axes)
		if err != nil {
			t.Fatalf("%s, %s: %v", name, img.how, err)
		}

		samePhysical(t, name+", "+img.how, got, want)

		past := slices.Clone(zero)
		past[0] = 1

		if got, err = img.hdu.PhysicalValues(past, axes); err != nil {
			t.Fatalf("%s, %s, past the first index: %v", name, img.how, err)
		}

		samePhysical(t, name+", "+img.how+", past the first index", got, want[len(want)/int(axes[0]):])

		for k := range want {
			lower, upper := pixelBox(axes, k)

			if got, err = img.hdu.PhysicalValues(lower, upper); err != nil {
				t.Fatalf("%s, %s, pixel %d: %v", name, img.how, k, err)
			}

			samePhysical(t, fmt.Sprintf("%s, %s, pixel %d", name, img.how, k), got, want[k:k+1])
		}
	}
}

// TestPhysicalValues: every BITPIX gives BZERO + BSCALE·stored in storage
// order, over the whole image and over a box, an integer image's BLANK gives
// NaN, and a floating image's BLANK card is ignored, its own NaN staying NaN.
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
// offset by BZERO = 2^(n-1), has the offset applied once, over the whole image
// and over a box, so the extremes of the stored range read as the extremes of
// the unsigned one. BLANK is a stored value, and BSCALE scales the stored
// value.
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

	got, err := img.PhysicalValues([]int64{0}, img.Axes)
	if err != nil {
		t.Fatal(err)
	}

	samePhysical(t, "float32, BSCALE 0, BZERO 1", got, []float64{2.5, -1, 40001})

	unsigned := []uint16{0, 40000, 65535}
	img = &fits.ImageHDU{Tensor: builtTensor(arrow.PrimitiveTypes.Uint16, 3, arrow.Uint16Traits.CastToBytes(unsigned)),
		Axes: []int64{3}}

	if got, err = img.PhysicalValues([]int64{1}, img.Axes); err != nil {
		t.Fatal(err)
	}

	samePhysical(t, "uint16, BZERO 0", got, []float64{40000, 65535})
}

// TestPhysicalValuesRefusals: an image holding no pixels, a box Section
// refuses, and a tensor of a type no FITS image stores are ErrInvalidSection.
func TestPhysicalValuesRefusals(t *testing.T) {
	t.Parallel()

	empty, err := fits.Read(bytes.NewReader(header(imageCards(card("SIMPLE", "T"), fits.BitpixInt16, []int{3, 0})...)))
	if err != nil {
		t.Fatal(err)
	}

	_, lazy := openBoth(t, primaryImage(fits.BitpixInt16, []int{3, 2}, nil, func(i int) float64 { return float64(i) }), 0)
	int8s := []int8{1, -2}

	for _, tc := range []struct {
		name         string
		img          *fits.ImageHDU
		lower, upper []int64
	}{
		{"a zero extent", primaryImageOf(t, empty), []int64{0, 0}, []int64{0, 3}},
		{"no tensor", &fits.ImageHDU{Axes: []int64{2}}, []int64{0}, []int64{2}},
		{"int8", &fits.ImageHDU{Tensor: builtTensor(arrow.PrimitiveTypes.Int8, 2, arrow.Int8Traits.CastToBytes(int8s)),
			Axes: []int64{2}}, []int64{0}, []int64{2}},
		{"a reversed box", lazy, []int64{1, 2}, []int64{0, 3}},
		{"a box past the image", lazy, []int64{0, 0}, []int64{2, 4}},
		{"a box with an axis too few", lazy, []int64{0}, []int64{2}},
	} {
		if _, err := tc.img.PhysicalValues(tc.lower, tc.upper); !errors.Is(err, fits.ErrInvalidSection) {
			t.Errorf("%s: %v, want ErrInvalidSection", tc.name, err)
		}
	}
}

// TestPhysicalValuesOfASourceShorterThanItsSize: a box reaching past the end
// of a source holding less than ReadAt was told is an error wrapping
// io.ErrUnexpectedEOF, and a box the source holds is still read.
func TestPhysicalValuesOfASourceShorterThanItsSize(t *testing.T) {
	t.Parallel()

	data := primaryImage(fits.BitpixInt16, []int{7, 5, 3}, []string{card("BZERO", "1")},
		func(i int) float64 { return float64(i) })

	file, err := fits.ReadAt(bytes.NewReader(data[:fits.BlockSize+100]), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}

	img := primaryImageOf(t, file)

	if _, err := img.PhysicalValues([]int64{0, 0, 0}, img.Axes); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("a box past the source's end: err %v, want io.ErrUnexpectedEOF", err)
	}

	got, err := img.PhysicalValues([]int64{0, 0, 0}, []int64{1, 1, 7})
	if err != nil {
		t.Fatalf("a box the source holds: %v", err)
	}

	samePhysical(t, "the first row", got, []float64{1, 2, 3, 4, 5, 6, 7})
}
