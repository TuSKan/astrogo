package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"slices"
	"testing"
)

func TestSplitQuarters(t *testing.T) {
	product := func(quarters int, fraction map[int]float64, rows map[int]int) keplerProduct {
		var p keplerProduct

		for q := 1; q <= quarters; q++ {
			f, ok := fraction[q]
			if !ok {
				f = .8
			}

			n, ok := rows[q]
			if !ok {
				n = 300
			}

			p.Quarters = append(p.Quarters, quarter{Quarter: q, PSFFraction: f})
			for range n {
				p.PSF.accepted = append(p.PSF.accepted, sample{Quarter: q})
			}
		}

		return p
	}

	for _, tc := range []struct {
		name               string
		p                  keplerProduct
		discovery, holdout []int
	}{
		{"three quarters hold out two", product(3, nil, nil), []int{1}, []int{2, 3}},
		{"eight hold out two", product(8, nil, nil), []int{1, 2, 3, 4, 5, 6}, []int{7, 8}},
		{"nine hold out three", product(9, nil, nil), []int{1, 2, 3, 4, 5, 6}, []int{7, 8, 9}},
		{"thirteen hold out four", product(13, nil, nil), []int{1, 2, 3, 4, 5, 6, 7, 8, 9}, []int{10, 11, 12, 13}},
		{"a PSF fraction under 0.5 or fewer than 300 rows is unusable", product(6, map[int]float64{1: .5, 3: .49}, map[int]int{6: 299}), []int{1, 2}, []int{4, 5}},
	} {
		discovery, holdout, err := splitQuarters(tc.p)
		if err != nil || !slices.Equal(discovery, tc.discovery) || !slices.Equal(holdout, tc.holdout) {
			t.Errorf("%s: %v, %v, %v; want %v, %v", tc.name, discovery, holdout, err, tc.discovery, tc.holdout)
		}
	}

	if _, _, err := splitQuarters(product(4, map[int]float64{1: .2, 2: .3}, nil)); !errors.Is(err, errCoverage) {
		t.Errorf("two usable quarters: %v, want a coverage error", err)
	}
}

func TestMedianAndMAD(t *testing.T) {
	odd := []float64{3, 1, 2}
	if m := median(odd); m != 2 || !slices.Equal(odd, []float64{3, 1, 2}) {
		t.Errorf("median %v of %v, want 2 with the input left in place", m, odd)
	}

	if m := median([]float64{4, 1, 3, 2}); m != 2.5 {
		t.Errorf("even median %v, want the mean of the middle two, 2.5", m)
	}

	if m := mad([]float64{1, 2, 3, 4, 100}); m != 1.4826 {
		t.Errorf("mad %v, want 1.4826 times the median absolute deviation, 1", m)
	}
}

func TestNormalized(t *testing.T) {
	rows := []sample{
		{Quarter: 1, Flux: 2, Sigma: 1}, {Quarter: 2, Flux: 10, Sigma: 5}, {Quarter: 1, Flux: 6, Sigma: 1},
		{Quarter: 2, Flux: 30, Sigma: 5}, {Quarter: 1, Flux: 4, Sigma: 1}, {Quarter: 2, Flux: 20, Sigma: 5}, {Quarter: 2, Flux: 40, Sigma: 5},
	}

	got := normalized(rows)

	// Quarter 1's median is 4, quarter 2's the mean of 20 and 30.
	want := []sample{
		{Quarter: 1, Flux: .5, Sigma: .25}, {Quarter: 2, Flux: .4, Sigma: .2}, {Quarter: 1, Flux: 1.5, Sigma: .25},
		{Quarter: 2, Flux: 1.2, Sigma: .2}, {Quarter: 1, Flux: 1, Sigma: .25}, {Quarter: 2, Flux: .8, Sigma: .2}, {Quarter: 2, Flux: 1.6, Sigma: .2},
	}

	for i := range want {
		if math.Abs(got[i].Flux-want[i].Flux) > 1e-15 || math.Abs(got[i].Sigma-want[i].Sigma) > 1e-15 || got[i].Quarter != want[i].Quarter {
			t.Errorf("row %d: %+v, want %+v", i, got[i], want[i])
		}
	}

	if rows[0].Flux != 2 {
		t.Error("normalized changed its input")
	}
}

