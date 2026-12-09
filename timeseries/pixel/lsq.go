package pixel

import "math"

// linearFit is a weighted linear least-squares fit: the coefficients, their
// covariance, the weighted residuals (model − data)/σ over the rows fitted,
// and the residuals' sum of squares.
type linearFit struct {
	beta, residuals []float64
	cov             [][]float64
	chi2            float64
}

// weightedFit fits data with the columns over the rows valid marks, each
// weighted by 1/σ, by Householder QR. It refuses fewer rows than columns,
// and columns that are not independent to within the fit's rounding, a
// diagonal element of R no larger than ε·rows·‖A‖, as NumPy's lstsq cuts
// singular values.
func weightedFit(columns [][]float64, data, sigma []float64, valid []bool) (linearFit, bool) {
	p := len(columns)

	var rows []int

	for k, ok := range valid {
		if ok {
			rows = append(rows, k)
		}
	}

	m := len(rows)
	if m < p {
		return linearFit{}, false
	}

	design, a := make([][]float64, p), make([][]float64, p)

	var norm float64

	for j, column := range columns {
		design[j], a[j] = make([]float64, m), make([]float64, m)
		for i, k := range rows {
			design[j][i] = column[k] / sigma[k]
			norm += design[j][i] * design[j][i]
		}

		copy(a[j], design[j])
	}

	y := make([]float64, m)
	for i, k := range rows {
		y[i] = data[k] / sigma[k]
	}

	// b becomes Qᵀy as the reflections are applied.
	b := make([]float64, m)
	copy(b, y)

	r := make([][]float64, p)
	tiny := 0x1p-52 * float64(m) * math.Sqrt(norm)

	for j := range p {
		v := a[j][j:]

		var vv float64
		for _, x := range v {
			vv += x * x
		}

		alpha := -math.Copysign(math.Sqrt(vv), v[0])
		if math.Abs(alpha) <= tiny || !finite(alpha) {
			return linearFit{}, false
		}

		// v becomes the reflector u = v − αe₁, with uᵀu = 2(vᵀv − αv₀).
		uu := 2 * (vv - alpha*v[0])
		v[0] -= alpha

		reflect := func(x []float64) {
			var ux float64
			for i := range v {
				ux += v[i] * x[i]
			}

			f := 2 * ux / uu
			for i := range v {
				x[i] -= f * v[i]
			}
		}

		r[j] = make([]float64, p)
		r[j][j] = alpha

		for l := j + 1; l < p; l++ {
			reflect(a[l][j:])
			r[j][l] = a[l][j]
		}

		reflect(b[j:])
	}

	beta := make([]float64, p)

	for j := p - 1; j >= 0; j-- {
		s := b[j]
		for l := j + 1; l < p; l++ {
			s -= r[j][l] * beta[l]
		}

		beta[j] = s / r[j][j]
	}

	// (AᵀA)⁻¹ = R⁻¹R⁻ᵀ.
	inv := make([][]float64, p)
	for j := range p {
		inv[j] = make([]float64, p)
	}

	for j := p - 1; j >= 0; j-- {
		inv[j][j] = 1 / r[j][j]

		for i := j - 1; i >= 0; i-- {
			var s float64
			for k := i + 1; k <= j; k++ {
				s += r[i][k] * inv[k][j]
			}

			inv[i][j] = -s / r[i][i]
		}
	}

	fit := linearFit{beta: beta, residuals: make([]float64, m), cov: make([][]float64, p)}

	for i := range p {
		fit.cov[i] = make([]float64, p)
		for j := range p {
			for k := max(i, j); k < p; k++ {
				fit.cov[i][j] += inv[i][k] * inv[j][k]
			}
		}
	}

	for i := range m {
		res := -y[i]
		for j := range p {
			res += design[j][i] * beta[j]
		}

		fit.residuals[i] = res
		fit.chi2 += res * res
	}

	return fit, true
}

