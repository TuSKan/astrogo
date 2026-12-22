package bls_test

import (
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/TuSKan/astrogo/timeseries"
	"github.com/TuSKan/astrogo/timeseries/bls"
	"github.com/TuSKan/astrogo/unit"
)

// curveWithTransit is a month of irregular, heteroscedastic photometry with a
// mid-sector gap and a 3.7-day transit 0.15 day long.
func curveWithTransit() timeseries.LightCurve {
	rng := rand.New(rand.NewPCG(1347, 1275))

	var c timeseries.LightCurve

	for len(c.Flux) < 400 {
		day := 27 * rng.Float64()
		if day > 13 && day < 14.5 {
			continue
		}

		sigma := .001 + .002*rng.Float64()
		flux := 1 + sigma*rng.NormFloat64()

		if phase := day - 1.3 - 3.7*float64(int((day-1.3)/3.7)); day >= 1.3 && phase < .15 {
			flux -= .004
		}

		c.TimeOffsets = append(c.TimeOffsets, unit.Days(day))
		c.Flux = append(c.Flux, flux)
		c.FluxSigma = append(c.FluxSigma, sigma)
	}

	return c
}

// A trial depends on its own period alone: searching the grid at once, in
// parallel, or in reverse gives the trials that searching each period by
// itself does, bit for bit.
func TestSearchDoesNotDependOnTheGrid(t *testing.T) {
	t.Parallel()

	c := curveWithTransit()

	g := bls.Grid{Durations: days(.05, .1, .15)}
	for i := range 97 {
		g.Periods = append(g.Periods, unit.Days(1.01+.0731*float64(i)))
	}

	all, err := bls.Search(c, g)
	if err != nil {
		t.Fatal(err)
	}

	reversed := bls.Grid{Periods: slices.Clone(g.Periods), Durations: g.Durations}
	slices.Reverse(reversed.Periods)

	backward, err := bls.Search(c, reversed)
	if err != nil {
		t.Fatal(err)
	}

	slices.Reverse(backward)

	for i, p := range g.Periods {
		one, err := bls.Search(c, bls.Grid{Periods: []unit.Duration{p}, Durations: g.Durations})
		if err != nil {
			t.Fatal(err)
		}

		if one[0] != all[i] || backward[i] != all[i] {
			t.Errorf("period %v: alone %+v, in the grid %+v, in reverse %+v", p, one[0], all[i], backward[i])
		}
	}
}

// Two stretches of photometry twenty days apart, and one transit in the
// first. At every period from 13 to 17.5 days the second stretch folds clear
// of the transit's phase, so each period's best box holds the same
// measurements, while the stretches interleave differently in each fold.
func TestEqualBoxesFitEqually(t *testing.T) {
	t.Parallel()

	rng := rand.New(rand.NewPCG(5689121, 1347))

	var c timeseries.LightCurve

	for _, start := range []float64{0, 20} {
		for k := range 1000 {
			day := start + .005*float64(k)
			sigma := .0005 + .002*rng.Float64()

			flux := 1 + sigma*rng.NormFloat64()
			if day >= 2 && day < 2.1 {
				flux -= .01
			}

			c.TimeOffsets = append(c.TimeOffsets, unit.Days(day))
			c.Flux = append(c.Flux, flux)
			c.FluxSigma = append(c.FluxSigma, sigma)
		}
	}

	g := bls.Grid{Durations: days(.1)}
	for i := range 46 {
		g.Periods = append(g.Periods, unit.Days(13+.1*float64(i)))
	}

	trials, err := bls.Search(c, g)
	if err != nil {
		t.Fatal(err)
	}

	first := trials[0]
	if !first.Valid || first.Midpoint < unit.Days(2) || first.Midpoint > unit.Days(2.1) {
		t.Fatalf("at %v the best box is %+v, want the transit near day 2.05", first.Period, first)
	}

	for _, trial := range trials[1:] {
		if trial.Midpoint != first.Midpoint || trial.Duration != first.Duration || trial.Depth != first.Depth ||
			trial.DepthSigma != first.DepthSigma || trial.Power != first.Power {
			t.Errorf("at %v the transit's box fits %+v, at %v %+v", trial.Period, trial, first.Period, first)
		}
	}
}

