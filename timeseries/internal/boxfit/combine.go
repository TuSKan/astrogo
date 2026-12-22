package boxfit

import (
	"errors"
	"math"
	"slices"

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

// WithoutOne returns, for each pair of depths and sigmas, the signal-to-noise
// ratio of the others: of the mean that Combine gives them, counting every one,
// over the larger of its errors.
//
// It joins what comes before each pair to what comes after, so its time grows
// with their number and not its square. Nothing is taken out of a sum, so each
// ratio is Combine's but for rounding, however much the pair left out says of
// the whole. The depths' differences must be small enough to square.
func WithoutOne(depths, sigmas []float64) []float64 {
	n := len(depths)
	after := make([]moments, n+1) // after[i] is of the pairs from i on

	for i, d := range slices.Backward(depths) {
		after[i] = momentsOf(d, sigmas[i]).join(after[i+1])
	}

	var before moments

	ratios := make([]float64, n)
	for i, d := range depths {
		ratios[i] = before.join(after[i+1]).ratio(n - 1)
		before = before.join(momentsOf(d, sigmas[i]))
	}

	return ratios
}

// moments are what the mean and errors of some pairs come from. A pair's
// weight is its inverse variance, and its share that over the pairs' weight.
// The cluster-robust error sums share²·(depth − mean)², which is
// scatter + squares·(mean − center)².
type moments struct {
	weight  float64
	mean    float64 // the depths', by share
	squares float64 // the sum of share²
	center  float64 // the depths' mean by share²
	scatter float64 // the sum of share²·(depth − center)²
}

// momentsOf returns the moments of one pair, none if it holds a NaN.
func momentsOf(depth, sigma float64) moments {
	if math.IsNaN(depth) || math.IsNaN(sigma) {
		return moments{}
	}

	return moments{weight: 1 / (sigma * sigma), mean: depth, squares: 1, center: depth}
}

// join returns the moments of a's pairs and b's together.
func (a moments) join(b moments) moments {
	if a.weight == 0 { // b's too, perhaps, and then their shares are 0/0
		return b
	}

	weight := a.weight + b.weight
	p, q := a.weight/weight, b.weight/weight
	pp, qq := p*p*a.squares, q*q*b.squares
	off := b.center - a.center

	// The means are averages of a's and b's, and not a's moved toward b's: a
	// depth that is huge, but of little weight, would round the result away.
	return moments{
		weight:  weight,
		mean:    p*a.mean + q*b.mean,
		squares: pp + qq,
		center:  (pp*a.center + qq*b.center) / (pp + qq),
		scatter: p*p*a.scatter + q*q*b.scatter + off*off*pp*(qq/(pp+qq)),
	}
}

// ratio returns the mean over the larger of its formal error and its
// cluster-robust one, which counts n events. It is NaN for no pairs.
func (a moments) ratio(n int) float64 {
	if a.weight == 0 {
		return math.NaN()
	}

	sigma := math.Sqrt(1 / a.weight)

	if n > 1 {
		off := a.mean - a.center
		sigma = max(sigma, math.Sqrt((a.scatter+a.squares*off*off)*float64(n)/float64(n-1)))
	}

	return a.mean / sigma
}
