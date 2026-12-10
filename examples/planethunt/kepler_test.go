package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/TuSKan/astrogo/fits/kplr"
)

// kbonusRow is one row of a LIGHTCURVE_Qn table, in the fixture's column
// order: TIME, CADENCENO, SAP_QUALITY, FLUX, FLUX_ERR, SAP_FLUX, SAP_FLUX_ERR.
type kbonusRow struct {
	Time             float64
	Cadence, Quality int32
	Flux, FluxErr    float64
	SAPFlux, SAPErr  float64
}

type kbonusTable struct {
	name  string
	cards [][2]string
	rows  []kbonusRow
}

func kbonusPrimary() [][2]string {
	return [][2]string{{"SIMPLE", "T"}, {"BITPIX", "8"}, {"NAXIS", "0"}, {"EXTEND", "T"}, {"TELESCOP", "'Kepler'"},
		{"HLSPID", "'KBONUS-BKG'"}, {"HLSPVER", "'V1.0'"}, {"TIMESYS", "'TDB'"}, {"KEPLERID", "5689121"}, {"PROCVER", "'2.0.9'"},
		{"VERSION", "'1.1.2'"}, {"XPOSURE", "1765.464"}, {"TPFORG", "5689116"}, {"GAIAID", "'Gaia DR3 2103792461826460288'"}}
}

func quarterCards(q int) [][2]string {
	return [][2]string{{"QUARTER", strconv.Itoa(q)}, {"SEASON", strconv.Itoa((q + 2) % 4)}, {"CHANNEL", "6"}, {"MODULE", "3"}, {"OUTPUT", "2"}, {"NPIXSAP", "6"},
		{"PSFFRAC", "0.81"}, {"CROWDSAP", "0.75"}, {"FLFRCSAP", "0.91"}}
}

// writeKBONUS encodes a KBONUS-BKG-shaped file independently of the reader:
// the primary header, then each table followed by a small aperture image, as
// the archive's files interleave them.
func writeKBONUS(t *testing.T, primary [][2]string, timeUnit string, tables ...kbonusTable) string {
	t.Helper()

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

	for _, table := range tables {
		cards = []string{card("XTENSION", "'BINTABLE'"), card("BITPIX", "8"), card("NAXIS", "2"), card("NAXIS1", "48"),
			card("NAXIS2", strconv.Itoa(len(table.rows))), card("PCOUNT", "0"), card("GCOUNT", "1"), card("TFIELDS", "7"),
			card("EXTNAME", "'"+table.name+"'")}

		for _, kv := range table.cards {
			cards = append(cards, card(kv[0], kv[1]))
		}

		for i, c := range [][2]string{{"TIME", "D"}, {"CADENCENO", "J"}, {"SAP_QUALITY", "J"}, {"FLUX", "D"}, {"FLUX_ERR", "D"}, {"SAP_FLUX", "D"}, {"SAP_FLUX_ERR", "D"}} {
			cards = append(cards, card(fmt.Sprintf("TTYPE%d", i+1), "'"+c[0]+"'"), card(fmt.Sprintf("TFORM%d", i+1), "'"+c[1]+"'"))
		}

		cards = append(cards, card("TUNIT1", "'"+timeUnit+"'"))
		for i := 4; i <= 7; i++ {
			cards = append(cards, card(fmt.Sprintf("TUNIT%d", i), "'e-/s'"))
		}

		data.WriteString(header(cards))

		for _, row := range table.rows {
			if err := binary.Write(&data, binary.BigEndian, row); err != nil {
				t.Fatal(err)
			}
		}

		data.Write(make([]byte, (2880-data.Len()%2880)%2880))

		image := []string{card("XTENSION", "'IMAGE'"), card("BITPIX", "8"), card("NAXIS", "2"), card("NAXIS1", "5"),
			card("NAXIS2", "4"), card("PCOUNT", "0"), card("GCOUNT", "1"), card("EXTNAME", "'APERTURE'")}
		data.WriteString(header(image))
		data.Write(make([]byte, 2880))
	}

	path := filepath.Join(t.TempDir(), "kbonus.fits")
	if err := os.WriteFile(path, data.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}

	return path
}

