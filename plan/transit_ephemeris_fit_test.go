package plan

import (
	"errors"
	"math"
	"math/rand/v2"
	"testing"

	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/unit"
)

// fitTruth is the ephemeris the fit tests measure transits of: a transit
// every 2.5 days lasting 3 hours, stating no uncertainty.
func fitTruth() TransitEphemeris {
	return TransitEphemeris{
		Epoch:    epoch.FromJD(2461000.5, epoch.TDB),
		Period:   unit.Days(2.5),
		Duration: unit.Hours(3),
	}
}

// measureAt returns truth's midpoints of the given cycles, each moved by its
// offset in seconds and given its sigma in seconds.
func measureAt(truth TransitEphemeris, cycles []int, offsets, sigmas []float64) []MeasuredTransit {
	out := make([]MeasuredTransit, len(cycles))
	for i, n := range cycles {
		mid := truth.Epoch.Add(unit.Seconds(float64(n)*truth.Period.Seconds() + offsets[i]))
		out[i] = MeasuredTransit{Cycle: n, Mid: mid, Sigma: unit.Seconds(sigmas[i])}
	}

	return out
}

// TestFitTransitEphemerisRecoversAnExactLine: midpoints lying exactly on an
// ephemeris give it back, whatever their sigmas, with no residual.
func TestFitTransitEphemerisRecoversAnExactLine(t *testing.T) {
	t.Parallel()

	truth := fitTruth()
	cycles := []int{-3, 0, 2, 7, 11}

	got, chi2, err := FitTransitEphemeris(measureAt(truth, cycles, make([]float64, 5), []float64{30, 90, 45, 20, 60}), truth.Duration)
	if err != nil {
		t.Fatal(err)
	}

	if off := got.Epoch.Sub(truth.Epoch).Seconds(); math.Abs(off) > 1e-6 {
		t.Errorf("epoch %.3g s from the truth", off)
	}

	if off := got.Period.Seconds() - truth.Period.Seconds(); math.Abs(off) > 1e-7 {
		t.Errorf("period %.3g s from the truth", off)
	}

	if got.Duration != truth.Duration {
		t.Errorf("duration %v, want the %v given", got.Duration, truth.Duration)
	}

	if chi2 > 1e-12 {
		t.Errorf("chi-square %.3g, want zero", chi2)
	}
}

// TestFitTransitEphemerisTwoMidpoints: two midpoints fix the line, with
// Var(P) = (σ1² + σ2²)/Δn², Var(T0) = σ1² for the first at cycle zero, and
// Cov(T0, P) = −σ1²/Δn, so ρ = −σ1/√(σ1² + σ2²): with σ1 = 30 s, σ2 = 40 s
// and Δn = 10, σ(P) = 5 s and ρ = −0.6.
func TestFitTransitEphemerisTwoMidpoints(t *testing.T) {
	t.Parallel()

	truth := fitTruth()

	got, chi2, err := FitTransitEphemeris(measureAt(truth, []int{0, 10}, []float64{20, -15}, []float64{30, 40}), truth.Duration)
	if err != nil {
		t.Fatal(err)
	}

	u := got.Uncertainty
	for _, c := range []struct {
		name      string
		got, want float64
	}{
		{"epoch offset (s)", got.Epoch.Sub(truth.Epoch).Seconds(), 20},
		{"period offset (s)", got.Period.Seconds() - truth.Period.Seconds(), -3.5},
		{"σ(epoch) (s)", u.Epoch.Seconds(), 30},
		{"σ(period) (s)", u.Period.Seconds(), 5},
		{"correlation", u.Correlation, -0.6},
		{"chi-square", chi2, 0},
	} {
		if math.Abs(c.got-c.want) > 1e-6 {
			t.Errorf("%s = %.9g, want %g", c.name, c.got, c.want)
		}
	}
}

