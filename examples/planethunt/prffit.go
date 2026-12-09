package main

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

	for j := range p {
		design[j], a[j] = make([]float64, m), make([]float64, m)
		for i, k := range rows {
			design[j][i] = columns[j][k] / sigma[k]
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

// prfFit is a source's PRF, with a constant, fitted to a quarter's
// difference image: the PRF's amplitude, which is the source's dip in
// e⁻/s summed over the whole PRF, its error, and the fit's χ².
type prfFit struct {
	Amplitude, AmplitudeError, Chi2 float64
}

// prfSource is a neighbor's fit at its place on the stamp, corrected by the
// quarter's offset. It is absent where its PRF reaches no valid pixel.
type prfSource struct {
	Designation string
	Fit         *prfFit `json:",omitempty"`
}

// prfFree is the PRF fitted with its place free: Center on the stamp, 0-based
// column and row, FromStar its offset from the star's corrected place, and
// the fit there.
type prfFree struct {
	Center, FromStar [2]float64
	Fit              prfFit
}

// prfQuarter is a quarter's PRF fit, from File. Offset corrects the stamp's
// WCS, in columns and rows: it moves the star, and the target where it is
// another source, to best fit the stamp's median image.
type prfQuarter struct {
	File    string
	Offset  [2]float64
	Sources []prfSource
	Free    *prfFree `json:",omitempty"`
}

// prfQuarterOf fits the quarter's difference image as Planethunt's
// pixel_localize.py does. The offset, within half a pixel each way, best
// fits the median image with the PRFs of the star and the target, a
// constant, and each pixel weighted by its median error: Mean and
// PointNoise. Each source's PRF is then fitted at its corrected place to the
// combined depths, weighted by their errors, and so is the PRF free to move,
// from the star's corrected place, anywhere from two pixels before the
// stamp's first column and row to one past its last. It needs the offset;
// the free fit may fail alone.
func prfQuarterOf(p stampPRF, img differenceImage, sources []sourcePixel, star, target int) (prfQuarter, bool) {
	anchors := []int{star}
	if target >= 0 && target != star {
		anchors = append(anchors, target)
	}

	constant := make([]float64, len(img.Mean))
	for k := range constant {
		constant[k] = 1
	}

	offset, ok := minimize2(func(z [2]float64) ([]float64, bool) {
		columns := make([][]float64, 0, len(anchors)+1)
		for _, i := range anchors {
			columns = append(columns, p.template(sources[i].Pixel[0]+z[0], sources[i].Pixel[1]+z[1]))
		}

		fit, ok := weightedFit(append(columns, constant), img.Mean, img.PointNoise, img.Valid)

		return fit.residuals, ok
	}, [2]float64{}, [2]float64{-.5, -.5}, [2]float64{.5, .5})
	if !ok {
		return prfQuarter{}, false
	}

	fitAt := func(at [2]float64) (prfFit, []float64, bool) {
		fit, ok := weightedFit([][]float64{p.template(at[0], at[1]), constant}, img.Difference, img.Sigma, img.Valid)
		if !ok {
			return prfFit{}, nil, false
		}

		return prfFit{Amplitude: fit.beta[0], AmplitudeError: math.Sqrt(fit.cov[0][0]), Chi2: fit.chi2}, fit.residuals, true
	}

	q := prfQuarter{Offset: offset, Sources: make([]prfSource, len(sources))}

	for i, s := range sources {
		at := [2]float64{s.Pixel[0] + offset[0], s.Pixel[1] + offset[1]}
		q.Sources[i].Designation = s.Designation

		if p.reaches(at, img.Valid) {
			if fit, _, ok := fitAt(at); ok {
				q.Sources[i].Fit = &fit
			}
		}
	}

	start := [2]float64{sources[star].Pixel[0] + offset[0], sources[star].Pixel[1] + offset[1]}

	center, ok := minimize2(func(at [2]float64) ([]float64, bool) {
		_, residuals, ok := fitAt(at)

		return residuals, ok
	}, start, [2]float64{-2, -2}, [2]float64{float64(p.Columns) + 1, float64(p.Rows) + 1})
	if !ok {
		return q, true
	}

	if fit, _, ok := fitAt(center); ok {
		q.Free = &prfFree{Center: center, FromStar: [2]float64{center[0] - start[0], center[1] - start[1]}, Fit: fit}
	}

	return q, true
}

// reaches reports whether the PRF of a source at column and row at reaches
// the center of a valid pixel within its grid, rather than only through the
// edge values held beyond it.
func (p stampPRF) reaches(at [2]float64, valid []bool) bool {
	rows, cols := p.spline.rows.x, p.spline.cols.x

	for k, ok := range valid {
		u, v := float64(k/p.Columns)-at[1], float64(k%p.Columns)-at[0]
		if ok && u >= rows[0] && u <= rows[len(rows)-1] && v >= cols[0] && v <= cols[len(cols)-1] {
			return true
		}
	}

	return false
}
