package bls_test

import (
	"errors"
	"math"
	"math/rand/v2"
	"runtime"
	"slices"
	"testing"

	"github.com/TuSKan/astrogo/timeseries"
	"github.com/TuSKan/astrogo/timeseries/bls"
	"github.com/TuSKan/astrogo/unit"
)

// exhaustiveSemicoherent is the statistic Semicoherent documents, computed box
// by box over the measurements themselves: no phase bins are summed and no
// running sums are differenced.
func exhaustiveSemicoherent(c timeseries.LightCurve, g bls.Grid) [][]float64 {
	bin := slices.Min(g.Durations).Days() / 3

	members := map[int][]int{}

	for i := range c.Flux {
		label := 0
		if c.Segments != nil {
			label = c.Segments[i]
		}

		members[label] = append(members[label], i)
	}

	out := make([][]float64, len(g.Periods))

	for pi, period := range g.Periods {
		p := period.Days()
		n := int(math.Ceil(p / bin))
		out[pi] = make([]float64, len(g.Durations))

		for _, segment := range members {
			for di, d := range g.Durations {
				width := max(1, int(math.Round(d.Days()/p*float64(n))))
				if width >= n {
					continue
				}

				best := 0.0

				for start := range n {
					var wIn, wyIn, wOut, wyOut float64

					held := 0

					for _, i := range segment {
						phase := math.Mod(c.TimeOffsets[i].Days(), p) / p
						if phase < 0 {
							phase++
						}

						k := min(int(phase*float64(n)), n-1)
						w := 1 / (c.FluxSigma[i] * c.FluxSigma[i])

						if (k-start+n)%n < width {
							wIn, wyIn, held = wIn+w, wyIn+w*c.Flux[i], held+1
						} else {
							wOut, wyOut = wOut+w, wyOut+w*c.Flux[i]
						}
					}

					if held == 0 || held == len(segment) {
						continue
					}

					if depth := wyOut/wOut - wyIn/wIn; depth > 0 {
						best = max(best, wIn*depth*depth/2)
					}
				}

				out[pi][di] += best
			}
		}
	}

	return out
}

// segmentedCurve is three stretches of irregular, heteroscedastic photometry,
// labeled out of order and beginning before the time origin, with a 2.3-day,
// 0.12-day transit 0.008 deep.
func segmentedCurve() timeseries.LightCurve {
	rng := rand.New(rand.NewPCG(1369, 2))

	var c timeseries.LightCurve

	for _, s := range []struct {
		label      int
		start, end float64
	}{{4, -5, 4}, {1, 25, 36}, {9, 65, 73}} {
		for range 120 {
			day := s.start + (s.end-s.start)*rng.Float64()
			sigma := .001 + .002*rng.Float64()

			flux := 1 + sigma*rng.NormFloat64()
			if phase := math.Mod(day+50-1.1, 2.3); phase < .12 {
				flux -= .008
			}

			c.TimeOffsets = append(c.TimeOffsets, unit.Days(day))
			c.Flux = append(c.Flux, flux)
			c.FluxSigma = append(c.FluxSigma, sigma)
			c.Segments = append(c.Segments, s.label)
		}
	}

	return c
}

// segmentedGrid holds periods that are no whole number of bins, the injected
// period, and 0.205 days, at which the 0.2-day box rounds to every one of the
// period's 16 bins.
func segmentedGrid() bls.Grid {
	g := bls.Grid{Durations: days(.04, .08, .12, .2)}
	for i := range 40 {
		g.Periods = append(g.Periods, unit.Days(1.003+.0937*float64(i)))
	}

	g.Periods = append(g.Periods, unit.Days(2.3), unit.Days(.205), unit.Days(.31))

	return g
}

