package transit

import (
	"math"
	"sync/atomic"
	"testing"
)

// rosenbrock is Rosenbrock's valley as residuals, whose squares sum to
// 100(y − x²)² + (1 − x)², least, zero, at (1, 1).
func rosenbrock(p []float64) ([]float64, bool) {
	return []float64{10 * (p[1] - p[0]*p[0]), 1 - p[0]}, true
}

func unbounded(n int) (lo, hi []float64) {
	lo, hi = make([]float64, n), make([]float64, n)
	for k := range n {
		lo[k], hi[k] = math.Inf(-1), math.Inf(1)
	}

	return lo, hi
}

func TestMinimizeFindsRosenbrocksMinimum(t *testing.T) {
	t.Parallel()

	lo, hi := unbounded(2)

	x, c, ok := minimize(rosenbrock, []float64{-1.2, 1}, lo, hi)
	if !ok || math.Abs(x[0]-1) > 1e-6 || math.Abs(x[1]-1) > 1e-6 || c > 1e-12 {
		t.Errorf("minimize = %v, cost %g, %v; want (1, 1), 0, true", x, c, ok)
	}
}

func TestMinimizeHoldsAParameterAtItsBound(t *testing.T) {
	t.Parallel()

	// With x ≤ 1/2, the least cost is at x = 1/2, y = 1/4, where only
	// (1 − x)² = 1/4 is left. One start is outside the box, and held to it;
	// from the other, inside, the steps toward (1, 1) cross the bound.
	lo, hi := unbounded(2)
	hi[0] = .5

	for _, x0 := range [][]float64{{3, 1}, {-1.2, 1}} {
		x, c, ok := minimize(rosenbrock, x0, lo, hi)
		if !ok || x[0] != .5 || math.Abs(x[1]-.25) > 1e-6 || math.Abs(c-.25) > 1e-12 {
			t.Errorf("minimize from %v = %v, cost %g, %v; want (0.5, 0.25), 0.25, true", x0, x, c, ok)
		}
	}
}

func TestMinimizeNeverReturnsWhatFRefuses(t *testing.T) {
	t.Parallel()

	// f refuses x > 0.9, a limit the box does not state: the solver
	// approaches it from inside, as for a bound, and every point it is
	// asked about while measuring a gradient there is taken on one side.
	refusing := func(p []float64) ([]float64, bool) {
		if p[0] > .9 {
			return nil, false
		}

		return rosenbrock(p)
	}

	lo, hi := unbounded(2)

	x, c, ok := minimize(refusing, []float64{-1.2, 1}, lo, hi)
	if !ok || x[0] > .9 || math.Abs(x[0]-.9) > 1e-3 || math.Abs(x[1]-.81) > 2e-3 {
		t.Errorf("minimize = %v, cost %g, %v; want near (0.9, 0.81), true", x, c, ok)
	}

	if _, ok := refusing(x); !ok {
		t.Errorf("minimize returned %v, which f refuses", x)
	}
}

func TestMinimizeRefuses(t *testing.T) {
	t.Parallel()

	lo, hi := unbounded(1)

	never := func([]float64) ([]float64, bool) { return nil, false }
	if _, _, ok := minimize(never, []float64{0}, lo, hi); ok {
		t.Error("minimize accepted an f it cannot evaluate at the start")
	}

	// A cost past float64's range at the start, though f is linear and its
	// minimum at x = −1e200 within reach.
	far := func(p []float64) ([]float64, bool) { return []float64{1e200 + p[0]}, true }
	if _, _, ok := minimize(far, []float64{0}, lo, hi); ok {
		t.Error("minimize accepted an infinite cost at the start")
	}

	// f answers at the start alone, so no difference can be taken there.
	only := func(p []float64) ([]float64, bool) { return []float64{p[0] - 1}, p[0] == 0 }
	if _, _, ok := minimize(only, []float64{0}, lo, hi); ok {
		t.Error("minimize accepted a start it could take no difference at")
	}

	// A residual of one at the start whose slope, 1e300, squares past
	// float64's range.
	steep := func(p []float64) ([]float64, bool) { return []float64{1e300 * p[0]}, true }
	if x, _, ok := minimize(steep, []float64{1e-300}, lo, hi); ok {
		t.Errorf("minimize stopped at %v, where its normal equations overflow", x)
	}

	// A residual that falls with every call, whatever x, so every step
	// lowers the cost by about 1e-3 of it, more than the stopping rule's
	// √ε, and only the cap of 500 steps ends the search.
	var calls atomic.Int64

	falling := func([]float64) ([]float64, bool) {
		return []float64{1 / (1 + 1e-3*float64(calls.Add(1)))}, true
	}

	// Each step asks f at least three times: the trial and the two sides of
	// the one difference.
	if x, _, ok := minimize(falling, []float64{0}, lo, hi); ok || calls.Load() < 3*500 {
		t.Errorf("minimize = %v, %v after %d calls; want a refusal after 500 steps", x, ok, calls.Load())
	}
}

