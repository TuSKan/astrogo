package bls

import (
	"cmp"
	"math"
	"math/rand/v2"
	"slices"
	"testing"
)

// TestFoldIsMathMod holds fold to math.Mod bit for bit: on exact and rounded
// multiples of the period and their neighbors, where the rounded quotient
// can exceed the true one, on quotients from 2⁵⁰ to 2⁶³ around where fold
// hands over to math.Mod, and on random times and periods spanning twelve
// orders.
func TestFoldIsMathMod(t *testing.T) {
	type pair struct{ t, period float64 }

	pairs := []pair{
		{0, 1}, {math.SmallestNonzeroFloat64, 1}, {.5, 1}, {1, 1}, {3, 1.5},
		{1e300, 1e-300}, {math.MaxFloat64, 1}, {1, math.SmallestNonzeroFloat64},
		{4.5e14, .1}, {4.6e14, .1}, {math.Ldexp(1, 52), 1}, {math.Ldexp(1, 52) - 1, 1},
	}

	r := rand.New(rand.NewPCG(5, 6))

	for e := 50; e <= 62; e++ {
		for range 1000 {
			period := r.Float64() + .5
			pairs = append(pairs, pair{math.Ldexp(period*(1+r.Float64()), e), period})
		}
	}

	for range 200000 {
		period := math.Pow(10, r.Float64()*6-3)
		k := math.Floor(r.Float64() * 1e6)
		x := k * period

		pairs = append(pairs,
			pair{x, period}, pair{math.Nextafter(x, 0), period}, pair{math.Nextafter(x, math.Inf(1)), period},
			pair{r.Float64() * math.Pow(10, r.Float64()*12-3), period})
	}

	for _, p := range pairs {
		if got, want := fold(p.t, p.period), math.Mod(p.t, p.period); math.Float64bits(got) != math.Float64bits(want) {
			t.Fatalf("fold(%v, %v) = %v, math.Mod gives %v", p.t, p.period, got, want)
		}
	}
}

// TestFoldGroupsByBin holds order.fold to a stable sort on each measurement's
// two bins followed by summing each run that shares both: on random spreads,
// on ties, on times at exact bin edges, on a period a whole number of bins
// long, where the second bin's offset takes no key bit, and on periods of
// enough bins that the keys take two and three radix passes. Each measurement
// weighs its input position and counts one, so every sum is exact.
func TestFoldGroupsByBin(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))

	type input struct {
		times        []float64
		period, step float64
	}

	cases := map[string]input{
		"two equal":     {[]float64{1, 1}, 3, .1},
		"two reverse":   {[]float64{2, 1}, 3, .1},
		"one bin":       {slices.Repeat([]float64{.55}, 300), 3, .1},
		"whole bins":    {nil, 3, .125},
		"bin edges":     {nil, 3.3, .125},
		"two passes":    {nil, 1000, 1e-3},
		"three passes":  {nil, 1e5, 1e-4},
		"ties and wrap": {nil, 2.7, .01},
	}

	for name, c := range cases {
		if c.times != nil {
			continue
		}

		for range 2 + r.IntN(4000) {
			switch name {
			case "whole bins", "bin edges":
				c.times = append(c.times, float64(r.IntN(2000))*c.step)
			case "ties and wrap":
				c.times = append(c.times, []float64{0, c.period, 2 * c.period, .5, 1.3}[r.IntN(5)]+float64(r.IntN(3))*c.period)
			default:
				c.times = append(c.times, r.Float64()*30*c.period)
			}
		}

		cases[name] = c
	}

	type group struct {
		first, second int64
		sums          sums
	}

	for name, c := range cases {
		n := len(c.times)

		data := make([]observation, n)
		placed := make([]group, n)

		for i, x := range c.times {
			data[i] = observation{x, sums{float64(i), 1}}
			phase := math.Mod(x, c.period)
			placed[i] = group{int64(math.Floor(phase / c.step)), int64(math.Floor((phase + c.period) / c.step)), data[i].sums}
		}

		slices.SortStableFunc(placed, func(a, b group) int {
			return cmp.Or(cmp.Compare(a.first, b.first), cmp.Compare(a.second, b.second))
		})

		var want []group

		for _, p := range placed {
			if last := len(want) - 1; last >= 0 && want[last].first == p.first && want[last].second == p.second {
				want[last].sums = want[last].sums.plus(p.sums)
			} else {
				want = append(want, p)
			}
		}

		o := newOrder(n)
		o.fold(data, c.period, c.step)

		g := o.groups
		if g != len(want) {
			t.Fatalf("%s: %d groups, want %d", name, g, len(want))
		}

		for j, w := range want {
			if o.bins[j] != w.first || o.bins[g+j] != w.second || o.tree[g+j] != w.sums {
				t.Fatalf("%s: group %d has bins %d and %d and sums %+v, want %d and %d and %+v",
					name, j, o.bins[j], o.bins[g+j], o.tree[g+j], w.first, w.second, w.sums)
			}
		}

		for _, total := range []sums{o.tree[1], o.prefix[g], o.suffix[0]} {
			if total.flux != float64(n) || total.weight != float64(n*(n-1)/2) {
				t.Errorf("%s: a total sums %+v, want %d measurements", name, total, n)
			}
		}
	}
}

// TestSumsKeepSmallTerms holds the group, prefix and suffix sums to what plain
// summation loses: a thousand terms of 1e-16 after or before a 1 each fall
// below half an ulp of the running sum, which compensation carries.
func TestSumsKeepSmallTerms(t *testing.T) {
	const n = 1001

	want := 1 + 1000e-16
	near := func(got sums) bool { return math.Abs(got.weight-want) <= 2e-16 && math.Abs(got.flux+want) <= 2e-16 }

	data := make([]observation, n)
	for j := range data {
		data[j] = observation{.55, sums{1e-16, -1e-16}}
	}

	data[0].sums = sums{1, -1}

	o := newOrder(n)
	o.fold(data, 3, .1)

	if o.groups != 1 || !near(o.tree[1]) {
		t.Errorf("%d groups, the first summing %+v, want one summing ±%.17g", o.groups, o.tree[1], want)
	}

	o.groups = n
	o.tree[n] = sums{1, -1}

	for j := 1; j < n; j++ {
		o.tree[n+j] = sums{1e-16, -1e-16}
	}

	o.accumulate()

	if !near(o.prefix[n]) || !near(o.suffix[0]) {
		t.Errorf("totals %+v and %+v, want ±%.17g", o.prefix[n], o.suffix[0], want)
	}

	if got := o.suffix[1]; math.Abs(got.weight-1000e-16) > 1e-28 {
		t.Errorf("suffix after the 1: %v, want 1e-13", got.weight)
	}

	if o.prefix[0] != (sums{}) || o.suffix[n] != (sums{}) {
		t.Errorf("empty prefix %+v and suffix %+v, want zero", o.prefix[0], o.suffix[n])
	}
}