func TestInvert3(t *testing.T) {
	m := [3][3]float64{{4, 7, 2}, {3, 6, 1}, {2, 5, 3}}

	inv, ok := invert3(m)
	if !ok {
		t.Fatal("a regular matrix was refused")
	}

	for i := range 3 {
		for j := range 3 {
			var s float64
			for k := range 3 {
				s += m[i][k] * inv[k][j]
			}

			want := 0.
			if i == j {
				want = 1
			}

			if math.Abs(s-want) > 1e-12 {
				t.Errorf("(M M⁻¹)[%d][%d] = %v, want %v", i, j, s, want)
			}
		}
	}

	if _, ok := invert3([3][3]float64{{1, 2, 3}, {2, 4, 6}, {1, 1, 1}}); ok {
		t.Error("a singular matrix was inverted")
	}
}

// boxFraction is the fraction of an exposure centered at x that a box of the
// given duration centered at zero covers, by sampling, independently of
// fitEvent's overlap formula.
func boxFraction(x, duration, exposure float64) float64 {
	const n = 10000

	in := 0

	for i := range n {
		if s := x - exposure/2 + exposure*(float64(i)+.5)/n; math.Abs(s) < duration/2 {
			in++
		}
	}

	return float64(in) / n
}

// splitAt puts the exposures after x in quarter 2 and the rest in quarter 1.
func splitAt(x float64) func(float64) int {
	return func(v float64) int {
		if v > x {
			return 2
		}

		return 1
	}
}

func TestLocalEventsSelectsAndFitsEvents(t *testing.T) {
	before, after := []float64{-.2, -.18, -.16, -.14}, []float64{.14, .16, .18, .2}
	base := slices.Concat(before, []float64{-.01, .01}, after, []float64{-.07, .07})
	long := []float64{-.14, -.12, -.1, -.08, -.06, -.04, -.02, 0, .02, .04, .06, .08, .1, .12, .14}

	for _, tc := range []struct {
		name            string
		xs              []float64
		exposure, hours float64
		quarter         func(x float64) int
		events          int
	}{
		{"two in the box, four on each side, twelve in the window", base, .02, 2, nil, 1},
		{"eleven in the window", base[:11], .02, 2, nil, 0},
		{"three before", slices.Concat(before[1:], []float64{-.01, .01}, after, []float64{-.07, .07, .065}), .02, 2, nil, 0},
		{"three after", slices.Concat(before, []float64{-.01, .01}, after[1:], []float64{-.07, .07, .065}), .02, 2, nil, 0},
		{"one in the box", slices.Concat(before, []float64{.01}, after, []float64{-.07, .07, .065}), .02, 2, nil, 0},
		{"exposures partly in the box count", slices.Concat(before, []float64{-.04, .04}, after, []float64{-.07, .07}), .02, 2, nil, 1},
		{"an event split between quarters is fitted per quarter", base, .02, 2, splitAt(0), 0},
		{"the twelve in the window may span quarters", slices.Concat(before, []float64{-.01, .01}, after, []float64{.22, .24}), .02, 2, splitAt(.21), 1},
		{"an exposure longer than the box leaves nothing outside it", long, .3, 1.2, nil, 0},
	} {
		const depth, mid = 2e-3, 100.

		xs := slices.Sorted(slices.Values(tc.xs))
		rows := make([]sample, len(xs))

		for i, x := range xs {
			q := 1
			if tc.quarter != nil {
				q = tc.quarter(x)
			}

			rows[i] = sample{Quarter: q, TimeBTJD: mid + x, Sigma: 1e-3, Flux: 1 + 3e-4*x - depth*boxFraction(x, tc.hours/24, tc.exposure)}
		}

		events := localEvents(rows, tc.exposure, ephemeris{PeriodDays: 10, MidBTJD: mid, DurationHours: tc.hours}, nil)
		if len(events) != tc.events {
			t.Errorf("%s: %d events %+v, want %d", tc.name, len(events), events, tc.events)
			continue
		}

		for _, e := range events {
			if math.Abs(e.Depth-depth) > 1e-3*depth || e.Cycle != 0 || e.Quarter != 1 || e.PredictedBTJD != mid || e.Inflation != 1 || !(e.DepthSigma > 0) {
				t.Errorf("%s: %+v, want a %g deep event in cycle 0 of quarter 1 at %g, uninflated", tc.name, e, depth, mid)
			}
		}
	}
}

