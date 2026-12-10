package bls_test

import (
	"encoding/json"
	"errors"
	"math"
	"math/rand/v2"
	"os"
	"testing"

	"github.com/TuSKan/astrogo/timeseries"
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

// testdata/bls_reference.json is Astropy 8.0.3's BoxLeastSquares on a
// synthetic light curve: method "fast", objective "likelihood", oversample 10,
// so its phase grid is a tenth of the shortest duration, as Search's is. The
// file records the inputs row by row and Astropy's best box at each of four
// periods. Depth, its error and power must agree to rounding; the midpoint to
// one bin of the shared grid, since the two place their grids from different
// origins. TestSearchMatchesExhaustiveBoxes holds every field to a direct
// evaluation of Search's own documented conventions.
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

	var c timeseries.LightCurve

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

		if delta := math.Abs(math.Remainder(got.Midpoint.Days()-want.Mid, want.Period)); !(delta <= 0.125/10+1e-14) {
			t.Errorf("trial %d midpoint: got %g want %g, residual %g days exceeds one bin", i, got.Midpoint.Days(), want.Mid, delta)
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
		curve := timeseries.LightCurve{TimeOffsets: days(0, .04, .5, .96, 1), Flux: []float64{7, 7, 10, 7, 7}, FluxSigma: []float64{1, 1, sigma, 1, 1}}

		trials, err := bls.Search(curve, bls.Grid{Periods: days(1), Durations: days(.125)})
		if err != nil {
			t.Fatal(err)
		}

		got := trials[0]
		if !got.Valid || got.Depth != 3 || math.Abs(got.Power-18) > 1e-12 || math.Abs(got.DepthSigma-math.Hypot(.5, sigma)) > 1e-12*sigma || math.Abs(math.Remainder(got.Midpoint.Days(), 1)) > .03 {
			t.Errorf("wrapped trial, baseline sigma %g: %+v", sigma, got)
		}
	}
}

// Two edges of the grid: a duration that rounds to the whole period is not a
// box at that period, and an earliest sample a hair before the origin, which
// float64 folds onto the period itself, still yields midpoints in
// [0, Period).
func TestGridEdges(t *testing.T) {
	c := timeseries.LightCurve{TimeOffsets: days(-1e-17, .25, .5, .75), Flux: []float64{1, 0, 1, 1}, FluxSigma: []float64{1, 1, 1, 1}}

	// A bin is a tenth of the shortest duration, 0.01 d, so 0.996 d rounds
	// to 100 bins: the whole period.
	trials, err := bls.Search(c, bls.Grid{Periods: days(1), Durations: days(.1, .996)})
	if err != nil {
		t.Fatal(err)
	}

	got := trials[0]
	if !got.Valid || got.Duration != unit.Days(.1) || got.Depth != 1 {
		t.Errorf("got %+v, want the 0.1 d box on the second sample, depth 1", got)
	}

	if got.Midpoint < 0 || got.Midpoint >= got.Period || math.Abs(got.Midpoint.Days()-.25) > .05 {
		t.Errorf("midpoint %v, want within half a box of 0.25 d and inside [0, %v)", got.Midpoint, got.Period)
	}
}

func TestOrderingAndUnsupportedTrials(t *testing.T) {
	c := timeseries.LightCurve{TimeOffsets: days(-1, -.5, 0), Flux: []float64{0, 1, 0}, FluxSigma: []float64{1, 1, 1}}
	g := bls.Grid{Periods: days(.5, 1, .5), Durations: days(.2, .1)}

	trials, err := bls.Search(c, g)
	if err != nil {
		t.Fatal(err)
	}

	if len(trials) != 3 || trials[0] != (bls.Trial{Period: g.Periods[0]}) || trials[2] != trials[0] {
		t.Fatalf("unsupported trial or input order lost: %+v", trials)
	}

	if got := trials[1]; !got.Valid || got.Duration != unit.Days(.1) || got.Midpoint != 0 {
		t.Errorf("exact tie: %+v", got)
	}

	c.Flux = []float64{3, 3, 3}

	trials, err = bls.Search(c, g)
	if err != nil || trials[1].Valid {
		t.Errorf("flat curve: %+v, %v", trials, err)
	}
}

