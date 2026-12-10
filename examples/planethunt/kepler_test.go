package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/TuSKan/astrogo/fits/kplr"
	"github.com/TuSKan/astrogo/timeseries"
	"github.com/TuSKan/astrogo/timeseries/bls"
	"github.com/TuSKan/astrogo/unit"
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

	if want := []rejection{{1, 3, "quality mask 128"}, {2, 2, "invalid uncertainty"}}; !slices.Equal(p.PSF.Rejected, want) {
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

	if want := []rejection{{1, 3, "quality mask 128"}, {1, 5, "invalid flux"}, {1, 6, "invalid uncertainty"}}; !slices.Equal(p.Aperture.Rejected, want) {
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
// abut with no gap and differ threefold in flux; a median taken across
// the boundary would leave both sides offset from zero.
func TestKeplerDetrendsEachQuarter(t *testing.T) {
	var x extraction

	for i := range 96 {
		q, flux := 1, 1000.
		if i >= 48 {
			q, flux = 2, 3000
		}

		x.accepted = append(x.accepted, sample{Quarter: q, Row: i%48 + 1, TimeBTJD: float64(i) / 48, Flux: flux, Sigma: flux / 1000})
	}

	if err := x.detrend(); err != nil {
		t.Fatal(err)
	}

	if x.AcceptedRows != 96 || len(x.Rejected) != 0 {
		t.Fatalf("accepted %d, rejected %+v", x.AcceptedRows, x.Rejected)
	}

	for _, r := range x.accepted {
		if r.Flux != 0 || r.Sigma != .001 {
			t.Fatalf("quarter %d row %d normalized to %g ± %g, want 0 ± 0.001", r.Quarter, r.Row, r.Flux, r.Sigma)
		}

		if r.Segment != r.Quarter {
			t.Fatalf("quarter %d row %d is in segment %d; segments must not span quarters", r.Quarter, r.Row, r.Segment)
		}
	}
}

func TestParsePeriod(t *testing.T) {
	for _, tc := range []struct {
		in              string
		days, precision float64
	}{{"13.77", 13.77, .005}, {"14", 14, .5}, {"13.7694", 13.7694, .00005}, {"0.5", .5, .05}} {
		days, precision, err := parsePeriod(tc.in)
		if err != nil || days != tc.days || math.Abs(precision-tc.precision) > 1e-18 {
			t.Errorf("parsePeriod(%q) = %g, %g, %v; want %g, %g", tc.in, days, precision, err, tc.days, tc.precision)
		}
	}

	for _, bad := range []string{"", "1.377e1", "-13.77", "0", "+13.77", "NaN", "Inf", "13,77", "days"} {
		if _, _, err := parsePeriod(bad); !errors.Is(err, errUsage) {
			t.Errorf("parsePeriod(%q) = %v, want a usage error", bad, err)
		}
	}
}

func TestLocateReportedPeriod(t *testing.T) {
	cfg := settings{MinPeriodDays: .5, MaxPeriodDays: 25, PeriodRatio: 1 + 1e-5}
	ranked := []peak{{PeriodDays: 6.8849}, {PeriodDays: 3.1}, {PeriodDays: 13.7694}, {PeriodDays: 13.774}, {PeriodDays: 13.8}}

	r := locate(13.77, .005, cfg, ranked, len(ranked))

	// Half of 13.77 is 6.885, within 0.0025 + half the local grid spacing.
	// No other alias ratio of 13.77 lands on 3.1 or 13.8.
	if len(r.Matches) != 2 {
		t.Fatalf("matches = %+v, want the period itself and its half", r.Matches)
	}

	one := r.Matches[0]
	if one.ratio != (ratio{1, 1}) || one.Rank != 3 || math.Abs(one.OffsetDays-(-.0006)) > 1e-12 || !slices.Equal(one.OtherRanks, []int{4}) || one.OutsideGrid {
		t.Fatalf("ratio 1 = %+v, want rank 3 with rank 4 also matching", one)
	}

	if half := r.Matches[1]; half.ratio != (ratio{1, 2}) || half.Rank != 1 || math.Abs(half.ToleranceDays-(.0025+6.885e-5/2)) > 1e-12 {
		t.Fatalf("ratio 1/2 = %+v, want rank 1", half)
	}

	if r.Nearest != nil {
		t.Fatalf("nearest = %+v, given only when nothing matches", r.Nearest)
	}

	// An alias matching only below the listed peaks is left out; the period
	// itself is always reported.
	if r = locate(13.77, .005, cfg, ranked, 0); len(r.Matches) != 1 || r.Matches[0].Rank != 3 {
		t.Fatalf("none listed: %+v, want only the period itself, still at rank 3", r.Matches)
	}

	// 13.7 is 0.07 days from the nearest peak, far outside 0.05 + spacing.
	r = locate(13.7, .05, cfg, ranked, len(ranked))
	if r.Matches[0].Peak != nil || r.NearestRank != 3 {
		t.Fatalf("13.7: %+v, want no match and the nearest at rank 3", r)
	}

	if r = locate(27.54, .005, cfg, ranked, len(ranked)); !r.Matches[0].OutsideGrid || r.Matches[0].Peak != nil {
		t.Fatalf("27.54: %+v, want the period outside the 25-day grid", r.Matches[0])
	}
}

func TestAliasRatios(t *testing.T) {
	got := aliasRatios()

	want := []ratio{{1, 2}, {2, 1}, {1, 3}, {3, 1}, {1, 4}, {4, 1}, {1, 5}, {5, 1}, {1, 6}, {2, 3}, {3, 2}, {6, 1}}
	if !slices.Equal(got[:len(want)], want) {
		t.Fatalf("simplest ratios = %v, want %v", got[:len(want)], want)
	}

	// Every m·n from 2 to 12 splits as 1·mn and mn·1; 6 and 10 also as 2·3
	// and 2·5, and 12 as 3·4, each both ways: 22 + 6.
	if len(got) != 28 {
		t.Fatalf("%d ratios, want 28", len(got))
	}

	for _, q := range got {
		if gcd(q.Numerator, q.Denominator) != 1 || q.Numerator*q.Denominator > 12 || q == (ratio{1, 1}) {
			t.Errorf("ratio %v is not in lowest terms with m·n up to 12, or is 1", q)
		}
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

	want := [][]alias{nil, {{ratio{1, 2}, 1}}, {{ratio{1, 3}, 1}, {ratio{2, 3}, 2}}, nil, {{ratio{3, 2}, 1}, {ratio{3, 1}, 2}}, nil, {{ratio{1, 11}, 1}}, nil}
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

// Splitting the grid must give exactly what one call gives, in order.
func TestSearchTrialsMatchOneCall(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))

	var c timeseries.LightCurve

	for i := range 400 {
		tm := float64(i) * .05

		flux := rng.NormFloat64() * 1e-3
		if math.Mod(tm, 2.3) < .1 {
			flux -= .01
		}

		c.TimeOffsets = append(c.TimeOffsets, unit.Days(tm))
		c.Flux = append(c.Flux, flux)
		c.FluxSigma = append(c.FluxSigma, 1e-3)
	}

	grid := bls.Grid{Durations: []unit.Duration{unit.Hours(1), unit.Hours(3)}}
	for p := .5; p < 8; p *= 1.01 {
		grid.Periods = append(grid.Periods, unit.Days(p))
	}

	want, err := bls.Search(c, grid)
	if err != nil {
		t.Fatal(err)
	}

	for _, workers := range []int{1, 3, 7, len(grid.Periods), 2 * len(grid.Periods)} {
		got, err := searchTrials(c, grid, workers)
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("%d workers: %v, results differ from one call", workers, err)
		}
	}

	bad := grid
	bad.Durations = []unit.Duration{unit.Days(1)}

	if _, err := searchTrials(c, bad, 4); !errors.Is(err, bls.ErrInvalidInput) {
		t.Fatalf("a duration longer than the shortest period: %v, want bls.ErrInvalidInput", err)
	}
}

// A 3.3-day box, 1% deep, in two quarters of 29.4-minute exposures with
// different flux scales, found in both extractions, and located when the
// reported period is the true one or half of it.
func TestKeplerCommand(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	cadence := 1765.464 / 86400

	tables := make([]kbonusTable, 0, 2)

	for q, span := range [][2]float64{{200, 220}, {221, 241}} {
		table := kbonusTable{name: fmt.Sprintf("LIGHTCURVE_Q%d", q+1), cards: quarterCards(q + 1)}
		scale := 1000 * float64(q+1)

		for i, tm := 0, span[0]; tm < span[1]; i, tm = i+1, tm+cadence {
			dip := 1.
			if phase := math.Mod(tm-201, 3.3); phase < 1.5/24 || phase > 3.3-1.5/24 {
				dip = .99
			}

			table.rows = append(table.rows, kbonusRow{Time: tm, Cadence: int32(10000*(q+1) + i),
				Flux: scale * (dip + 1e-3*rng.NormFloat64()), FluxErr: scale * 1e-3,
				SAPFlux: .9 * scale * (dip + 1.2e-3*rng.NormFloat64()), SAPErr: .9 * scale * 1.2e-3})
		}

		tables = append(tables, table)
	}

	path := writeKBONUS(t, kbonusPrimary(), "BJD - 2454833", tables...)

	for _, tc := range []struct {
		reported string
		ratio    ratio
	}{{"3.3", ratio{1, 1}}, {"1.65", ratio{2, 1}}} {
		var out bytes.Buffer
		if err := keplerCommand(path, tc.reported, &out); err != nil {
			t.Fatal(err)
		}

		var r keplerReport
		if err := json.Unmarshal(out.Bytes(), &r); err != nil {
			t.Fatal(err)
		}

		if len(r.Searches) != 2 || r.Searches[0].Extraction != "PSF" || r.Searches[1].Extraction != "aperture" {
			t.Fatalf("searches = %+v", r.Searches)
		}

		for _, s := range r.Searches {
			top := s.Peaks[0]
			if math.Abs(top.PeriodDays-3.3) > .01 || top.SampledCycles < 11 || math.Abs(top.Depth-.01) > .002 {
				t.Errorf("%s: top peak %+v, want 3.3 days, 1%% deep, at least 11 sampled cycles", s.Extraction, top)
			}

			i := slices.IndexFunc(s.Reported.Matches, func(m periodMatch) bool { return m.ratio == tc.ratio })
			if i < 0 || s.Reported.Matches[i].Rank != 1 {
				t.Errorf("%s, reported %s: matches %+v, want the top peak at ratio %v", s.Extraction, tc.reported, s.Reported.Matches, tc.ratio)
			}

			// The half period ranks among the listed peaks, labeled as half
			// of the top one.
			if half := s.Reported.Matches[0]; tc.reported == "1.65" && (half.Peak == nil || half.Rank > keplerPeaks || !slices.Contains(half.Peak.Aliases, alias{ratio{1, 2}, 1})) {
				t.Errorf("%s: 1.65 days %+v, want a listed peak labeled half of rank 1", s.Extraction, half)
			}
		}
	}

	if err := keplerCommand(path, "1e1", &bytes.Buffer{}); !errors.Is(err, errUsage) {
		t.Fatalf("an exponent reported period: %v, want a usage error", err)
	}
}
