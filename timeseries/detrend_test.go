package timeseries_test

import (
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/TuSKan/astrogo/timeseries"
	"github.com/TuSKan/astrogo/unit"
)

// bruteDetrend decides every pair directly: k is in i's window if it has i's
// segment, lies within width/2 of i's time, both ends included, is not masked,
// and no two consecutive times of the segment between theirs are more than
// gap apart.
func bruteDetrend(c timeseries.LightCurve, width, gap unit.Duration, minSamples int, mask []bool) (timeseries.LightCurve, []int) {
	segment := func(i int) int {
		if c.Segments == nil {
			return 0
		}

		return c.Segments[i]
	}

	var (
		out  timeseries.LightCurve
		kept []int
	)

	half := width / 2

	for i, t := range c.TimeOffsets {
		var times []unit.Duration

		for k, u := range c.TimeOffsets {
			if segment(k) == segment(i) {
				times = append(times, u)
			}
		}

		slices.Sort(times)

		var window []float64

		for k, u := range c.TimeOffsets {
			if segment(k) != segment(i) || u < t-half || u > t+half || (mask != nil && mask[k]) {
				continue
			}

			first, last := min(t, u), max(t, u)
			connected := true

			for j := 1; j < len(times); j++ {
				if times[j-1] >= first && times[j] <= last && times[j]-times[j-1] > gap {
					connected = false
				}
			}

			if connected {
				window = append(window, c.Flux[k])
			}
		}

		if len(window) < minSamples {
			continue
		}

		slices.Sort(window)

		m := window[len(window)/2]
		if len(window)%2 == 0 {
			m = .5*window[len(window)/2-1] + .5*m
		}

		if m <= 0 {
			continue
		}

		kept = append(kept, i)
		out.TimeOffsets = append(out.TimeOffsets, t)
		out.Flux = append(out.Flux, c.Flux[i]/m-1)
		out.FluxSigma = append(out.FluxSigma, c.FluxSigma[i]/m)

		if c.Segments != nil {
			out.Segments = append(out.Segments, c.Segments[i])
		}
	}

	return out, kept
}

// TestDetrendMatchesBruteForce holds Detrend to bruteDetrend bit for bit on
// shuffled light curves: interleaved and absent segment labels, clustered
// times with gaps and repeats, fluxes that make some medians negative, masks,
// zero gaps and windows of every size against the sampling.
func TestDetrendMatchesBruteForce(t *testing.T) {
	t.Parallel()

	r := rand.New(rand.NewPCG(1345, 9))

	for trial := range 300 {
		n := r.IntN(300)

		var c timeseries.LightCurve

		day := 0.0

		for range n {
			switch r.IntN(10) {
			case 0:
				day += 2 * r.Float64()
			case 1:
			default:
				day += .05 * r.Float64()
			}

			flux := 100 + r.NormFloat64()
			if r.IntN(4) == 0 {
				flux = math.Round(flux) // which others in the window have too
			}

			if r.IntN(8) == 0 {
				flux = -flux
			}

			c.TimeOffsets = append(c.TimeOffsets, unit.Days(day))
			c.Flux = append(c.Flux, flux)
			c.FluxSigma = append(c.FluxSigma, r.Float64())
		}

		if r.IntN(3) > 0 {
			for range n {
				c.Segments = append(c.Segments, r.IntN(3))
			}
		}

		var mask []bool

		if r.IntN(2) == 0 {
			for range n {
				mask = append(mask, r.IntN(5) == 0)
			}
		}

		perm := r.Perm(n)
		shuffle := func(c timeseries.LightCurve, mask []bool) (timeseries.LightCurve, []bool) {
			var s timeseries.LightCurve

			var m []bool

			for _, i := range perm {
				s.TimeOffsets = append(s.TimeOffsets, c.TimeOffsets[i])
				s.Flux = append(s.Flux, c.Flux[i])
				s.FluxSigma = append(s.FluxSigma, c.FluxSigma[i])

				if c.Segments != nil {
					s.Segments = append(s.Segments, c.Segments[i])
				}

				if mask != nil {
					m = append(m, mask[i])
				}
			}

			return s, m
		}

		c, mask = shuffle(c, mask)
		width := unit.Days(3 * r.Float64())
		gap := unit.Days([]float64{0, .1, .5, 1, math.Inf(1)}[r.IntN(5)])
		minSamples := 1 + r.IntN(8)

		got, kept, err := timeseries.Detrend(c, width, gap, minSamples, mask)
		if err != nil {
			t.Fatalf("trial %d: %v", trial, err)
		}

		want, wantKept := bruteDetrend(c, width, gap, minSamples, mask)
		if !slices.Equal(kept, wantKept) || !slices.Equal(got.TimeOffsets, want.TimeOffsets) || !slices.Equal(got.Flux, want.Flux) ||
			!slices.Equal(got.FluxSigma, want.FluxSigma) || !slices.Equal(got.Segments, want.Segments) {
			t.Fatalf("trial %d (n %d, width %v, gap %v, min %d): Detrend kept %v, brute force %v", trial, n, width, gap, minSamples, kept, wantKept)
		}
	}
}