// A curved baseline that the line cannot follow leaves residuals above the
// point-to-point scatter, and the depth error grows with them: here by a
// factor of about √3.
func TestLocalEventsInflatesForMisfit(t *testing.T) {
	xs := []float64{-.2, -.18, -.16, -.14, -.07, -.01, .01, .07, .14, .16, .18, .2}
	rows := make([]sample, len(xs))

	for i, x := range xs {
		rows[i] = sample{Quarter: 1, TimeBTJD: 100 + x, Sigma: 1e-5, Flux: 1 + 1e-3*(x/.25)*(x/.25) - 2e-3*boxFraction(x, 2./24, .02)}
	}

	events := localEvents(rows, .02, ephemeris{PeriodDays: 10, MidBTJD: 100, DurationHours: 2}, nil)
	if len(events) != 1 || events[0].Inflation < 2 {
		t.Errorf("events %+v, want one, its variance inflated at least twofold", events)
	}
}

func TestCombine(t *testing.T) {
	if combine(nil) != nil {
		t.Error("no events combined to a depth")
	}

	// Weights 4/9, 1/9 and 4/9 give 4000/3; the white error is 200/3 and the
	// cluster error √(3/2 · 24e6/729) = 6000/27.
	c := combine([]transitEvent{{Depth: 1000, DepthSigma: 100}, {Depth: 2000, DepthSigma: 200}, {Depth: 1500, DepthSigma: 100}})
	if c.Events != 3 || math.Abs(c.Depth-4000./3) > 1e-9 || math.Abs(c.WhiteSigma-200./3) > 1e-9 ||
		math.Abs(c.ClusterSigma-6000./27) > 1e-9 || c.Sigma != c.ClusterSigma {
		t.Errorf("combined %+v, want 4000/3 ± max(200/3, 6000/27)", c)
	}

	if c := combine([]transitEvent{{Depth: 1000, DepthSigma: 100}}); c.Depth != 1000 || c.ClusterSigma != 100 || c.Sigma != 100 {
		t.Errorf("one event combined to %+v, want its own depth and error", c)
	}
}

// holdoutFixture is four 8-day quarters a day apart, each with its own flux
// scale, holding an exposure-integrated 3-hour, 1% dip every 3.3 days. Both
// extractions scatter by 0.1%. The PSF errors understate that fivefold, so
// the empirical floor must replace them; the aperture errors overstate it
// fivefold, so its depth errors come out five times the PSF ones only if each
// extraction carries its own errors.
func holdoutTables() []kbonusTable {
	rng := rand.New(rand.NewPCG(5, 6))
	exposure := 1765.464 / 86400
	tables := make([]kbonusTable, 0, 4)

	for q := range 4 {
		start := 200 + 9*float64(q)
		table := kbonusTable{name: fmt.Sprintf("LIGHTCURVE_Q%d", q+1), cards: quarterCards(q + 1)}
		scale := 1000 * float64(q+1)

		for i, tm := 0, start; tm < start+8; i, tm = i+1, tm+exposure {
			dip := 1 - .01*boxFraction(math.Remainder(tm-201, 3.3), 3./24, exposure)
			table.rows = append(table.rows, kbonusRow{Time: tm, Cadence: int32(10000*(q+1) + i),
				Flux: scale * (dip + 1e-3*rng.NormFloat64()), FluxErr: scale * 2e-4,
				SAPFlux: .9 * scale * (dip + 1e-3*rng.NormFloat64()), SAPErr: .9 * scale * 5e-3})
		}

		tables = append(tables, table)
	}

	return tables
}

