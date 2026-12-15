package transit

import (
	"math"
	"sync"
)

// minimize finds a local minimum of |f(x)|² over the box [lo, hi], from x0
// held to the box, by Levenberg and Marquardt's method with a
// central-difference Jacobian. A parameter at a bound is held there while the
// gradient pushes it outward, and a trial f cannot evaluate is refused like
// one that does not lower the cost, so f can refuse what lies outside a
// region the box does not describe. It returns the point and its cost, and
// stops where no step lowers the cost, which for a smooth f is the minimum to
// the cost's rounding. It refuses an f it cannot evaluate at the start, a
// point where it cannot take a parameter's difference on either side or
// where the normal equations overflow, or 500 steps without stopping.
func minimize(f func([]float64) ([]float64, bool), x0, lo, hi []float64) ([]float64, float64, bool) {
	const ftol = 0x1p-26 // √ε, MINPACK's default

	n := len(x0)

	clamp := func(x []float64) []float64 {
		out := make([]float64, n)
		for k := range x {
			out[k] = min(max(x[k], lo[k]), hi[k])
		}

		return out
	}

	cost := func(x []float64) ([]float64, float64, bool) {
		r, ok := f(x)
		if !ok {
			return nil, 0, false
		}

		var c float64
		for _, v := range r {
			c += v * v
		}

		return r, c, finite(c)
	}

	x := clamp(x0)

	r, c, ok := cost(x)
	if !ok {
		return x, 0, false
	}

	lambda := 1e-3

	for range 500 {
		g, h, ok := normalEquations(f, x, r, lo, hi)
		if !ok {
			return x, c, false
		}

		free := make([]bool, n)
		for k := range x {
			free[k] = !(x[k] <= lo[k] && g[k] > 0) && !(x[k] >= hi[k] && g[k] < 0)
		}

		improved := false

		// A system dampedStep cannot solve is damped more, like a trial
		// that does not lower the cost.
		for lambda < 1e20 {
			if step, ok := dampedStep(g, h, free, lambda); ok {
				trial := make([]float64, n)
				for k := range x {
					trial[k] = x[k] + step[k]
				}

				trial = clamp(trial)
				if equal(trial, x) {
					break
				}

				if rt, ct, ok := cost(trial); ok && ct < c {
					settled := c-ct <= ftol*c
					x, r, c, improved = trial, rt, ct, true
					lambda = max(lambda/10, 1e-12)

					if settled {
						return x, c, true
					}

					break
				}
			}

			lambda *= 10
		}

		if !improved {
			return x, c, true
		}
	}

	return x, c, false
}

func equal(a, b []float64) bool {
	for k := range a {
		if a[k] != b[k] {
			return false
		}
	}

	return true
}

// normalEquations is the gradient Jᵀr and the matrix JᵀJ of ½|f|² at x,
// where f is r, the Jacobian by central differences of 10⁻⁶ of each
// parameter, or of 10⁻⁶ where it is smaller than 1, each column evaluated
// concurrently, so f must be safe for concurrent use. A difference that would
// leave the box, or that f refuses, is taken on the other side alone. It
// refuses a parameter it cannot difference on either side, and a JᵀJ that
// overflows; the gradient is then finite too, since |gₖ| ≤ √(hₖₖ·|r|²) and
// minimize holds only residuals of finite cost.
func normalEquations(f func([]float64) ([]float64, bool), x, r, lo, hi []float64) (g []float64, h [][]float64, ok bool) {
	n := len(x)
	jac := make([][]float64, n)
	failed := make([]bool, n)

	var wg sync.WaitGroup

	for k := range x {
		wg.Go(func() {
			jac[k], failed[k] = column(f, x, r, lo, hi, k)
		})
	}

	wg.Wait()

	for _, bad := range failed {
		if bad {
			return nil, nil, false
		}
	}

	g, h = make([]float64, n), make([][]float64, n)

	for k := range n {
		h[k] = make([]float64, n)

		for i := range r {
			g[k] += jac[k][i] * r[i]
		}

		for l := range k + 1 {
			for i := range r {
				h[k][l] += jac[k][i] * jac[l][i]
			}

			h[l][k] = h[k][l]
			if !finite(h[k][l]) {
				return nil, nil, false
			}
		}
	}

	return g, h, true
}

// column is the Jacobian's column k at x, where f is r, and whether it could
// not be taken on either side.
func column(f func([]float64) ([]float64, bool), x, r, lo, hi []float64, k int) ([]float64, bool) {
	step := 1e-6 * max(1, math.Abs(x[k]))

	side := func(s float64) ([]float64, float64, bool) {
		y := append([]float64(nil), x...)
		y[k] += s

		if y[k] < lo[k] || y[k] > hi[k] {
			return nil, 0, false
		}

		ry, ok := f(y)
		if !ok || len(ry) != len(r) {
			return nil, 0, false
		}

		return ry, y[k], true
	}

	var (
		ru, rd       []float64
		xu, xd       float64
		okUp, okDown bool
		wg           sync.WaitGroup
	)

	wg.Go(func() { ru, xu, okUp = side(step) })
	wg.Go(func() { rd, xd, okDown = side(-step) })
	wg.Wait()

	switch {
	case okUp && okDown:
	case okUp:
		rd, xd = r, x[k]
	case okDown:
		ru, xu = r, x[k]
	default:
		return nil, true
	}

	out := make([]float64, len(r))
	for i := range r {
		out[i] = (ru[i] - rd[i]) / (xu - xd)
	}

	return out, false
}

// dampedStep solves (JᵀJ + λ·diag(JᵀJ))·δ = −Jᵀr for the free parameters by
// Gaussian elimination with partial pivoting, leaving the others still, with
// a parameter whose diagonal is zero damped by λ alone. It refuses a system
// it cannot solve, or one with no free parameter.
func dampedStep(g []float64, h [][]float64, free []bool, lambda float64) ([]float64, bool) {
	var idx []int

	for k, ok := range free {
		if ok {
			idx = append(idx, k)
		}
	}

	m := len(idx)
	if m == 0 {
		return nil, false
	}

	a := make([][]float64, m)
	for i, k := range idx {
		a[i] = make([]float64, m+1)

		for j, l := range idx {
			a[i][j] = h[k][l]
		}

		d := h[k][k]
		if d <= 0 {
			d = 1
		}

		a[i][i] += lambda * d
		a[i][m] = -g[k]
	}

	for col := range m {
		pivot := col
		for row := col + 1; row < m; row++ {
			if math.Abs(a[row][col]) > math.Abs(a[pivot][col]) {
				pivot = row
			}
		}

		if a[pivot][col] == 0 || !finite(a[pivot][col]) {
			return nil, false
		}

		a[col], a[pivot] = a[pivot], a[col]

		for row := col + 1; row < m; row++ {
			f := a[row][col] / a[col][col]
			for j := col; j <= m; j++ {
				a[row][j] -= f * a[col][j]
			}
		}
	}

	step := make([]float64, len(g))

	for i := m - 1; i >= 0; i-- {
		s := a[i][m]
		for j := i + 1; j < m; j++ {
			s -= a[i][j] * step[idx[j]]
		}

		step[idx[i]] = s / a[i][i]
		if !finite(step[idx[i]]) {
			return nil, false
		}
	}

	return step, true
}