// minimize2 finds a local minimum of ½|f(x)|² over the box [lo, hi], from x0
// held to the box, by Levenberg and Marquardt's method with a
// central-difference Jacobian. A parameter at a bound is held there while
// the gradient pushes it outward. It stops at a point no step lowers the
// cost from, which for a smooth f is the minimum to the cost's rounding, and
// refuses an f it cannot evaluate at the start, or 500 steps without
// stopping.
func minimize2(f func([2]float64) ([]float64, bool), x0, lo, hi [2]float64) ([2]float64, bool) {
	clamp := func(x [2]float64) [2]float64 {
		for k := range x {
			x[k] = min(max(x[k], lo[k]), hi[k])
		}

		return x
	}

	cost := func(x [2]float64) (float64, bool) {
		r, ok := f(x)
		if !ok {
			return 0, false
		}

		var c float64
		for _, v := range r {
			c += v * v
		}

		return c / 2, finite(c)
	}

	x := clamp(x0)

	c, ok := cost(x)
	if !ok {
		return x, false
	}

	lambda := 1e-3

	for range 500 {
		g, h, ok := normalEquations(f, x)
		if !ok {
			return x, false
		}

		var free [2]bool
		for k := range x {
			free[k] = !(x[k] <= lo[k] && g[k] > 0) && !(x[k] >= hi[k] && g[k] < 0)
		}

		improved := false

		for lambda < 1e20 {
			step, ok := dampedStep(g, h, free, lambda)
			trial := clamp([2]float64{x[0] + step[0], x[1] + step[1]})

			if !ok || trial == x {
				break
			}

			if ct, ok := cost(trial); ok && ct < c {
				x, c, improved = trial, ct, true
				lambda = max(lambda/10, 1e-12)

				break
			}

			lambda *= 10
		}

		if !improved {
			return x, true
		}
	}

	return x, false
}

// normalEquations is the gradient Jᵀr and the matrix JᵀJ of ½|f|² at x,
// the Jacobian by central differences of 10⁻⁶ of each parameter, or of
// 10⁻⁶ where it is smaller than 1.
func normalEquations(f func([2]float64) ([]float64, bool), x [2]float64) (g [2]float64, h [2][2]float64, ok bool) {
	r, ok := f(x)
	if !ok {
		return g, h, false
	}

	var jac [2][]float64

	for k := range x {
		step := 1e-6 * max(1, math.Abs(x[k]))
		up, down := x, x
		up[k] += step
		down[k] -= step

		ru, okUp := f(up)
		rd, okDown := f(down)

		if !okUp || !okDown || len(ru) != len(r) || len(rd) != len(r) {
			return g, h, false
		}

		jac[k] = make([]float64, len(r))
		for i := range r {
			jac[k][i] = (ru[i] - rd[i]) / (up[k] - down[k])
		}
	}

	for k := range 2 {
		for i := range r {
			g[k] += jac[k][i] * r[i]
		}

		for l := range 2 {
			for i := range r {
				h[k][l] += jac[k][i] * jac[l][i]
			}
		}
	}

	return g, h, true
}

// dampedStep solves (JᵀJ + λ·diag(JᵀJ))·δ = −Jᵀr for the free parameters,
// leaving the others still, with a parameter whose diagonal is zero damped
// by λ alone.
func dampedStep(g [2]float64, h [2][2]float64, free [2]bool, lambda float64) ([2]float64, bool) {
	var m [2][2]float64

	for k := range 2 {
		d := h[k][k]
		if d <= 0 {
			d = 1
		}

		m[k] = h[k]
		m[k][k] += lambda * d
	}

	switch {
	case free[0] && free[1]:
		det := m[0][0]*m[1][1] - m[0][1]*m[1][0]
		if det <= 0 || !finite(det) {
			return [2]float64{}, false
		}

		return [2]float64{(-g[0]*m[1][1] + g[1]*m[0][1]) / det, (-g[1]*m[0][0] + g[0]*m[1][0]) / det}, true
	case free[0]:
		return [2]float64{-g[0] / m[0][0], 0}, true
	case free[1]:
		return [2]float64{0, -g[1] / m[1][1]}, true
	default:
		return [2]float64{}, false
	}
}
