package main

import (
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"reflect"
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

func TestMedian(t *testing.T) {
	odd := []float64{3, 1, 2}
	if m := median(odd); m != 2 || !slices.Equal(odd, []float64{3, 1, 2}) {
		t.Errorf("median %v of %v, want 2 with the input left in place", m, odd)
	}

	if m := median([]float64{4, 1, 3, 2}); m != 2.5 {
		t.Errorf("even median %v, want the mean of the middle two, 2.5", m)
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

// phase is t's offset in days from the nearest midpoint of e, in
// [−P/2, P/2), taking the remainder toward minus infinity as Python does.
func phase(t float64, e ephemeris) float64 {
	m := math.Mod(t-e.MidBTJD+e.PeriodDays/2, e.PeriodDays)
	if m < 0 {
		m += e.PeriodDays
	}

	return m - e.PeriodDays/2
}

// boxFraction is the fraction of a long-cadence Kepler exposure centered at
// x that the fixtures' three-hour transit, centered at zero, covers, by
// sampling, independently of timeseries/vet's overlap formula.
func boxFraction(x float64) float64 {
	const n, exposure, duration = 10000, 1765.464 / 86400, 3. / 24

	in := 0

	for i := range n {
		if s := x - exposure/2 + exposure*(float64(i)+.5)/n; math.Abs(s) < duration/2 {
			in++
		}
	}

	return float64(in) / n
}

// holdoutTables is four 8-day quarters a day apart, each with its own flux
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
			dip := 1 - .01*boxFraction(math.Remainder(tm-201, 3.3))
			table.rows = append(table.rows, kbonusRow{Time: tm, Cadence: int32(10000*(q+1) + i),
				Flux: scale * (dip + 1e-3*rng.NormFloat64()), FluxErr: scale * 2e-4,
				SAPFlux: .9 * scale * (dip + 1e-3*rng.NormFloat64()), SAPErr: .9 * scale * 5e-3})
		}

		tables = append(tables, table)
	}

	return tables
}

// The walk holds out the last two of four quarters, freezes the PSF
// search's 3.3-day peak or a given ephemeris, and measures the events in the
// held-out quarters with each extraction's own errors.
func TestWalkMeasuresTheHeldOutQuarters(t *testing.T) {
	tables := holdoutTables()
	path := writeKBONUS(t, kbonusPrimary(), "BJD - 2454833", tables...)
	mid := 201. + bkjdToBTJD
	given := ephemeris{"as given", 3.3, mid, 3}

	// The transits in the held-out quarters; the one at 217.5 falls in the
	// gap before them.
	predicted := []float64{220.8, 224.1, 227.4, 230.7, 234}
	for i := range predicted {
		predicted[i] += bkjdToBTJD
	}

	for _, tc := range []struct {
		name  string
		given *ephemeris
	}{{"search", nil}, {"given", &given}} {
		w, err := walk(t.Context(), options{path: path, given: tc.given})
		if err != nil {
			t.Fatal(err)
		}

		if !slices.Equal(w.Searched, []int{1, 2}) || !slices.Equal(w.HeldOut, []int{3, 4}) || !slices.Equal(w.Usable, []int{1, 2, 3, 4}) {
			t.Errorf("%s: searched %v, held out %v of %v", tc.name, w.Searched, w.HeldOut, w.Usable)
		}

		switch {
		case tc.given == nil && (len(w.Discovery) != 2 || w.Frozen.Source != "the PSF search's highest-ranked peak" || math.Abs(w.Frozen.PeriodDays-3.3) > .01):
			t.Errorf("search: froze %+v from %d searches, want the PSF search's 3.3-day peak", w.Frozen, len(w.Discovery))
		case tc.given != nil && (len(w.Discovery) != 0 || w.Frozen != given):
			t.Errorf("given: froze %+v after %d searches, want %+v and no search", w.Frozen, len(w.Discovery), given)
		}

		if len(w.Holdout) != 2 || w.Holdout[0].Extraction != "PSF" || w.Holdout[1].Extraction != "aperture" {
			t.Fatalf("%s: holdout %+v", tc.name, w.Holdout)
		}

		for _, h := range w.Holdout {
			if len(h.Events) != len(predicted) {
				t.Errorf("%s, %s: %d events, want %d", tc.name, h.Extraction, len(h.Events), len(predicted))
				continue
			}

			for i, e := range h.Events {
				if math.Abs(e.Predicted.Days()-predicted[i]) > .05 || !slices.Contains(w.HeldOut, e.Segment) {
					t.Errorf("%s, %s: event %+v, want one at %g in a held-out quarter", tc.name, h.Extraction, e, predicted[i])
				}
			}

			// The floor is a median of a few dozen differences, so one event's
			// can land well off the scatter, and its inflation then makes up
			// for it; a drifting searched ephemeris also inflates. With the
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
		if ratio := w.Holdout[1].Combined.WhiteSigma / w.Holdout[0].Combined.WhiteSigma; ratio < 3 || ratio > 6 {
			t.Errorf("%s: aperture white error %g times the PSF's, want about 5, not the 1 of a shared error column", tc.name, ratio)
		}
	}

	// A file listing its quarters in reverse measures the same events.
	holdout := func(path string) []heldOut {
		w, err := walk(t.Context(), options{path: path, given: &given})
		if err != nil {
			t.Fatal(err)
		}

		return w.Holdout
	}

	forward := holdout(path)

	slices.Reverse(tables)

	if reversed := holdout(writeKBONUS(t, kbonusPrimary(), "BJD - 2454833", tables...)); !reflect.DeepEqual(forward, reversed) {
		t.Errorf("quarters in reverse measured %+v, want %+v", reversed, forward)
	}
}

func TestParseEphemeris(t *testing.T) {
	mid := 201. + bkjdToBTJD

	e, err := parseEphemeris(fmt.Sprintf(" 3.3, %s ,3", exact(mid)))
	if want := (ephemeris{"as given", 3.3, mid, 3}); err != nil || e != want {
		t.Errorf("parsed %+v, %v; want %+v", e, err, want)
	}

	for _, bad := range []string{"3.3,x,3", "3.3,-2000", "3.3,-2000,3,1", "3.3,-2000,0", "3.3,-2000,18.3", "-3.3,-2000,3", "NaN,-2000,3", "3.3,+Inf,3"} {
		if _, err := parseEphemeris(bad); !errors.Is(err, errUsage) {
			t.Errorf("-ephemeris %s: %v, want a usage error", bad, err)
		}
	}
}
