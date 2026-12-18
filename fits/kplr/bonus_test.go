package kplr_test

import (
	"bytes"
	"encoding/binary"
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

// column is a binary-table column the fixture writer encodes: form D is a
// float64, J an int32.
type column struct{ name, form, unit string }

type table struct {
	name    string
	cards   [][2]string
	columns []column
	rows    [][]float64
}

// encode writes a FITS file independently of the reader: the primary header,
// then each table followed by a small aperture image, as KBONUS-BKG files
// interleave them.
func encode(tb testing.TB, primary [][2]string, tables ...table) []byte {
	tb.Helper()

	card := func(k, v string) string { return fmt.Sprintf("%-80s", fmt.Sprintf("%-8s= %s", k, v)) }
	header := func(cards []string) string {
		h := strings.Join(cards, "") + fmt.Sprintf("%-80s", "END")
		return h + strings.Repeat(" ", (2880-len(h)%2880)%2880)
	}

	cards := make([]string, 0, len(primary))
	for _, kv := range primary {
		cards = append(cards, card(kv[0], kv[1]))
	}

	var data bytes.Buffer
	data.WriteString(header(cards))

	for _, t := range tables {
		width := 0
		for _, c := range t.columns {
			width += map[string]int{"D": 8, "J": 4}[c.form]
		}

		cards = []string{card("XTENSION", "'BINTABLE'"), card("BITPIX", "8"), card("NAXIS", "2"), card("NAXIS1", strconv.Itoa(width)),
			card("NAXIS2", strconv.Itoa(len(t.rows))), card("PCOUNT", "0"), card("GCOUNT", "1"), card("TFIELDS", strconv.Itoa(len(t.columns))),
			card("EXTNAME", "'"+t.name+"'")}

		for _, kv := range t.cards {
			cards = append(cards, card(kv[0], kv[1]))
		}

		for i, c := range t.columns {
			cards = append(cards, card(fmt.Sprintf("TTYPE%d", i+1), "'"+c.name+"'"), card(fmt.Sprintf("TFORM%d", i+1), "'"+c.form+"'"))
			if c.unit != "" {
				cards = append(cards, card(fmt.Sprintf("TUNIT%d", i+1), "'"+c.unit+"'"))
			}
		}

		data.WriteString(header(cards))

		for _, row := range t.rows {
			for i, c := range t.columns {
				var v any = row[i]
				if c.form == "J" {
					v = int32(row[i])
				}

				if err := binary.Write(&data, binary.BigEndian, v); err != nil {
					tb.Fatal(err)
				}
			}
		}

		data.Write(make([]byte, (2880-data.Len()%2880)%2880))

		image := []string{card("XTENSION", "'IMAGE'"), card("BITPIX", "8"), card("NAXIS", "2"), card("NAXIS1", "5"),
			card("NAXIS2", "4"), card("PCOUNT", "0"), card("GCOUNT", "1"), card("EXTNAME", "'APERTURE'")}
		data.WriteString(header(image))
		data.Write(make([]byte, 2880))
	}

	return data.Bytes()
}

func primary() [][2]string {
	return [][2]string{{"SIMPLE", "T"}, {"BITPIX", "8"}, {"NAXIS", "0"}, {"EXTEND", "T"}, {"TELESCOP", "'Kepler'"},
		{"HLSPID", "'KBONUS-BKG'"}, {"HLSPVER", "'V1.0'"}, {"TIMESYS", "'TDB'"}, {"KEPLERID", "5689121"}, {"PROCVER", "'2.0.9'"},
		{"VERSION", "'1.1.2'"}, {"XPOSURE", "1765.464"}, {"TPFORG", "5689116"}, {"GAIAID", "'Gaia DR3 2103792461826460288'"},
		{"RA_OBJ", "285.9078361543101"}, {"DEC_OBJ", "40.94198476904723"}}
}

func quarterCards(q int) [][2]string {
	return [][2]string{{"QUARTER", strconv.Itoa(q)}, {"SEASON", strconv.Itoa((q + 2) % 4)}, {"CHANNEL", "6"}, {"MODULE", "3"},
		{"OUTPUT", "2"}, {"NPIXSAP", "6"}, {"PSFFRAC", "0.81"}, {"CROWDSAP", "0.75"}, {"FLFRCSAP", "0.91"}}
}

// columns are a LIGHTCURVE_Qn table's, in the order the fixture's rows give
// them, with the time unit given.
func columns(timeUnit string) []column {
	return []column{{"TIME", "D", timeUnit}, {"CADENCENO", "J", ""}, {"SAP_QUALITY", "J", ""}, {"FLUX", "D", "e-/s"},
		{"FLUX_ERR", "D", "e-/s"}, {"SAP_FLUX", "D", "e-/s"}, {"SAP_FLUX_ERR", "D", "e-/s"}}
}

// fixture is a stitched table the reader skips, then two quarters whose PSF
// and aperture errors differ (2 and 3 e-/s), so a reader that swaps a flux or
// error column, or pairs one measurement's flux with the other's error, reads
// the wrong values. The first quarter flags one exposure and holds a missing
// flux and a zero error, which the reader keeps as they are.
func fixture() []table {
	q1 := table{name: "LIGHTCURVE_Q1", cards: quarterCards(1), columns: columns("BJD - 2454833")}

	for i := range 6 {
		row := []float64{131.5 + float64(i)/48, float64(1105 + i), 0, 1000 + float64(i), 2, 900 + float64(i), 3}

		switch i {
		case 2:
			row[2] = 128
		case 4:
			row[5] = math.NaN()
		case 5:
			row[6] = 0
		}

		q1.rows = append(q1.rows, row)
	}

	q2 := table{name: "LIGHTCURVE_Q2", cards: quarterCards(2), columns: columns("BJD - 2454833")}
	for i := range 3 {
		q2.rows = append(q2.rows, []float64{169.75 + float64(i)/48, float64(2961 + i), 0, 2000, 2, 1800, 3})
	}

	stitched := table{name: "LIGHTCURVE_STITCHED", columns: columns("BJD - 2454833"), rows: [][]float64{{1, 1, 0, 1, 1, 1, 1}}}

	return []table{stitched, q1, q2}
}

func read(tb testing.TB, data []byte) (*kplr.BonusLightCurve, error) {
	tb.Helper()

	file, err := fits.Read(bytes.NewReader(data))
	if err != nil {
		tb.Fatal(err)
	}

	defer release(file)

	lc, err := kplr.ReadBonusLightCurve(file)
	if err != nil {
		return nil, fmt.Errorf("read the fixture: %w", err)
	}

	return lc, nil
}

func release(file *fits.File) {
	for _, hdu := range file.HDUs {
		if t, ok := hdu.(*fits.BintableHDU); ok && t.Batch != nil {
			t.Batch.Release()
		}
	}
}

// same reports whether two columns hold the same values, NaN matching NaN.
func same(a, b []float64) bool {
	return slices.EqualFunc(a, b, func(x, y float64) bool { return x == y || math.IsNaN(x) && math.IsNaN(y) })
}

func TestReadBonusLightCurve(t *testing.T) {
	lc, err := read(t, encode(t, primary(), fixture()...))
	if err != nil {
		t.Fatal(err)
	}

	if lc.KeplerID != 5689121 || lc.OriginTarget != 5689116 || lc.GaiaID != "Gaia DR3 2103792461826460288" ||
		lc.Version != "V1.0" || lc.ProcessingVersion != "2.0.9" || lc.SoftwareVersion != "1.1.2" || lc.Exposure != unit.Seconds(1765.464) {
		t.Errorf("provenance %+v", lc)
	}

	if lc.RA == nil || lc.Dec == nil || *lc.RA != angle.Deg(285.9078361543101) || *lc.Dec != angle.Deg(40.94198476904723) {
		t.Errorf("position %v, %v, want RA_OBJ and DEC_OBJ", lc.RA, lc.Dec)
	}

	if want := epoch.FromJD(2454833, epoch.TDB); !lc.Origin.Equal(want) || lc.Origin.Scale() != epoch.TDB {
		t.Errorf("origin %v, want BJD_TDB 2454833", lc.Origin)
	}

	if len(lc.Quarters) != 2 {
		t.Fatalf("%d quarters, want 2: the stitched table is skipped", len(lc.Quarters))
	}

	for i, q := range lc.Quarters {
		want := kplr.BonusQuarter{Quarter: i + 1, Season: (i + 3) % 4, Channel: 6, Module: 3, Output: 2, AperturePixels: 6,
			PSFFraction: .81, Crowding: .75, FluxFraction: .91}
		got := q
		got.TimeOffsets, got.Cadences, got.Quality, got.PSF, got.Aperture = nil, nil, nil, kplr.Photometry{}, kplr.Photometry{}

		if !equalQuarter(got, want) {
			t.Errorf("quarter %d metadata %+v, want %+v", i+1, got, want)
		}
	}

	q1 := lc.Quarters[0]
	times := make([]unit.Duration, 6)

	for i := range times {
		times[i] = unit.Days(131.5 + float64(i)/48)
	}

	if !slices.Equal(q1.TimeOffsets, times) || !slices.Equal(q1.Cadences, []int{1105, 1106, 1107, 1108, 1109, 1110}) ||
		!slices.Equal(q1.Quality, []int{0, 0, 128, 0, 0, 0}) {
		t.Errorf("quarter 1 times %v, cadences %v, quality %v", q1.TimeOffsets, q1.Cadences, q1.Quality)
	}

	if !same(q1.PSF.Flux, []float64{1000, 1001, 1002, 1003, 1004, 1005}) || !same(q1.PSF.FluxSigma, []float64{2, 2, 2, 2, 2, 2}) ||
		!same(q1.Aperture.Flux, []float64{900, 901, 902, 903, math.NaN(), 905}) || !same(q1.Aperture.FluxSigma, []float64{3, 3, 3, 3, 3, 0}) {
		t.Errorf("quarter 1 PSF %+v, aperture %+v", q1.PSF, q1.Aperture)
	}

	if q2 := lc.Quarters[1]; q2.TimeOffsets[2] != unit.Days(169.75+2./48) || !slices.Equal(q2.Cadences, []int{2961, 2962, 2963}) ||
		!same(q2.Aperture.Flux, []float64{1800, 1800, 1800}) {
		t.Errorf("quarter 2 %+v", q2)
	}
}

func equalQuarter(a, b kplr.BonusQuarter) bool {
	return a.Quarter == b.Quarter && a.Season == b.Season && a.Channel == b.Channel && a.Module == b.Module && a.Output == b.Output &&
		a.AperturePixels == b.AperturePixels && a.PSFFraction == b.PSFFraction && a.Crowding == b.Crowding && a.FluxFraction == b.FluxFraction
}

// TestReadBonusLightCurveWithoutOptionalKeywords: a file that does not say
// where the star is or whose pixels hold it still reads.
func TestReadBonusLightCurveWithoutOptionalKeywords(t *testing.T) {
	p := slices.DeleteFunc(primary(), func(kv [2]string) bool {
		return slices.Contains([]string{"TPFORG", "GAIAID", "RA_OBJ"}, kv[0])
	})

	lc, err := read(t, encode(t, p, fixture()[1]))
	if err != nil || lc.OriginTarget != 0 || lc.GaiaID != "" || lc.RA != nil || lc.Dec != nil {
		t.Errorf("light curve %+v, err %v: want no origin target, Gaia designation or position", lc, err)
	}
}

// TestReadBonusLightCurveOutsideTheKIC reads the header of a light curve
// whose star is not in the Kepler Input Catalog, as KBONUS-BKG writes it for
// Gaia DR3 2131992151938849536 in the pixels of KIC 11338492: a blank KEPLERID,
// and the Gaia designation in GAIAID.
func TestReadBonusLightCurveOutsideTheKIC(t *testing.T) {
	p := slices.Clone(primary())
	for i := range p {
		switch p[i][0] {
		case "KEPLERID":
			p[i][1] = "''"
		case "TPFORG":
			p[i][1] = "11338492"
		case "GAIAID":
			p[i][1] = "'Gaia DR3 2131992151938849536'"
		}
	}

	lc, err := read(t, encode(t, p, fixture()[1]))
	if err != nil || lc.KeplerID != 0 || lc.GaiaID != "Gaia DR3 2131992151938849536" || lc.OriginTarget != 11338492 || len(lc.Quarters) != 1 {
		t.Errorf("light curve %+v, err %v: want no KIC number, the Gaia designation and origin target, and one quarter", lc, err)
	}
}

func TestReadBonusLightCurveRefuses(t *testing.T) {
	q1 := fixture()[1]
	edit := func(cards [][2]string, key, value string) [][2]string {
		out := slices.Clone(cards)
		for i := range out {
			if out[i][0] == key {
				out[i][1] = value
			}
		}

		return out
	}
	drop := func(cards [][2]string, key string) [][2]string {
		return slices.DeleteFunc(slices.Clone(cards), func(c [2]string) bool { return c[0] == key })
	}
	with := func(f func(*table)) table {
		t := table{name: q1.name, cards: slices.Clone(q1.cards), columns: slices.Clone(q1.columns), rows: slices.Clone(q1.rows)}
		f(&t)

		return t
	}
	cell := func(col int, v float64, form string) table {
		return with(func(t *table) {
			t.columns[col].form = form
			t.rows = slices.Clone(t.rows)
			t.rows[1] = slices.Clone(t.rows[1])
			t.rows[1][col] = v
		})
	}

	for _, tc := range []struct {
		name    string
		primary [][2]string
		tables  []table
	}{
		{"another mission", edit(primary(), "TELESCOP", "'TESS'"), []table{q1}},
		{"another product", edit(primary(), "HLSPID", "'TESS-SPOC'"), []table{q1}},
		{"UTC timestamps", edit(primary(), "TIMESYS", "'UTC'"), []table{q1}},
		{"no Kepler ID", drop(primary(), "KEPLERID"), []table{q1}},
		{"a Kepler ID that is not a number", edit(primary(), "KEPLERID", "'KIC 5689121'"), []table{q1}},
		{"a blank Kepler ID and no Gaia designation", drop(edit(primary(), "KEPLERID", "''"), "GAIAID"), []table{q1}},
		{"a blank Kepler ID and a blank Gaia designation", edit(edit(primary(), "KEPLERID", "''"), "GAIAID", "' '"), []table{q1}},
		{"no exposure time", drop(primary(), "XPOSURE"), []table{q1}},
		{"a zero exposure time", edit(primary(), "XPOSURE", "0"), []table{q1}},
		{"an infinite exposure time", edit(primary(), "XPOSURE", "Inf"), []table{q1}},
		{"no processing version", drop(primary(), "PROCVER"), []table{q1}},
		{"TESS time reference", primary(), []table{with(func(t *table) { t.columns = columns("BJD - 2457000") })}},
		{"flux in another unit", primary(), []table{with(func(t *table) { t.columns[5].unit = "ADU" })}},
		{"a quarter number that is not one", primary(), []table{with(func(t *table) { t.name = "LIGHTCURVE_Qx" })}},
		{"quarter disagrees with name", primary(), []table{with(func(t *table) { t.name = "LIGHTCURVE_Q3" })}},
		{"repeated quarter", primary(), []table{q1, q1}},
		{"no PSF fraction", primary(), []table{with(func(t *table) { t.cards = drop(t.cards, "PSFFRAC") })}},
		{"a PSF fraction that is not a number", primary(), []table{with(func(t *table) { t.cards = edit(t.cards, "PSFFRAC", "NaN") })}},
		{"no season", primary(), []table{with(func(t *table) { t.cards = drop(t.cards, "SEASON") })}},
		{"no aperture error column", primary(), []table{with(func(t *table) {
			t.columns = t.columns[:6]
			for i := range t.rows {
				t.rows[i] = t.rows[i][:6]
			}
		})}},
		{"no cadence column", primary(), []table{with(func(t *table) {
			t.columns = slices.Delete(t.columns, 1, 2)
			for i := range t.rows {
				t.rows[i] = slices.Delete(slices.Clone(t.rows[i]), 1, 2)
			}
		})}},
		{"a fractional cadence number", primary(), []table{cell(1, 1106.5, "D")}},
		{"a missing quality flag", primary(), []table{cell(2, math.NaN(), "D")}},
		{"a cadence number past 32 bits", primary(), []table{cell(1, 1<<32, "D")}},
		{"no quarter tables", primary(), []table{fixture()[0]}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := read(t, encode(t, tc.primary, tc.tables...)); !errors.Is(err, kplr.ErrInvalidProduct) {
				t.Fatalf("error %v, want ErrInvalidProduct", err)
			}
		})
	}

	if _, err := kplr.ReadBonusLightCurve(&fits.File{}); !errors.Is(err, kplr.ErrInvalidProduct) {
		t.Errorf("a file without HDUs: %v, want ErrInvalidProduct", err)
	}
}

// FuzzReadBonusLightCurve holds the reader to never panicking on a file that
// fits.Read accepts.
func FuzzReadBonusLightCurve(f *testing.F) {
	f.Add(encode(f, primary(), fixture()...))
	f.Add(encode(f, primary(), fixture()[1]))

	f.Fuzz(func(_ *testing.T, data []byte) {
		file, err := fits.Read(bytes.NewReader(data))
		if err != nil {
			return
		}

		defer release(file)

		_, _ = kplr.ReadBonusLightCurve(file)
	})
}
