package bls_test

import (
	"encoding/json"
	"math"
	"os"
	"testing"

	"github.com/TuSKan/astrogo/timeseries/bls"
	"github.com/TuSKan/astrogo/unit"
)

func days(values ...float64) []unit.Duration {
	out := make([]unit.Duration, len(values))
	for i, value := range values {
		out[i] = unit.Days(value)
	}

	return out
}

func TestAstropyReference(t *testing.T) {
	var ref struct {
		Astropy, Method, Objective string
		Oversample                 int
		Rows                       [][5]float64
		Period, Durations          []float64
		Expected                   []struct {
			Period, Duration, Depth, Power float64
			Mid                            float64 `json:"transit_time"`
			Sigma                          float64 `json:"depth_err"`
		}
	}

	body, err := os.ReadFile("testdata/bls_reference.json")
	if err != nil {
		t.Fatal(err)
	}

	if err := json.Unmarshal(body, &ref); err != nil {
		t.Fatal(err)
	}

	if ref.Astropy != "8.0.3" || ref.Method != "fast" || ref.Objective != "likelihood" || ref.Oversample != 10 || len(ref.Expected) != 4 {
		t.Fatal("unexpected reference configuration")
	}

	var c bls.LightCurve

	for _, r := range ref.Rows {
		if r[4] != 0 {
			continue
		}

		c.TimeOffsets = append(c.TimeOffsets, unit.Days(r[1]))
		c.Flux = append(c.Flux, r[2])
		c.FluxSigma = append(c.FluxSigma, r[3])
	}

	if len(c.Flux) != 284 {
		t.Fatal("incorrect accepted sample count")
	}

	results, err := bls.Search(c, bls.Grid{Periods: days(ref.Period...), Durations: days(ref.Durations...)})
	if err != nil {
		t.Fatal(err)
	}

	best := 0

	for i, want := range ref.Expected {
		got := results[i]
		if got.Power > results[best].Power {
			best = i
		}

		if !got.Valid || got.Period != unit.Days(want.Period) || got.Duration != unit.Days(want.Duration) {
			t.Errorf("trial %d: got %+v, want period %g and duration %g days", i, got, want.Period, want.Duration)
		}

		for _, v := range []struct {
			name                  string
			actual, expected, abs float64
		}{
			{"power", got.Power, want.Power, 1e-8}, {"depth", got.Depth, want.Depth, 1e-9}, {"depth error", got.DepthSigma, want.Sigma, 1e-9},
		} {
			tol := v.abs + 1e-6*math.Abs(v.expected)
			if !(math.Abs(v.actual-v.expected) <= tol) {
				t.Errorf("trial %d %s: got %.12g want %.12g tolerance %g", i, v.name, v.actual, v.expected, tol)
			}
		}

		if delta := math.Abs(math.Remainder(got.MidpointOffset.Days()-want.Mid, want.Period)); !(delta <= 0.125/10+1e-14) {
			t.Errorf("trial %d midpoint: got %g want %g, residual %g days exceeds one bin", i, got.MidpointOffset.Days(), want.Mid, delta)
		}
	}

	if best != 1 {
		t.Errorf("stronger two-day harmonic: winning trial %d, want 1", best)
	}
}

// Check the two wrapped halves and both means directly, including a baseline
// whose weight would vanish if computed by subtracting two cumulative sums.
func TestWrappedTransit(t *testing.T) {
	for _, sigma := range []float64{1, 1e10} {
		curve := bls.LightCurve{TimeOffsets: days(0, .04, .5, .96, 1), Flux: []float64{7, 7, 10, 7, 7}, FluxSigma: []float64{1, 1, sigma, 1, 1}}

		trials, err := bls.Search(curve, bls.Grid{Periods: days(1), Durations: days(.125)})
		if err != nil {
			t.Fatal(err)
		}

		got := trials[0]
		if !got.Valid || got.Depth != 3 || math.Abs(got.Power-18) > 1e-12 || math.Abs(got.DepthSigma-math.Hypot(.5, sigma)) > 1e-12*sigma || math.Abs(math.Remainder(got.MidpointOffset.Days(), 1)) > .03 {
			t.Errorf("wrapped trial, baseline sigma %g: %+v", sigma, got)
		}
	}
}

