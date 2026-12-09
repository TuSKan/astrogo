package pixel

import (
	"cmp"
	"errors"
	"math"
	"slices"
	"testing"

	"github.com/TuSKan/astrogo/unit"
)

// boxStamp is a 1×2 stamp exposed every Kepler long cadence from day 200 for
// days: pixel 0 dips by 7 e⁻/s in each transit of testEphemeris and pixel 1
// is flat, both on a slope, each with an error of 1.
func boxStamp(days float64) Stamp {
	const depth = 7

	s := Stamp{Rows: 1, Columns: 2}

	for t := 200.0; t < 200+days; t += exposureDays {
		dip := depth * sampledOverlap(phaseDays(t, testEphemeris), exposureDays, 3./24)
		s.TimeOffsets = append(s.TimeOffsets, unit.Days(t))
		s.Flux = append(s.Flux, []float64{1000 + 2*(t-200) - dip, 500 + (t - 200)})
		s.FluxSigma = append(s.FluxSigma, []float64{1, 1})
	}

	return s
}

// column is pixel k's values over the exposures.
func column(images [][]float64, k int) []float64 {
	v := make([]float64, len(images))
	for i, image := range images {
		v[i] = image[k]
	}

	return v
}

func TestDifference(t *testing.T) {
	exposure := unit.Days(exposureDays)

	img, err := Difference(boxStamp(8), exposure, testEphemeris)
	if err != nil || !slices.Equal(img.Cycles, []int{0, 1, 2}) || img.Rows != 1 || img.Columns != 2 {
		t.Fatalf("cycles = %v on %d × %d pixels (%v), want [0 1 2] on the stamp's 1 × 2", img.Cycles, img.Rows, img.Columns, err)
	}

	// Noiseless, each event recovers the dip, to the test box's 1e-4, and
	// the flat pixel nothing; the line takes the slope.
	for i := range img.Cycles {
		if d := img.EventDepths[i]; math.Abs(d[0]-7) > 1e-3 || math.Abs(d[1]) > 1e-9 {
			t.Errorf("event %d: depths %v, want [7 0]", i, d)
		}
	}

	if math.Abs(img.Depth[0]-7) > 1e-3 || math.Abs(img.Depth[1]) > 1e-9 || img.ValidPixels != 2 || !img.Valid[0] || !img.Valid[1] {
		t.Errorf("depth = %v, valid %v (%d)", img.Depth, img.Valid, img.ValidPixels)
	}

	if want := testMedian(column(boxStamp(8).Flux, 1)); img.Mean[1] != want || img.PointNoise[0] != 1 {
		t.Errorf("mean %v (pixel 1 want %g), point noise %v", img.Mean, want, img.PointNoise)
	}

	// A transit at the start of the data has too few exposures before it:
	// from day 200.95 the first event at 201 is skipped.
	s := boxStamp(8)
	s.TimeOffsets, s.Flux, s.FluxSigma = s.TimeOffsets[47:], s.Flux[47:], s.FluxSigma[47:]

	if img, err := Difference(s, exposure, testEphemeris); err != nil || !slices.Equal(img.Cycles, []int{1, 2}) {
		t.Errorf("late start: cycles %v (%v), want [1 2]", img.Cycles, err)
	}

	// One event makes no difference image.
	if _, err := Difference(boxStamp(3), exposure, testEphemeris); !errors.Is(err, ErrNotMeasured) {
		t.Errorf("one event: error %v, want ErrNotMeasured", err)
	} else {
		t.Logf("one event: %v", err)
	}

	// Noise its errors understate raises a pixel's error, through the noise
	// floor or the fit's χ²: pixel 1's alternating noise at least doubles
	// it, where an error of 1 is honest for pixel 0.
	s = boxStamp(8)
	for i := range s.Flux {
		s.Flux[i][1] += 2 * float64(i%2*2-1)
	}

	img, _ = Difference(s, exposure, testEphemeris)
	if img.Sigma[1] < 1.5*img.Sigma[0] {
		t.Errorf("noisy pixel's error %g is not above the quiet one's %g", img.Sigma[1], img.Sigma[0])
	}
}

