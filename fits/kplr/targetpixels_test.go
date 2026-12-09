package kplr_test

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/fits"
	"github.com/TuSKan/astrogo/fits/kplr"
	"github.com/TuSKan/astrogo/unit"
)

// tpfColumn is a TARGETTABLES column: form D is a float64, J an int32, and E
// a float32, each with an optional repeat count before it. value gives a
// row's elements.
type tpfColumn struct {
	name, form, unit, dim string
	value                 func(row int) []float64
}

// tpfFixture is a target pixel file's parts, kept apart so a test can change
// one before it is written. order names the extensions in file order, t for
// the TARGETTABLES table and a for the APERTURE image.
type tpfFixture struct {
	primary, table, aperture [][2]string
	columns                  []tpfColumn
	rows                     int
	order                    string
}

// The fixture's stamp is 4 rows by 5 columns, so a reader that swaps the axes
// reads the wrong pixels.
const stampRows, stampColumns = 4, 5

// fixtureTime is exposure i's TIME, NaN for exposure 3, as Kepler leaves an
// exposure the spacecraft did not time.
func fixtureTime(i int) float64 {
	return finiteOrNaN(260.2+float64(i)*0.02043359821692, i == 3)
}

// fixtureFlux is pixel k's flux in exposure i, distinct for every pixel and
// exposure, NaN for pixel 7 of exposure 4.
func fixtureFlux(i, k int) float64 { return finiteOrNaN(float64(1000*i+k), i == 4 && k == 7) }

func fixtureSigma(k int) float64 { return 1 + float64(k)/4 }

// fixtureQuality flags exposure 2, as Kepler flags one an attitude tweak
// disturbed.
func fixtureQuality(i int) []float64 {
	if i == 2 {
		return []float64{128}
	}

	return []float64{0}
}

// image is one exposure's stamp, value(k) at pixel k.
func image(value func(k int) float64) []float64 {
	out := make([]float64, stampRows*stampColumns)
	for k := range out {
		out[k] = value(k)
	}

	return out
}

// newTPF is six exposures of quarter 3 of KIC 5689116, with the stamp's WCS
// as quarter 2's file gives it. A background column, FLUX_BKG, sits between
// the flux error and the quality flags, as in Kepler's files, holding -1
// everywhere, so a reader that takes the wrong image column reads it.
func newTPF() tpfFixture {
	return tpfFixture{
		primary: [][2]string{{"SIMPLE", "T"}, {"BITPIX", "8"}, {"NAXIS", "0"}, {"EXTEND", "T"}, {"TELESCOP", "'Kepler'"},
			{"OBSMODE", "'long cadence'"}, {"KEPLERID", "5689116"}, {"QUARTER", "3"}, {"SEASON", "1"}, {"CHANNEL", "78"},
			{"MODULE", "23"}, {"OUTPUT", "2"}, {"RA_OBJ", "285.905261"}, {"DEC_OBJ", "40.94213"}},
		table: [][2]string{{"EXTNAME", "'TARGETTABLES'"}, {"TIMEREF", "'SOLARSYSTEM'"}, {"TIMESYS", "'TDB'"}, {"BJDREFI", "2454833"},
			{"BJDREFF", "0.0"}, {"TIMEUNIT", "'d'"}, {"TIMEPIXR", "0.5"}, {"TIMEDEL", "0.02043359821692"}},
		columns: []tpfColumn{
			{"TIME", "D", "BJD - 2454833", "", func(i int) []float64 { return []float64{fixtureTime(i)} }},
			{"CADENCENO", "J", "", "", func(i int) []float64 { return []float64{float64(7404 + i)} }},
			{"FLUX", "20E", "e-/s", "(5,4)", func(i int) []float64 { return image(func(k int) float64 { return fixtureFlux(i, k) }) }},
			{"FLUX_ERR", "20E", "e-/s", "(5,4)", func(int) []float64 { return image(fixtureSigma) }},
			{"FLUX_BKG", "20E", "e-/s", "(5,4)", func(int) []float64 { return image(func(int) float64 { return -1 }) }},
			{"QUALITY", "J", "", "", fixtureQuality},
		},
		rows: 6,
		aperture: [][2]string{{"XTENSION", "'IMAGE'"}, {"BITPIX", "32"}, {"NAXIS", "2"}, {"NAXIS1", "5"}, {"NAXIS2", "4"},
			{"PCOUNT", "0"}, {"GCOUNT", "1"}, {"EXTNAME", "'APERTURE'"}, {"CTYPE1", "'RA---TAN'"}, {"CTYPE2", "'DEC--TAN'"},
			{"CRPIX1", "3.2770627762917"}, {"CRPIX2", "2.4760930956603033"}, {"CRVAL1", "285.9052605"}, {"CRVAL2", "40.94213"},
			{"CUNIT1", "'deg'"}, {"CUNIT2", "'deg'"}, {"CDELT1", "-0.001103090799417"}, {"CDELT2", "0.001103090799417"},
			{"PC1_1", "0.5904765323204806"}, {"PC1_2", "0.80531355249158"}, {"PC2_1", "0.8072969507716289"},
			{"PC2_2", "-0.5925262148582502"}, {"CRVAL1P", "261"}, {"CRVAL2P", "337"}},
		order: "ta",
	}
}

