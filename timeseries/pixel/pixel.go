// Package pixel locates a transit on the pixels it was observed in, as
// Planethunt's pixel-level localization (github.com/Kuberwastaken/planethunt,
// evidence/codex/database_expansion/kbonus/pixel_localize.py, and
// analysis/validation-20261011/scripts/kepler/kcentroid_tpf.py for the
// centroid test) does. A difference image measures the transit's depth in
// each pixel of a stamp. The flux-weighted centroid test measures how far the
// stamp's light centroid moves in transit, and sets that against the shift a
// dip on each candidate source would give. A [PRF] fitted to the difference
// image weighs each candidate source by how well a dip on it, spread over the
// pixels as the PRF spreads its light, explains the image.
//
// Times are [unit.Duration] offsets from an origin the caller keeps, as in
// timeseries/vet, whose [vet.Ephemeris] gives the transits, and the package
// performs no I/O. The caller selects the exposures, places the candidate
// sources on the stamp, and judges which source the measurements favor.
package pixel

import (
	"errors"
	"fmt"
	"math"

	"github.com/TuSKan/astrogo/timeseries/vet"
	"github.com/TuSKan/astrogo/unit"
)

var (
	// ErrInvalidInput reports a stamp, exposure, ephemeris, source position,
	// difference image or PRF the measurement cannot use.
	ErrInvalidInput = errors.New("pixel: invalid input")

	// ErrNotMeasured reports data that does not hold the measurement: too
	// few events, no pixel to measure, or no offset a PRF fit can find.
	ErrNotMeasured = errors.New("pixel: not measured")
)

// window is how far from a predicted midpoint an exposure counts toward its
// event, Planethunt's 0.4 day.
var window = unit.Days(.4)

// Stamp is a stamp of pixels observed at a series of exposures, sorted by
// time. It has Rows × Columns pixels, numbered row by row: pixel k is column
// k mod Columns of row k / Columns, its center at that column and row on the
// stamp. TimeOffsets are the exposures' midpoints, elapsed since an origin
// the caller keeps. Flux and FluxSigma hold, for each exposure, every pixel's
// flux and one-sigma error, in one linear unit, NaN where the pixel was not
// measured.
type Stamp struct {
	Rows, Columns   int
	TimeOffsets     []unit.Duration
	Flux, FluxSigma [][]float64
}

// check refuses a stamp or ephemeris the measurements cannot use. A flux or
// error may be NaN, but not infinite. The duration must be positive and under
// 0.23 of the period, as [vet.Ephemeris] requires.
func check(s Stamp, e vet.Ephemeris) error {
	if s.Rows <= 0 || s.Columns <= 0 {
		return fmt.Errorf("%w: a stamp of %d × %d pixels", ErrInvalidInput, s.Rows, s.Columns)
	}

	n, pixels := len(s.TimeOffsets), s.Rows*s.Columns
	if len(s.Flux) != n || len(s.FluxSigma) != n {
		return fmt.Errorf("%w: %d times, %d flux images and %d error images", ErrInvalidInput, n, len(s.Flux), len(s.FluxSigma))
	}

	for i, t := range s.TimeOffsets {
		if !finite(float64(t)) {
			return fmt.Errorf("%w: exposure %d has time %v", ErrInvalidInput, i, t)
		}

		if i > 0 && t < s.TimeOffsets[i-1] {
			return fmt.Errorf("%w: exposure %d precedes the one before it", ErrInvalidInput, i)
		}

		if len(s.Flux[i]) != pixels || len(s.FluxSigma[i]) != pixels {
			return fmt.Errorf("%w: exposure %d has %d fluxes and %d errors for %d pixels",
				ErrInvalidInput, i, len(s.Flux[i]), len(s.FluxSigma[i]), pixels)
		}

		for k := range pixels {
			if math.IsInf(s.Flux[i][k], 0) || math.IsInf(s.FluxSigma[i][k], 0) {
				return fmt.Errorf("%w: pixel %d of exposure %d has flux %v and error %v",
					ErrInvalidInput, k, i, s.Flux[i][k], s.FluxSigma[i][k])
			}
		}
	}

	if !(e.Duration > 0) || !(e.Duration < .23*e.Period) || !finite(float64(e.Period)) || !finite(float64(e.Midpoint)) {
		return fmt.Errorf("%w: the ephemeris needs a finite midpoint and period, and a positive duration "+
			"under 0.23 of the period", ErrInvalidInput)
	}

	return nil
}

// cycleOf is the transit nearest t, in periods from the ephemeris's midpoint.
func cycleOf(t unit.Duration, e vet.Ephemeris) int {
	return int(math.RoundToEven(float64((t - e.Midpoint) / e.Period)))
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }
