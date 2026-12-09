package pixel

import (
	"errors"
	"math"
	"testing"

	"github.com/TuSKan/astrogo/unit"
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

func TestCentroidChi2(t *testing.T) {
	c := CentroidShift{Shift: [2]float64{-.01, 0}, ShiftSigma: [2]float64{.005, .005}}

	for _, v := range []struct {
		predicted [2]float64
		want      float64
	}{{[2]float64{-.01, 0}, 0}, {[2]float64{.01, 0}, 16}, {[2]float64{0, -.02}, 4 + 16}, {[2]float64{}, 4}} {
		if got := c.chi2(v.predicted); math.Abs(got-v.want) > 1e-9 {
			t.Errorf("χ² against %v = %g, want %g", v.predicted, got, v.want)
		}
	}
}

// centroidStamp is a 2×3 stamp from day 200 for days, 0.02 day apart: star A
// of 100 e⁻/s in pixel 0 (column 0, row 0), star B of 300 in pixel 5 (column
// 2, row 1), 10 in pixels 1, 2 and 4, and −5 in pixel 3. A dips by dips[n]
// e⁻/s within 1.5 hours of transit n of testEphemeris; pixel 4 is missing
// from one exposure.
func centroidStamp(days float64, dips []float64) Stamp {
	s := Stamp{Rows: 2, Columns: 3}

	for i := 0; 200+.02*float64(i) < 200+days; i++ {
		day := 200 + .02*float64(i)
		a := 100.0

		if math.Abs(phaseDays(day, testEphemeris)) < .0625 {
			a -= dips[int(math.Round((day-201)/3.3))]
		}

		s.TimeOffsets = append(s.TimeOffsets, unit.Days(day))
		s.Flux = append(s.Flux, []float64{a, 10, 10, -5, 10, 300})
		s.FluxSigma = append(s.FluxSigma, []float64{1, 1, 1, 1, 1, 1})
	}

	s.Flux[3][4] = math.NaN()

	return s
}

// TestCentroid works the test by hand. Pixels 3 (a negative median) and 4
// (missing once) are left out, so the summed flux is 420 e⁻/s with its
// centroid at column 630/420 = 1.5 and row 300/420. When A dips by d, the
// sum dips by d/420 and the centroid moves to 630/(420 − d) and
// 300/(420 − d).
func TestCentroid(t *testing.T) {
	dips := []float64{8, 10, 12}
	sources := [][2]float64{{0, 0}, {2, 1}, {1, 0}}

	c, err := Centroid(centroidStamp(8, dips), testEphemeris, sources)
	if err != nil || c.Events != 3 || c.Pixels != 4 {
		t.Fatalf("events %d, pixels %d (%v), want 3 and 4", c.Events, c.Pixels, err)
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

	square := func(x float64) float64 { return x * x }

	noShift := square(sx/sxSigma) + square(sy/sySigma)
	if math.Abs(c.NoShiftChi2-noShift) > 1e-9*noShift {
		t.Errorf("no-shift χ² = %g, want %g", c.NoShiftChi2, noShift)
	}

	// Each source's predicted shift is −Depth·(x − Center), in the order the
	// sources were given.
	if len(c.Sources) != len(sources) {
		t.Fatalf("%d sources scored, want %d", len(c.Sources), len(sources))
	}

	for i, at := range sources {
		px, py := -depth*(at[0]-1.5), -depth*(at[1]-300./420)
		chi2 := square((sx-px)/sxSigma) + square((sy-py)/sySigma)

		if got := c.Sources[i]; math.Abs(got.Predicted[0]-px) > 1e-12 || math.Abs(got.Predicted[1]-py) > 1e-12 ||
			math.Abs(got.Chi2-chi2) > 1e-9*chi2 {
			t.Errorf("source %d at %v: %+v, want shift [%g %g] with χ² %g", i, at, got, px, py, chi2)
		}
	}

	// A, which dips, accounts for the shift far better than B or no shift.
	if a := c.Sources[0].Chi2; a >= c.Sources[1].Chi2/100 || a >= c.NoShiftChi2/100 {
		t.Errorf("χ² of A %g, of B %g, of no shift %g", a, c.Sources[1].Chi2, c.NoShiftChi2)
	}

	// Two transits are not enough.
	if _, err := Centroid(centroidStamp(5, dips), testEphemeris, nil); !errors.Is(err, ErrNotMeasured) {
		t.Errorf("two events: error %v, want ErrNotMeasured", err)
	} else {
		t.Logf("two events: %v", err)
	}

	// Nor is a stamp with no pixel to sum.
	s := centroidStamp(8, dips)
	for i := range s.Flux {
		s.Flux[i] = []float64{-1, -1, -1, -1, -1, -1}
	}

	if _, err := Centroid(s, testEphemeris, nil); !errors.Is(err, ErrNotMeasured) {
		t.Errorf("no positive pixel: error %v, want ErrNotMeasured", err)
	} else {
		t.Logf("no positive pixel: %v", err)
	}
}

// TestCentroidSelection changes the stamp only where the test must not look,
// and finds it as it was. Star A is raised to 150 e⁻/s between 0.4 duration
// and half a duration plus 0.03 day from each midpoint, neither in transit
// nor out of it, and from 0.4 to 0.5 day, outside the window. Every pixel
// around the second transit is scaled by 1.1, which leaves its fractional dip
// and centroid alone. Star B is doubled in the first exposure, far from any
// transit, which leaves the median centroid alone.
func TestCentroidSelection(t *testing.T) {
	dips := []float64{8, 10, 12}
	want, _ := Centroid(centroidStamp(8, dips), testEphemeris, nil)

	s := centroidStamp(8, dips)
	for i, ti := range s.TimeOffsets {
		if math.Abs(ti.Days()-204.3) < .4 {
			for k := range s.Flux[i] {
				s.Flux[i][k] *= 1.1
			}
		}

		if p := math.Abs(phaseDays(ti.Days(), testEphemeris)); (p >= .05 && p <= .0925) || (p >= .4 && p < .5) {
			s.Flux[i][0] = 150
		}
	}

	s.Flux[0][5] = 600

	got, err := Centroid(s, testEphemeris, nil)
	if err != nil || got.Events != 3 {
		t.Fatalf("events %d (%v), want 3", got.Events, err)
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

// TestCentroidEventBounds: an event needs two exposures within 0.4 duration
// of the midpoint and eight more than half a duration and 0.03 day from it,
// within 0.4 day. Thinning the second of four transits shows each bound.
func TestCentroidEventBounds(t *testing.T) {
	full := centroidStamp(11.4, []float64{8, 10, 12, 9})

	// thin keeps, of the exposures within 0.4 day of day 204.3 that pick
	// accepts, the first n.
	thin := func(pick func(dt float64) bool, n int) Stamp {
		seen := 0

		return keep(full, func(t float64) bool {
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
		s      Stamp
		events int
	}{
		{"every exposure", full, 4},
		{"2 in transit", thin(in, 2), 4},
		{"1 in transit", thin(in, 1), 3},
		{"8 out of transit", thin(out, 8), 4},
		{"7 out of transit", thin(out, 7), 3},
	} {
		if got, err := Centroid(c.s, testEphemeris, nil); err != nil || got.Events != c.events {
			t.Errorf("%s: %d events (%v), want %d", c.name, got.Events, err, c.events)
		}
	}
}
