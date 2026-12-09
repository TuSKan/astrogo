package boxfit

import (
	"errors"
	"math"

	"github.com/TuSKan/astrogo/timeseries"
)

// ErrEphemeris describes an ephemeris whose events cannot be measured. Each
// package wraps it in its own sentinel.
var ErrEphemeris = errors.New("the ephemeris needs a finite midpoint and period, and a positive duration " +
	"under 0.23 of the period")

// CheckEphemeris returns ErrEphemeris unless e has a finite midpoint and
// period and a positive duration under 0.23 of the period, short enough that
// an event's window exceeds it.
func CheckEphemeris(e timeseries.Ephemeris) error {
	if !(e.Duration > 0) || !(e.Duration < .23*e.Period) || !finite(float64(e.Period)) || !finite(float64(e.Midpoint)) {
		return ErrEphemeris
	}

	return nil
}

// Combine returns the inverse-variance mean of depths, whose one-sigma errors
// are sigmas, skipping each pair that holds a NaN, with its formal error white
// and its cluster-robust error cluster, which grows with the depths' scatter
// about the mean. The cluster-robust error counts n events, which may include
// those skipped; with n under 2 it is the formal error.
func Combine(depths, sigmas []float64, n int) (mean, white, cluster float64) {
	var sw, swd float64

	for i, d := range depths {
		if s := sigmas[i]; !math.IsNaN(d) && !math.IsNaN(s) {
			w := 1 / (s * s)
			sw += w
			swd += w * d
		}
	}

	mean, white = swd/sw, math.Sqrt(1/sw)
	if n < 2 {
		return mean, white, white
	}

	var spread float64

	for i, d := range depths {
		if s := sigmas[i]; !math.IsNaN(d) && !math.IsNaN(s) {
			a := (d - mean) * (1 / (s * s)) / sw
			spread += a * a
		}
	}

	return mean, white, math.Sqrt(spread * float64(n) / float64(n-1))
}
