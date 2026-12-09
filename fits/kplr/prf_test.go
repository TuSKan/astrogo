package kplr_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"testing"

	"github.com/TuSKan/astrogo/fits"
	"github.com/TuSKan/astrogo/fits/kplr"
)

// prfFixture is a PRF file's primary cards and its images' cards and samples,
// kept apart so a test can change one before it is written.
type prfFixture struct {
	primary [][2]string
	images  [][][2]string
	value   func(k, i int) float64
}

// prfPlaces are the CCD columns and rows at which the Kepler PRF files'
// images were measured: the output's four corners and its center.
func prfPlaces() [][2]float64 {
	return [][2]float64{{11.99, 19.99}, {11.99, 1042.99}, {1110.99, 1042.99}, {1110.99, 19.99}, {549.49, 511.49}}
}

// newPRF is module 3's output 2, five images on a grid of 3 rows by 4
// columns, 0.25 pixel apart along the columns and 0.2 along the rows, so a
// reader that swaps the axes or the steps reads the wrong grid. Sample i of
// image k holds 100k + i.
func newPRF() prfFixture {
	f := prfFixture{
		primary: [][2]string{{"SIMPLE", "T"}, {"BITPIX", "8"}, {"NAXIS", "0"}, {"EXTEND", "T"}, {"TELESCOP", "'Kepler'"},
			{"CHANNEL", "6"}, {"MODULE", "3"}, {"OUTPUT", "2"}},
		value: func(k, i int) float64 { return float64(100*k + i) },
	}

	for k, at := range prfPlaces() {
		f.images = append(f.images, [][2]string{{"XTENSION", "'IMAGE'"}, {"BITPIX", "-32"}, {"NAXIS", "2"}, {"NAXIS1", "4"},
			{"NAXIS2", "3"}, {"PCOUNT", "0"}, {"GCOUNT", "1"}, {"EXTNAME", fmt.Sprintf("'PRF_M3_O2_P%d'", k+1)},
			{"CRVAL1P", strconv.FormatFloat(at[0], 'g', -1, 64)}, {"CRVAL2P", strconv.FormatFloat(at[1], 'g', -1, 64)},
			{"CDELT1P", "0.25"}, {"CDELT2P", "0.2"}})
	}

	return f
}

// encodePRF writes the fixture independently of the reader.
func encodePRF(tb testing.TB, f prfFixture) []byte {
	tb.Helper()

	units := make([]hdu, 0, 1+len(f.images))
	units = append(units, hdu{cards: f.primary})

	for k, cards := range f.images {
		units = append(units, hdu{cards, imageData(tb, cards, func(i int) float64 { return f.value(k, i) })})
	}

	return writeFITS(units...)
}

func readPRF(tb testing.TB, data []byte) (*kplr.PRF, error) {
	tb.Helper()

	file, err := fits.Read(bytes.NewReader(data))
	if err != nil {
		tb.Fatal(err)
	}

	p, err := kplr.ReadPRF(file)
	if err != nil {
		return nil, fmt.Errorf("read the fixture: %w", err)
	}

	return p, nil
}

func TestReadPRF(t *testing.T) {
	p, err := readPRF(t, encodePRF(t, newPRF()))
	if err != nil {
		t.Fatal(err)
	}

	if p.Module != 3 || p.Output != 2 || p.Channel != 6 || p.Rows != 3 || p.Columns != 4 || p.ColumnStep != .25 || p.RowStep != .2 {
		t.Errorf("PRF %+v, want module 3, output 2, channel 6 on a grid of 3 × 4 by 0.25 × 0.2", p)
	}

	if len(p.Images) != 5 {
		t.Fatalf("%d images, want 5", len(p.Images))
	}

	for k, img := range p.Images {
		want := make([]float64, 12)
		for i := range want {
			want[i] = float64(100*k + i)
		}

		if at := prfPlaces()[k]; img.Column != at[0] || img.Row != at[1] || !slices.Equal(img.Values, want) {
			t.Errorf("image %d at column %v, row %v holds %v, want %v at %v", k+1, img.Column, img.Row, img.Values, want, at)
		}
	}

	// The sample in grid row 2 and column 1 of the center image.
	if got := p.Images[4].Values[2*p.Columns+1]; got != 409 {
		t.Errorf("image 5, row 2, column 1: %v, want 409", got)
	}
}

