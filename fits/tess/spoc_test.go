package tess_test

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

	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/fits"
	"github.com/TuSKan/astrogo/fits/tess"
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
// then each table followed by a small aperture image, as SPOC files hold them.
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
	return [][2]string{{"SIMPLE", "T"}, {"BITPIX", "8"}, {"NAXIS", "0"}, {"EXTEND", "T"}, {"TELESCOP", "'TESS'"},
		{"TICID", "123"}, {"SECTOR", "2"}, {"DATA_REL", "5"}, {"PROCVER", "'spoc-3.3.37-20181207'"}}
}

// lightCurve is a LIGHTCURVE table of SPOC's layout. Its columns are in an
// order of their own, so a reader that reads by position reads the wrong
// values. The third exposure is flagged and the fourth has no flux.
func lightCurve() table {
	t := table{
		name: "LIGHTCURVE",
		cards: [][2]string{{"TIMEPIXR", ".5"}, {"TIMESYS", "'TDB'"}, {"TIMEREF", "'SOLARSYSTEM'"}, {"TIMEUNIT", "'d'"},
			{"BJDREFI", "2457000"}, {"BJDREFF", "0"}, {"TIMEDEL", "0.00138888888888889"}},
		columns: []column{{"PDCSAP_FLUX_ERR", "D", "e-/s"}, {"QUALITY", "J", ""}, {"TIME", "D", "BJD - 2457000, days"},
			{"CADENCENO", "J", ""}, {"PDCSAP_FLUX", "D", "e-/s"}},
	}

	for i := range 5 {
		row := []float64{2 + float64(i)/10, 0, 1354.1 + float64(i)/720, float64(91000 + i), 1000 + float64(i)}

		switch i {
		case 2:
			row[1] = 4096
		case 3:
			row[4] = math.NaN()
		}

		t.rows = append(t.rows, row)
	}

	return t
}