// TestDifferenceEventBounds holds each event rule at its bound, on the
// transit at day 204.3: at least 15 exposures within 0.4 day of the midpoint,
// two overlapping the box, and four each more than a duration before and
// after it.
func TestDifferenceEventBounds(t *testing.T) {
	exposure := unit.Days(exposureDays)
	full := boxStamp(8)

	// window keeps, of the 40 exposures within 0.4 day of the second
	// transit, the first box of the 7 overlapping the box, the first between
	// of the 5 outside it but within a duration of the midpoint, and the
	// first before and after of the 14 more than a duration before and
	// after it.
	window := func(box, between, before, after int) Stamp {
		var inBox, near, early, late int

		return keep(full, func(t float64) bool {
			switch x := t - 204.3; {
			case math.Abs(x) >= .4:
				return true
			case math.Abs(x) < (3./24+exposureDays)/2:
				inBox++

				return inBox <= box
			case x < -3./24:
				early++

				return early <= before
			case x > 3./24:
				late++

				return late <= after
			default:
				near++

				return near <= between
			}
		})
	}

	for _, c := range []struct {
		name                        string
		box, between, before, after int
		want                        []int
	}{
		{"the whole window", 7, 5, 14, 14, []int{0, 1, 2}},
		{"15 in the window", 7, 0, 4, 4, []int{0, 1, 2}},
		{"14 in the window", 6, 0, 4, 4, []int{0, 2}},
		{"2 in the box", 2, 5, 14, 14, []int{0, 1, 2}},
		{"1 in the box", 1, 5, 14, 14, []int{0, 2}},
		{"4 before", 7, 5, 4, 14, []int{0, 1, 2}},
		{"3 before", 7, 5, 3, 14, []int{0, 2}},
		{"4 after", 7, 5, 14, 4, []int{0, 1, 2}},
		{"3 after", 7, 5, 14, 3, []int{0, 2}},
	} {
		img, err := Difference(window(c.box, c.between, c.before, c.after), exposure, testEphemeris)
		if err != nil || !slices.Equal(img.Cycles, c.want) {
			t.Errorf("%s: cycles %v (%v), want %v", c.name, img.Cycles, err, c.want)
		}
	}

	// An exposure 0.4 day or more from the midpoint is outside the window:
	// one just beyond it, a thousand e⁻/s high, leaves the depth alone.
	s := boxStamp(8)
	for i, t := range s.TimeOffsets {
		if x := t.Days() - 204.3; x >= .4 && x < .4+exposureDays {
			s.Flux[i][0] += 1000
		}
	}

	if img, _ := Difference(s, exposure, testEphemeris); math.Abs(img.EventDepths[1][0]-7) > 1e-3 {
		t.Errorf("an outlier beyond the window moved the depth to %g", img.EventDepths[1][0])
	}
}

// TestDifferenceNoiseFloor: each error is raised to the scatter of the
// window's successive differences, 1.4826 times their median absolute
// deviation, over √2, and an error above that is kept. Pixel 1 carries
// anticorrelated noise, whose successive differences scatter more than the
// noise about the fit, so the fit's χ² never inflates an error and the floor
// alone sets it.
func TestDifferenceNoiseFloor(t *testing.T) {
	exposure := unit.Days(exposureDays)

	noisy := func(sigma float64) Stamp {
		s := boxStamp(8)
		for i := range s.Flux {
			s.Flux[i][1] += 4 * (splitmix(uint64(i)+1) - splitmix(uint64(i)))
			s.FluxSigma[i] = []float64{1, sigma}
		}

		return s
	}

	floored, _ := Difference(noisy(1e-6), exposure, testEphemeris)
	kept, _ := Difference(noisy(100), exposure, testEphemeris)
	s := noisy(1)

	for j, n := range floored.Cycles {
		var window []float64

		for i, t := range s.TimeOffsets {
			if math.Abs(t.Days()-(201+3.3*float64(n))) < .4 {
				window = append(window, s.Flux[i][1])
			}
		}

		diffs := make([]float64, len(window)-1)
		for i := range diffs {
			diffs[i] = window[i+1] - window[i]
		}

		m := testMedian(diffs)
		for i := range diffs {
			diffs[i] = math.Abs(diffs[i] - m)
		}

		floor := 1.4826 * testMedian(diffs) / math.Sqrt2
		if got := floored.EventSigmas[j][1] / kept.EventSigmas[j][1]; math.Abs(got-floor/100) > 1e-9*floor/100 {
			t.Errorf("event %d: floored over kept error %g, want the floor %g over 100", n, got, floor)
		}
	}
}

// TestDifferencePixelEvents: a pixel needs 12 measured exposures in an
// event's window. Pixel 1, missing from the 28 of the 40 around the second
// transit farthest from its midpoint, is measured there; missing from 29, it
// is not, though it stays usable, measured in 363 of the 392 exposures.
func TestDifferencePixelEvents(t *testing.T) {
	exposure := unit.Days(exposureDays)

	for missing, measured := range map[int]bool{28: true, 29: false} {
		s := boxStamp(8)

		var window []int

		for i, t := range s.TimeOffsets {
			if math.Abs(t.Days()-204.3) < .4 {
				window = append(window, i)
			}
		}

		slices.SortFunc(window, func(a, b int) int {
			return cmp.Compare(math.Abs(s.TimeOffsets[b].Days()-204.3), math.Abs(s.TimeOffsets[a].Days()-204.3))
		})

		for _, i := range window[:missing] {
			s.Flux[i][1] = math.NaN()
		}

		img, _ := Difference(s, exposure, testEphemeris)
		if got := !math.IsNaN(img.EventDepths[1][1]); got != measured || !img.Valid[1] {
			t.Errorf("missing from %d: measured %v, valid %v; want measured %v", missing, got, img.Valid[1], measured)
		}
	}
}