func TestSemicoherentMatchesExhaustiveBoxes(t *testing.T) {
	t.Parallel()

	c, g := segmentedCurve(), segmentedGrid()

	got, err := bls.Semicoherent(c, g)
	if err != nil {
		t.Fatal(err)
	}

	want := exhaustiveSemicoherent(c, g)
	if len(got) != len(g.Periods) {
		t.Fatalf("%d periods' powers, want %d", len(got), len(g.Periods))
	}

	for i := range want {
		for d := range want[i] {
			if a, b := got[i][d], want[i][d]; math.Abs(a-b) > 1e-9*math.Abs(b) {
				t.Errorf("period %v, duration %v: Semicoherent %v, exhaustive %v", g.Periods[i], g.Durations[d], a, b)
			}
		}
	}

	if whole := got[len(got)-2][3]; whole != 0 {
		t.Errorf("a 0.2-day box at 0.205 days, which rounds to every bin: power %v, want 0", whole)
	}

	injected := slices.Max(got[len(got)-3])
	for i, p := range got {
		if i != len(got)-3 && slices.Max(p) >= injected {
			t.Errorf("the injected 2.3-day transit's power %v does not outrank %v at %v", injected, slices.Max(p), g.Periods[i])
		}
	}
}

// Segments that share a stretch of time, as two cameras' would, are each
// folded by themselves.
func TestSemicoherentMatchesExhaustiveBoxesOfInterleavedSegments(t *testing.T) {
	t.Parallel()

	c, g := segmentedCurve(), segmentedGrid()

	c.Segments = make([]int, len(c.Flux))
	for i := range c.Segments {
		c.Segments[i] = 7 - i%3
	}

	got, err := bls.Semicoherent(c, g)
	if err != nil {
		t.Fatal(err)
	}

	want := exhaustiveSemicoherent(c, g)
	for i := range want {
		for d := range want[i] {
			if a, b := got[i][d], want[i][d]; math.Abs(a-b) > 1e-9*math.Abs(b) {
				t.Errorf("period %v, duration %v: Semicoherent %v, exhaustive %v", g.Periods[i], g.Durations[d], a, b)
			}
		}
	}
}

func TestSemicoherentIsTheSumOfItsSegments(t *testing.T) {
	t.Parallel()

	c, g := segmentedCurve(), segmentedGrid()

	whole, err := bls.Semicoherent(c, g)
	if err != nil {
		t.Fatal(err)
	}

	sum := make([][]float64, len(g.Periods))
	for i := range sum {
		sum[i] = make([]float64, len(g.Durations))
	}

	// Labels in increasing order, the order Semicoherent adds the segments.
	for _, label := range []int{1, 4, 9} {
		var alone timeseries.LightCurve

		for i, l := range c.Segments {
			if l == label {
				alone.TimeOffsets = append(alone.TimeOffsets, c.TimeOffsets[i])
				alone.Flux = append(alone.Flux, c.Flux[i])
				alone.FluxSigma = append(alone.FluxSigma, c.FluxSigma[i])
			}
		}

		part, err := bls.Semicoherent(alone, g)
		if err != nil {
			t.Fatal(err)
		}

		for i := range sum {
			for d := range sum[i] {
				sum[i][d] += part[i][d]
			}
		}
	}

	for i := range sum {
		if !slices.Equal(whole[i], sum[i]) {
			t.Errorf("period %v: the light curve's powers %v, its segments' sum %v", g.Periods[i], whole[i], sum[i])
		}
	}
}

// A constant added to every flux changes no depth. At 10⁶, rounding each
// flux to a float64 moves the powers by about 2e-8 of themselves; summing
// weighted fluxes before subtracting each segment's mean would move them by
// 2e-6.
func TestSemicoherentIgnoresAFluxOffset(t *testing.T) {
	t.Parallel()

	c, g := segmentedCurve(), segmentedGrid()

	base, err := bls.Semicoherent(c, g)
	if err != nil {
		t.Fatal(err)
	}

	c.Flux = slices.Clone(c.Flux)
	for i := range c.Flux {
		c.Flux[i] += 1e6
	}

	offset, err := bls.Semicoherent(c, g)
	if err != nil {
		t.Fatal(err)
	}

	for i := range base {
		for d := range base[i] {
			if a, b := offset[i][d], base[i][d]; math.Abs(a-b) > 2e-7*b {
				t.Errorf("period %v, duration %v: %v with every flux 10⁶ brighter, %v without", g.Periods[i], g.Durations[d], a, b)
			}
		}
	}
}