func read(tb testing.TB, data []byte) (*tess.LightCurve, error) {
	tb.Helper()

	file, err := fits.Read(bytes.NewReader(data))
	if err != nil {
		tb.Fatal(err)
	}

	defer release(file)

	lc, err := tess.ReadLightCurve(file)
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

func TestReadLightCurve(t *testing.T) {
	lc, err := read(t, encode(t, primary(), lightCurve()))
	if err != nil {
		t.Fatal(err)
	}

	if lc.TIC != 123 || lc.Sector != 2 || lc.DataRelease != 5 || lc.ProcessingVersion != "spoc-3.3.37-20181207" ||
		lc.Cadence != unit.Days(.00138888888888889) {
		t.Errorf("provenance %+v", lc)
	}

	if want := epoch.FromJD(2457000, epoch.TDB); !lc.Origin.Equal(want) || lc.Origin.Scale() != epoch.TDB {
		t.Errorf("origin %v, want BJD_TDB 2457000", lc.Origin)
	}

	times := make([]unit.Duration, 5)
	for i := range times {
		times[i] = unit.Days(1354.1 + float64(i)/720)
	}

	same := func(a, b []float64) bool {
		return slices.EqualFunc(a, b, func(x, y float64) bool { return x == y || math.IsNaN(x) && math.IsNaN(y) })
	}

	if !slices.Equal(lc.TimeOffsets, times) || !slices.Equal(lc.Cadences, []int{91000, 91001, 91002, 91003, 91004}) ||
		!slices.Equal(lc.Quality, []int{0, 0, 4096, 0, 0}) || !same(lc.Flux, []float64{1000, 1001, 1002, math.NaN(), 1004}) ||
		!same(lc.FluxSigma, []float64{2, 2.1, 2.2, 2.3, 2.4}) {
		t.Errorf("columns %+v", lc)
	}
}

func TestReadLightCurveRefuses(t *testing.T) {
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
		t := lightCurve()
		f(&t)

		return t
	}
	cell := func(col int, v float64) table {
		return with(func(t *table) {
			t.columns[col].form = "D"
			t.rows[1][col] = v
		})
	}

	for _, tc := range []struct {
		name    string
		primary [][2]string
		tables  []table
	}{
		{"another mission", edit(primary(), "TELESCOP", "'Kepler'"), []table{lightCurve()}},
		{"no TIC", drop(primary(), "TICID"), []table{lightCurve()}},
		{"no sector", drop(primary(), "SECTOR"), []table{lightCurve()}},
		{"no data release", drop(primary(), "DATA_REL"), []table{lightCurve()}},
		{"no processing version", drop(primary(), "PROCVER"), []table{lightCurve()}},
		{"no light curve", primary(), []table{with(func(t *table) { t.name = "TARGETPIXELS" })}},
		{"two light curves", primary(), []table{lightCurve(), lightCurve()}},
		{"UTC timestamps", primary(), []table{with(func(t *table) { t.cards = edit(t.cards, "TIMESYS", "'UTC'") })}},
		{"geocentric timestamps", primary(), []table{with(func(t *table) { t.cards = edit(t.cards, "TIMEREF", "'LOCAL'") })}},
		{"timestamps in seconds", primary(), []table{with(func(t *table) { t.cards = edit(t.cards, "TIMEUNIT", "'s'") })}},
		{"exposure-start timestamps", primary(), []table{with(func(t *table) { t.cards = edit(t.cards, "TIMEPIXR", "0") })}},
		{"a time offset", primary(), []table{with(func(t *table) { t.cards = append(t.cards, [2]string{"TIMEZERO", "1"}) })}},
		{"another reference", primary(), []table{with(func(t *table) { t.cards = edit(t.cards, "BJDREFI", "2454833") })}},
		{"a fractional reference", primary(), []table{with(func(t *table) { t.cards = edit(t.cards, "BJDREFF", "0.5") })}},
		{"no cadence", primary(), []table{with(func(t *table) { t.cards = drop(t.cards, "TIMEDEL") })}},
		{"a negative cadence", primary(), []table{with(func(t *table) { t.cards = edit(t.cards, "TIMEDEL", "-1") })}},
		{"an infinite cadence", primary(), []table{with(func(t *table) { t.cards = edit(t.cards, "TIMEDEL", "Inf") })}},
		{"time in another unit", primary(), []table{with(func(t *table) { t.columns[2].unit = "BJD - 2454833" })}},
		{"flux in another unit", primary(), []table{with(func(t *table) { t.columns[4].unit = "ADU" })}},
		{"no flux error column", primary(), []table{with(func(t *table) {
			t.columns = t.columns[1:]
			for i := range t.rows {
				t.rows[i] = t.rows[i][1:]
			}
		})}},
		{"no cadence column", primary(), []table{with(func(t *table) {
			t.columns = slices.Delete(t.columns, 3, 4)
			for i := range t.rows {
				t.rows[i] = slices.Delete(t.rows[i], 3, 4)
			}
		})}},
		{"a fractional cadence number", primary(), []table{cell(3, 91001.5)}},
		{"a missing quality flag", primary(), []table{cell(1, math.NaN())}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := read(t, encode(t, tc.primary, tc.tables...)); !errors.Is(err, tess.ErrInvalidProduct) {
				t.Fatalf("error %v, want ErrInvalidProduct", err)
			}
		})
	}

	if _, err := tess.ReadLightCurve(&fits.File{}); !errors.Is(err, tess.ErrInvalidProduct) {
		t.Errorf("a file without HDUs: %v, want ErrInvalidProduct", err)
	}
}

// FuzzReadLightCurve holds the reader to never panicking on a file that
// fits.Read accepts.
func FuzzReadLightCurve(f *testing.F) {
	f.Add(encode(f, primary(), lightCurve()))

	f.Fuzz(func(_ *testing.T, data []byte) {
		file, err := fits.Read(bytes.NewReader(data))
		if err != nil {
			return
		}

		defer release(file)

		_, _ = tess.ReadLightCurve(file)
	})
}
