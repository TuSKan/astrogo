package transit

import (
	"errors"
	"math"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/TuSKan/astrogo/timeseries"
	"github.com/TuSKan/astrogo/unit"
)

// chordLightCurve samples a periodic transit of g every cadence seconds over
// span seconds, its cycle-0 midpoint at mid, from the chord reference alone,
// on a flux that reads level out of transit:
// the flux the planet blocks over the star's whole flux, which the reference
// integrates as the flux a planet of the star's own radius, centered on it,
// blocks. Each sample stands for a one-second exposure, over which the shape
// barely changes, so the instantaneous shape is its average. The planet
// blocks light only on the near half of its orbit: separation alone cannot
// tell it from the far half, where the planet is behind the star.
func chordLightCurve(g Geometry, mid, level, cadence, span, sigma float64) timeseries.LightCurve {
	total := chordBlocked(0, 1, g.U1, g.U2)
	period := g.Period.Seconds()

	var lc timeseries.LightCurve

	for t := 0.; t < span; t += cadence {
		flux := level
		if offset := math.Remainder(t-mid, period); math.Abs(offset) < period/4 {
			flux -= chordBlocked(separation(g, offset), g.RadiusRatio, g.U1, g.U2) / total
		}

		lc.TimeOffsets = append(lc.TimeOffsets, unit.Seconds(t))
		lc.Flux = append(lc.Flux, flux)
		lc.FluxSigma = append(lc.FluxSigma, sigma)
	}

	return lc
}

// parametersOf is the point of FitGeometry's solver that stands for g with
// its cycle-0 midpoint at mid on a flux reading level out of transit, scaled
// by e.
func parametersOf(g Geometry, mid, level float64, e timeseries.Ephemeris) []float64 {
	x := make([]float64, parameters)
	x[parMidpoint] = (mid - e.Midpoint.Seconds()) / e.Duration.Seconds()
	x[parPeriod] = g.Period.Seconds()/e.Period.Seconds() - 1
	x[parRadius] = g.RadiusRatio
	x[parSemimajor] = g.ScaledSemimajorAxis / (1 + g.RadiusRatio)
	x[parImpact] = g.Impact / (1 - g.RadiusRatio)
	x[parQ1] = (g.U1 + g.U2) * (g.U1 + g.U2)
	x[parQ2] = g.U1 / (2 * (g.U1 + g.U2))
	x[parLevel] = level

	return x
}

func TestGeometryOfInvertsParametersOf(t *testing.T) {
	t.Parallel()

	e := timeseries.Ephemeris{Period: unit.Days(3), Midpoint: unit.Days(10), Duration: unit.Hours(3)}

	for _, c := range modelCases() {
		if c.g.U1+c.g.U2 == 0 {
			continue // q2 is undefined for a uniform disk
		}

		got := geometryOf(parametersOf(c.g, e.Midpoint.Seconds(), 0, e), e)

		for _, d := range []struct {
			name      string
			got, want float64
		}{
			{"period", got.Period.Seconds(), c.g.Period.Seconds()},
			{"radius ratio", got.RadiusRatio, c.g.RadiusRatio},
			{"semimajor axis", got.ScaledSemimajorAxis, c.g.ScaledSemimajorAxis},
			{"impact", got.Impact, c.g.Impact},
			{"u1", got.U1, c.g.U1},
			{"u2", got.U2, c.g.U2},
		} {
			if math.Abs(d.got-d.want) > 1e-12*max(1, math.Abs(d.want)) {
				t.Errorf("%s: %s %v, want %v", c.name, d.name, d.got, d.want)
			}
		}
	}
}