// TestFitTransitEphemerisMatchesTheStraightLineClosedForm: the fit agrees with
// the uncentered closed form of a weighted straight-line fit (Press et al.,
// Numerical Recipes, §15.2): with S = Σ1/σ², Sx = Σx/σ², Sy = Σy/σ²,
// Sxx = Σx²/σ², Sxy = Σxy/σ² and Δ = S·Sxx − Sx², the intercept is
// (Sxx·Sy − Sx·Sxy)/Δ, the slope (S·Sxy − Sx·Sy)/Δ, their variances Sxx/Δ and
// S/Δ, and their correlation −Sx/√(S·Sxx).
func TestFitTransitEphemerisMatchesTheStraightLineClosedForm(t *testing.T) {
	t.Parallel()

	truth := fitTruth()
	cycles := []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}
	offsets := []float64{12, -35, 8, 41, -22, 5, -18, 30, -9, 3}
	sigmas := []float64{30, 45, 25, 60, 35, 40, 50, 30, 55, 20}
	measured := measureAt(truth, cycles, offsets, sigmas)

	got, chi2, err := FitTransitEphemeris(measured, truth.Duration)
	if err != nil {
		t.Fatal(err)
	}

	ref := measured[0].Mid

	var s, sx, sy, sxx, sxy float64

	for _, m := range measured {
		w := 1 / (m.Sigma.Seconds() * m.Sigma.Seconds())
		x, y := float64(m.Cycle), m.Mid.Sub(ref).Seconds()
		s += w
		sx += w * x
		sy += w * y
		sxx += w * x * x
		sxy += w * x * y
	}

	delta := s*sxx - sx*sx
	a, b := (sxx*sy-sx*sxy)/delta, (s*sxy-sx*sy)/delta

	var wantChi2 float64

	for _, m := range measured {
		r := (m.Mid.Sub(ref).Seconds() - a - b*float64(m.Cycle)) / m.Sigma.Seconds()
		wantChi2 += r * r
	}

	u := got.Uncertainty
	for _, c := range []struct {
		name           string
		got, want, tol float64
	}{
		{"intercept (s)", got.Epoch.Sub(ref).Seconds(), a, 1e-6},
		{"slope (s)", got.Period.Seconds(), b, 1e-6},
		{"σ(intercept) (s)", u.Epoch.Seconds(), math.Sqrt(sxx / delta), 1e-9},
		{"σ(slope) (s)", u.Period.Seconds(), math.Sqrt(s / delta), 1e-9},
		{"correlation", u.Correlation, -sx / math.Sqrt(s*sxx), 1e-12},
		{"chi-square", chi2, wantChi2, 1e-9},
	} {
		if math.Abs(c.got-c.want) > c.tol {
			t.Errorf("%s = %.12g, want %.12g", c.name, c.got, c.want)
		}
	}
}

// TestFitTransitEphemerisLeastUncertaintyAtTheWeightedMeanCycle: through
// Transits, the fitted ephemeris predicts each cycle's midpoint with
// Var(Tn) = 1/S + (n − n̄)²/Σw(n − n̄)², least at the weighted mean cycle n̄.
// Four midpoints of 60 s at cycles 2, 5, 7 and 10 put n̄ at 6, where the
// prediction is 30 s; a correlation of the wrong sign would put it at 127 s.
func TestFitTransitEphemerisLeastUncertaintyAtTheWeightedMeanCycle(t *testing.T) {
	t.Parallel()

	truth := fitTruth()

	got, _, err := FitTransitEphemeris(measureAt(truth, []int{2, 5, 7, 10}, []float64{25, -40, 10, 5}, []float64{60, 60, 60, 60}), truth.Duration)
	if err != nil {
		t.Fatal(err)
	}

	predicted, err := got.Transits(Window{
		Start: truth.Epoch.Add(unit.Days(2.5 * 1.5)),
		End:   truth.Epoch.Add(unit.Days(2.5 * 10.5)),
	}, TransitWindow{})
	if err != nil {
		t.Fatal(err)
	}

	if len(predicted) != 9 {
		t.Fatalf("%d transits predicted over cycles 2 to 10, want 9", len(predicted))
	}

	for _, p := range predicted {
		k := float64(p.Cycle) - 6
		want := math.Sqrt(3600.0/4 + k*k*3600/34)

		if math.Abs(p.Sigma.Seconds()-want) > 1e-6 {
			t.Errorf("cycle %d: σ %.9g s, want %.9g", p.Cycle, p.Sigma.Seconds(), want)
		}
	}
}