func TestOrderingAndUnsupportedTrials(t *testing.T) {
	c := bls.LightCurve{TimeOffsets: days(-1, -.5, 0), Flux: []float64{0, 1, 0}, FluxSigma: []float64{1, 1, 1}}
	g := bls.Grid{Periods: days(.5, 1, .5), Durations: days(.2, .1)}

	trials, err := bls.Search(c, g)
	if err != nil {
		t.Fatal(err)
	}

	if len(trials) != 3 || trials[0] != (bls.Trial{Period: g.Periods[0]}) || trials[2] != trials[0] {
		t.Fatalf("unsupported trial or input order lost: %+v", trials)
	}

	if got := trials[1]; !got.Valid || got.Duration != unit.Days(.1) || got.MidpointOffset != 0 {
		t.Errorf("exact tie: %+v", got)
	}

	c.Flux = []float64{3, 3, 3}

	trials, err = bls.Search(c, g)
	if err != nil || trials[1].Valid {
		t.Errorf("flat curve: %+v, %v", trials, err)
	}
}

func TestInvalidInputs(t *testing.T) {
	tests := map[string]func(*bls.LightCurve, *bls.Grid){
		"length":           func(c *bls.LightCurve, _ *bls.Grid) { c.Flux = nil },
		"uncertainty":      func(c *bls.LightCurve, _ *bls.Grid) { c.FluxSigma[0] = 0 },
		"time":             func(c *bls.LightCurve, _ *bls.Grid) { c.TimeOffsets[0] = unit.Days(math.NaN()) },
		"flux":             func(c *bls.LightCurve, _ *bls.Grid) { c.Flux[0] = math.Inf(1) },
		"empty grid":       func(_ *bls.LightCurve, g *bls.Grid) { g.Periods = nil },
		"long duration":    func(_ *bls.LightCurve, g *bls.Grid) { g.Durations = days(1) },
		"nonpositive grid": func(_ *bls.LightCurve, g *bls.Grid) { g.Periods = days(-1) },
		"precision":        func(_ *bls.LightCurve, g *bls.Grid) { g.Durations = days(1e-25) },
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			c := bls.LightCurve{TimeOffsets: days(0, .5), Flux: []float64{1, 0}, FluxSigma: []float64{1, 1}}
			g := bls.Grid{Periods: days(1), Durations: days(.1)}
			change(&c, &g)

			if trials, err := bls.Search(c, g); err == nil || trials != nil {
				t.Fatalf("got trials %v, error %v", trials, err)
			}
		})
	}
}

// Compare the optimized circular search to explicit sample-by-sample fits.
// The period is deliberately a nonintegral number of phase bins.
func TestDirectSearch(t *testing.T) {
	const (
		period = 1.077
		step   = .0125
	)

	curve := bls.LightCurve{}

	for i := range 37 {
		time := float64((i*31)%97)/17.0 - .25
		curve.TimeOffsets = append(curve.TimeOffsets, unit.Days(time))
		curve.Flux = append(curve.Flux, 1+.01*math.Sin(float64(i)))
		curve.FluxSigma = append(curve.FluxSigma, .005*float64(i%4+1))
	}

	got, err := bls.Search(curve, bls.Grid{Periods: days(period), Durations: days(.125, .25)})
	if err != nil {
		t.Fatal(err)
	}

	best := 0.0

	for _, width := range []float64{.125, .25} {
		for k := 0; float64(k)*step < period; k++ {
			var wi, wo, yi, yo float64

			for j, tj := range curve.TimeOffsets {
				phase := math.Mod(tj.Days()+.25, period) - float64(k)*step
				if phase < 0 {
					phase += period
				}

				w := 1 / (curve.FluxSigma[j] * curve.FluxSigma[j])
				if phase < width {
					wi += w
					yi += w * curve.Flux[j]
				} else {
					wo += w
					yo += w * curve.Flux[j]
				}
			}

			if wi > 0 && wo > 0 {
				depth := yo/wo - yi/wi
				if depth > 0 {
					best = max(best, 0.5*wi*depth*depth)
				}
			}
		}
	}

	if !got[0].Valid || math.Abs(got[0].Power-best) > 1e-10 {
		t.Fatalf("optimized power %g, direct %g", got[0].Power, best)
	}
}

func BenchmarkSearch(b *testing.B) {
	c := bls.LightCurve{}
	for i := range 2048 {
		c.TimeOffsets = append(c.TimeOffsets, unit.Minutes(20*float64(i)))
		c.Flux = append(c.Flux, 1+.01*math.Sin(float64(i)))
		c.FluxSigma = append(c.FluxSigma, .002)
	}

	g := bls.Grid{Durations: days(.0625, .125, .25)}
	for i := range 64 {
		g.Periods = append(g.Periods, unit.Days(1+.125*float64(i)))
	}

	b.ReportAllocs()

	for b.Loop() {
		if _, err := bls.Search(c, g); err != nil {
			b.Fatal(err)
		}
	}
}
