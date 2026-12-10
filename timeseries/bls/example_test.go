package bls_test

import (
	"fmt"
	"math"
	"math/rand/v2"

	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/plan"
	"github.com/TuSKan/astrogo/timeseries"
	"github.com/TuSKan/astrogo/timeseries/bls"
	"github.com/TuSKan/astrogo/unit"
)

func ExampleSearch() {
	// The synthetic photometry has already been referred to the barycenter.
	origin := epoch.FromJDParts(2457000, 0.125, epoch.TDB)
	curve := timeseries.LightCurve{
		Flux:      []float64{1, .98, 1, 1, .98, 1, 1, .98, 1},
		FluxSigma: []float64{.003, .002, .003, .003, .002, .003, .003, .002, .003},
	}

	for _, offset := range []float64{0, .25, .5, 2, 2.25, 2.5, 4, 4.25, 4.5} {
		midpoint := epoch.FromJDParts(2457000, 0.125+offset, epoch.TDB)
		curve.TimeOffsets = append(curve.TimeOffsets, midpoint.Sub(origin))
	}

	trials, err := bls.Search(curve, bls.Grid{
		Periods:   []unit.Duration{unit.Days(1.8), unit.Days(2), unit.Days(2.2)},
		Durations: []unit.Duration{unit.Hours(2)},
	})
	if err != nil {
		panic(err)
	}

	var best bls.Trial
	for _, v := range trials {
		if v.Valid && (!best.Valid || v.Power > best.Power) {
			best = v
		}
	}

	if !best.Valid {
		return
	}
	// In this synthetic system a separate contact measurement supplies T14.
	// An actual follow-up requires a vetted epoch, period and timing errors.
	e := plan.TransitEphemeris{Epoch: origin.Add(best.Midpoint), Period: best.Period, Duration: unit.Hours(2.5)}
	window := plan.Window{Start: origin.Add(unit.Days(6)), End: origin.Add(unit.Days(7))}

	events, err := e.Transits(window, plan.TransitWindow{})
	if err != nil {
		panic(err)
	}

	fmt.Printf("Period %.1f days, depth %.1f%%, predicted windows %d\n", best.Period.Days(), 100*best.Depth, len(events))
	// Output: Period 2.0 days, depth 2.0%, predicted windows 1
}

func ExamplePeaks() {
	// Sixty days of half-hourly photometry, 0.1% noise, and a 0.5% transit
	// lasting three hours every 3.7 days.
	rng := rand.New(rand.NewPCG(3, 7))

	var curve timeseries.LightCurve

	for k := range 60 * 48 {
		t := unit.Hours(float64(k) / 2)

		flux := 1 + .001*rng.NormFloat64()
		if math.Mod(t.Days()-1.2, 3.7) < .125 && t.Days() >= 1.2 {
			flux -= .005
		}

		curve.TimeOffsets = append(curve.TimeOffsets, t)
		curve.Flux = append(curve.Flux, flux)
		curve.FluxSigma = append(curve.FluxSigma, .001)
	}

	span := curve.TimeOffsets[len(curve.TimeOffsets)-1] - curve.TimeOffsets[0]

	grid, err := bls.NewGrid(span, unit.Days(1), unit.Days(10), []unit.Duration{unit.Hours(2), unit.Hours(3), unit.Hours(4)})
	if err != nil {
		panic(err)
	}

	trials, err := bls.Search(curve, grid)
	if err != nil {
		panic(err)
	}

	peaks := bls.Peaks(trials, span)
	for i, p := range peaks[:3] {
		fmt.Printf("%d: %.3f d, %.1f h, depth %.2f%%, %d transits sampled", i+1, p.Period.Days(), p.Duration.Hours(), 100*p.Depth, p.Sampled(curve.TimeOffsets))

		if m, n, ok := bls.Alias(p.Ephemeris, peaks[0].Ephemeris, span); ok && i > 0 {
			fmt.Printf(", %d/%d of the first", m, n)
		}

		fmt.Println()
	}
	// Output:
	// 1: 3.701 d, 3.0 h, depth 0.47%, 16 transits sampled
	// 2: 1.850 d, 3.0 h, depth 0.24%, 32 transits sampled, 1/2 of the first
	// 3: 7.402 d, 3.0 h, depth 0.47%, 8 transits sampled, 2/1 of the first
}