// TestSemicoherentDoesNotDependOnOrderOrGoroutines changes GOMAXPROCS, which
// is process-wide, so it does not run in parallel.
func TestSemicoherentDoesNotDependOnOrderOrGoroutines(t *testing.T) {
	c, g := segmentedCurve(), segmentedGrid()

	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))

	one, err := bls.Semicoherent(c, g)
	if err != nil {
		t.Fatal(err)
	}

	runtime.GOMAXPROCS(8)

	shuffled := timeseries.LightCurve{}
	for _, i := range rand.New(rand.NewPCG(7, 7)).Perm(len(c.Flux)) {
		shuffled.TimeOffsets = append(shuffled.TimeOffsets, c.TimeOffsets[i])
		shuffled.Flux = append(shuffled.Flux, c.Flux[i])
		shuffled.FluxSigma = append(shuffled.FluxSigma, c.FluxSigma[i])
		shuffled.Segments = append(shuffled.Segments, c.Segments[i])
	}

	eight, err := bls.Semicoherent(shuffled, g)
	if err != nil {
		t.Fatal(err)
	}

	for i := range one {
		if !slices.Equal(one[i], eight[i]) {
			t.Errorf("period %v: %v in input order on one goroutine, %v shuffled on eight", g.Periods[i], one[i], eight[i])
		}
	}
}

// Six 40-day seasons, 10 days apart, of hourly photometry hold a 4.4321-day
// transit. A grid set by one season finds it, and one segment over a grid set
// by the whole light curve, around that peak, refines it.
func TestSemicoherentFindsATransitOnASeasonsGrid(t *testing.T) {
	t.Parallel()

	const period, duration = 4.4321, .15

	rng := rand.New(rand.NewPCG(4, 4321))

	var c timeseries.LightCurve

	for season := range 6 {
		for hour := range 40 * 24 {
			day := 50*float64(season) + float64(hour)/24

			flux := 1 + .001*rng.NormFloat64()
			if math.Mod(day-.7, period) < duration {
				flux -= .002
			}

			c.TimeOffsets = append(c.TimeOffsets, unit.Days(day))
			c.Flux = append(c.Flux, flux)
			c.FluxSigma = append(c.FluxSigma, .001)
			c.Segments = append(c.Segments, season)
		}
	}

	durations := days(.1, .15, .2)

	strongest := func(g bls.Grid, curve timeseries.LightCurve) (unit.Duration, float64) {
		t.Helper()

		power, err := bls.Semicoherent(curve, g)
		if err != nil {
			t.Fatal(err)
		}

		best := 0
		for i := range power {
			if slices.Max(power[i]) > slices.Max(power[best]) {
				best = i
			}
		}

		return g.Periods[best], g.Periods[min(best+1, len(g.Periods)-1)].Days() - g.Periods[best].Days()
	}

	coarse, err := bls.NewGrid(unit.Days(40), unit.Days(3), unit.Days(6), durations)
	if err != nil {
		t.Fatal(err)
	}

	found, step := strongest(coarse, c)
	if math.Abs(found.Days()-period) > step {
		t.Fatalf("the seasons' grid peaks at %v, %v from %v d, more than its step %v d", found, found.Days()-period, period, step)
	}

	fine, err := bls.NewGrid(unit.Days(c.TimeOffsets[len(c.TimeOffsets)-1].Days()), unit.Days(found.Days()-2*step), unit.Days(found.Days()+2*step), durations)
	if err != nil {
		t.Fatal(err)
	}

	refined, fineStep := strongest(fine, timeseries.LightCurve{TimeOffsets: c.TimeOffsets, Flux: c.Flux, FluxSigma: c.FluxSigma})
	if math.Abs(refined.Days()-period) > fineStep || fineStep >= step/4 {
		t.Errorf("one segment refines it to %v, %v d from %v d, on a step of %v d after %v d", refined, refined.Days()-period, period, fineStep, step)
	}
}

