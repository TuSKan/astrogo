package bls

import (
	"math"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/TuSKan/astrogo/timeseries"
	"github.com/TuSKan/astrogo/unit"
)

// TestWeakerBoxesLose takes every box of some folds, wrapping ones too, and holds
// weaker to what the box's fit says: it reports the box for no power that the fit
// reaches, and so for none when the fit has an error, nor when every prefix sum is
// as far off as slackFor allows. The light curves are ones that a difference of
// prefix sums tells little of, or a product of weights nothing.
func TestWeakerBoxesLose(t *testing.T) {
	t.Parallel()

	var r *rand.Rand

	normal := func(int) float64 { return 1 + r.NormFloat64() }
	even := func(int) float64 { return 1 }

	for name, tc := range map[string]struct {
		flux, sigma func(i int) float64
		// told is the least share of the boxes that weaker has to report for a power
		// a hundredth above theirs, or for any if they have no dip.
		told float64
	}{
		"plain":  {normal, even, 1},
		"a sine": {func(i int) float64 { return math.Sin(float64(i)) }, even, 1},
		// Every flux is taken from the first, so the sums are of ones, and the depths
		// of a millionth of a millionth.
		"tiny depths far from zero": {func(i int) float64 {
			if i == 0 {
				return 0
			}

			return 1 + 1e-12*r.NormFloat64()
		}, even, 0},
		// Their sum is next to nothing, and that of their sizes is not.
		"fluxes that cancel": {func(i int) float64 {
			if i == 0 || i == 249 {
				return 0
			}

			return math.Copysign(math.Pi, float64(i%2)-.5) * (1 + 1e-13*r.NormFloat64())
		}, even, 0},
		// A box of these has a weight that is lost in the others', and the power to win.
		"light measurements of large fluxes": {func(i int) float64 {
			if i%10 == 5 {
				return 1e18 * r.NormFloat64()
			}

			return r.NormFloat64()
		}, func(i int) float64 {
			if i%10 == 5 {
				return 1
			}

			return 1e-9
		}, 0},
		// Boxes of one of these have weights on both sides of the least that weaker
		// works with.
		"light measurements by degrees": {func(i int) float64 {
			if i%10 == 5 {
				return -1e18 * math.Pow(2, float64(8+i/10))
			}

			return r.NormFloat64()
		}, func(i int) float64 {
			if i%10 == 5 {
				return math.Pow(2, float64(8+i/10)/2)
			}

			return 1
		}, 0},
		"a few measurements outweigh the rest":  {normal, func(int) float64 { return math.Pow(10, -9*r.Float64()) }, 0},
		"weights that vanish when multiplied":   {func(int) float64 { return 1e150 * r.NormFloat64() }, func(int) float64 { return 1e150 }, 0},
		"weights that overflow when multiplied": {func(int) float64 { return 1e-150 * r.NormFloat64() }, func(int) float64 { return 1e-150 }, 0},
		"powers near the largest float64":       {func(int) float64 { return 1e204 * r.NormFloat64() }, func(int) float64 { return 1e50 }, 0},
		"powers beyond it":                      {func(int) float64 { return 1e200 * r.NormFloat64() }, even, 0},
	} {
		// Each case's own, as a map has no order.
		r = rand.New(rand.NewPCG(1404, 40))

		var c timeseries.LightCurve

		for i := range 250 {
			c.TimeOffsets = append(c.TimeOffsets, unit.Days(40*r.Float64()))
			c.Flux = append(c.Flux, tc.flux(i))
			c.FluxSigma = append(c.FluxSigma, tc.sigma(i))
		}

		data, _, err := observations(c)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}

		o := newOrder(len(data))
		o.fold(data, 3, .001)

		// Differences of these are off by up to the slack.
		off := o
		off.prefix = slices.Clone(o.prefix)

		for i := range off.prefix {
			side := float64(r.IntN(2)) - .5
			off.prefix[i] = off.prefix[i].plus(sums{side * o.slack.weight, side * o.slack.flux})
		}

		n, boxes, told := o.groups, 0, 0

		for lo := range n {
			for hi := lo + 1; hi < lo+n; hi++ {
				inner, outer := o.sides(lo, hi)

				depth, power, err := fit(inner, outer, unit.Days(3))
				if err != nil {
					power = math.MaxFloat64
				}

				for _, p := range []float64{power, math.Nextafter(power, 0), power / 2, power / 1e6, 1} {
					if (depth > 0 || err != nil) && p <= power && (o.weaker(lo, hi, p) || off.weaker(lo, hi, p)) {
						t.Fatalf("%s: the box from %d to %d of %d has power %g, error %v, and is reported as weaker than %g",
							name, lo, hi, n, power, err, p)
					}
				}

				for _, p := range []float64{0, 1 / (2 * widest), 2 * widest, math.Inf(1), math.NaN()} {
					if o.weaker(lo, hi, p) {
						t.Fatalf("%s: a box is reported as weaker than %g, which no product is safe with", name, p)
					}
				}

				if boxes++; err == nil && o.weaker(lo, hi, max(1.01*power, 1e-6)) {
					told++
				}
			}
		}

		if float64(told) < tc.told*float64(boxes) {
			t.Errorf("%s: %d of %d boxes are told from one a hundredth more powerful, want a share of %g", name, told, boxes, tc.told)
		}
	}
}

// TestSlackIsInfiniteWhereAProductIsNotSafe holds slackFor to the range that weaker
// can work in.
func TestSlackIsInfiniteWhereAProductIsNotSafe(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		weight, absolute float64
		safe             bool
	}{
		{1, 1, true},
		{widest, widest, true},
		{1 / widest, 0, true},
		{2 * widest, 1, false},
		{1 / (2 * widest), 1, false},
		{0, 0, false},
		{1, 2 * widest, false},
		{math.NaN(), 1, false},
		{1, math.NaN(), false},
	} {
		s := slackFor(tc.weight, tc.absolute)
		if want := (sums{0x1p-40 * tc.weight, 0x1p-40 * tc.absolute}); tc.safe && s != want {
			t.Errorf("slackFor(%g, %g) = %v, want %v", tc.weight, tc.absolute, s, want)
		}

		if !tc.safe && (!math.IsInf(s.weight, 1) || !math.IsInf(s.flux, 1)) {
			t.Errorf("slackFor(%g, %g) = %v, want infinities", tc.weight, tc.absolute, s)
		}
	}
}
