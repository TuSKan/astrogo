package boxfit

import (
	"math"
	"slices"
	"testing"
)

func TestMedianAndMAD(t *testing.T) {
	odd := []float64{3, 1, 2}
	if m := Median(odd); m != 2 || !slices.Equal(odd, []float64{3, 1, 2}) {
		t.Errorf("median %v of %v, want 2 with the input left in place", m, odd)
	}

	if m := Median([]float64{4, 1, 3, 2}); m != 2.5 {
		t.Errorf("even median %v, want the mean of the middle two, 2.5", m)
	}

	if m := MAD([]float64{1, 2, 3, 4, 100}); m != 1.4826 {
		t.Errorf("MAD %v, want 1.4826 times the median absolute deviation, 1", m)
	}
}

// TestSuccessiveScatter: the scatter of a line's successive differences is
// nothing, whatever its slope; differences alternating 1 and 2 lie 0.5 from
// their median, 1.5; fewer than two values have none.
func TestSuccessiveScatter(t *testing.T) {
	if s := SuccessiveScatter([]float64{1, 3, 5, 7, 9}); s != 0 {
		t.Errorf("a line's scatter is %v, want 0", s)
	}

	if s := SuccessiveScatter([]float64{1, 2, 4, 5, 7}); s != 1.4826*.5/math.Sqrt2 {
		t.Errorf("differences 1, 2, 1, 2: scatter %v, want 1.4826 × 0.5 / √2", s)
	}

	for _, xs := range [][]float64{nil, {1}} {
		if s := SuccessiveScatter(xs); s != 0 {
			t.Errorf("%v: scatter %v, want 0", xs, s)
		}
	}
}

func TestInvert3(t *testing.T) {
	m := [3][3]float64{{4, 7, 2}, {3, 6, 1}, {2, 5, 3}}

	inv, ok := invert3(m)
	if !ok {
		t.Fatal("a regular matrix was refused")
	}

	for i := range 3 {
		for j := range 3 {
			var s float64
			for k := range 3 {
				s += m[i][k] * inv[k][j]
			}

			want := 0.
			if i == j {
				want = 1
			}

			if math.Abs(s-want) > 1e-12 {
				t.Errorf("(M M⁻¹)[%d][%d] = %v, want %v", i, j, s, want)
			}
		}
	}

	if _, ok := invert3([3][3]float64{{1, 2, 3}, {2, 4, 6}, {1, 1, 1}}); ok {
		t.Error("a singular matrix was inverted")
	}
}

// sampledOverlap is the fraction of an exposure centered at x that a dip of
// the given duration centered at zero covers, by sampling, independently of
// Overlap's formula.
func sampledOverlap(x, exposure, duration float64) float64 {
	const n = 100000

	in := 0

	for i := range n {
		if s := x - exposure/2 + exposure*(float64(i)+.5)/n; math.Abs(s) < duration/2 {
			in++
		}
	}

	return float64(in) / n
}

func TestOverlap(t *testing.T) {
	for _, tc := range []struct{ x, exposure, duration float64 }{
		{0, 1, 4}, {1.5, 1, 4}, {2, 1, 4}, {2.4, 1, 4}, {3, 1, 4}, {-1.75, 1, 4}, {0, 6, 2}, {2.5, 6, 2}, {-3.9, 6, 2},
	} {
		if got, want := Overlap(tc.x, tc.exposure, tc.duration), sampledOverlap(tc.x, tc.exposure, tc.duration); math.Abs(got-want) > 1e-4 {
			t.Errorf("Overlap(%g, %g, %g) = %v, want %v", tc.x, tc.exposure, tc.duration, got, want)
		}
	}
}

// TestDepth: a dip over a line is recovered exactly with its formal error
// when the fit is perfect; an error under the floor, missing or not positive
// is raised to it; a line the fit cannot follow inflates the error; and a
// design without a box is refused.
func TestDepth(t *testing.T) {
	x := []float64{-6, -5, -4, -3, -2, -1, 0, 1, 2, 3, 4, 5, 6}
	box := make([]float64, len(x))
	flux := make([]float64, len(x))
	sigma := make([]float64, len(x))

	for i, v := range x {
		box[i] = Overlap(v, 1, 3)
		flux[i] = 2 + .3*v/6 - .01*box[i]
		sigma[i] = .001
	}

	depth, depthSigma, inflation, ok := Depth(x, box, flux, sigma, 0, 6)
	if !ok || math.Abs(depth-.01) > 1e-13 || inflation != 1 || !(depthSigma > 0) {
		t.Fatalf("depth %v ± %v, inflation %v, ok %v: want 0.01 exactly, uninflated", depth, depthSigma, inflation, ok)
	}

	// Every error raised to a floor ten times larger scales the formal
	// error tenfold, and a missing, infinite or negative one is the floor.
	floored := slices.Clone(sigma)
	floored[0], floored[1], floored[2] = math.NaN(), math.Inf(1), -1

	if _, s, _, _ := Depth(x, box, flux, floored, .01, 6); math.Abs(s/depthSigma-10) > 1e-9 {
		t.Errorf("errors floored at 0.01: depth error %v, want ten times %v", s, depthSigma)
	}

	curved := slices.Clone(flux)
	for i, v := range x {
		curved[i] += .01 * (v / 6) * (v / 6)
	}

	if _, s, inf, _ := Depth(x, box, curved, sigma, 0, 6); !(inf > 1) || math.Abs(s-depthSigma*math.Sqrt(inf)) > 1e-15 {
		t.Errorf("a curve: depth error %v, inflation %v, want %v × √inflation", s, inf, depthSigma)
	}

	if _, _, _, ok := Depth(x, make([]float64, len(x)), flux, sigma, 0, 6); ok {
		t.Error("a design without a box was fitted")
	}
}