func TestReadPRFRefuses(t *testing.T) {
	image := func(k int, change func([][2]string) [][2]string) func(*prfFixture) {
		return func(f *prfFixture) { f.images[k] = change(f.images[k]) }
	}
	card := func(key, value string) func([][2]string) [][2]string {
		return func(cards [][2]string) [][2]string { return setCard(cards, key, value) }
	}

	for _, tc := range []struct {
		name   string
		change func(*prfFixture)
	}{
		{"another mission", func(f *prfFixture) { f.primary = setCard(f.primary, "TELESCOP", "'TESS'") }},
		{"no module", func(f *prfFixture) { f.primary = setCard(f.primary, "MODULE", "") }},
		{"no channel", func(f *prfFixture) { f.primary = setCard(f.primary, "CHANNEL", "") }},
		{"no images", func(f *prfFixture) { f.images = nil }},
		{"a one-dimensional image", image(1, func(c [][2]string) [][2]string { return setCard(setCard(c, "NAXIS", "1"), "NAXIS2", "") })},
		{"an empty image", image(0, card("NAXIS1", "0"))},
		{"no CRVAL2P", image(3, card("CRVAL2P", ""))},
		{"a step that is not a number", image(0, card("CDELT1P", "NaN"))},
		{"a zero step", image(0, card("CDELT2P", "0"))},
		{"another grid", image(2, card("NAXIS1", "5"))},
		{"another step", image(4, card("CDELT1P", "0.3"))},
		{"a sample that is not finite", func(f *prfFixture) {
			f.value = func(k, i int) float64 { return finiteOrNaN(float64(100*k+i), k == 2 && i == 7) }
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPRF()
			tc.change(&f)

			if _, err := readPRF(t, encodePRF(t, f)); !errors.Is(err, kplr.ErrInvalidProduct) {
				t.Fatalf("error %v, want ErrInvalidProduct", err)
			}
		})
	}

	if _, err := kplr.ReadPRF(&fits.File{}); !errors.Is(err, kplr.ErrInvalidProduct) {
		t.Errorf("a file without HDUs: %v, want ErrInvalidProduct", err)
	}
}

// errGone is a source that no longer serves its bytes.
var errGone = errors.New("source gone")

// fadingSource serves its bytes until gone is set.
type fadingSource struct {
	data []byte
	gone bool
}

func (s *fadingSource) ReadAt(p []byte, off int64) (int, error) {
	if s.gone {
		return 0, errGone
	}

	n, err := bytes.NewReader(s.data).ReadAt(p, off)
	if err != nil && !errors.Is(err, io.EOF) {
		return n, fmt.Errorf("read the fixture: %w", err)
	}

	return n, err //nolint:wrapcheck // io.ReaderAt's contract: io.EOF is returned unwrapped.
}

// TestReadPRFRefusesUnreadableSamples: an image read by fits.ReadAt leaves
// its samples in the source, and a source that fails when they are read is
// refused.
func TestReadPRFRefusesUnreadableSamples(t *testing.T) {
	src := &fadingSource{data: encodePRF(t, newPRF())}

	file, err := fits.ReadAt(src, int64(len(src.data)))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := kplr.ReadPRF(file); err != nil {
		t.Fatalf("while the source serves: %v", err)
	}

	src.gone = true

	if _, err := kplr.ReadPRF(file); !errors.Is(err, kplr.ErrInvalidProduct) || !errors.Is(err, errGone) {
		t.Errorf("error %v, want ErrInvalidProduct wrapping the source's", err)
	}
}

// FuzzReadPRF holds the reader to never panicking on a file that fits.Read
// accepts.
func FuzzReadPRF(f *testing.F) {
	f.Add(encodePRF(f, newPRF()))

	one := newPRF()
	one.images = one.images[:1]
	f.Add(encodePRF(f, one))

	f.Fuzz(func(_ *testing.T, data []byte) {
		file, err := fits.Read(bytes.NewReader(data))
		if err != nil {
			return
		}

		_, _ = kplr.ReadPRF(file)
	})
}