func TestFitGeometryRecoversAChordIntegratedTransit(t *testing.T) {
	t.Parallel()

	// WASP-4 b's geometry, sampled every four minutes over ten days on a
	// flux reading 3e-4 out of transit, as a detrending can leave it, from a
	// box search's ephemeris: the period 2e-5 of itself long, the midpoint
	// five minutes late, and a two-hour box for a 2.17-hour transit.
	const mid, level = 2 * 86400., 3e-4

	g := modelCases()[0].g
	lc := chordLightCurve(g, mid, level, 240, 10*86400, 1e-4)
	e := timeseries.Ephemeris{Period: unit.Seconds(g.Period.Seconds() * (1 + 2e-5)), Midpoint: unit.Seconds(mid + 300), Duration: unit.Hours(2)}

	fit, err := FitGeometry(lc, unit.Seconds(1), e)
	if err != nil {
		t.Fatalf("FitGeometry: %v", err)
	}

	// The reference shares no code with the template, and the two agree
	// to 1e-8 of the flux here: the truth's χ² is 4e-7. Measured, the fit
	// lands within 5e-6 of every parameter of the truth, at a lower χ²;
	// the bounds leave room for another platform's rounding to take the
	// solver along another path to the same minimum.
	truth, ok := geometryResiduals(secondsOf(lc.TimeOffsets), lc.Flux, lc.FluxSigma, 1, e)(parametersOf(g, mid, level, e))
	if !ok {
		t.Fatal("the truth's residuals")
	}

	if c := sumOfSquares(truth); fit.ChiSquare > c {
		t.Errorf("χ² %g, more than the truth's %g", fit.ChiSquare, c)
	}

	got := fit.Geometry
	for _, d := range []struct {
		name           string
		got, want, tol float64
	}{
		{"period (s)", got.Period.Seconds(), g.Period.Seconds(), 1e-4},
		{"midpoint (s)", fit.Midpoint.Seconds(), mid, 1e-4},
		{"radius ratio", got.RadiusRatio, g.RadiusRatio, 1e-6},
		{"semimajor axis", got.ScaledSemimajorAxis, g.ScaledSemimajorAxis, 1e-4},
		{"impact", got.Impact, g.Impact, 1e-4},
		{"u1", got.U1, g.U1, 1e-4},
		{"u2", got.U2, g.U2, 1e-4},
	} {
		if math.Abs(d.got-d.want) > d.tol {
			t.Errorf("%s %.9g, want %.9g within %g", d.name, d.got, d.want, d.tol)
		}
	}

	if fit.Samples != len(lc.Flux) {
		t.Errorf("fitted %d samples, want %d", fit.Samples, len(lc.Flux))
	}
}

func sumOfSquares(r []float64) float64 {
	var c float64
	for _, v := range r {
		c += v * v
	}

	return c
}

func TestFitGeometryWithNoise(t *testing.T) {
	t.Parallel()

	// A hot Jupiter's transit, made up, at Kepler's long cadence over 120
	// days with white noise of 1e-4, from a box search's ephemeris.
	truth := Geometry{Period: unit.Days(3.2347), RadiusRatio: .095, ScaledSemimajorAxis: 7.5, Impact: .2, U1: .4, U2: .25}

	m, err := NewTemplate(truth)
	if err != nil {
		t.Fatal(err)
	}

	const cadence, sigma, mid, span = 1765.5, 1e-4, 30 * 86400., 120 * 86400.

	rng := rand.New(rand.NewPCG(3, 4))

	var lc timeseries.LightCurve

	for i := 0; float64(i)*cadence < span; i++ {
		tt := float64(i) * cadence
		offset := math.Remainder(tt-mid, truth.Period.Seconds())
		lc.TimeOffsets = append(lc.TimeOffsets, unit.Seconds(tt))
		lc.Flux = append(lc.Flux, -m.depth*m.Shape(unit.Seconds(offset), unit.Seconds(cadence))+sigma*rng.NormFloat64())
		lc.FluxSigma = append(lc.FluxSigma, sigma)
	}

	e := timeseries.Ephemeris{Period: unit.Days(3.2347 + 1e-5), Midpoint: unit.Seconds(mid + 180), Duration: unit.Hours(3)}

	fit, err := FitGeometry(lc, unit.Seconds(cadence), e)
	if err != nil {
		t.Fatalf("FitGeometry: %v", err)
	}

	r, ok := geometryResiduals(secondsOf(lc.TimeOffsets), lc.Flux, lc.FluxSigma, cadence, e)(parametersOf(truth, mid, 0, e))
	if !ok {
		t.Fatal("the truth's residuals")
	}

	// The minimum lies at or below the truth's χ², and within four of its
	// standard deviations, √(2n), of the n measurements.
	n := float64(len(lc.Flux))
	if c := sumOfSquares(r); fit.ChiSquare > c || math.Abs(fit.ChiSquare-n) > 4*math.Sqrt(2*n) {
		t.Errorf("χ² %.2f for %.0f measurements, against the truth's %.2f", fit.ChiSquare, n, c)
	}

	// The noise moves the impact parameter, the semimajor axis and the limb
	// darkening along the directions the data constrain least, often to no
	// impact at all, but barely moves the duration, the depth and the
	// midpoint. Measured over twenty draws of the noise, their errors' RMS
	// is 31 s of the 3.56 hours, 1.6e-5 of the 0.0108 and 3.5 s, and every
	// fit's χ² is below the truth's; the bounds are four of those RMS.
	fm, err := NewTemplate(fit.Geometry)
	if err != nil {
		t.Fatalf("the fitted geometry's template: %v", err)
	}

	if d := fm.Duration().Seconds() - m.Duration().Seconds(); math.Abs(d) > 125 {
		t.Errorf("first to fourth contact %+.1f s from the truth's", d)
	}

	if d := fm.depth - m.depth; math.Abs(d) > 6.5e-5 {
		t.Errorf("depth %+.2e from the truth's %.5f", d, m.depth)
	}

	if d := fit.Midpoint.Seconds() - mid; math.Abs(d) > 14 {
		t.Errorf("midpoint %+.1f s from the truth's", d)
	}

	again, err := FitGeometry(lc, unit.Seconds(cadence), e)
	if err != nil || again != fit {
		t.Errorf("a second fit gave %+v, %v; want the first's %+v", again, err, fit)
	}
}