// TestFitTransitEphemerisNumberingMovesOnlyTheEpoch: numbering the same
// midpoints from a cycle far outside them changes Epoch, and drives the
// correlation toward −1, but predicts every measured transit the same.
func TestFitTransitEphemerisNumberingMovesOnlyTheEpoch(t *testing.T) {
	t.Parallel()

	truth := fitTruth()
	offsets := []float64{14, -21, 33, -8, 2}
	sigmas := []float64{40, 25, 55, 30, 45}
	near := measureAt(truth, []int{-2, -1, 0, 1, 2}, offsets, sigmas)

	far := make([]MeasuredTransit, len(near))
	for i, m := range near {
		far[i] = MeasuredTransit{Cycle: m.Cycle + 1000, Mid: m.Mid, Sigma: m.Sigma}
	}

	eNear, chiNear, err := FitTransitEphemeris(near, truth.Duration)
	if err != nil {
		t.Fatal(err)
	}

	eFar, chiFar, err := FitTransitEphemeris(far, truth.Duration)
	if err != nil {
		t.Fatal(err)
	}

	if rho := eFar.Uncertainty.Correlation; rho > -0.999 {
		t.Errorf("correlation %.6f numbered from 1000 cycles before, want near −1", rho)
	}

	if math.Abs(chiNear-chiFar) > 1e-9*chiNear {
		t.Errorf("chi-square %.12g and %.12g", chiNear, chiFar)
	}

	w := Window{Start: near[0].Mid.Add(unit.Hours(-6)), End: near[len(near)-1].Mid.Add(unit.Hours(6))}

	pNear, err := eNear.Transits(w, TransitWindow{})
	if err != nil {
		t.Fatal(err)
	}

	pFar, err := eFar.Transits(w, TransitWindow{})
	if err != nil {
		t.Fatal(err)
	}

	if len(pNear) != 5 || len(pFar) != 5 {
		t.Fatalf("%d and %d transits predicted, want 5 each", len(pNear), len(pFar))
	}

	for i := range pNear {
		if pFar[i].Cycle != pNear[i].Cycle+1000 {
			t.Errorf("cycles %d and %d", pNear[i].Cycle, pFar[i].Cycle)
		}

		if off := pFar[i].Mid.Sub(pNear[i].Mid).Seconds(); math.Abs(off) > 1e-5 {
			t.Errorf("cycle %d: midpoints %.3g s apart", pNear[i].Cycle, off)
		}

		if a, b := pNear[i].Sigma.Seconds(), pFar[i].Sigma.Seconds(); math.Abs(a-b) > 1e-6*a {
			t.Errorf("cycle %d: σ %.9g s and %.9g s", pNear[i].Cycle, a, b)
		}
	}
}

// TestFitTransitEphemerisUncertaintyFollowsTheNoise: over midpoints drawn with
// Gaussian errors of their stated sigmas, the fitted epoch and period miss the
// truth by their stated uncertainties, the pulls having zero mean and unit
// spread, and chi-square averages the len − 2 degrees of freedom. With 2000
// draws of ten midpoints the bounds are three or more standard errors wide:
// the mean pull's is 0.022, the pull spread's 0.016 and the mean
// chi-square's 0.089.
func TestFitTransitEphemerisUncertaintyFollowsTheNoise(t *testing.T) {
	t.Parallel()

	const draws = 2000

	truth := fitTruth()
	cycles := []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}
	sigmas := []float64{30, 45, 25, 60, 35, 40, 50, 30, 55, 20}
	rng := rand.New(rand.NewPCG(1275, 3))

	var pullEpoch, pullPeriod, chi2 [draws]float64
	for d := range draws {
		offsets := make([]float64, len(cycles))
		for i, s := range sigmas {
			offsets[i] = s * rng.NormFloat64()
		}

		got, c, err := FitTransitEphemeris(measureAt(truth, cycles, offsets, sigmas), truth.Duration)
		if err != nil {
			t.Fatal(err)
		}

		u := got.Uncertainty
		pullEpoch[d] = got.Epoch.Sub(truth.Epoch).Seconds() / u.Epoch.Seconds()
		pullPeriod[d] = (got.Period.Seconds() - truth.Period.Seconds()) / u.Period.Seconds()
		chi2[d] = c
	}

	meanAndSpread := func(x []float64) (mean, spread float64) {
		for _, v := range x {
			mean += v
		}

		mean /= float64(len(x))
		for _, v := range x {
			spread += (v - mean) * (v - mean)
		}

		return mean, math.Sqrt(spread / float64(len(x)-1))
	}

	for _, p := range []struct {
		name  string
		pulls []float64
	}{{"epoch", pullEpoch[:]}, {"period", pullPeriod[:]}} {
		mean, spread := meanAndSpread(p.pulls)
		t.Logf("%s pulls: mean %.4f, spread %.4f", p.name, mean, spread)

		if math.Abs(mean) > 0.08 || math.Abs(spread-1) > 0.05 {
			t.Errorf("%s pulls: mean %.4f, spread %.4f; want 0 and 1", p.name, mean, spread)
		}
	}

	mean, _ := meanAndSpread(chi2[:])
	t.Logf("mean chi-square %.4f over %d draws", mean, draws)

	if math.Abs(mean-8) > 0.3 {
		t.Errorf("mean chi-square %.4f, want 8", mean)
	}
}

