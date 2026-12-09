package main

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"

	"github.com/TuSKan/astrogo/fits"
)

var errPRF = errors.New("invalid Kepler PRF")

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
		return splineAxis{}, fmt.Errorf("%w: a cubic spline needs 4 grid points, not %d", errPRF, n)
	}

	if slices.ContainsFunc(x, notFinite) {
		return splineAxis{}, fmt.Errorf("%w: a grid point is not finite", errPRF)
	}

	for i := 1; i < n; i++ {
		if x[i] <= x[i-1] {
			return splineAxis{}, fmt.Errorf("%w: the grid is not strictly increasing at %d", errPRF, i)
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
		return splineAxis{}, fmt.Errorf("%w: the collocation matrix is singular", errPRF)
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
		return nil, fmt.Errorf("%w: %d values for a grid of %d × %d", errPRF, len(values), nr, nc)
	}

	if slices.ContainsFunc(values, notFinite) {
		return nil, fmt.Errorf("%w: a value on the grid is not finite", errPRF)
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

// prfName is the file in which the Kepler Science Office released the pixel
// response function of a module's output in 2011.
func prfName(module, output int) string {
	return fmt.Sprintf("kplr%02d.%d_2011265_prf.fits", module, output)
}

// prfImage is one of a PRF file's five images, measured with the PRF at CCD
// column and row CRVAL1P and CRVAL2P, its values row by row.
type prfImage struct {
	column, row float64
	values      []float64
}

// prfCalibration is a module output's pixel response function: five images
// on one grid of Rows × Columns, Step CCD pixels apart in each, measured
// near the output's four corners and its center.
type prfCalibration struct {
	File                    string
	Module, Output, Channel int
	Rows, Columns           int
	Step                    [2]float64
	images                  [5]prfImage
}

// readPRF reads the PRF of a module's output from dir, gzipped or not, and
// checks it names that module, output and channel.
func readPRF(dir string, module, output, channel int) (*prfCalibration, error) {
	c := &prfCalibration{File: prfName(module, output), Module: module, Output: output, Channel: channel}

	raw, err := os.ReadFile(filepath.Join(dir, c.File))
	if err != nil {
		return nil, fmt.Errorf("read the PRF: %w", err)
	}

	if bytes.HasPrefix(raw, []byte{0x1f, 0x8b}) {
		if raw, err = gunzip(raw); err != nil {
			return nil, fmt.Errorf("decompress %s: %w", c.File, err)
		}
	}

	file, err := fits.Read(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", c.File, err)
	}

	if err := c.read(file); err != nil {
		return nil, fmt.Errorf("%s: %w", c.File, err)
	}

	return c, nil
}

func (c *prfCalibration) read(file *fits.File) error {
	if len(file.HDUs) < 6 {
		return fmt.Errorf("%w: %d HDUs, expected a primary header and five images", errPRF, len(file.HDUs))
	}

	primary := file.HDUs[0].Header()

	for key, want := range map[string]int{"MODULE": c.Module, "OUTPUT": c.Output, "CHANNEL": c.Channel} {
		got, err := primary.GetInt(key)
		if err != nil || got != want {
			return fmt.Errorf("%w: %s is %d, the target pixel file's is %d", errPRF, key, got, want)
		}
	}

	for k := range c.images {
		if err := c.readImage(k, file.HDUs[k+1]); err != nil {
			return fmt.Errorf("image %d: %w", k+1, err)
		}
	}

	return nil
}

// readImage reads image k, which must share the first image's grid.
func (c *prfCalibration) readImage(k int, hdu fits.HDU) error {
	img, ok := hdu.(*fits.ImageHDU)
	if !ok || len(img.Axes) != 2 {
		return fmt.Errorf("%w: not a two-dimensional image", errPRF)
	}

	h := img.Header()
	keys := map[string]float64{}

	for _, key := range []string{"CRVAL1P", "CRVAL2P", "CDELT1P", "CDELT2P"} {
		v, err := h.GetFloat(key)
		if err != nil || !finite(v) {
			return fmt.Errorf("%w: invalid %s", errPRF, key)
		}

		keys[key] = v
	}

	rows, cols, step := int(img.Axes[0]), int(img.Axes[1]), [2]float64{keys["CDELT1P"], keys["CDELT2P"]}
	if step[0] <= 0 || step[1] <= 0 {
		return fmt.Errorf("%w: a step of %g × %g pixels", errPRF, step[0], step[1])
	}

	if k == 0 {
		c.Rows, c.Columns, c.Step = rows, cols, step
	} else if rows != c.Rows || cols != c.Columns || step != c.Step {
		return fmt.Errorf("%w: a grid of %d × %d by %g × %g, not the first image's %d × %d by %g × %g",
			errPRF, rows, cols, step[0], step[1], c.Rows, c.Columns, c.Step[0], c.Step[1])
	}

	values, err := img.PhysicalValues(make([]int64, len(img.Axes)), img.Axes)
	if err != nil {
		return fmt.Errorf("read the pixels: %w", err)
	}

	if slices.ContainsFunc(values, notFinite) {
		return fmt.Errorf("%w: a pixel is not finite", errPRF)
	}

	c.images[k] = prfImage{column: keys["CRVAL1P"], row: keys["CRVAL2P"], values: values}

	return nil
}

// stampPRF is the PRF for one stamp, Rows × Columns pixels.
type stampPRF struct {
	Rows, Columns int
	spline        *bicubic
}

// forStamp blends the five images for the stamp as lightkurve's KeplerPRF
// does, each weighted by the inverse of its distance from the stamp's
// center, at least 10⁻⁶ pixel, and scales the blend to integrate to 1 over
// the CCD's pixels. The images' grid is centered on the source: grid point
// i of n lies (i + 0.5 − n/2)·Step pixels from it.
func (c *prfCalibration) forStamp(tp targetPixels) (stampPRF, error) {
	column := float64(tp.CCDColumn) + .5*float64(tp.Columns)
	row := float64(tp.CCDRow) + .5*float64(tp.Rows)
	blend := make([]float64, c.Rows*c.Columns)

	for _, img := range c.images {
		d := math.Sqrt((column-img.column)*(column-img.column) + (row-img.row)*(row-img.row))
		d = max(d, 1e-6)

		for k, v := range img.values {
			blend[k] += v / d
		}
	}

	var total float64
	for _, v := range blend {
		total += v
	}

	scale := total * c.Step[0] * c.Step[1]
	if scale <= 0 || !finite(scale) {
		return stampPRF{}, fmt.Errorf("%w: %s blends to a total of %g", errPRF, c.File, total)
	}

	for k := range blend {
		blend[k] /= scale
	}

	rows, cols := make([]float64, c.Rows), make([]float64, c.Columns)
	for i := range rows {
		rows[i] = (float64(i) + .5 - float64(c.Rows)/2) * c.Step[1]
	}

	for j := range cols {
		cols[j] = (float64(j) + .5 - float64(c.Columns)/2) * c.Step[0]
	}

	spline, err := newBicubic(rows, cols, blend)
	if err != nil {
		return stampPRF{}, fmt.Errorf("%s: %w", c.File, err)
	}

	return stampPRF{Rows: tp.Rows, Columns: tp.Columns, spline: spline}, nil
}

// template is the PRF of a source at column x and row y of the stamp,
// 0-based, at each pixel's center, row by row. A pixel beyond the images'
// grid takes the value at its edge, as FITPACK's evaluation does.
func (p stampPRF) template(x, y float64) []float64 {
	out := make([]float64, p.Rows*p.Columns)

	for r := range p.Rows {
		for c := range p.Columns {
			out[r*p.Columns+c] = p.spline.at(float64(r)-y, float64(c)-x)
		}
	}

	return out
}

// prfLibrary reads the PRF files in a directory, each once.
type prfLibrary struct {
	dir   string
	files map[string]*prfCalibration
}

func newPRFLibrary(dir string) *prfLibrary {
	return &prfLibrary{dir: dir, files: map[string]*prfCalibration{}}
}

// forStamp is the PRF for a target pixel file's stamp, from the file of its
// module and output.
func (l *prfLibrary) forStamp(tp targetPixels) (stampPRF, string, error) {
	name := prfName(tp.Module, tp.Output)

	c, ok := l.files[name]
	if !ok {
		var err error
		if c, err = readPRF(l.dir, tp.Module, tp.Output, tp.Channel); err != nil {
			return stampPRF{}, name, err
		}

		l.files[name] = c
	}

	p, err := c.forStamp(tp)

	return p, name, err
}