// encodeTPF writes the fixture independently of the reader.
func encodeTPF(tb testing.TB, f tpfFixture) []byte {
	tb.Helper()

	width := 0

	for _, c := range f.columns {
		repeat, _ := strconv.Atoi(strings.TrimRight(c.form, "DJE"))
		width += max(1, repeat) * map[byte]int{'D': 8, 'J': 4, 'E': 4}[c.form[len(c.form)-1]]
	}

	cards := [][2]string{{"XTENSION", "'BINTABLE'"}, {"BITPIX", "8"}, {"NAXIS", "2"}, {"NAXIS1", strconv.Itoa(width)},
		{"NAXIS2", strconv.Itoa(f.rows)}, {"PCOUNT", "0"}, {"GCOUNT", "1"}, {"TFIELDS", strconv.Itoa(len(f.columns))}}
	cards = append(cards, f.table...)

	for i, c := range f.columns {
		n := strconv.Itoa(i + 1)
		cards = append(cards, [2]string{"TTYPE" + n, "'" + c.name + "'"}, [2]string{"TFORM" + n, "'" + c.form + "'"})

		if c.unit != "" {
			cards = append(cards, [2]string{"TUNIT" + n, "'" + c.unit + "'"})
		}

		if c.dim != "" {
			cards = append(cards, [2]string{"TDIM" + n, "'" + c.dim + "'"})
		}
	}

	var values []any

	for r := range f.rows {
		for _, c := range f.columns {
			for _, v := range c.value(r) {
				switch c.form[len(c.form)-1] {
				case 'D':
					values = append(values, v)
				case 'J':
					values = append(values, int32(v))
				default:
					values = append(values, float32(v))
				}
			}
		}
	}

	units := []hdu{{cards: f.primary}}

	for _, ext := range f.order {
		if ext == 't' {
			units = append(units, hdu{cards, bigEndian(tb, values...)})
		} else {
			units = append(units, hdu{f.aperture, imageData(tb, f.aperture, func(int) float64 { return 1 })})
		}
	}

	return writeFITS(units...)
}

func readTPF(tb testing.TB, data []byte) (*kplr.TargetPixels, error) {
	tb.Helper()

	file, err := fits.Read(bytes.NewReader(data))
	if err != nil {
		tb.Fatal(err)
	}

	defer release(file)

	tp, err := kplr.ReadTargetPixels(file)
	if err != nil {
		return nil, fmt.Errorf("read the fixture: %w", err)
	}

	return tp, nil
}

