package transit

import (
	"fmt"
	"math"
	"sync"

	"github.com/TuSKan/astrogo/timeseries"
	"github.com/TuSKan/astrogo/timeseries/internal/boxfit"
	"github.com/TuSKan/astrogo/unit"
)

// GeometryFit is the outcome of [FitGeometry].
type GeometryFit struct {
	// Geometry is the fitted transit. Its Period is the fitted period.
	Geometry Geometry

	// Midpoint is the fitted midpoint of the transit the ephemeris numbers
	// cycle 0, on the light curve's time axis.
	Midpoint unit.Duration

	// ChiSquare is the sum of squared residuals over FluxSigma², and Samples
	// the number of measurements fitted.
	ChiSquare float64
	Samples   int
}

// The parameters FitGeometry's solver holds, each scaled to a box: the
// midpoint as an offset from the ephemeris's in its durations, the period as
// its relative change, the semimajor axis over 1 + RadiusRatio, which must
// exceed one, the impact over 1 − RadiusRatio, under one, and the limb
// darkening as Kipping (2013, MNRAS 435, 2152) maps the coefficients to
// q1, q2 ∈ [0, 1], every point of which obeys Geometry's limits.
const (
	parMidpoint = iota
	parPeriod
	parRadius
	parSemimajor
	parImpact
	parQ1
	parQ2
	parLevel
	parameters
)

// geometryOf is the Geometry the solver's parameters x stand for, with the
// ephemeris e they are scaled by.
func geometryOf(x []float64, e timeseries.Ephemeris) Geometry {
	k := x[parRadius]
	root := math.Sqrt(x[parQ1])

	return Geometry{
		Period:              unit.Seconds(e.Period.Seconds() * (1 + x[parPeriod])),
		RadiusRatio:         k,
		ScaledSemimajorAxis: x[parSemimajor] * (1 + k),
		Impact:              x[parImpact] * (1 - k),
		U1:                  2 * root * x[parQ2],
		U2:                  root * (1 - 2*x[parQ2]),
	}
}

