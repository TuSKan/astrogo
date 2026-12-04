package bls

import (
	"cmp"
	"fmt"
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

// TestSortPhasesIsAStableSort holds sortPhases to slices.SortStableFunc on
// times with many ties, zeros, subnormals and neighbors one ulp apart, each
// observation tagged with its input position.
func TestSortPhasesIsAStableSort(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	pool := []float64{
		0, math.SmallestNonzeroFloat64, 2 * math.SmallestNonzeroFloat64, 1e-300,
		.25, math.Nextafter(.25, 1), .5, 1, math.Nextafter(1, 2), 3, 12.999, 13, 1e300,
	}

	cases := map[string][]float64{
		"two equal":   {1, 1},
		"two reverse": {2, 1},
		"all equal":   slices.Repeat([]float64{.5}, 300),
	}

	for _, n := range []int{2, 3, 17, 256, 1000, 4096} {
		ties := make([]float64, n)
		spread := make([]float64, n)

		for i := range n {
			ties[i] = pool[r.IntN(len(pool))]
			spread[i] = r.Float64() * 13
		}

		cases[fmt.Sprintf("%d with ties", n)] = ties
		cases[fmt.Sprintf("%d spread", n)] = spread
	}

	for name, times := range cases {
		phases := make([]observation, len(times))
		for i, x := range times {
			phases[i] = observation{x, sums{float64(i), 0}}
		}

		want := slices.Clone(phases)
		slices.SortStableFunc(want, func(a, b observation) int { return cmp.Compare(a.time, b.time) })

		got := sortPhases(phases, make([]observation, len(phases)))
		if !slices.Equal(got, want) {
			t.Errorf("%s: sortPhases differs from a stable sort on time", name)
		}
	}
}