func TestReadTargetPixels(t *testing.T) {
	tp, err := readTPF(t, encodeTPF(t, newTPF()))
	if err != nil {
		t.Fatal(err)
	}

	if tp.KeplerID != 5689116 || tp.Quarter != 3 || tp.Season != 1 || tp.Channel != 78 || tp.Module != 23 || tp.Output != 2 {
		t.Errorf("identity %+v", tp)
	}

	if tp.RA == nil || tp.Dec == nil || *tp.RA != angle.Deg(285.905261) || *tp.Dec != angle.Deg(40.94213) {
		t.Errorf("position %v, %v, want RA_OBJ and DEC_OBJ", tp.RA, tp.Dec)
	}

	if tp.Rows != stampRows || tp.Columns != stampColumns || tp.CCDColumn != 261 || tp.CCDRow != 337 {
		t.Errorf("stamp %d × %d at CCD column %d, row %d, want 4 × 5 at 261, 337", tp.Rows, tp.Columns, tp.CCDColumn, tp.CCDRow)
	}

	if !slices.Equal(tp.WCS.CRVAL(), []float64{285.9052605, 40.94213}) ||
		!slices.Equal(tp.WCS.CRPIX(), []float64{3.2770627762917, 2.4760930956603033}) ||
		!slices.Equal(tp.WCS.PC()[0], []float64{0.5904765323204806, 0.80531355249158}) {
		t.Errorf("WCS reference %v at pixel %v, PC %v", tp.WCS.CRVAL(), tp.WCS.CRPIX(), tp.WCS.PC())
	}

	if want := epoch.FromJD(2454833, epoch.TDB); !tp.Origin.Equal(want) || tp.Origin.Scale() != epoch.TDB {
		t.Errorf("origin %v, want BJD_TDB 2454833", tp.Origin)
	}

	if tp.Cadence != unit.Days(0.02043359821692) {
		t.Errorf("cadence %v, want TIMEDEL", tp.Cadence)
	}

	if !slices.Equal(tp.Cadences, []int{7404, 7405, 7406, 7407, 7408, 7409}) || !slices.Equal(tp.Quality, []int{0, 0, 128, 0, 0, 0}) {
		t.Errorf("cadences %v, quality %v", tp.Cadences, tp.Quality)
	}

	wantFlux, wantSigma := make([][]float64, 6), make([][]float64, 6)

	for i := range 6 {
		if got := tp.TimeOffsets[i]; got != unit.Days(fixtureTime(i)) && (i != 3 || !math.IsNaN(got.Days())) {
			t.Errorf("exposure %d time offset %v, want %v", i, got, unit.Days(fixtureTime(i)))
		}

		wantFlux[i] = image(func(k int) float64 { return fixtureFlux(i, k) })
		wantSigma[i] = image(fixtureSigma)
	}

	if !identical(tp.Flux, wantFlux) || !identical(tp.FluxSigma, wantSigma) {
		t.Errorf("flux %v\nerror %v", tp.Flux, tp.FluxSigma)
	}

	// The pixel in stamp row 2 and column 3 of exposure 1.
	if got := tp.Flux[1][2*tp.Columns+3]; got != 1013 {
		t.Errorf("exposure 1, row 2, column 3: %v, want 1013", got)
	}
}

// TestReadTargetPixelsWithoutPosition: a file that does not say where the
// target is still reads.
func TestReadTargetPixelsWithoutPosition(t *testing.T) {
	f := newTPF()
	f.primary = setCard(f.primary, "DEC_OBJ", "")

	if tp, err := readTPF(t, encodeTPF(t, f)); err != nil || tp.RA != nil || tp.Dec != nil {
		t.Errorf("target pixels %+v, err %v: want no position", tp, err)
	}
}

// TestReadTargetPixelsMatchesNamesAsFITSDoes: a column's name matches without
// regard to case, as the fits package matches it, its TDIMn included.
func TestReadTargetPixelsMatchesNamesAsFITSDoes(t *testing.T) {
	f := newTPF()
	for i := range f.columns {
		f.columns[i].name = strings.ToLower(f.columns[i].name)
	}

	tp, err := readTPF(t, encodeTPF(t, f))
	if err != nil {
		t.Fatal(err)
	}

	if got := tp.Flux[1][13]; got != 1013 {
		t.Errorf("exposure 1, pixel 13: %v, want 1013", got)
	}
}