// Two quarters whose PSF and aperture errors differ (2 and 3 e-/s), so a
// reader that swaps a flux or error column, or pairs one extraction's flux
// with the other's error, gives the wrong values below.
func kbonusFixture() []kbonusTable {
	q1 := kbonusTable{name: "LIGHTCURVE_Q1", cards: quarterCards(1)}

	for i := range 6 {
		row := kbonusRow{Time: 131.5 + float64(i)/48, Cadence: int32(1105 + i), Flux: 1000 + float64(i), FluxErr: 2, SAPFlux: 900 + float64(i), SAPErr: 3}

		switch i {
		case 2:
			row.Quality = 128
		case 4:
			row.SAPFlux = math.NaN()
		case 5:
			row.SAPErr = 0
		}

		q1.rows = append(q1.rows, row)
	}

	q2 := kbonusTable{name: "LIGHTCURVE_Q2", cards: quarterCards(2)}
	for i := range 3 {
		q2.rows = append(q2.rows, kbonusRow{Time: 169.75 + float64(i)/48, Cadence: int32(2961 + i), Flux: 2000, FluxErr: 2, SAPFlux: 1800, SAPErr: 3})
	}

	q2.rows[1].FluxErr = math.Inf(1)

	stitched := kbonusTable{name: "LIGHTCURVE_STITCHED", rows: []kbonusRow{{Time: 1, Flux: 1, FluxErr: 1, SAPFlux: 1, SAPErr: 1}}}

	return []kbonusTable{stitched, q1, q2}
}