// TestFitTransitEphemerisRefusesWhatCannotBeFitted: midpoints no line can be
// fitted to are ErrInvalidMeasuredTransits, and a line that is no ephemeris
// is ErrInvalidEphemeris.
func TestFitTransitEphemerisRefusesWhatCannotBeFitted(t *testing.T) {
	t.Parallel()

	truth := fitTruth()
	valid := func() []MeasuredTransit {
		return measureAt(truth, []int{0, 1, 2}, []float64{0, 0, 0}, []float64{30, 30, 30})
	}

	for _, c := range []struct {
		name     string
		transits func() []MeasuredTransit
		duration unit.Duration
		want     error
	}{
		{"none", func() []MeasuredTransit { return nil }, truth.Duration, ErrInvalidMeasuredTransits},
		{"one", func() []MeasuredTransit { return valid()[:1] }, truth.Duration, ErrInvalidMeasuredTransits},
		{"one cycle twice", func() []MeasuredTransit {
			m := valid()[:2]
			m[1].Cycle = m[0].Cycle

			return m
		}, truth.Duration, ErrInvalidMeasuredTransits},
		{"a UTC midpoint", func() []MeasuredTransit {
			m := valid()
			m[1].Mid = epoch.FromJD(m[1].Mid.JD(), epoch.UTC)

			return m
		}, truth.Duration, ErrInvalidMeasuredTransits},
		{"a NaN midpoint", func() []MeasuredTransit {
			m := valid()
			m[2].Mid = epoch.FromJD(math.NaN(), epoch.TDB)

			return m
		}, truth.Duration, ErrInvalidMeasuredTransits},
		{"a zero sigma", func() []MeasuredTransit {
			m := valid()
			m[0].Sigma = 0

			return m
		}, truth.Duration, ErrInvalidMeasuredTransits},
		{"a negative sigma", func() []MeasuredTransit {
			m := valid()
			m[1].Sigma = unit.Seconds(-30)

			return m
		}, truth.Duration, ErrInvalidMeasuredTransits},
		{"an infinite sigma", func() []MeasuredTransit {
			m := valid()
			m[2].Sigma = unit.Seconds(math.Inf(1))

			return m
		}, truth.Duration, ErrInvalidMeasuredTransits},
		{"a NaN sigma", func() []MeasuredTransit {
			m := valid()
			m[2].Sigma = unit.Seconds(math.NaN())

			return m
		}, truth.Duration, ErrInvalidMeasuredTransits},
		{"cycles numbered backward", func() []MeasuredTransit {
			m := valid()
			for i := range m {
				m[i].Cycle = -m[i].Cycle
			}

			return m
		}, truth.Duration, ErrInvalidEphemeris},
		{"no duration", valid, 0, ErrInvalidEphemeris},
		{"a duration of a period", valid, truth.Period, ErrInvalidEphemeris},
	} {
		if _, _, err := FitTransitEphemeris(c.transits(), c.duration); !errors.Is(err, c.want) {
			t.Errorf("%s: error %v, want %v", c.name, err, c.want)
		}
	}
}