func secondsOf(ds []unit.Duration) []float64 {
	out := make([]float64, len(ds))
	for i, d := range ds {
		out[i] = d.Seconds()
	}

	return out
}

func TestFitGeometryRejectsInvalidInput(t *testing.T) {
	t.Parallel()

	g := modelCases()[0].g
	good := chordLightCurve(g, 86400, 0, 600, 4*86400, 1e-4)
	e := timeseries.Ephemeris{Period: g.Period, Midpoint: unit.Days(1), Duration: unit.Hours(2)}

	edit := func(f func(lc *timeseries.LightCurve)) timeseries.LightCurve {
		lc := timeseries.LightCurve{
			TimeOffsets: append([]unit.Duration(nil), good.TimeOffsets...),
			Flux:        append([]float64(nil), good.Flux...),
			FluxSigma:   append([]float64(nil), good.FluxSigma...),
		}
		f(&lc)

		return lc
	}

	cases := []struct {
		name     string
		lc       timeseries.LightCurve
		exposure unit.Duration
		e        timeseries.Ephemeris
		deficit  bool // refused for its box, before any fit
	}{
		{"columns of different lengths", edit(func(lc *timeseries.LightCurve) { lc.Flux = lc.Flux[1:] }), unit.Seconds(600), e, false},
		{"a time that is not finite", edit(func(lc *timeseries.LightCurve) { lc.TimeOffsets[3] = unit.Seconds(math.NaN()) }), unit.Seconds(600), e, false},
		{"a flux that is not finite", edit(func(lc *timeseries.LightCurve) { lc.Flux[3] = math.Inf(1) }), unit.Seconds(600), e, false},
		{"a zero error", edit(func(lc *timeseries.LightCurve) { lc.FluxSigma[3] = 0 }), unit.Seconds(600), e, false},
		{"no exposure", good, 0, e, false},
		{"a box of a quarter of the period", good, unit.Seconds(600), timeseries.Ephemeris{Period: g.Period, Midpoint: e.Midpoint, Duration: g.Period / 4}, false},
		{"no midpoint", good, unit.Seconds(600), timeseries.Ephemeris{Period: g.Period, Midpoint: unit.Seconds(math.NaN()), Duration: e.Duration}, false},
		{"no deficit", edit(func(lc *timeseries.LightCurve) { clear(lc.Flux) }), unit.Seconds(600), e, true},
		{"nothing in the box", edit(func(lc *timeseries.LightCurve) {
			lc.TimeOffsets, lc.Flux, lc.FluxSigma = lc.TimeOffsets[:20], lc.Flux[:20], lc.FluxSigma[:20]
		}), unit.Seconds(600), timeseries.Ephemeris{Period: g.Period, Midpoint: unit.Seconds(20 * 600), Duration: unit.Seconds(600)}, true},
		// Refused by every start of the fit instead.
		{"a deficit of the whole flux", edit(func(lc *timeseries.LightCurve) {
			for i := range lc.Flux {
				if lc.Flux[i] < 0 {
					lc.Flux[i] = -2
				}
			}
		}), unit.Seconds(600), e, false},
	}

	for _, c := range cases {
		_, err := FitGeometry(c.lc, c.exposure, c.e)
		if !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: %v, want %v", c.name, err, ErrInvalidInput)
		} else if c.deficit && !strings.Contains(err.Error(), "deficit") {
			t.Errorf("%s: %v, want the box's deficit refused", c.name, err)
		}
	}
}
