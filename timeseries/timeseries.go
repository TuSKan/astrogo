package timeseries

import (
	"math"
	"slices"

	"github.com/TuSKan/astrogo/unit"
)

// LightCurve holds a star's flux measured over time. TimeOffsets are the
// exposures' midpoints, elapsed since an origin the caller keeps, and Flux and
// its one-sigma error FluxSigma share linear units. Segments, if not nil,
// labels each measurement with the stretch of observations it belongs to, a
// Kepler quarter or a TESS sector; nil puts every measurement in segment 0.
// Each function that takes a light curve states what it requires of one: the
// order of its times, and which errors it accepts.
type LightCurve struct {
	TimeOffsets []unit.Duration
	Flux        []float64
	FluxSigma   []float64
	Segments    []int
}

// Ephemeris is a transit's period, the midpoint of one of its transits as an
// offset from the light curve's origin, and its duration. Transit cycle n is
// predicted at Midpoint + n·Period, cycle 0 at Midpoint.
type Ephemeris struct {
	Period, Midpoint, Duration unit.Duration
}

// Cycle returns the transit predicted nearest t: the periods from Midpoint to
// t, rounded to the nearest integer and a half to even. Period must be
// nonzero, t, Midpoint and Period finite, and the count within an int.
func (e Ephemeris) Cycle(t unit.Duration) int {
	return int(math.RoundToEven(float64((t - e.Midpoint) / e.Period)))
}

// Predicted returns the predicted midpoint of transit cycle, Midpoint plus
// cycle periods.
func (e Ephemeris) Predicted(cycle int) unit.Duration {
	return e.Midpoint + unit.Duration(cycle)*e.Period
}

// Sampled returns how many transits have at least one of times in their
// window, from Duration/2 before the predicted midpoint, inclusive, to
// Duration/2 after it, exclusive. Each time counts toward the transit
// [Ephemeris.Cycle] finds nearest it, the only one whose window can hold it
// when Duration is shorter than Period. The times may come in any order, and
// each must meet Cycle's conditions. Sampled neither mutates nor retains
// times.
func (e Ephemeris) Sampled(times []unit.Duration) int {
	half := e.Duration / 2

	var cycles []int

	for _, t := range times {
		n := e.Cycle(t)
		if c := e.Predicted(n); t >= c-half && t < c+half {
			cycles = append(cycles, n)
		}
	}

	slices.Sort(cycles)

	return len(slices.Compact(cycles))
}
