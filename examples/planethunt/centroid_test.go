package main

import (
	"math"
	"testing"
)

func TestLineFit(t *testing.T) {
	x, y := []float64{0, 1, 2}, []float64{1, 3, 2}

	// Least squares through all three: slope 1/2, intercept 3/2.
	if a, b := lineFit(x, y, []int{0, 1, 2}); math.Abs(a-1.5) > 1e-15 || math.Abs(b-.5) > 1e-15 {
		t.Errorf("all rows: %g + %g x, want 1.5 + 0.5 x", a, b)
	}

	// Only the rows given: the line through (0, 1) and (2, 2).
	if a, b := lineFit(x, y, []int{0, 2}); math.Abs(a-1) > 1e-15 || math.Abs(b-.5) > 1e-15 {
		t.Errorf("rows 0 and 2: %g + %g x, want 1 + 0.5 x", a, b)
	}
}

func TestMeanAndError(t *testing.T) {
	// The sample standard deviation of 1, 2, 3, 4 is √(5/3).
	if m, s := meanAndError([]float64{1, 2, 3, 4}); m != 2.5 || math.Abs(s-math.Sqrt(5./3)/2) > 1e-15 {
		t.Errorf("got %g ± %g, want 2.5 ± %g", m, s, math.Sqrt(5./3)/2)
	}
}

func TestCentroidSourceChi2(t *testing.T) {
	c := centroidShift{Depth: .01, Center: [2]float64{2, 1}, Shift: [2]float64{-.01, 0}, ShiftSigma: [2]float64{.005, .005}}
	c.NoShiftChi2 = c.chi2([2]float64{})

	// A dip on a source a column right of the center pulls the centroid a
	// hundredth of a column left, as measured; one a column left pushes it
	// right, 4σ off.
	c.addSource("right", [2]float64{3, 1})
	c.addSource("left", [2]float64{1, 1})
	c.addSource("above", [2]float64{2, 3})

	want := []centroidSource{
		{"right", [2]float64{3, 1}, [2]float64{-.01, 0}, 0},
		{"left", [2]float64{1, 1}, [2]float64{.01, 0}, 16},
		{"above", [2]float64{2, 3}, [2]float64{0, -.02}, 4 + 16},
	}

	for i, w := range want {
		s := c.Sources[i]
		if s.Name != w.Name || s.Pixel != w.Pixel || math.Abs(s.Predicted[0]-w.Predicted[0]) > 1e-15 ||
			math.Abs(s.Predicted[1]-w.Predicted[1]) > 1e-15 || math.Abs(s.Chi2-w.Chi2) > 1e-9 {
			t.Errorf("source %d = %+v, want %+v", i, s, w)
		}
	}

	if math.Abs(c.NoShiftChi2-4) > 1e-12 {
		t.Errorf("no-shift χ² = %g, want 4", c.NoShiftChi2)
	}
}

// centroidStamp is a 2×3 stamp from BKJD 200 for days, 0.02 day apart:
// star A of 100 e-/s in pixel 0 (column 0, row 0), star B of 300 in pixel 5
// (column 2, row 1), 10 in pixels 1, 2 and 4, and −5 in pixel 3. A dips by
// dips[n] e-/s within 1.5 hours of transit n of e; pixel 4 is missing from
// one exposure.
func centroidStamp(days float64, e ephemeris, dips []float64) targetPixels {
	tp := targetPixels{Rows: 2, Columns: 3}

	for i := 0; 200+.02*float64(i) < 200+days; i++ {
		btjd := 200 + .02*float64(i) + bkjdToBTJD
		a := 100.0

		if p := phase(btjd, e); math.Abs(p) < .0625 {
			a -= dips[int(math.Round((btjd-e.MidBTJD)/e.PeriodDays))]
		}

		tp.times = append(tp.times, btjd)
		tp.flux = append(tp.flux, []float64{a, 10, 10, -5, 10, 300})
		tp.sigma = append(tp.sigma, []float64{1, 1, 1, 1, 1, 1})
	}

	tp.flux[3][4] = math.NaN()

	return tp
}