// FitGeometry fits a periodic transit's [Geometry] and midpoint to a
// detrended light curve, every transit at once. The light curve's Flux must
// read zero out of transit and a dip as its fractional depth, as
// [timeseries.Detrend] leaves it, and exposure is the time each measurement
// integrates.
//
// Each measurement at time t is modeled as c − δ·s(t − T0 − n·P), where s is
// the geometry's shape averaged over the exposure, as [Template.Shape] gives
// it, δ the geometry's depth at mid-transit, the flux its planet blocks over
// the star's whole flux, n the cycle whose midpoint is nearest t, and c a
// constant. The period P, the midpoint T0 of e's cycle 0, the radius ratio,
// the scaled semimajor axis, the impact parameter, the two limb-darkening
// coefficients and c are fitted by weighted least squares, weights
// 1/FluxSigma², with Levenberg and Marquardt's method. The limb darkening is
// fitted through Kipping's (2013) q1 and q2, so every trial is a geometry
// [NewTemplate] accepts.
//
// The fit starts from e: its period and midpoint, the radius ratio whose
// square is the flux deficit in e's box, and the semimajor axis that makes
// e's duration the time from first to fourth contact. A shallow transit
// constrains the impact parameter weakly, so the fit starts from three, at
// the centers of the thirds of its range, with the limb darkening at the
// center of its own, and keeps the best of the three.
//
// The result is a point estimate: FitGeometry reports no errors, and the
// midpoints [Template.Fit] measures with its geometry carry errors
// conditional on it. A transit that is grazing, eccentric, or diluted by
// other light in the photometry is fitted as the circular, non-grazing
// transit that matches it best; dilution makes the radius ratio too small.
//
// FitGeometry returns an error wrapping [ErrInvalidInput] for a light curve
// whose times, fluxes or errors are not finite, whose errors are not
// positive, or whose columns differ in length; an exposure that is not
// positive; an ephemeris without a finite midpoint and period and a positive
// duration under 0.23 of the period; a light curve whose flux in e's box is
// not below its flux outside it, or that has no measurement in one of the
// two; or a fit that converges from none of its starts, as one whose deficit
// is the star's whole flux does not.
func FitGeometry(lc timeseries.LightCurve, exposure unit.Duration, e timeseries.Ephemeris) (GeometryFit, error) {
	if err := boxfit.CheckEphemeris(e); err != nil {
		return GeometryFit{}, fmt.Errorf("%w: %w", ErrInvalidInput, err)
	}

	n := len(lc.TimeOffsets)
	if len(lc.Flux) != n || len(lc.FluxSigma) != n {
		return GeometryFit{}, fmt.Errorf("%w: light curve columns of different lengths", ErrInvalidInput)
	}

	width := exposure.Seconds()
	if !finite(width) || width <= 0 {
		return GeometryFit{}, fmt.Errorf("%w: exposure must be positive", ErrInvalidInput)
	}

	times := make([]float64, n)

	for i, t := range lc.TimeOffsets {
		times[i] = t.Seconds()
		if !finite(times[i]) || !finite(lc.Flux[i]) || !finite(lc.FluxSigma[i]) || lc.FluxSigma[i] <= 0 {
			return GeometryFit{}, fmt.Errorf("%w: light curve times, fluxes and positive errors must be finite", ErrInvalidInput)
		}
	}

	period, mid, duration := e.Period.Seconds(), e.Midpoint.Seconds(), e.Duration.Seconds()

	// The box's flux deficit, from the weighted mean flux in and out of it.
	var inSum, inWeight, outSum, outWeight float64

	for i, t := range times {
		w := 1 / (lc.FluxSigma[i] * lc.FluxSigma[i])
		if math.Abs(math.Remainder(t-mid, period)) < duration/2 {
			inSum, inWeight = inSum+w*lc.Flux[i], inWeight+w
		} else {
			outSum, outWeight = outSum+w*lc.Flux[i], outWeight+w
		}
	}

	// No measurement on one side leaves the deficit NaN, refused with the
	// rest. A deficit of the whole flux or more starts every fit at a radius
	// ratio of one, which NewTemplate refuses.
	level := outSum / outWeight

	deficit := level - inSum/inWeight
	if !(deficit > 0) {
		return GeometryFit{}, fmt.Errorf("%w: no flux deficit in the ephemeris's box against the flux outside it", ErrInvalidInput)
	}

	residuals := geometryResiduals(times, lc.Flux, lc.FluxSigma, width, e)

	lo := []float64{math.Inf(-1), math.Inf(-1), 0, 1, 0, 0, 0, math.Inf(-1)}
	hi := []float64{math.Inf(1), math.Inf(1), 1, math.Inf(1), 1, 1, 1, math.Inf(1)}

	k := math.Sqrt(deficit)
	chord := math.Sin(math.Pi * duration / period)

	starts := []float64{1. / 6, 1. / 2, 5. / 6}
	fits := make([]struct {
		x    []float64
		cost float64
		ok   bool
	}, len(starts))

	var wg sync.WaitGroup

	for i, beta := range starts {
		wg.Go(func() {
			// The circular orbit whose first and fourth contacts are e's
			// duration apart: Winn (2010) Eq. 14 solved for a, with
			// b = a·cos i.
			b := beta * (1 - k)
			a := math.Sqrt(b*b + ((1+k)*(1+k)-b*b)/(chord*chord))

			x0 := make([]float64, parameters)
			x0[parRadius], x0[parSemimajor], x0[parImpact] = k, a/(1+k), beta
			x0[parQ1], x0[parQ2], x0[parLevel] = .5, .5, level

			fits[i].x, fits[i].cost, fits[i].ok = minimize(residuals, x0, lo, hi)
		})
	}

	wg.Wait()

	// The best of the starts, the first of equals, so the result does not
	// depend on which start finishes first.
	best, bestCost := []float64(nil), math.Inf(1)

	for _, f := range fits {
		if f.ok && f.cost < bestCost {
			best, bestCost = f.x, f.cost
		}
	}

	if best == nil {
		return GeometryFit{}, fmt.Errorf("%w: the geometry fit converged from none of its starts", ErrInvalidInput)
	}

	return GeometryFit{
		Geometry:  geometryOf(best, e),
		Midpoint:  unit.Seconds(mid + best[parMidpoint]*duration),
		ChiSquare: bestCost,
		Samples:   n,
	}, nil
}

// geometryResiduals is the function FitGeometry's solver minimizes: the
// weighted residuals (model − flux)/σ at the solver's parameters, refusing
// a geometry NewTemplate refuses. It is safe for concurrent use, and keeps
// the templates it builds by shape, since the midpoint and level change
// none, holding at most a few dozen.
func geometryResiduals(times, flux, sigma []float64, width float64, e timeseries.Ephemeris) func([]float64) ([]float64, bool) {
	type shapeKey [parQ2 - parPeriod + 1]float64

	var (
		mu    sync.Mutex
		cache = map[shapeKey]*Template{}
	)

	widthDuration := unit.Seconds(width)
	mid0, duration := e.Midpoint.Seconds(), e.Duration.Seconds()

	template := func(x []float64, g Geometry) (*Template, bool) {
		var key shapeKey
		copy(key[:], x[parPeriod:parQ2+1])

		mu.Lock()
		m, ok := cache[key]
		mu.Unlock()

		if ok {
			return m, true
		}

		m, err := NewTemplate(g)
		if err != nil {
			return nil, false
		}

		mu.Lock()
		if len(cache) >= 64 {
			clear(cache)
		}

		cache[key] = m
		mu.Unlock()

		return m, true
	}

	return func(x []float64) ([]float64, bool) {
		g := geometryOf(x, e)

		m, ok := template(x, g)
		if !ok {
			return nil, false
		}

		period := g.Period.Seconds()
		mid := mid0 + x[parMidpoint]*duration
		out := make([]float64, len(times))

		for i, t := range times {
			offset := math.Remainder(t-mid, period)
			model := x[parLevel] - m.depth*m.Shape(unit.Seconds(offset), widthDuration)
			out[i] = (model - flux[i]) / sigma[i]
		}

		return out, true
	}
}