func TestKBONUSProduct(t *testing.T) {
	p, err := readKepler(writeKBONUS(t, kbonusPrimary(), "BJD - 2454833", kbonusFixture()...))
	if err != nil {
		t.Fatal(err)
	}

	if p.KIC != 5689121 || p.OriginTarget != 5689116 || p.GaiaID != "Gaia DR3 2103792461826460288" ||
		p.Version != "V1.0" || p.ProcessingVersion != "2.0.9" || p.SoftwareVersion != "1.1.2" || p.ExposureSeconds != 1765.464 || len(p.SHA256) != 64 {
		t.Fatalf("provenance = %+v", p)
	}

	want := []quarter{{Quarter: 1, Season: 3, Rows: 6, Channel: 6, Module: 3, Output: 2, AperturePixels: 6, PSFFraction: .81, Crowding: .75, FluxFraction: .91},
		{Quarter: 2, Season: 0, Rows: 3, Channel: 6, Module: 3, Output: 2, AperturePixels: 6, PSFFraction: .81, Crowding: .75, FluxFraction: .91}}
	if !slices.Equal(p.Quarters, want) {
		t.Fatalf("quarters = %+v, want %+v (the stitched table must be skipped)", p.Quarters, want)
	}

	// BTJD = BKJD − 2167 days.
	psf := []sample{
		{Quarter: 1, Row: 1, Cadence: 1105, TimeBTJD: 131.5 - 2167, Flux: 1000, Sigma: 2},
		{Quarter: 1, Row: 2, Cadence: 1106, TimeBTJD: 131.5 + 1.0/48 - 2167, Flux: 1001, Sigma: 2},
		{Quarter: 1, Row: 4, Cadence: 1108, TimeBTJD: 131.5 + 3.0/48 - 2167, Flux: 1003, Sigma: 2},
		{Quarter: 1, Row: 5, Cadence: 1109, TimeBTJD: 131.5 + 4.0/48 - 2167, Flux: 1004, Sigma: 2},
		{Quarter: 1, Row: 6, Cadence: 1110, TimeBTJD: 131.5 + 5.0/48 - 2167, Flux: 1005, Sigma: 2},
		{Quarter: 2, Row: 1, Cadence: 2961, TimeBTJD: 169.75 - 2167, Flux: 2000, Sigma: 2},
		{Quarter: 2, Row: 3, Cadence: 2963, TimeBTJD: 169.75 + 2.0/48 - 2167, Flux: 2000, Sigma: 2},
	}
	if !slices.Equal(p.PSF.accepted, psf) {
		t.Fatalf("PSF rows = %+v,\nwant %+v", p.PSF.accepted, psf)
	}

	if want := []rejection{{1, 3, rejectQuality}, {2, 2, rejectSigma}}; !slices.Equal(p.PSF.Rejected, want) {
		t.Fatalf("PSF rejections = %+v, want %+v", p.PSF.Rejected, want)
	}

	aperture := []sample{
		{Quarter: 1, Row: 1, Cadence: 1105, TimeBTJD: 131.5 - 2167, Flux: 900, Sigma: 3},
		{Quarter: 1, Row: 2, Cadence: 1106, TimeBTJD: 131.5 + 1.0/48 - 2167, Flux: 901, Sigma: 3},
		{Quarter: 1, Row: 4, Cadence: 1108, TimeBTJD: 131.5 + 3.0/48 - 2167, Flux: 903, Sigma: 3},
		{Quarter: 2, Row: 1, Cadence: 2961, TimeBTJD: 169.75 - 2167, Flux: 1800, Sigma: 3},
		{Quarter: 2, Row: 2, Cadence: 2962, TimeBTJD: 169.75 + 1.0/48 - 2167, Flux: 1800, Sigma: 3},
		{Quarter: 2, Row: 3, Cadence: 2963, TimeBTJD: 169.75 + 2.0/48 - 2167, Flux: 1800, Sigma: 3},
	}
	if !slices.Equal(p.Aperture.accepted, aperture) {
		t.Fatalf("aperture rows = %+v,\nwant %+v", p.Aperture.accepted, aperture)
	}

	if want := []rejection{{1, 3, rejectQuality}, {1, 5, rejectFlux}, {1, 6, rejectSigma}}; !slices.Equal(p.Aperture.Rejected, want) {
		t.Fatalf("aperture rejections = %+v, want %+v", p.Aperture.Rejected, want)
	}
}

func TestKBONUSRefusesWhatItCannotRead(t *testing.T) {
	q1 := kbonusFixture()[1]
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
	renamed := func(name string, cards [][2]string) kbonusTable {
		return kbonusTable{name: name, cards: cards, rows: q1.rows}
	}

	for _, tc := range []struct {
		name     string
		primary  [][2]string
		timeUnit string
		tables   []kbonusTable
	}{
		{"another mission", edit(kbonusPrimary(), "TELESCOP", "'TESS'"), "BJD - 2454833", []kbonusTable{q1}},
		{"another product", edit(kbonusPrimary(), "HLSPID", "'TESS-SPOC'"), "BJD - 2454833", []kbonusTable{q1}},
		{"UTC timestamps", edit(kbonusPrimary(), "TIMESYS", "'UTC'"), "BJD - 2454833", []kbonusTable{q1}},
		{"no exposure time", drop(kbonusPrimary(), "XPOSURE"), "BJD - 2454833", []kbonusTable{q1}},
		{"TESS time reference", kbonusPrimary(), "BJD - 2457000", []kbonusTable{q1}},
		{"quarter disagrees with name", kbonusPrimary(), "BJD - 2454833", []kbonusTable{renamed("LIGHTCURVE_Q3", q1.cards)}},
		{"repeated quarter", kbonusPrimary(), "BJD - 2454833", []kbonusTable{q1, q1}},
		{"no PSF fraction", kbonusPrimary(), "BJD - 2454833", []kbonusTable{renamed("LIGHTCURVE_Q1", drop(q1.cards, "PSFFRAC"))}},
		{"no quarter tables", kbonusPrimary(), "BJD - 2454833", []kbonusTable{kbonusFixture()[0]}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := readKepler(writeKBONUS(t, tc.primary, tc.timeUnit, tc.tables...)); !errors.Is(err, kplr.ErrInvalidProduct) {
				t.Fatalf("error %v, want kplr.ErrInvalidProduct", err)
			}
		})
	}
}