// TestDifferenceScreensPixels: a pixel missing from more than a tenth of the
// exposures is not fitted, and one measured enough but missing from an
// event's window is fitted where it has twelve exposures.
func TestDifferenceScreensPixels(t *testing.T) {
	exposure := unit.Days(exposureDays)

	s := boxStamp(8)
	for i := range s.Flux {
		if i%9 == 0 {
			s.Flux[i][1] = math.NaN()
		}
	}

	img, _ := Difference(s, exposure, testEphemeris)
	if img.Valid[1] || !math.IsNaN(img.Depth[1]) || !img.Valid[0] || img.ValidPixels != 1 {
		t.Errorf("a pixel missing from 1 in 9 exposures: valid %v (%d), depth %v", img.Valid, img.ValidPixels, img.Depth)
	}

	// Its median flux is over the exposures that measured it.
	measured := slices.DeleteFunc(column(s.Flux, 1), math.IsNaN)
	if img.Mean[1] != testMedian(measured) {
		t.Errorf("mean of a pixel with gaps = %g, want %g", img.Mean[1], testMedian(measured))
	}

	// The point noise is the median error, at least 1 e⁻/s.
	s = boxStamp(8)
	for i := range s.FluxSigma {
		s.FluxSigma[i] = []float64{2, .5}
	}

	if img, _ := Difference(s, exposure, testEphemeris); img.PointNoise[0] != 2 || img.PointNoise[1] != 1 {
		t.Errorf("point noise %v, want [2 1]", img.PointNoise)
	}

	// A pixel never measured has no mean and no point noise.
	s = boxStamp(8)
	for i := range s.Flux {
		s.Flux[i][1], s.FluxSigma[i][1] = math.NaN(), math.NaN()
	}

	if img, _ := Difference(s, exposure, testEphemeris); !math.IsNaN(img.Mean[1]) || !math.IsNaN(img.PointNoise[1]) || img.Valid[1] {
		t.Errorf("an unmeasured pixel: mean %g, point noise %g, valid %v", img.Mean[1], img.PointNoise[1], img.Valid[1])
	}

	// Pixel 1 has only 11 finite exposures with a positive error within 0.4
	// day of the second transit, at day 204.3.
	s = boxStamp(8)

	kept := 0

	for i, t := range s.TimeOffsets {
		if math.Abs(t.Days()-204.3) < .4 {
			if kept++; kept > 11 {
				s.FluxSigma[i][1] = 0
			}
		}
	}

	img, _ = Difference(s, exposure, testEphemeris)
	if !math.IsNaN(img.EventDepths[1][1]) || math.IsNaN(img.EventDepths[0][1]) || !img.Valid[1] {
		t.Errorf("event depths %v, valid %v", img.EventDepths, img.Valid)
	}
}

func TestCombine(t *testing.T) {
	nan := math.NaN()
	img := DifferenceImage{
		EventDepths: [][]float64{{1, 1, 5}, {3, 3, 5}, {nan, nan, 5}},
		EventSigmas: [][]float64{{1, 1, 1}, {2, 1, 1}, {nan, nan, 1}},
	}

	img.combine([]bool{true, true, false})

	// Pixel 0: weights 1 and 1/4 give 1.4 ± √0.8, and the events' scatter,
	// divided by N − 1 = 2 for all three events, gives less. Pixel 1: equal
	// weights give 2 ± √0.5, and the scatter √0.75.
	for k, want := range [][2]float64{{1.4, math.Sqrt(.8)}, {2, math.Sqrt(.75)}, {5, math.Sqrt(1. / 3)}} {
		if math.Abs(img.Depth[k]-want[0]) > 1e-12 || math.Abs(img.Sigma[k]-want[1]) > 1e-12 {
			t.Errorf("pixel %d: %g ± %g, want %g ± %g", k, img.Depth[k], img.Sigma[k], want[0], want[1])
		}
	}

	if !slices.Equal(img.Valid, []bool{true, true, false}) || img.ValidPixels != 2 {
		t.Errorf("valid = %v (%d)", img.Valid, img.ValidPixels)
	}

	// A pixel no event measured has no depth.
	img = DifferenceImage{EventDepths: [][]float64{{nan}, {nan}}, EventSigmas: [][]float64{{nan}, {nan}}}
	if img.combine([]bool{true}); !math.IsNaN(img.Depth[0]) || img.Valid[0] || img.ValidPixels != 0 {
		t.Errorf("unmeasured pixel: %g, valid %v", img.Depth[0], img.Valid[0])
	}
}