// BenchmarkDetrend normalizes a light curve of each mission, with the window of
// a transit search: Kepler's 3.7 years of one exposure every 29.4 minutes, in 17
// quarters, and a TESS sector's 27 days of one every 2 minutes.
func BenchmarkDetrend(b *testing.B) {
	for _, m := range []struct {
		name     string
		n        int
		cadence  unit.Duration
		segments int
		width    unit.Duration
	}{
		{"Kepler", 65536, unit.Minutes(29.4244), 17, unit.Days(2)},
		{"TESS", 19440, unit.Minutes(2), 1, unit.Days(1)},
	} {
		b.Run(m.name, func(b *testing.B) {
			r := rand.New(rand.NewPCG(1404, 2))

			var c timeseries.LightCurve
			for i := range m.n {
				c.TimeOffsets = append(c.TimeOffsets, unit.Duration(float64(i)*m.cadence.Seconds()))
				c.Flux = append(c.Flux, 1000+math.Sin(float64(i)/500)+r.NormFloat64())
				c.FluxSigma = append(c.FluxSigma, 1)
				c.Segments = append(c.Segments, i*m.segments/m.n)
			}

			b.ReportAllocs()

			for b.Loop() {
				if _, _, err := timeseries.Detrend(c, m.width, unit.Days(.5), 10, nil); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// evenly returns n measurements every 1/64 day, exact in binary, so a window
// of one day holds 32 measurements on each side, and flux(i) for each.
func evenly(n int, flux func(i int) float64) timeseries.LightCurve {
	var c timeseries.LightCurve
	for i := range n {
		c.TimeOffsets = append(c.TimeOffsets, unit.Days(float64(i)/64))
		c.Flux = append(c.Flux, flux(i))
		c.FluxSigma = append(c.FluxSigma, .1)
	}

	return c
}

// A linear trend normalizes to exactly zero wherever the window is
// symmetric, since the median is then the measurement itself, and a dip
// shorter than half the window keeps its fractional depth.
func TestDetrendFlattensATrendAndKeepsADip(t *testing.T) {
	t.Parallel()

	trend := evenly(256, func(i int) float64 { return 100 + float64(i)/64 })

	got, kept, err := timeseries.Detrend(trend, unit.Days(1), unit.Days(.5), 5, nil)
	if err != nil || len(kept) != 256 {
		t.Fatalf("kept %d of 256, error %v", len(kept), err)
	}

	for i := 32; i < 256-32; i++ {
		if got.Flux[i] != 0 || got.FluxSigma[i] != .1/trend.Flux[i] {
			t.Errorf("measurement %d: flux %g and error %g, want 0 and %g", i, got.Flux[i], got.FluxSigma[i], .1/trend.Flux[i])
		}
	}

	low, level := 99.0, 100.0
	dip := evenly(256, func(i int) float64 {
		if i >= 125 && i < 131 {
			return low
		}

		return level
	})

	got, _, err = timeseries.Detrend(dip, unit.Days(1), unit.Days(.5), 5, nil)
	if err != nil {
		t.Fatal(err)
	}

	for i, f := range got.Flux {
		want := 0.0
		if i >= 125 && i < 131 {
			want = low/level - 1
		}

		if f != want {
			t.Errorf("measurement %d normalizes to %g, want %g", i, f, want)
		}
	}
}

// A 14-hour transit fills more than half of the one-day windows near its
// middle. Unmasked, it is its own baseline there and vanishes; masked, it
// keeps its depth throughout and the baseline beside it stays exactly flat.
func TestDetrendMaskKeepsALongTransit(t *testing.T) {
	t.Parallel()

	low, level := 99.0, 100.0
	inTransit := func(i int) bool { return i >= 192-28 && i < 192+28 }
	c := evenly(384, func(i int) float64 {
		if inTransit(i) {
			return low
		}

		return level
	})

	unmasked, _, err := timeseries.Detrend(c, unit.Days(1), unit.Days(.5), 5, nil)
	if err != nil {
		t.Fatal(err)
	}

	if unmasked.Flux[192] != 0 {
		t.Errorf("unmasked, mid-transit normalizes to %g; its own median should erase it", unmasked.Flux[192])
	}

	mask := make([]bool, 384)
	for i := range mask {
		mask[i] = inTransit(i)
	}

	masked, kept, err := timeseries.Detrend(c, unit.Days(1), unit.Days(.5), 5, mask)
	if err != nil || len(kept) != 384 {
		t.Fatalf("masked: kept %d of 384, error %v", len(kept), err)
	}

	for i, f := range masked.Flux {
		want := 0.0
		if inTransit(i) {
			want = low/level - 1
		}

		if f != want {
			t.Fatalf("masked, measurement %d normalizes to %g, want %g", i, f, want)
		}
	}
}

// Medians never mix segments or cross a gap: two stars' worth of flux, one
// segment at 100 and one at 200 interleaved in time, or two stretches either
// side of a gap, each normalize to exactly zero.
func TestDetrendSeparatesSegmentsAndGaps(t *testing.T) {
	t.Parallel()

	interleaved := evenly(200, func(i int) float64 { return float64(100 * (1 + i%2)) })

	interleaved.Segments = make([]int, 200)
	for i := range interleaved.Segments {
		interleaved.Segments[i] = 7 + i%2
	}

	got, _, err := timeseries.Detrend(interleaved, unit.Days(1), unit.Days(.5), 5, nil)
	if err != nil {
		t.Fatal(err)
	}

	if i := slices.IndexFunc(got.Flux, func(f float64) bool { return f != 0 }); i >= 0 || !slices.Equal(got.Segments, interleaved.Segments) {
		t.Errorf("interleaved segments: measurement %d normalizes to nonzero, or the segment labels changed", i)
	}

	// Ten measurements at 100, then 0.6 day later a hundred at 200, which
	// outnumber them in every two-day window that reaches across the gap.
	split := evenly(110, func(i int) float64 { return float64(100 * (1 + min(i/10, 1))) })
	for i := 10; i < 110; i++ {
		split.TimeOffsets[i] += unit.Days(.6)
	}

	for _, tc := range []struct {
		gap  float64
		flat bool
	}{{.5, true}, {1, false}} {
		got, _, err := timeseries.Detrend(split, unit.Days(2), unit.Days(tc.gap), 5, nil)
		if err != nil {
			t.Fatal(err)
		}

		flat := !slices.ContainsFunc(got.Flux, func(f float64) bool { return f != 0 })
		if flat != tc.flat {
			t.Errorf("gap %g days: every measurement zero is %v, want %v", tc.gap, flat, tc.flat)
		}
	}
}

// A measurement is dropped when its window holds too few measurements
// outside the mask or its median is not positive; the rest come back in
// input order with their indices and segment labels.
func TestDetrendDrops(t *testing.T) {
	t.Parallel()

	c := timeseries.LightCurve{
		TimeOffsets: days(5, 0, .1, .2, .3, 10, 10.1, 10.2, 10.3, 20, 20.1, 20.2),
		Flux:        []float64{100, 100, 100, 100, 100, -5, -5, -5, 2, 50, 50, 50},
		FluxSigma:   []float64{1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1},
		Segments:    []int{1, 1, 1, 1, 1, 2, 2, 2, 2, 3, 3, 3},
	}
	mask := []bool{false, false, false, false, false, false, false, false, false, true, true, false}

	got, kept, err := timeseries.Detrend(c, unit.Days(1), unit.Days(.5), 2, mask)
	if err != nil {
		t.Fatal(err)
	}

	// Day 5 stands alone, segment 2's median is negative, and segment 3 has
	// one measurement outside the mask.
	if want := []int{1, 2, 3, 4}; !slices.Equal(kept, want) || !slices.Equal(got.Segments, []int{1, 1, 1, 1}) ||
		!slices.Equal(got.TimeOffsets, c.TimeOffsets[1:5]) || !slices.Equal(got.Flux, []float64{0, 0, 0, 0}) {
		t.Errorf("kept %v with segments %v, times %v and fluxes %v, want %v", kept, got.Segments, got.TimeOffsets, got.Flux, want)
	}

	got, kept, err = timeseries.Detrend(timeseries.LightCurve{}, unit.Days(1), 0, 1, nil)
	if err != nil || len(kept) != 0 || len(got.Flux) != 0 {
		t.Errorf("empty light curve: kept %v, fluxes %v, error %v", kept, got.Flux, err)
	}
}

func days(values ...float64) []unit.Duration {
	out := make([]unit.Duration, len(values))
	for i, v := range values {
		out[i] = unit.Days(v)
	}

	return out
}

// Detrend refuses what it cannot use, and leaves its input as it found it.
func TestDetrendInvalidInput(t *testing.T) {
	t.Parallel()

	good := evenly(10, func(int) float64 { return 100 })
	good.Segments = make([]int, 10)

	clone := func(edit func(*timeseries.LightCurve)) timeseries.LightCurve {
		c := timeseries.LightCurve{
			TimeOffsets: slices.Clone(good.TimeOffsets), Flux: slices.Clone(good.Flux),
			FluxSigma: slices.Clone(good.FluxSigma), Segments: slices.Clone(good.Segments),
		}
		edit(&c)

		return c
	}

	type call struct {
		c          timeseries.LightCurve
		width, gap unit.Duration
		minSamples int
		mask       []bool
	}

	cases := map[string]func(*call){
		"short flux":     func(a *call) { a.c = clone(func(c *timeseries.LightCurve) { c.Flux = c.Flux[1:] }) },
		"short errors":   func(a *call) { a.c = clone(func(c *timeseries.LightCurve) { c.FluxSigma = c.FluxSigma[1:] }) },
		"short segments": func(a *call) { a.c = clone(func(c *timeseries.LightCurve) { c.Segments = c.Segments[1:] }) },
		"short mask":     func(a *call) { a.mask = make([]bool, 9) },
		"NaN time": func(a *call) {
			a.c = clone(func(c *timeseries.LightCurve) { c.TimeOffsets[3] = unit.Days(math.NaN()) })
		},
		"infinite flux": func(a *call) { a.c = clone(func(c *timeseries.LightCurve) { c.Flux[3] = math.Inf(-1) }) },
		"NaN error":     func(a *call) { a.c = clone(func(c *timeseries.LightCurve) { c.FluxSigma[3] = math.NaN() }) },
		"zero width":    func(a *call) { a.width = 0 },
		"NaN width":     func(a *call) { a.width = unit.Days(math.NaN()) },
		"negative gap":  func(a *call) { a.gap = unit.Days(-1) },
		"NaN gap":       func(a *call) { a.gap = unit.Days(math.NaN()) },
		"no samples":    func(a *call) { a.minSamples = 0 },
	}

	for name, edit := range cases {
		a := call{c: good, width: unit.Days(1), gap: unit.Days(.5), minSamples: 5}
		edit(&a)

		if _, _, err := timeseries.Detrend(a.c, a.width, a.gap, a.minSamples, a.mask); !errors.Is(err, timeseries.ErrInvalidInput) {
			t.Errorf("%s: error %v, want ErrInvalidInput", name, err)
		}
	}

	before := clone(func(*timeseries.LightCurve) {})
	mask := make([]bool, 10)
	mask[4] = true

	if _, _, err := timeseries.Detrend(good, unit.Days(1), unit.Days(.5), 5, mask); err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(good.Flux, before.Flux) || !slices.Equal(good.FluxSigma, before.FluxSigma) ||
		!slices.Equal(good.TimeOffsets, before.TimeOffsets) || !mask[4] || slices.Index(mask, true) != 4 {
		t.Error("Detrend changed its input")
	}
}

// Detrending divides by the median of the measurements around each one, so
// a slow drift reads zero and a transit its fractional depth.
func ExampleDetrend() {
	var c timeseries.LightCurve

	for i := range 96 {
		flux := 1000 + float64(i)/10
		if i == 48 || i == 49 {
			flux *= .99
		}

		c.TimeOffsets = append(c.TimeOffsets, unit.Hours(float64(i)/2))
		c.Flux = append(c.Flux, flux)
		c.FluxSigma = append(c.FluxSigma, 1)
	}

	detrended, kept, err := timeseries.Detrend(c, unit.Days(1), unit.Hours(6), 5, nil)
	if err != nil {
		fmt.Println(err)
		return
	}

	fmt.Printf("kept %d of %d\n", len(kept), len(c.Flux))

	for _, i := range []int{40, 48, 49, 56} {
		fmt.Printf("hour %4.1f: %+.4f ± %.5f\n", c.TimeOffsets[i].Hours(), detrended.Flux[i], detrended.FluxSigma[i])
	}
	// Output:
	// kept 96 of 96
	// hour 20.0: +0.0002 ± 0.00100
	// hour 24.0: -0.0098 ± 0.00100
	// hour 24.5: -0.0098 ± 0.00100
	// hour 28.0: +0.0000 ± 0.00099
}
