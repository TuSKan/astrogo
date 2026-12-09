package kplr

import (
	"fmt"
	"slices"
	"sort"
)

// band is a square matrix of order n that is zero outside kl diagonals
// below the main one and ku above it, held row by row, and after factor its
// LU factors in the same place.
type band struct {
	n, kl, ku int
	a         []float64
}

func newBand(n, kl, ku int) band {
	return band{n: n, kl: kl, ku: ku, a: make([]float64, n*(kl+ku+1))}
}

// at is element i, j, which must lie in the band.
func (b *band) at(i, j int) *float64 { return &b.a[i*(b.kl+b.ku+1)+j-i+b.kl] }

// factor replaces the matrix by its LU factors, without pivoting, which is
// stable for a totally positive matrix such as a B-spline collocation
// matrix, and keeps the factors in the band. It refuses a zero pivot.
func (b *band) factor() bool {
	for k := range b.n {
		p := *b.at(k, k)
		if p == 0 || !finite(p) {
			return false
		}

		for i := k + 1; i <= min(b.n-1, k+b.kl); i++ {
			m := *b.at(i, k) / p
			*b.at(i, k) = m

			for j := k + 1; j <= min(b.n-1, k+b.ku); j++ {
				*b.at(i, j) -= m * *b.at(k, j)
			}
		}
	}

	return true
}

// solve replaces y by the solution of the factored system.
func (b *band) solve(y []float64) {
	for i := 1; i < b.n; i++ {
		for k := max(0, i-b.kl); k < i; k++ {
			y[i] -= *b.at(i, k) * y[k]
		}
	}

	for i := b.n - 1; i >= 0; i-- {
		for j := i + 1; j <= min(b.n-1, i+b.ku); j++ {
			y[i] -= *b.at(i, j) * y[j]
		}

		y[i] /= *b.at(i, i)
	}
}

// splineAxis is one axis of an interpolating cubic spline: its strictly
// increasing grid x, the knots FITPACK chooses to interpolate on it, the
// ends four times and every grid point but the first two and last two
// between them, and the factored matrix of the B-splines' values at x.
type splineAxis struct {
	x, t []float64
	lu   band
}

func newSplineAxis(x []float64) (splineAxis, error) {
	n := len(x)
	if n < 4 {
		return splineAxis{}, fmt.Errorf("%w: a cubic spline needs 4 grid points, not %d", ErrInvalidProduct, n)
	}

	if slices.ContainsFunc(x, notFinite) {
		return splineAxis{}, fmt.Errorf("%w: a grid point is not finite", ErrInvalidProduct)
	}

	for i := 1; i < n; i++ {
		if x[i] <= x[i-1] {
			return splineAxis{}, fmt.Errorf("%w: the grid is not strictly increasing at %d", ErrInvalidProduct, i)
		}
	}

	t := make([]float64, 0, n+4)
	t = append(t, x[0], x[0], x[0], x[0])
	t = append(t, x[2:n-2]...)
	t = append(t, x[n-1], x[n-1], x[n-1], x[n-1])

	// Grid point i lies in knot interval i to i+3, so its four B-splines,
	// l-3 to l, lie within three diagonals of the main one.
	a := splineAxis{x: x, t: t, lu: newBand(n, 3, 3)}

	for i, xi := range x {
		l := a.interval(xi)
		for k, v := range a.basis(xi, l) {
			*a.lu.at(i, l-3+k) = v
		}
	}

	if !a.lu.factor() {
		return splineAxis{}, fmt.Errorf("%w: the collocation matrix is singular", ErrInvalidProduct)
	}

	return a, nil
}

// interval is the knot interval l holding u, t[l] ≤ u < t[l+1], the last
// one for u at the grid's end. u must lie on the grid.
func (a *splineAxis) interval(u float64) int {
	l := sort.Search(len(a.t), func(i int) bool { return a.t[i] > u }) - 1

	return min(max(l, 3), len(a.x)-1)
}

// basis is the four cubic B-splines that do not vanish on knot interval l,
// l-3 to l, at u, by de Boor and Cox's recurrence as FITPACK's fpbspl
// writes it.
func (a *splineAxis) basis(u float64, l int) [4]float64 {
	var h [4]float64

	var hh [3]float64

	h[0] = 1

	for j := 1; j <= 3; j++ {
		copy(hh[:j], h[:j])
		h[0] = 0

		for i := 1; i <= j; i++ {
			li, lj := l+i, l+i-j
			f := hh[i-1] / (a.t[li] - a.t[lj])
			h[i-1] += f * (a.t[li] - u)
			h[i] = f * (u - a.t[lj])
		}
	}

	return h
}

// bicubic is the bicubic spline through values on the grid rows × cols,
// FITPACK's for smoothing 0, which SciPy's RectBivariateSpline builds by
// default: the tensor product of an interpolating cubic spline on each
// axis, its coefficients one per grid point, row by row.
type bicubic struct {
	rows, cols splineAxis
	coef       []float64
}

func newBicubic(rows, cols, values []float64) (*bicubic, error) {
	r, err := newSplineAxis(rows)
	if err != nil {
		return nil, err
	}

	c, err := newSplineAxis(cols)
	if err != nil {
		return nil, err
	}

	nr, nc := len(rows), len(cols)
	if len(values) != nr*nc {
		return nil, fmt.Errorf("%w: %d values for a grid of %d × %d", ErrInvalidProduct, len(values), nr, nc)
	}

	if slices.ContainsFunc(values, notFinite) {
		return nil, fmt.Errorf("%w: a value on the grid is not finite", ErrInvalidProduct)
	}

	// The values are R·C·Cᵀ for the coefficients C and each axis's
	// collocation matrix: solve down each column, then along each row.
	coef := slices.Clone(values)
	column := make([]float64, nr)

	for j := range nc {
		for i := range nr {
			column[i] = coef[i*nc+j]
		}

		r.lu.solve(column)

		for i := range nr {
			coef[i*nc+j] = column[i]
		}
	}

	for i := range nr {
		c.lu.solve(coef[i*nc : (i+1)*nc])
	}

	return &bicubic{rows: r, cols: c, coef: coef}, nil
}

func notFinite(v float64) bool { return !finite(v) }

// at is the spline at row u and column v, each held to the grid's range as
// FITPACK holds it.
func (s *bicubic) at(u, v float64) float64 {
	u = min(max(u, s.rows.x[0]), s.rows.x[len(s.rows.x)-1])
	v = min(max(v, s.cols.x[0]), s.cols.x[len(s.cols.x)-1])

	lu, lv := s.rows.interval(u), s.cols.interval(v)
	hu, hv := s.rows.basis(u, lu), s.cols.basis(v, lv)
	nc := len(s.cols.x)

	var sum float64

	for a := range 4 {
		row := s.coef[(lu-3+a)*nc+lv-3:]

		var inner float64
		for b := range 4 {
			inner += hv[b] * row[b]
		}

		sum += hu[a] * inner
	}

	return sum
}
