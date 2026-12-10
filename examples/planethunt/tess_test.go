package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/TuSKan/astrogo/timeseries/bls"
	"github.com/TuSKan/astrogo/unit"
)

// Write known FITS bytes independently of the reader. The two segments have
// very different baselines, a rejected exposure, and hand-checkable weights.
func testProduct(t *testing.T, scale string) string {
	t.Helper()

	rows := make([][5]float64, 0, 13)

	for i := range 13 {
		tm, flux, q := float64(i)/100, 10., 0.
		if i == 2 {
			flux = 8
		}

		if i == 6 {
			q = 16
			flux = 2000
		}

		if i > 6 {
			tm += 2
			flux = 1000
		}

		rows = append(rows, [5]float64{2, q, tm, float64(100 + i), flux})
	}

	return writeSPOC(t, scale, .01, rows)
}

// writeSPOC writes a SPOC-shaped light curve, leaving out the primary header
// keywords omit names.
func writeSPOC(t *testing.T, scale string, cadenceDays float64, rows [][5]float64, omit ...string) string {
	t.Helper()

	card := func(k, v string) string { return fmt.Sprintf("%-80s", fmt.Sprintf("%-8s= %s", k, v)) }
	header := func(cards string) string {
		h := cards + fmt.Sprintf("%-80s", "END")
		return h + strings.Repeat(" ", (2880-len(h)%2880)%2880)
	}

	var cards strings.Builder

	for _, kv := range [][2]string{{"SIMPLE", "T"}, {"BITPIX", "8"}, {"NAXIS", "0"}, {"EXTEND", "T"}, {"TELESCOP", "'TESS'"},
		{"TICID", "123"}, {"SECTOR", "2"}, {"DATA_REL", "5"}, {"PROCVER", "'spoc-3.3.37-20181207'"}} {
		if !slices.Contains(omit, kv[0]) {
			cards.WriteString(card(kv[0], kv[1]))
		}
	}

	primary := header(cards.String())

	h := card("XTENSION", "'BINTABLE'") + card("BITPIX", "8") + card("NAXIS", "2") + card("NAXIS1", "40") + card("NAXIS2", strconv.Itoa(len(rows))) + card("PCOUNT", "0") + card("GCOUNT", "1") + card("TFIELDS", "5") + card("EXTNAME", "'LIGHTCURVE'") + card("TIMEPIXR", ".5") + card("TIMESYS", "'"+scale+"'") + card("TIMEREF", "'SOLARSYSTEM'") + card("TIMEUNIT", "'d'") + card("BJDREFI", "2457000") + card("BJDREFF", "0") + card("TIMEDEL", fmt.Sprint(cadenceDays))

	var columns strings.Builder

	for i, c := range []string{"PDCSAP_FLUX_ERR", "QUALITY", "TIME", "CADENCENO", "PDCSAP_FLUX"} {
		columns.WriteString(card(fmt.Sprintf("TTYPE%d", i+1), "'"+c+"'"))
		columns.WriteString(card(fmt.Sprintf("TFORM%d", i+1), "'D'"))
	}

	h += columns.String()

	h += card("TUNIT1", "'e-/s'") + card("TUNIT3", "'BJD - 2457000, days'") + card("TUNIT5", "'e-/s'")

	var data bytes.Buffer
	data.WriteString(primary)
	data.WriteString(header(h))

	for _, row := range rows {
		if err := binary.Write(&data, binary.BigEndian, row); err != nil {
			t.Fatal(err)
		}
	}

	data.Write(make([]byte, (2880-data.Len()%2880)%2880))

	path := filepath.Join(t.TempDir(), "fixture.fits")
	if err := os.WriteFile(path, data.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}

	return path
}