func TestInvalidInputs(t *testing.T) {
	tests := map[string]struct {
		change func(*timeseries.LightCurve, *bls.Grid)
		want   error
	}{
		"length": {func(c *timeseries.LightCurve, _ *bls.Grid) { c.Flux = nil }, bls.ErrInvalidInput},
		"one sample": {func(c *timeseries.LightCurve, _ *bls.Grid) {
			c.TimeOffsets, c.Flux, c.FluxSigma = c.TimeOffsets[:1], c.Flux[:1], c.FluxSigma[:1]
		}, bls.ErrInvalidInput},
		"uncertainty":      {func(c *timeseries.LightCurve, _ *bls.Grid) { c.FluxSigma[0] = 0 }, bls.ErrInvalidInput},
		"time":             {func(c *timeseries.LightCurve, _ *bls.Grid) { c.TimeOffsets[0] = unit.Days(math.NaN()) }, bls.ErrInvalidInput},
		"flux":             {func(c *timeseries.LightCurve, _ *bls.Grid) { c.Flux[0] = math.Inf(1) }, bls.ErrInvalidInput},
		"empty grid":       {func(_ *timeseries.LightCurve, g *bls.Grid) { g.Periods = nil }, bls.ErrInvalidInput},
		"long duration":    {func(_ *timeseries.LightCurve, g *bls.Grid) { g.Durations = days(1) }, bls.ErrInvalidInput},
		"nonpositive grid": {func(_ *timeseries.LightCurve, g *bls.Grid) { g.Periods = days(-1) }, bls.ErrInvalidInput},
		"precision":        {func(_ *timeseries.LightCurve, g *bls.Grid) { g.Durations = days(1e-25) }, bls.ErrNumericRange},
		// 1/σ² overflows, or underflows to a weight of zero.
		"infinite weight": {func(c *timeseries.LightCurve, _ *bls.Grid) { c.FluxSigma[1] = 1e-200 }, bls.ErrNumericRange},
		"zero weight":     {func(c *timeseries.LightCurve, _ *bls.Grid) { c.FluxSigma[1] = 1e200 }, bls.ErrNumericRange},
		"weighted flux":   {func(c *timeseries.LightCurve, _ *bls.Grid) { c.Flux[1], c.FluxSigma[1] = 1e300, 1e-10 }, bls.ErrNumericRange},
		// A depth whose square overflows the power.
		"power": {func(c *timeseries.LightCurve, _ *bls.Grid) { c.Flux[0] = 1e160 }, bls.ErrNumericRange},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			c := timeseries.LightCurve{TimeOffsets: days(0, .5), Flux: []float64{1, 0}, FluxSigma: []float64{1, 1}}
			g := bls.Grid{Periods: days(1), Durations: days(.1)}
			test.change(&c, &g)

			if trials, err := bls.Search(c, g); !errors.Is(err, test.want) || trials != nil {
				t.Fatalf("got trials %v, error %v; want %v", trials, err, test.want)
			}
		})
	}
}

// exhaustive evaluates every box Search documents, one sample at a time: a
// phase grid of a tenth the shortest duration anchored at the earliest
// sample, each duration rounded to whole bins, windows wrapping across phase
// zero, and ties broken toward the shorter width and then the earlier
// midpoint. It shares no code with Search, whose sweep skips the boxes that
// add or drop no sample and sums with a segment tree.
func exhaustive(c timeseries.LightCurve, g bls.Grid) []bls.Trial {
	origin := math.Inf(1)
	for _, t := range c.TimeOffsets {
		origin = min(origin, t.Days())
	}

	step := math.Inf(1)
	for _, d := range g.Durations {
		step = min(step, d.Days()/10)
	}

	trials := make([]bls.Trial, len(g.Periods))

	for i, period := range g.Periods {
		p := period.Days()
		best := bls.Trial{Period: period}

		for _, d := range g.Durations {
			width := int64(math.Round(d.Days() / step))

			duration := float64(width) * step
			if duration >= p {
				continue
			}

			wrap := func(x float64) float64 {
				x = math.Mod(x, p)
				if x < 0 {
					x += p
				}

				return x
			}
			mid0 := wrap(wrap(origin) + duration/2)

			for k := range int64(math.Ceil(p / step)) {
				var wIn, yIn, wOut, yOut float64

				for j, t := range c.TimeOffsets {
					phase := math.Mod(t.Days()-origin, p)
					first, second := int64(math.Floor(phase/step)), int64(math.Floor((phase+p)/step))
					w := 1 / (c.FluxSigma[j] * c.FluxSigma[j])

					if (first >= k && first < k+width) || (second >= k && second < k+width) {
						wIn += w
						yIn += w * c.Flux[j]
					} else {
						wOut += w
						yOut += w * c.Flux[j]
					}
				}

				if wIn == 0 || wOut == 0 {
					continue
				}

				depth := yOut/wOut - yIn/wIn
				if depth <= 0 {
					continue
				}

				power := .5 * wIn * depth * depth

				mid := wrap(float64(k)*step + mid0)
				if mid >= p {
					mid = 0
				}

				dur, at := unit.Days(duration), unit.Days(mid)
				if !best.Valid || power > best.Power || (power == best.Power && (dur < best.Duration || (dur == best.Duration && at < best.Midpoint))) {
					best = bls.Trial{Period: period, Midpoint: at, Duration: dur, Valid: true,
						Depth: depth, DepthSigma: math.Hypot(1/math.Sqrt(wIn), 1/math.Sqrt(wOut)), Power: power}
				}
			}
		}

		trials[i] = best
	}

	return trials
}