// Each quarter is normalized by its own medians. Here the two quarters
// abut with no gap and differ threefold in flux; a median taken across the
// boundary would leave both sides offset from zero. A third quarter's three
// rows have too few neighbors to detrend by.
func TestKeplerDetrendsEachQuarter(t *testing.T) {
	var x extraction

	for i := range 96 {
		q, flux := 1, 1000.
		if i >= 48 {
			q, flux = 2, 3000
		}

		x.accepted = append(x.accepted, sample{Quarter: q, Row: i%48 + 1, TimeBTJD: float64(i) / 48, Flux: flux, Sigma: flux / 1000})
	}

	for i := range 3 {
		x.accepted = append(x.accepted, sample{Quarter: 3, Row: i + 1, TimeBTJD: 10 + float64(i)/48, Flux: 500, Sigma: 1})
	}

	rows, rejected, err := x.detrended([]int{1, 2, 3})
	if err != nil {
		t.Fatal(err)
	}

	if len(rows) != 96 {
		t.Fatalf("kept %d rows, want the 96 of quarters 1 and 2", len(rows))
	}

	for i, r := range rows {
		if r.Flux != 0 || r.Sigma != .001 || r.TimeBTJD != float64(i)/48 {
			t.Fatalf("quarter %d row %d at %g normalized to %g ± %g, want 0 ± 0.001 in time order", r.Quarter, r.Row, r.TimeBTJD, r.Flux, r.Sigma)
		}
	}

	want := []rejection{{3, 1, rejectDetrend}, {3, 2, rejectDetrend}, {3, 3, rejectDetrend}}
	if !slices.Equal(rejected, want) {
		t.Fatalf("rejected %+v, want %+v", rejected, want)
	}
}

func TestLabelAliases(t *testing.T) {
	// Over 1000 days, a 2-hour peak tolerates a relative mismatch of
	// 0.083/1000. 15.0004 is 3/2 of 10 within it, and 3/1 of 5; 9/2 of 10/3
	// has m·n = 18. 10/11 is an eleventh of 10; 10/13, at m·n = 13, is
	// labeled nothing. 3.1 and 15.2 are no simple ratio of anything.
	peaks := []peak{{PeriodDays: 10}, {PeriodDays: 5}, {PeriodDays: 10. / 3}, {PeriodDays: 3.1}, {PeriodDays: 15.0004}, {PeriodDays: 15.2}, {PeriodDays: 10. / 11}, {PeriodDays: 10. / 13}}
	for i := range peaks {
		peaks[i].DurationHours = 2
	}

	labelAliases(peaks, 1000)

	want := [][]alias{nil, {{1, 2, 1}}, {{1, 3, 1}, {2, 3, 2}}, nil, {{3, 2, 1}, {3, 1, 2}}, nil, {{1, 11, 1}}, nil}
	for i, p := range peaks {
		if !slices.Equal(p.Aliases, want[i]) {
			t.Errorf("peak %d (%v d): aliases %v, want %v", i+1, p.PeriodDays, p.Aliases, want[i])
		}
	}

	// 15.0004 is 3/2 of 10 only within the tolerance; across 10000 days the
	// mismatch is 0.27 days, beyond 2 hours.
	labelAliases(peaks, 10000)

	if got := peaks[4].Aliases; got != nil {
		t.Errorf("over 10000 days, 15.0004 d aliases %v, want none", got)
	}
}
