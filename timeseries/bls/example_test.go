package bls_test

import (
	"fmt"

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