// A month of irregular, heteroscedastic photometry with a mid-sector gap and a
// 3.7-day transit, searched over periods that are no whole number of bins.
func TestSearchMatchesExhaustiveBoxes(t *testing.T) {
	t.Parallel()

	rng := rand.New(rand.NewPCG(1275, 1321))

	var c timeseries.LightCurve

	for len(c.Flux) < 300 {
		day := 27 * rng.Float64()
		if day > 13 && day < 14.5 {
			continue
		}

		sigma := .001 + .002*rng.Float64()
		flux := 1 + sigma*rng.NormFloat64()

		if phase := math.Mod(day-1.3, 3.7); phase >= 0 && phase < .15 {
			flux -= .004
		}

		c.TimeOffsets = append(c.TimeOffsets, unit.Days(day-5))
		c.Flux = append(c.Flux, flux)
		c.FluxSigma = append(c.FluxSigma, sigma)
	}

	g := bls.Grid{Durations: days(.05, .1, .15, .2)}
	for i := range 60 {
		g.Periods = append(g.Periods, unit.Days(1.003+.1517*float64(i)))
	}

	g.Periods = append(g.Periods, unit.Days(3.7))

	got, err := bls.Search(c, g)
	if err != nil {
		t.Fatal(err)
	}

	want := exhaustive(c, g)
	for i := range want {
		a, b := got[i], want[i]

		near := func(x, y float64) bool { return math.Abs(x-y) <= 1e-9*math.Abs(y) }
		if a.Period != b.Period || a.Valid != b.Valid || a.Duration != b.Duration || a.Midpoint != b.Midpoint ||
			!near(a.Depth, b.Depth) || !near(a.DepthSigma, b.DepthSigma) || !near(a.Power, b.Power) {
			t.Errorf("period %v: Search %+v, exhaustive %+v", g.Periods[i], a, b)
		}
	}

	for _, trial := range got[:len(got)-1] {
		if injected := got[len(got)-1]; trial.Power >= injected.Power || injected.Duration != unit.Hours(3.6) {
			t.Errorf("the injected 3.7 d, 0.15 d transit, %+v, does not outrank %+v", injected, trial)
		}
	}
}

func BenchmarkSearch(b *testing.B) {
	c := timeseries.LightCurve{}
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

// benchmarkKepler searches 65,536 exposures, 3.7 years of Kepler's
// 29.4-minute cadence, at 16 periods from first spaced first/1300 apart, with
// the five durations of a Kepler transit search.
func benchmarkKepler(b *testing.B, first float64) {
	b.Helper()

	c := timeseries.LightCurve{}
	for i := range 65536 {
		c.TimeOffsets = append(c.TimeOffsets, unit.Minutes(29.4244*float64(i)))
		c.Flux = append(c.Flux, 1+.001*math.Sin(float64(i)))
		c.FluxSigma = append(c.FluxSigma, .0005)
	}

	g := bls.Grid{Durations: days(1./24, 2./24, 3./24, 4./24, 6./24)}
	for i := range 16 {
		g.Periods = append(g.Periods, unit.Days(first+first/1300*float64(i)))
	}

	b.ReportAllocs()

	for b.Loop() {
		if _, err := bls.Search(c, g); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkSearchKeplerLongCadence searches near 13 days, the scale at which
// ordering the folded phases dominated a search.
func BenchmarkSearchKeplerLongCadence(b *testing.B) { benchmarkKepler(b, 13) }

// BenchmarkSearchKeplerShortPeriods searches near half a day, where a period
// holds the fewest box positions and folding and ordering dominate.
func BenchmarkSearchKeplerShortPeriods(b *testing.B) { benchmarkKepler(b, .5) }

// BenchmarkSearchKeplerLongPeriods searches near 25 days, where a period
// holds the most box positions and the box sums dominate.
func BenchmarkSearchKeplerLongPeriods(b *testing.B) { benchmarkKepler(b, 25) }
