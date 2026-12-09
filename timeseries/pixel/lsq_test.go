package pixel

import (
	"math"
	"testing"
)

// invert3 inverts a 3×3 matrix by its cofactors, refusing a singular one: the
// normal equations' solution TestWeightedFit checks the QR fit against.
func invert3(m [3][3]float64) ([3][3]float64, bool) {
	var inv [3][3]float64

	for i := range 3 {
		for j := range 3 {
			a, b := (j+1)%3, (j+2)%3
			c, d := (i+1)%3, (i+2)%3
			inv[i][j] = m[a][c]*m[b][d] - m[a][d]*m[b][c]
		}
	}

	det := m[0][0]*inv[0][0] + m[0][1]*inv[1][0] + m[0][2]*inv[2][0]
	if det == 0 || !finite(det) {
		return inv, false
	}

	for i := range 3 {
		for j := range 3 {
			inv[i][j] /= det
		}
	}

	return inv, true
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

// TestWeightedFit: the QR fit is the weighted normal equations' solution,
// over the valid rows only, with their inverse for the covariance and the
// residuals as (model − data)/σ.
func TestWeightedFit(t *testing.T) {
	a := []float64{.1, .4, .35, .9, .2, .7, .05}
	b := []float64{1, -2, .5, 3, 0, 1.5, 9}
	data := []float64{2.1, -1.3, 1.7, 5.2, .4, 3.3, 100}
	sigma := []float64{.5, 1, 2, .7, 1.1, .9, 1}
	valid := []bool{true, true, true, true, true, true, false}
	ones := []float64{1, 1, 1, 1, 1, 1, 1}

	fit, ok := weightedFit([][]float64{a, b, ones}, data, sigma, valid)
	if !ok {
		t.Fatal("refused")
	}

	var normal [3][3]float64

	var rhs [3]float64

	for k := range 6 {
		w := 1 / (sigma[k] * sigma[k])
		x := [3]float64{a[k], b[k], 1}

		for i := range 3 {
			rhs[i] += w * x[i] * data[k]
			for j := range 3 {
				normal[i][j] += w * x[i] * x[j]
			}
		}
	}

	cov, _ := invert3(normal)

	var chi2 float64

	for i := range 3 {
		var beta float64
		for j := range 3 {
			beta += cov[i][j] * rhs[j]

			if math.Abs(fit.cov[i][j]-cov[i][j]) > 1e-12*math.Abs(cov[i][i]) {
				t.Errorf("cov[%d][%d] = %.15g, want %.15g", i, j, fit.cov[i][j], cov[i][j])
			}
		}

		if math.Abs(fit.beta[i]-beta) > 1e-12*max(1, math.Abs(beta)) {
			t.Errorf("beta[%d] = %.15g, want %.15g", i, fit.beta[i], beta)
		}
	}

	for k := range 6 {
		model := fit.beta[0]*a[k] + fit.beta[1]*b[k] + fit.beta[2]
		if want := (model - data[k]) / sigma[k]; math.Abs(fit.residuals[k]-want) > 1e-12 {
			t.Errorf("residual %d = %.15g, want %.15g", k, fit.residuals[k], want)
		}

		chi2 += fit.residuals[k] * fit.residuals[k]
	}

	if len(fit.residuals) != 6 || math.Abs(fit.chi2-chi2) > 1e-12*chi2 {
		t.Errorf("χ² = %v over %d residuals, want %v over 6", fit.chi2, len(fit.residuals), chi2)
	}

	for _, tc := range []struct {
		name    string
		columns [][]float64
		valid   []bool
	}{
		{"two rows for three columns", [][]float64{a, b, ones}, []bool{true, false, false, true, false, false, false}},
		{"proportional columns", [][]float64{a, {.2, .8, .7, 1.8, .4, 1.4, .1}, ones}, valid},
		{"a zero column", [][]float64{a, make([]float64, 7), ones}, valid},
	} {
		if _, ok := weightedFit(tc.columns, data, sigma, tc.valid); ok {
			t.Errorf("%s: fitted", tc.name)
		}
	}
}

// TestMinimize2: the minimum is found from afar on a curved valley, and on
// a bound, of one parameter or both, where the gradient pushes outward; a
// start outside the box is held to it, and an f that cannot be evaluated at
// the start is refused.
func TestMinimize2(t *testing.T) {
	wide := [2][2]float64{{-5, -5}, {5, 5}}
	half := [2][2]float64{{-.5, -.5}, {.5, .5}}

	for _, tc := range []struct {
		name   string
		f      func(x [2]float64) []float64
		start  [2]float64
		box    [2][2]float64
		want   [2]float64
		within float64
	}{
		{"Rosenbrock's valley", func(x [2]float64) []float64 { return []float64{10 * (x[1] - x[0]*x[0]), 1 - x[0]} },
			[2]float64{-1.2, 1}, wide, [2]float64{1, 1}, 1e-8},
		{"both bounds", func(x [2]float64) []float64 { return []float64{x[0] - 2, x[1] + 1} },
			[2]float64{}, half, [2]float64{.5, -.5}, 0},
		{"one bound", func(x [2]float64) []float64 { return []float64{x[0] - 2, x[1] - .1, x[0] * x[1]} },
			[2]float64{}, half, [2]float64{.5, .08}, 1e-10},
		{"a start outside", func(x [2]float64) []float64 { return []float64{x[0] + x[1], x[0] - x[1]} },
			[2]float64{3, -4}, half, [2]float64{}, 1e-10},
		{"a narrow valley across a bound", func(x [2]float64) []float64 { return []float64{x[0] - 2, (x[1] - 3*x[0]) / .001} },
			[2]float64{}, [2][2]float64{{-.5, -5}, {.5, 5}}, [2]float64{.5, 1.5}, 1e-10},
	} {
		got, ok := minimize2(func(x [2]float64) ([]float64, bool) { return tc.f(x), true }, tc.start, tc.box[0], tc.box[1])
		if !ok || math.Abs(got[0]-tc.want[0]) > tc.within || math.Abs(got[1]-tc.want[1]) > tc.within {
			t.Errorf("%s: %v (ok %v), want %v", tc.name, got, ok, tc.want)
		}
	}

	if _, ok := minimize2(func([2]float64) ([]float64, bool) { return nil, false }, [2]float64{}, half[0], half[1]); ok {
		t.Error("an f that cannot be evaluated was minimized")
	}
}

// TestMinimize2Edges: the first parameter alone free, at the second's bound;
// a parameter f does not depend on, damped by λ alone; a curvature that
// overflows, which takes no step; an f that fails beside the start, or at
// the start on its second evaluation; and a cost that falls at every one of
// 500 steps without stopping.
func TestMinimize2Edges(t *testing.T) {
	half := [2][2]float64{{-.5, -.5}, {.5, .5}}

	for _, tc := range []struct {
		name   string
		f      func(x [2]float64) []float64
		want   [2]float64
		within float64
	}{
		{"the first free", func(x [2]float64) []float64 { return []float64{x[0] - .1, x[1] - 2, x[0] * x[1]} },
			[2]float64{.08, .5}, 1e-10},
		{"a parameter f ignores", func(x [2]float64) []float64 { return []float64{x[0] - .3} }, [2]float64{.3, 0}, 1e-10},
		{"an overflowing curvature", func(x [2]float64) []float64 { return []float64{1e200 * x[0], x[1] - 1} },
			[2]float64{}, 0},
	} {
		got, ok := minimize2(func(x [2]float64) ([]float64, bool) { return tc.f(x), true }, [2]float64{}, half[0], half[1])
		if !ok || math.Abs(got[0]-tc.want[0]) > tc.within || math.Abs(got[1]-tc.want[1]) > tc.within {
			t.Errorf("%s: %v (ok %v), want %v", tc.name, got, ok, tc.want)
		}
	}

	beside := func(x [2]float64) ([]float64, bool) { return []float64{x[0] - .2, x[1]}, x[0] <= 0 }
	if _, ok := minimize2(beside, [2]float64{}, half[0], half[1]); ok {
		t.Error("an f failing beside the start was minimized")
	}

	calls := 0
	second := func(x [2]float64) ([]float64, bool) {
		calls++

		return []float64{x[0] - .2, x[1]}, calls != 2
	}

	if _, ok := minimize2(second, [2]float64{}, half[0], half[1]); ok || calls != 2 {
		t.Errorf("an f failing on its second evaluation was minimized, after %d calls", calls)
	}

	// A cost that falls at every evaluation, wherever it is evaluated, is
	// lowered by every step and never stops.
	calls = 0
	falling := func([2]float64) ([]float64, bool) {
		calls++

		return []float64{1 / float64(calls)}, true
	}

	if x, ok := minimize2(falling, [2]float64{}, [2]float64{-1e6, -1e6}, [2]float64{1e6, 1e6}); ok || calls < 2500 {
		t.Errorf("a cost falling at every evaluation: stopped at %v (ok %v) after %d calls, want a failure after 500 steps", x, ok, calls)
	}
}