func TestNormalEquationsAtABound(t *testing.T) {
	t.Parallel()

	// At x = 0 with x ≥ 0, the difference is one-sided, and residuals
	// linear inside the box make it exact to rounding. They fold at the
	// bound, so a difference reaching outside the box would be wrong.
	linear := func(p []float64) ([]float64, bool) {
		return []float64{2*math.Abs(p[0]) + p[1] - 1, math.Abs(p[0]) - 3*p[1] + 2}, true
	}

	x := []float64{0, 1}
	r, _ := linear(x)
	lo, hi := []float64{0, math.Inf(-1)}, []float64{math.Inf(1), math.Inf(1)}

	g, h, ok := normalEquations(linear, x, r, lo, hi)
	if !ok {
		t.Fatal("normalEquations refused a linear f")
	}

	// J = [[2, 1], [1, −3]], r = (0, −1).
	wantG := []float64{-1, 3}
	wantH := [][]float64{{5, -1}, {-1, 10}}

	for k := range 2 {
		if math.Abs(g[k]-wantG[k]) > 1e-8 {
			t.Errorf("g[%d] = %g, want %g", k, g[k], wantG[k])
		}

		for l := range 2 {
			if math.Abs(h[k][l]-wantH[k][l]) > 1e-8 {
				t.Errorf("h[%d][%d] = %g, want %g", k, l, h[k][l], wantH[k][l])
			}
		}
	}

	// A parameter boxed to a point leaves no difference to take.
	if _, _, ok := normalEquations(linear, x, r, []float64{0, 1}, []float64{0, 1}); ok {
		t.Error("normalEquations took a difference in a box of one point")
	}
}

func TestDampedStep(t *testing.T) {
	t.Parallel()

	g := []float64{-1, 3}
	h := [][]float64{{5, -1}, {-1, 10}}

	// Undamped, the step solves h·δ = −g: δ = (1, −2)/7.
	step, ok := dampedStep(g, h, []bool{true, true}, 0)
	if !ok || math.Abs(step[0]-1./7) > 1e-15 || math.Abs(step[1]+2./7) > 1e-15 {
		t.Errorf("dampedStep = %v, %v; want (1/7, −2/7)", step, ok)
	}

	// A held parameter stays still, and the other solves its own row.
	step, ok = dampedStep(g, h, []bool{false, true}, 0)
	if !ok || step[0] != 0 || math.Abs(step[1]+.3) > 1e-15 {
		t.Errorf("dampedStep holding the first = %v, %v; want (0, −0.3)", step, ok)
	}

	if _, ok := dampedStep(g, h, []bool{false, false}, 0); ok {
		t.Error("dampedStep accepted a system with no free parameter")
	}

	if _, ok := dampedStep(g, [][]float64{{1, 1}, {1, 1}}, []bool{true, true}, 0); ok {
		t.Error("dampedStep accepted a singular system")
	}

	// A zero leading entry needs the rows exchanged: δ = (−2, −1).
	step, ok = dampedStep([]float64{1, 2}, [][]float64{{0, 1}, {1, 0}}, []bool{true, true}, 0)
	if !ok || step[0] != -2 || step[1] != -1 {
		t.Errorf("dampedStep needing a pivot = %v, %v; want (−2, −1)", step, ok)
	}

	// A step past float64's range.
	if step, ok := dampedStep([]float64{1e300}, [][]float64{{1e-300}}, []bool{true}, 0); ok {
		t.Errorf("dampedStep accepted the step %v", step)
	}

	// A zero diagonal is damped by λ itself.
	step, ok = dampedStep([]float64{2}, [][]float64{{0}}, []bool{true}, 4)
	if !ok || step[0] != -.5 {
		t.Errorf("dampedStep with a zero diagonal = %v, %v; want −0.5", step, ok)
	}
}