func TestHoldoutCommand(t *testing.T) {
	tables := holdoutTables()
	path := writeKBONUS(t, kbonusPrimary(), "BJD - 2454833", tables...)
	mid := 201. + bkjdToBTJD
	given := ephemeris{"given", 3.3, mid, 3}

	// The transits in the held-out quarters; the one at 217.5 falls in the
	// gap before them.
	predicted := []float64{220.8, 224.1, 227.4, 230.7, 234}
	for i := range predicted {
		predicted[i] += bkjdToBTJD
	}

	for _, tc := range []struct {
		name  string
		given *ephemeris
	}{{"discovery", nil}, {"given", &given}} {
		var out bytes.Buffer
		if err := holdoutCommand(path, tc.given, &out); err != nil {
			t.Fatal(err)
		}

		var r holdoutReport
		if err := json.Unmarshal(out.Bytes(), &r); err != nil {
			t.Fatal(err)
		}

		if !slices.Equal(r.DiscoveryQuarters, []int{1, 2}) || !slices.Equal(r.HoldoutQuarters, []int{3, 4}) || r.Rule != holdoutRule {
			t.Errorf("%s: split %v / %v under %q", tc.name, r.DiscoveryQuarters, r.HoldoutQuarters, r.Rule)
		}

		switch {
		case tc.given == nil && (len(r.Discovery) != 2 || r.Frozen.Source != "PSF discovery search, rank 1" || math.Abs(r.Frozen.PeriodDays-3.3) > .01):
			t.Errorf("discovery: froze %+v from %d searches, want the PSF search's 3.3-day peak", r.Frozen, len(r.Discovery))
		case tc.given != nil && (len(r.Discovery) != 0 || r.Frozen != given):
			t.Errorf("given: froze %+v after %d searches, want %+v and no search", r.Frozen, len(r.Discovery), given)
		}

		if len(r.Holdout) != 2 || r.Holdout[0].Extraction != "PSF" || r.Holdout[1].Extraction != "aperture" {
			t.Fatalf("%s: holdout %+v", tc.name, r.Holdout)
		}

		for _, h := range r.Holdout {
			if len(h.Events) != len(predicted) {
				t.Errorf("%s, %s: %d events, want %d", tc.name, h.Extraction, len(h.Events), len(predicted))
				continue
			}

			for i, e := range h.Events {
				if math.Abs(e.PredictedBTJD-predicted[i]) > .05 || !slices.Contains(r.HoldoutQuarters, e.Quarter) {
					t.Errorf("%s, %s: event %+v, want one at %g in a held-out quarter", tc.name, h.Extraction, e, predicted[i])
				}
			}

			// The floor is a median of a few dozen differences, so one event's
			// can land well off the scatter, and its inflation then makes up
			// for it; a drifting discovery ephemeris also inflates. With the
			// given ephemeris, the typical PSF event sits at the scatter.
			if h.Extraction == "PSF" && tc.given != nil {
				var floors, inflations []float64
				for _, e := range h.Events {
					floors, inflations = append(floors, e.NoiseFloor), append(inflations, e.Inflation)
				}

				if f, i := median(floors), median(inflations); f < 6e-4 || f > 1.6e-3 || i > 2 {
					t.Errorf("PSF events' median floor %g and inflation %g, want the 0.1%% scatter and little inflation", f, i)
				}
			}

			if c := h.Combined; tc.given != nil && math.Abs(c.Depth-.01) > 4*c.Sigma {
				t.Errorf("%s, %s: combined %+v, want 1%% deep", tc.name, h.Extraction, c)
			}
		}

		// The PSF errors are the empirical floor, which may sit a little
		// above the scatter, and may be inflated, so the ratio can fall a
		// little under five.
		if ratio := r.Holdout[1].Combined.WhiteSigma / r.Holdout[0].Combined.WhiteSigma; ratio < 3 || ratio > 6 {
			t.Errorf("%s: aperture white error %g times the PSF's, want about 5, not the 1 of a shared error column", tc.name, ratio)
		}
	}

	// A file listing its quarters in reverse measures the same events.
	holdout := func(path string) []byte {
		var out bytes.Buffer
		if err := holdoutCommand(path, &given, &out); err != nil {
			t.Fatal(err)
		}

		var r holdoutReport
		if err := json.Unmarshal(out.Bytes(), &r); err != nil {
			t.Fatal(err)
		}

		b, err := json.Marshal(r.Holdout)
		if err != nil {
			t.Fatal(err)
		}

		return b
	}

	forward := holdout(path)

	slices.Reverse(tables)

	if reversed := holdout(writeKBONUS(t, kbonusPrimary(), "BJD - 2454833", tables...)); !bytes.Equal(forward, reversed) {
		t.Errorf("quarters in reverse measured %s, want %s", reversed, forward)
	}

	if _, err := parseEphemeris([]string{"3.3", "x", "3"}); !errors.Is(err, errUsage) {
		t.Errorf("an unparsable midpoint: %v, want a usage error", err)
	}

	for _, bad := range []ephemeris{{"given", 3.3, mid, 0}, {"given", 3.3, mid, .23 * 3.3 * 24}, {"given", -3.3, mid, 3}, {"given", math.NaN(), mid, 3}, {"given", 3.3, math.Inf(1), 3}} {
		if err := holdoutCommand(path, &bad, io.Discard); !errors.Is(err, errUsage) {
			t.Errorf("ephemeris %+v: %v, want a usage error", bad, err)
		}
	}

	if err := command([]string{"holdout", path, "3.3"}); !errors.Is(err, errUsage) {
		t.Errorf("a period alone: %v, want a usage error", err)
	}
}