func TestSPOCProduct(t *testing.T) {
	p, err := readProduct(testProduct(t, "TDB"))
	if err != nil {
		t.Fatal(err)
	}

	if p.DataRelease != 5 || p.ProcessingVersion != "spoc-3.3.37-20181207" {
		t.Errorf("provenance %d %q, want DATA_REL 5 and PROCVER spoc-3.3.37-20181207", p.DataRelease, p.ProcessingVersion)
	}

	if err := p.detrend(nil); err != nil {
		t.Fatal(err)
	}

	if len(p.Accepted) != 12 || len(p.Rejected) != 1 || p.Rejected[0].Row != 7 || p.Rejected[0].Reason != "quality mask 16" {
		t.Fatalf("wrong accepted/rejected row mapping: %+v", p)
	}

	dip, late := p.Accepted[2], p.Accepted[6]
	if dip.Row != 3 || dip.Cadence != 102 || dip.TimeBTJD != .02 || math.Abs(dip.Flux+.2) > 1e-14 || dip.Sigma != .2 || dip.Segment != 1 || late.Sigma != .002 || late.Segment != 2 {
		t.Fatalf("incorrect normalization or segment boundary: %+v %+v", dip, late)
	}

	if _, err := readProduct(testProduct(t, "UTC")); err == nil {
		t.Fatal("accepted unsupported FITS time scale")
	}

	for _, key := range []string{"DATA_REL", "PROCVER"} {
		if _, err := readProduct(writeSPOC(t, "TDB", .01, [][5]float64{{1, 0, 0, 1, 10}}, key)); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("a product without %s: error %v", key, err)
		}
	}
}

// A 14-hour transit fills more than half of some ±0.5-day windows. Unmasked,
// those medians are the in-transit flux, which erases the transit's middle
// and lifts the baseline beside it; masked, the baseline is exactly flat.
func TestDetrendMasksTransits(t *testing.T) {
	t.Parallel()

	const mid, half = 1.5, 7. / 24

	build := func() product {
		var p product

		for i := range 3 * 720 {
			day := float64(i) / 720
			flux := 1000.

			if math.Abs(day-mid) < half {
				flux = 900
			}

			p.Accepted = append(p.Accepted, sample{Row: i + 1, TimeBTJD: day, Flux: flux, Sigma: 1})
		}

		return p
	}

	unmasked := build()
	if err := unmasked.detrend(nil); err != nil {
		t.Fatal(err)
	}

	if v := unmasked.Accepted[mid*720].Flux; v != 0 {
		t.Errorf("unmasked, mid-transit normalizes to %g; the in-transit median should erase it", v)
	}

	masked := build()
	if err := masked.detrend(transitMask(mid, 100, half+.05)); err != nil {
		t.Fatal(err)
	}

	for _, s := range masked.Accepted {
		want := 0.
		if math.Abs(s.TimeBTJD-mid) < half {
			want = -.1
		}

		if math.Abs(s.Flux-want) > 1e-15 {
			t.Fatalf("masked, day %.4f normalizes to %g, want %g", s.TimeBTJD, s.Flux, want)
		}
	}

	if len(masked.Accepted) != 3*720 || len(masked.Rejected) != 0 {
		t.Errorf("masking rejected rows: %d accepted, %d rejected", len(masked.Accepted), len(masked.Rejected))
	}
}

func TestRankingAndEventCoverage(t *testing.T) {
	a := make([]bls.Trial, 0, 6)
	for i, p := range []float64{1, 2, 3, 4, 5, 6} {
		a = append(a, bls.Trial{Period: unit.Days(p), Duration: unit.Hours(2), Power: []float64{2, 3, 3, 1, 4, 2}[i], Valid: true})
	}

	r := rank(a, 27)
	if len(r) != 2 || r[0].Period != unit.Days(5) || r[1].Period != unit.Days(2) {
		t.Fatalf("wrong plateau or ranking: %v", r)
	}

	p := peak{MidBTJD: 1, PeriodDays: 2, DurationHours: 2}

	rows := []sample{{TimeBTJD: .98}, {TimeBTJD: 1.02}, {TimeBTJD: 3.4}, {TimeBTJD: 5}}
	if n := sampledCycles(rows, p); n != 2 {
		t.Fatalf("sampled cycles %d, want 2", n)
	}
}