func TestSemicoherentRefuses(t *testing.T) {
	t.Parallel()

	c, g := segmentedCurve(), segmentedGrid()

	with := func(f func(*timeseries.LightCurve, *bls.Grid)) (timeseries.LightCurve, bls.Grid) {
		cc := timeseries.LightCurve{
			TimeOffsets: slices.Clone(c.TimeOffsets), Flux: slices.Clone(c.Flux),
			FluxSigma: slices.Clone(c.FluxSigma), Segments: slices.Clone(c.Segments),
		}
		gg := bls.Grid{Periods: slices.Clone(g.Periods), Durations: slices.Clone(g.Durations)}
		f(&cc, &gg)

		return cc, gg
	}

	for _, tc := range []struct {
		name string
		f    func(*timeseries.LightCurve, *bls.Grid)
	}{
		{"a label too many", func(c *timeseries.LightCurve, _ *bls.Grid) { c.Segments = append(c.Segments, 1) }},
		{"a label short", func(c *timeseries.LightCurve, _ *bls.Grid) { c.Segments = c.Segments[1:] }},
		{"one measurement", func(c *timeseries.LightCurve, _ *bls.Grid) {
			c.TimeOffsets, c.Flux, c.FluxSigma, c.Segments = c.TimeOffsets[:1], c.Flux[:1], c.FluxSigma[:1], c.Segments[:1]
		}},
		{"a NaN flux", func(c *timeseries.LightCurve, _ *bls.Grid) { c.Flux[7] = math.NaN() }},
		{"a zero error", func(c *timeseries.LightCurve, _ *bls.Grid) { c.FluxSigma[7] = 0 }},
		{"no periods", func(_ *timeseries.LightCurve, g *bls.Grid) { g.Periods = nil }},
		{"no durations", func(_ *timeseries.LightCurve, g *bls.Grid) { g.Durations = nil }},
		{"a duration as long as a period", func(_ *timeseries.LightCurve, g *bls.Grid) { g.Durations[0] = g.Periods[0] }},
		{"more than 2^24 bins", func(_ *timeseries.LightCurve, g *bls.Grid) { g.Periods = append(g.Periods, unit.Days(1e7)) }},
	} {
		cc, gg := with(tc.f)
		if power, err := bls.Semicoherent(cc, gg); !errors.Is(err, bls.ErrInvalidInput) || power != nil {
			t.Errorf("%s: %v with %d periods' powers, want %v and none", tc.name, err, len(power), bls.ErrInvalidInput)
		}
	}

	// A box holding inverse variance 1e300, 1e5 deep, has a power of 5e309.
	heavy := timeseries.LightCurve{
		TimeOffsets: days(.1, .3, .5, .7), Flux: []float64{0, 1e5, 1e5, 1e5},
		FluxSigma: []float64{1e-150, 1e-150, 1e-150, 1e-150},
	}
	if _, err := bls.Semicoherent(heavy, bls.Grid{Periods: days(1), Durations: days(.1)}); !errors.Is(err, bls.ErrNumericRange) {
		t.Errorf("an unrepresentable power: %v, want %v", err, bls.ErrNumericRange)
	}

	// Each weighted flux is 1e300·1e10, beyond float64, though their
	// differences from the first are zero.
	bright := timeseries.LightCurve{
		TimeOffsets: days(.1, .3, .5, .7), Flux: []float64{1e300, 1e300, 1e300, 1e300},
		FluxSigma: []float64{1e-5, 1e-5, 1e-5, 1e-5},
	}
	if _, err := bls.Semicoherent(bright, bls.Grid{Periods: days(1), Durations: days(.1)}); !errors.Is(err, bls.ErrNumericRange) {
		t.Errorf("an unrepresentable mean flux: %v, want %v", err, bls.ErrNumericRange)
	}
}

// BenchmarkSemicoherentKepler searches 65,536 exposures, 3.7 years of Kepler's
// 29.4-minute cadence in 90-day segments, at 256 periods near 13 days with the
// five durations of a Kepler transit search.
func BenchmarkSemicoherentKepler(b *testing.B) {
	c := timeseries.LightCurve{}

	for i := range 65536 {
		day := 29.4244 * float64(i) / 1440
		c.TimeOffsets = append(c.TimeOffsets, unit.Days(day))
		c.Flux = append(c.Flux, 1+.001*math.Sin(float64(i)))
		c.FluxSigma = append(c.FluxSigma, .0005)
		c.Segments = append(c.Segments, int(day/90))
	}

	g := bls.Grid{Durations: days(1./24, 2./24, 3./24, 4./24, 6./24)}
	for i := range 256 {
		g.Periods = append(g.Periods, unit.Days(13+13./1300*float64(i)))
	}

	b.ReportAllocs()

	for b.Loop() {
		if _, err := bls.Semicoherent(c, g); err != nil {
			b.Fatal(err)
		}
	}
}
