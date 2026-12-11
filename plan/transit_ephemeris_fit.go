package plan

import (
	"fmt"
	"math"

	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/unit"
)

// MeasuredTransit is one transit's measured midpoint, which
// [FitTransitEphemeris] fits.
type MeasuredTransit struct {
	// Cycle numbers the transit. The fitted ephemeris's Epoch is the midpoint
	// of cycle zero and cycle n's is n periods later, so two transits' cycles
	// differ by the number of periods between them. They need not start at
	// zero or be consecutive.
	Cycle int

	// Mid is the measured midpoint as it arrives at the solar system
	// barycenter, a TDB instant: what transit.Measurement.Midpoint returns
	// for exposures timed in BJD_TDB.
	Mid epoch.Time

	// Sigma is the one-sigma uncertainty of Mid, positive.
	Sigma unit.Duration
}

// FitTransitEphemeris fits the linear ephemeris Mid = Epoch + Cycle·Period to
// measured midpoints by weighted least squares, each weighted by 1/Sigma². The
// ephemeris returned has the given duration, which the fit does not measure,
// and an Uncertainty holding the fit's covariance of Epoch and Period, so each
// predicted midpoint's uncertainty follows from the measured ones.
//
// chiSquare is the sum of the squared residuals over Sigma². Midpoints that
// keep a constant period within their errors give about len(transits) − 2.
// Much more says the Sigmas understate the scatter or the period is not
// constant, and the Uncertainty, which takes the Sigmas as given, is then too
// small: scaling it by the square root of chiSquare/(len(transits) − 2), or
// setting TimingVariations, is the caller's choice.
//
// Epoch is the midpoint of cycle zero, wherever that lies. Numbering from a
// measured transit near the middle of the others keeps Correlation small;
// numbering from one far outside them drives it toward ±1.
//
// Midpoints at fewer than two distinct cycles, a Mid that is not a finite TDB
// instant, or a Sigma that is not positive and finite is
// [ErrInvalidMeasuredTransits]. A fitted period that is not positive, or a
// duration that is not positive and shorter than the period, is
// [ErrInvalidEphemeris].
func FitTransitEphemeris(transits []MeasuredTransit, duration unit.Duration) (e TransitEphemeris, chiSquare float64, err error) {
	if err := checkMeasuredTransits(transits); err != nil {
		return TransitEphemeris{}, 0, err
	}

	// Each midpoint is taken in days from the first. Every one is TDB, so
	// the difference is of the labels, with no change of scale.
	ref := transits[0].Mid
	days := func(t epoch.Time) float64 { return t.Sub(ref).Days() }

	// The fit is made about the weighted mean cycle, where the intercept and
	// the slope are uncorrelated, and moved to cycle zero after.
	var sw, swn float64

	for _, tr := range transits {
		w := 1 / (tr.Sigma.Days() * tr.Sigma.Days())
		sw += w
		swn += w * float64(tr.Cycle)
	}

	mean := swn / sw

	var swy, swnn, swny float64

	for _, tr := range transits {
		w := 1 / (tr.Sigma.Days() * tr.Sigma.Days())
		n := float64(tr.Cycle) - mean
		y := days(tr.Mid)
		swy += w * y
		swnn += w * n * n
		swny += w * n * y
	}

	atMean, period := swy/sw, swny/swnn

	for _, tr := range transits {
		r := (days(tr.Mid) - atMean - period*(float64(tr.Cycle)-mean)) / tr.Sigma.Days()
		chiSquare += r * r
	}

	// Var(T0) = Var(T at the mean) + mean²·Var(P) and Cov(T0, P) =
	// −mean·Var(P), the intercept and slope about the mean being
	// uncorrelated.
	varPeriod := 1 / swnn
	varEpoch := 1/sw + mean*mean*varPeriod
	correlation := -mean * varPeriod / math.Sqrt(varEpoch*varPeriod)

	e = TransitEphemeris{
		Epoch:    ref.Add(unit.Days(atMean - period*mean)),
		Period:   unit.Days(period),
		Duration: duration,
		Uncertainty: &TimingUncertainty{
			Epoch:       unit.Days(math.Sqrt(varEpoch)),
			Period:      unit.Days(math.Sqrt(varPeriod)),
			Correlation: max(-1, min(1, correlation)),
		},
	}
	if err := e.validate(); err != nil {
		return TransitEphemeris{}, 0, err
	}

	return e, chiSquare, nil
}

// checkMeasuredTransits refuses midpoints no ephemeris can be fitted to.
func checkMeasuredTransits(transits []MeasuredTransit) error {
	if len(transits) < 2 {
		return fmt.Errorf("%w: %d midpoints, fewer than two", ErrInvalidMeasuredTransits, len(transits))
	}

	lo, hi := transits[0].Cycle, transits[0].Cycle
	for i, tr := range transits {
		switch {
		case tr.Mid.Scale() != epoch.TDB || !finiteTime(tr.Mid):
			return fmt.Errorf("%w: midpoint %d, JD %v in %v, is not a finite TDB instant",
				ErrInvalidMeasuredTransits, i, tr.Mid.JD(), tr.Mid.Scale())
		case !finite(tr.Sigma.Seconds()) || tr.Sigma <= 0:
			return fmt.Errorf("%w: midpoint %d's sigma %v s is not positive",
				ErrInvalidMeasuredTransits, i, tr.Sigma.Seconds())
		}

		lo, hi = min(lo, tr.Cycle), max(hi, tr.Cycle)
	}

	if lo == hi {
		return fmt.Errorf("%w: all %d midpoints are of cycle %d", ErrInvalidMeasuredTransits, len(transits), lo)
	}

	return nil
}