// TestCentroidShiftOf works the test by hand. Pixels 3 (a negative median)
// and 4 (missing once) are left out, so the summed flux is 420 e-/s with
// its centroid at column 630/420 = 1.5 and row 300/420. When A dips by d,
// the sum dips by d/420 and the centroid moves to 630/(420 − d) and
// 300/(420 − d).
func TestCentroidShiftOf(t *testing.T) {
	e := ephemeris{"given", 3.3, 201 + bkjdToBTJD, 3}
	dips := []float64{8, 10, 12}

	c, ok := centroidShiftOf(centroidStamp(8, e, dips), e)
	if !ok || c.Events != 3 || c.Pixels != 4 {
		t.Fatalf("events %d, pixels %d (%v), want 3 and 4", c.Events, c.Pixels, ok)
	}

	stats := func(f func(d float64) float64) (mean, sigma float64) {
		var v [3]float64
		for i, d := range dips {
			v[i] = f(d)
		}

		mean = (v[0] + v[1] + v[2]) / 3
		ss := (v[0]-mean)*(v[0]-mean) + (v[1]-mean)*(v[1]-mean) + (v[2]-mean)*(v[2]-mean)

		return mean, math.Sqrt(ss/2) / math.Sqrt(3)
	}

	depth, depthSigma := stats(func(d float64) float64 { return d / 420 })
	sx, sxSigma := stats(func(d float64) float64 { return 630/(420-d) - 1.5 })
	sy, sySigma := stats(func(d float64) float64 { return 300/(420-d) - 300./420 })

	for _, v := range []struct {
		name      string
		got, want float64
	}{
		{"depth", c.Depth, depth}, {"depth sigma", c.DepthSigma, depthSigma},
		{"column shift", c.Shift[0], sx}, {"column shift sigma", c.ShiftSigma[0], sxSigma},
		{"row shift", c.Shift[1], sy}, {"row shift sigma", c.ShiftSigma[1], sySigma},
		{"center column", c.Center[0], 1.5}, {"center row", c.Center[1], 300. / 420},
	} {
		if math.Abs(v.got-v.want) > 1e-12*math.Max(1, math.Abs(v.want)) {
			t.Errorf("%s = %.15g, want %.15g", v.name, v.got, v.want)
		}
	}

	noShift := (sx/sxSigma)*(sx/sxSigma) + (sy/sySigma)*(sy/sySigma)
	if math.Abs(c.NoShiftChi2-noShift) > 1e-9*noShift {
		t.Errorf("no-shift χ² = %g, want %g", c.NoShiftChi2, noShift)
	}

	// Two transits are not enough.
	if _, ok := centroidShiftOf(centroidStamp(5, e, dips), e); ok {
		t.Error("two events made a centroid test")
	}

	// Nor is a stamp with no pixel to sum.
	tp := centroidStamp(8, e, dips)
	for i := range tp.flux {
		tp.flux[i] = []float64{-1, -1, -1, -1, -1, -1}
	}

	if _, ok := centroidShiftOf(tp, e); ok {
		t.Error("a stamp with no positive pixel made a centroid test")
	}
}

// TestCentroidShiftSelection changes the stamp only where the test must not
// look, and finds it as it was. Star A is raised to 150 e-/s between 0.4
// duration and half a duration plus 0.03 day from each midpoint, neither in
// transit nor out of it, and from 0.4 to 0.5 day, outside the window. Every
// pixel around the second transit is scaled by 1.1, which leaves its
// fractional dip and centroid alone. Star B is doubled in the first
// exposure, far from any transit, which leaves the median centroid alone.
func TestCentroidShiftSelection(t *testing.T) {
	e := ephemeris{"given", 3.3, 201 + bkjdToBTJD, 3}
	dips := []float64{8, 10, 12}
	want, _ := centroidShiftOf(centroidStamp(8, e, dips), e)

	tp := centroidStamp(8, e, dips)
	for i, btjd := range tp.times {
		if math.Abs(btjd-bkjdToBTJD-204.3) < .4 {
			for k := range tp.flux[i] {
				tp.flux[i][k] *= 1.1
			}
		}

		if p := math.Abs(phase(btjd, e)); (p >= .05 && p <= .0925) || (p >= .4 && p < .5) {
			tp.flux[i][0] = 150
		}
	}

	tp.flux[0][5] = 600

	got, ok := centroidShiftOf(tp, e)
	if !ok || got.Events != 3 {
		t.Fatalf("events %d (%v), want 3", got.Events, ok)
	}

	for _, v := range [][2]float64{
		{got.Depth, want.Depth}, {got.DepthSigma, want.DepthSigma},
		{got.Shift[0], want.Shift[0]}, {got.Shift[1], want.Shift[1]},
		{got.ShiftSigma[0], want.ShiftSigma[0]}, {got.ShiftSigma[1], want.ShiftSigma[1]},
		{got.Center[0], want.Center[0]}, {got.Center[1], want.Center[1]},
	} {
		if math.Abs(v[0]-v[1]) > 1e-12*math.Abs(v[1]) {
			t.Errorf("got %+v, want %+v", got, want)

			break
		}
	}
}

// TestCentroidShiftEventBounds: an event needs two exposures within 0.4
// duration of the midpoint and eight more than half a duration and 0.03 day
// from it, within 0.4 day. Thinning the second of four transits shows each
// bound.
func TestCentroidShiftEventBounds(t *testing.T) {
	e := ephemeris{"given", 3.3, 201 + bkjdToBTJD, 3}
	full := centroidStamp(11.4, e, []float64{8, 10, 12, 9})

	// thin keeps, of the exposures within 0.4 day of BKJD 204.3 that pick
	// accepts, the first n.
	thin := func(pick func(dt float64) bool, n int) targetPixels {
		seen := 0

		return keepRows(full, func(t float64) bool {
			if dt := t - 204.3; math.Abs(dt) < .4 && pick(dt) {
				seen++

				return seen <= n
			}

			return true
		})
	}

	in := func(dt float64) bool { return math.Abs(dt) < .05 }
	out := func(dt float64) bool { return math.Abs(dt) > .0925 }

	for _, c := range []struct {
		name   string
		tp     targetPixels
		events int
	}{
		{"every exposure", full, 4},
		{"2 in transit", thin(in, 2), 4},
		{"1 in transit", thin(in, 1), 3},
		{"8 out of transit", thin(out, 8), 4},
		{"7 out of transit", thin(out, 7), 3},
	} {
		if got, _ := centroidShiftOf(c.tp, e); got.Events != c.events {
			t.Errorf("%s: %d events, want %d", c.name, got.Events, c.events)
		}
	}
}