func TestReadTargetPixelsRefuses(t *testing.T) {
	column := func(f *tpfFixture, name string) *tpfColumn {
		return &f.columns[slices.IndexFunc(f.columns, func(c tpfColumn) bool { return c.name == name })]
	}
	without := func(name string) func(*tpfFixture) {
		return func(f *tpfFixture) {
			f.columns = slices.DeleteFunc(f.columns, func(c tpfColumn) bool { return c.name == name })
		}
	}

	for _, tc := range []struct {
		name   string
		change func(*tpfFixture)
	}{
		{"another mission", func(f *tpfFixture) { f.primary = setCard(f.primary, "TELESCOP", "'TESS'") }},
		{"short cadence", func(f *tpfFixture) { f.primary = setCard(f.primary, "OBSMODE", "'short cadence'") }},
		{"no Kepler ID", func(f *tpfFixture) { f.primary = setCard(f.primary, "KEPLERID", "") }},
		{"no season", func(f *tpfFixture) { f.primary = setCard(f.primary, "SEASON", "") }},
		{"no target table", func(f *tpfFixture) { f.order = "a" }},
		{"no aperture image", func(f *tpfFixture) { f.order = "t" }},
		{"two target tables", func(f *tpfFixture) { f.order = "tta" }},
		{"two aperture images", func(f *tpfFixture) { f.order = "taa" }},
		{"a target table that is an image", func(f *tpfFixture) { f.aperture = setCard(f.aperture, "EXTNAME", "'TARGETTABLES'") }},
		{"an aperture that is a table", func(f *tpfFixture) { f.table = setCard(f.table, "EXTNAME", "'APERTURE'") }},
		{"a three-dimensional aperture", func(f *tpfFixture) {
			f.aperture = slices.Insert(setCard(f.aperture, "NAXIS", "3"), 5, [2]string{"NAXIS3", "1"})
		}},
		{"an empty stamp", func(f *tpfFixture) { f.aperture = setCard(f.aperture, "NAXIS2", "0") }},
		{"no CCD column", func(f *tpfFixture) { f.aperture = setCard(f.aperture, "CRVAL1P", "") }},
		{"an unsupported projection", func(f *tpfFixture) {
			f.aperture = setCard(setCard(f.aperture, "CTYPE1", "'RA---XYZ'"), "CTYPE2", "'DEC--XYZ'")
		}},
		{"UTC timestamps", func(f *tpfFixture) { f.table = setCard(f.table, "TIMESYS", "'UTC'") }},
		{"start-of-exposure timestamps", func(f *tpfFixture) { f.table = setCard(f.table, "TIMEPIXR", "0.0") }},
		{"a time offset", func(f *tpfFixture) { f.table = setCard(f.table, "TIMEZERO", "0.5") }},
		{"TESS's reference day", func(f *tpfFixture) { f.table = setCard(f.table, "BJDREFI", "2457000") }},
		{"no cadence", func(f *tpfFixture) { f.table = setCard(f.table, "TIMEDEL", "") }},
		{"a negative cadence", func(f *tpfFixture) { f.table = setCard(f.table, "TIMEDEL", "-0.02") }},
		{"an infinite cadence", func(f *tpfFixture) { f.table = setCard(f.table, "TIMEDEL", "Inf") }},
		{"TESS's time unit", func(f *tpfFixture) { column(f, "TIME").unit = "BJD - 2457000" }},
		{"no cadence numbers", without("CADENCENO")},
		{"a fractional cadence number", func(f *tpfFixture) {
			column(f, "CADENCENO").form = "D"
			column(f, "CADENCENO").value = func(i int) []float64 { return []float64{7404.5 + float64(i)} }
		}},
		{"no quality flags", without("QUALITY")},
		{"flux in counts", func(f *tpfFixture) { column(f, "FLUX").unit = "count" }},
		{"no flux", without("FLUX")},
		{"a transposed flux image", func(f *tpfFixture) { column(f, "FLUX").dim = "(4,5)" }},
		{"a flux image without TDIM", func(f *tpfFixture) { column(f, "FLUX").dim = "" }},
		{"one flux value per row", func(f *tpfFixture) {
			column(f, "FLUX").form = "E"
			column(f, "FLUX").value = func(int) []float64 { return []float64{1} }
		}},
		{"a flux value too many", func(f *tpfFixture) {
			column(f, "FLUX").form = "21E"
			column(f, "FLUX").value = func(int) []float64 { return append(image(fixtureSigma), 1) }
		}},
		{"errors in counts", func(f *tpfFixture) { column(f, "FLUX_ERR").unit = "count" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTPF()
			tc.change(&f)

			if _, err := readTPF(t, encodeTPF(t, f)); !errors.Is(err, kplr.ErrInvalidProduct) {
				t.Fatalf("error %v, want ErrInvalidProduct", err)
			}
		})
	}

	if _, err := kplr.ReadTargetPixels(&fits.File{}); !errors.Is(err, kplr.ErrInvalidProduct) {
		t.Errorf("a file without HDUs: %v, want ErrInvalidProduct", err)
	}
}

// FuzzReadTargetPixels holds the reader to never panicking on a file that
// fits.Read accepts.
func FuzzReadTargetPixels(f *testing.F) {
	f.Add(encodeTPF(f, newTPF()))

	short := newTPF()
	short.rows = 1
	f.Add(encodeTPF(f, short))

	f.Fuzz(func(_ *testing.T, data []byte) {
		file, err := fits.Read(bytes.NewReader(data))
		if err != nil {
			return
		}

		defer release(file)

		_, _ = kplr.ReadTargetPixels(file)
	})
}