// Twelve exposures ten thousand times more precise than the rest make the
// transit, so the baseline's weight is a part in four million of the total. The
// fit still agrees with the box and baseline summed directly.
func TestRefitKeepsALightBaseline(t *testing.T) {
	t.Parallel()

	rng := rand.New(rand.NewPCG(12, 1347))

	var c timeseries.LightCurve

	for k := range 300 {
		flux, sigma := 1+.01*rng.NormFloat64(), .01
		if k%50 < 2 {
			flux, sigma = .99, 1e-6
		}

		c.TimeOffsets = append(c.TimeOffsets, unit.Days(.1*float64(k)))
		c.Flux = append(c.Flux, flux)
		c.FluxSigma = append(c.FluxSigma, sigma)
	}

	g := bls.Grid{Periods: days(5), Durations: days(.3)}

	got, err := bls.Search(c, g)
	if err != nil {
		t.Fatal(err)
	}

	a, b := got[0], exhaustive(c, g)[0]

	near := func(x, y float64) bool { return math.Abs(x-y) <= 1e-12*math.Abs(y) }
	if a.Midpoint != b.Midpoint || a.Duration != b.Duration || !near(a.Depth, b.Depth) || !near(a.DepthSigma, b.DepthSigma) || !near(a.Power, b.Power) {
		t.Errorf("Search %+v, direct sums %+v", a, b)
	}
}

// The baseline is one measurement at −1, below which a box at −4 is 3 deep, and
// at least 10³⁰ times lighter than the box: taken from a total, its weight
// would come out wrong, negative or zero.
func TestSearchKeepsABaselineOfAnyWeight(t *testing.T) {
	t.Parallel()

	const p27 = 1 << 27

	near := func(x, y float64) bool { return math.Abs(x-y) <= 1e-15*y }

	for _, baseline := range []float64{3e15, 8.96e15, 1.2e16, 1e150} {
		c := timeseries.LightCurve{
			TimeOffsets: days(0, 0, 5, 0, 0, 0, 0),
			Flux:        []float64{0, 0, -1, -4, 0, 0, 0},
			FluxSigma:   []float64{p27, p27, baseline, 1, p27 - 0x1p-25, p27 - 0x1p-24, p27 - 0x3p-25},
		}

		got, err := bls.Search(c, bls.Grid{Periods: days(10), Durations: days(1)})
		if err != nil {
			t.Fatalf("a baseline error of %v: %v", baseline, err)
		}

		if b := got[0]; !b.Valid || !near(b.Depth, 3) || !near(b.DepthSigma, baseline) || !near(b.Power, 4.5) {
			t.Errorf("a baseline error of %v: %+v, want depth 3 ± that and power 4.5", baseline, b)
		}
	}
}

// From 2⁵¹ cycles on a phase says nothing of a bin, and an infinite one is in
// none: an error, though the longer period alone would allow 1.01·2⁵⁰ s, which
// is over 2⁵¹ cycles of the shorter.
func TestSemicoherentRefusesAPhaseTooLarge(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		time float64
		want error
	}{{.99 * 0x1p50, nil}, {1.01 * 0x1p50, bls.ErrNumericRange}, {1e308, bls.ErrNumericRange}} {
		for _, far := range []float64{tc.time, -tc.time} {
			c := timeseries.LightCurve{TimeOffsets: []unit.Duration{0, unit.Duration(far)}, Flux: []float64{1, 2}, FluxSigma: []float64{1, 1}}
			g := bls.Grid{Periods: []unit.Duration{5, .5}, Durations: []unit.Duration{.1}}

			if got, err := bls.Semicoherent(c, g); !errors.Is(err, tc.want) {
				t.Errorf("a time of %v s: %v, %v, want error %v", far, got, err, tc.want)
			}
		}
	}
}

// Every period's best box is too deep to square: the error is the first
// period's, as a search in order finds it, however the periods are spread.
func TestSearchReportsTheFirstFailingPeriod(t *testing.T) {
	t.Parallel()

	var c timeseries.LightCurve

	for k := range 300 {
		flux := 1e200
		if k%37 == 0 {
			flux = 0
		}

		c.TimeOffsets = append(c.TimeOffsets, unit.Days(.1*float64(k)))
		c.Flux = append(c.Flux, flux)
		c.FluxSigma = append(c.FluxSigma, 1)
	}

	g := bls.Grid{Durations: days(.05)}
	for i := range 40 {
		g.Periods = append(g.Periods, unit.Days(1.1+.05*float64(i)))
	}

	_, err := bls.Search(c, g)
	if want := fmt.Sprintf("at period %v", g.Periods[0]); !errors.Is(err, bls.ErrNumericRange) || !strings.HasSuffix(err.Error(), want) {
		t.Errorf("error %v, want ErrNumericRange %s", err, want)
	}
}
