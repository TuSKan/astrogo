package kplr

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/TuSKan/astrogo/fits"
)

// PRF is a Kepler pixel response function file: one CCD output's response to
// a point source, sampled finely around the source and measured at several
// places on the output, such as its corners and its center.
//
// Module, Output and Channel are the primary header's MODULE, OUTPUT and
// CHANNEL. Every image shares one grid of Rows × Columns samples, ColumnStep
// and RowStep CCD pixels apart, the images' CDELT1P and CDELT2P. Images holds
// the file's images in file order.
type PRF struct {
	Module, Output, Channel int
	Rows, Columns           int
	ColumnStep, RowStep     float64
	Images                  []PRFImage
}

// PRFImage is one image of a [PRF]: the response measured at CCD column
// Column and row Row, the image's CRVAL1P and CRVAL2P. Values holds its
// samples on the PRF's grid, row by row, the sample in grid row i and column j
// at i·Columns + j.
type PRFImage struct {
	Column, Row float64
	Values      []float64
}

// ReadPRF reads a Kepler pixel response function file from a file the caller
// has read.
//
// It refuses with [ErrInvalidProduct] a file whose primary header does not
// name Kepler or lacks MODULE, OUTPUT or CHANNEL, and a file with no image
// after the primary header. It refuses an extension that is not a
// two-dimensional image of at least one sample, that lacks a finite CRVAL1P,
// CRVAL2P, CDELT1P or CDELT2P, whose steps are not positive, whose grid and
// steps differ from the first image's, or that holds a sample that is not
// finite.
func ReadPRF(f *fits.File) (*PRF, error) {
	if len(f.HDUs) == 0 {
		return nil, fmt.Errorf("%w: no HDUs", ErrInvalidProduct)
	}

	p := &PRF{}
	h := f.HDUs[0].Header()

	if scope, err := h.GetString("TELESCOP"); err != nil || strings.TrimSpace(scope) != "Kepler" {
		return nil, fmt.Errorf("%w: TELESCOP: expected Kepler, got %q", ErrInvalidProduct, scope)
	}

	for _, v := range []struct {
		key string
		to  *int
	}{{"MODULE", &p.Module}, {"OUTPUT", &p.Output}, {"CHANNEL", &p.Channel}} {
		x, err := h.GetInt(v.key)
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrInvalidProduct, v.key, err)
		}

		*v.to = x
	}

	if len(f.HDUs) < 2 {
		return nil, fmt.Errorf("%w: no images", ErrInvalidProduct)
	}

	for k, hdu := range f.HDUs[1:] {
		if err := p.readImage(hdu); err != nil {
			return nil, fmt.Errorf("image %d: %w", k+1, err)
		}
	}

	return p, nil
}

// StampPRF is a [PRF] blended for one target pixel file's stamp: the response
// to a point source anywhere on the stamp, as [StampPRF.Template] evaluates
// it. Its methods are safe for concurrent use.
type StampPRF struct {
	rows, columns int
	spline        *bicubic
}

// ForStamp blends the PRF's images for a target pixel file's stamp, as
// lightkurve's KeplerPRF does. Each image is weighted by the inverse of its
// distance from the stamp's center on the CCD, at least 10⁻⁶ pixel, and the
// blend is scaled to integrate to 1 over the CCD's pixels. It is interpolated
// by the bicubic spline that SciPy's RectBivariateSpline builds with its
// default smoothing of 0, FITPACK's, on the images' grid centered on the
// source: grid point i of n lies (i + 0.5 − n/2) steps from it.
//
// It refuses with [ErrInvalidProduct] a stamp of no pixels, and a PRF whose
// module, output or channel differ from the stamp's, whose grid has fewer
// than 4 points or a step that is not positive and finite along either axis,
// whose images do not each hold one finite value per grid point at a finite
// place, or whose blend does not integrate to a positive, finite total.
func (p *PRF) ForStamp(tp *TargetPixels) (*StampPRF, error) {
	if tp.Rows <= 0 || tp.Columns <= 0 {
		return nil, fmt.Errorf("%w: a stamp of %d × %d pixels", ErrInvalidProduct, tp.Rows, tp.Columns)
	}

	if p.Module != tp.Module || p.Output != tp.Output || p.Channel != tp.Channel {
		return nil, fmt.Errorf("%w: the PRF is for module %d, output %d, channel %d, the stamp on module %d, output %d, channel %d",
			ErrInvalidProduct, p.Module, p.Output, p.Channel, tp.Module, tp.Output, tp.Channel)
	}

	if !(p.ColumnStep > 0) || !(p.RowStep > 0) || !finite(p.ColumnStep) || !finite(p.RowStep) {
		return nil, fmt.Errorf("%w: a step of %v × %v pixels", ErrInvalidProduct, p.ColumnStep, p.RowStep)
	}

	column := float64(tp.CCDColumn) + .5*float64(tp.Columns)
	row := float64(tp.CCDRow) + .5*float64(tp.Rows)
	blend := make([]float64, p.Rows*p.Columns)

	for k, img := range p.Images {
		if len(img.Values) != len(blend) || !finite(img.Column) || !finite(img.Row) {
			return nil, fmt.Errorf("%w: image %d holds %d values at column %v and row %v, for a grid of %d × %d",
				ErrInvalidProduct, k, len(img.Values), img.Column, img.Row, p.Rows, p.Columns)
		}

		d := math.Sqrt((column-img.Column)*(column-img.Column) + (row-img.Row)*(row-img.Row))
		d = max(d, 1e-6)

		for i, v := range img.Values {
			blend[i] += v / d
		}
	}

	var total float64
	for _, v := range blend {
		total += v
	}

	scale := total * p.ColumnStep * p.RowStep
	if !(scale > 0) || !finite(scale) {
		return nil, fmt.Errorf("%w: the images blend to a total of %g", ErrInvalidProduct, total)
	}

	for i := range blend {
		blend[i] /= scale
	}

	rows, cols := make([]float64, p.Rows), make([]float64, p.Columns)
	for i := range rows {
		rows[i] = (float64(i) + .5 - float64(p.Rows)/2) * p.RowStep
	}

	for j := range cols {
		cols[j] = (float64(j) + .5 - float64(p.Columns)/2) * p.ColumnStep
	}

	spline, err := newBicubic(rows, cols, blend)
	if err != nil {
		return nil, err
	}

	return &StampPRF{rows: tp.Rows, columns: tp.Columns, spline: spline}, nil
}

// readImage reads an image, which must share the first image's grid.
func (p *PRF) readImage(hdu fits.HDU) error {
	img, ok := hdu.(*fits.ImageHDU)
	if !ok || len(img.Axes) != 2 || img.Axes[0] < 1 || img.Axes[1] < 1 {
		return fmt.Errorf("%w: not a two-dimensional image", ErrInvalidProduct)
	}

	h := img.Header()
	keys := map[string]float64{}

	for _, key := range []string{"CRVAL1P", "CRVAL2P", "CDELT1P", "CDELT2P"} {
		v, err := h.GetFloat(key)
		if err != nil {
			return fmt.Errorf("%w: %s: %w", ErrInvalidProduct, key, err)
		}

		if !finite(v) {
			return fmt.Errorf("%w: %s is %v", ErrInvalidProduct, key, v)
		}

		keys[key] = v
	}

	// Axes runs slowest first, so the rows come first.
	rows, cols := int(img.Axes[0]), int(img.Axes[1])
	colStep, rowStep := keys["CDELT1P"], keys["CDELT2P"]

	if colStep <= 0 || rowStep <= 0 {
		return fmt.Errorf("%w: a step of %v × %v pixels", ErrInvalidProduct, colStep, rowStep)
	}

	if len(p.Images) == 0 {
		p.Rows, p.Columns, p.ColumnStep, p.RowStep = rows, cols, colStep, rowStep
	} else if rows != p.Rows || cols != p.Columns || colStep != p.ColumnStep || rowStep != p.RowStep {
		return fmt.Errorf("%w: a grid of %d × %d by %v × %v, not the first image's %d × %d by %v × %v",
			ErrInvalidProduct, rows, cols, colStep, rowStep, p.Rows, p.Columns, p.ColumnStep, p.RowStep)
	}

	values, err := img.PhysicalValues(make([]int64, 2), img.Axes)
	if err != nil {
		return fmt.Errorf("%w: samples: %w", ErrInvalidProduct, err)
	}

	if i := slices.IndexFunc(values, func(v float64) bool { return !finite(v) }); i >= 0 {
		return fmt.Errorf("%w: sample %d is %v", ErrInvalidProduct, i, values[i])
	}

	p.Images = append(p.Images, PRFImage{Column: keys["CRVAL1P"], Row: keys["CRVAL2P"], Values: values})

	return nil
}

// Template returns the PRF of a source at column at[0] and row at[1] of the
// stamp, 0-based, at each pixel's center: one value per pixel, numbered as in
// [TargetPixels]. A pixel beyond the images' grid takes the value at the
// grid's edge, as FITPACK's evaluation does.
func (s *StampPRF) Template(at [2]float64) []float64 {
	out := make([]float64, s.rows*s.columns)

	for r := range s.rows {
		for c := range s.columns {
			out[r*s.columns+c] = s.spline.at(float64(r)-at[1], float64(c)-at[0])
		}
	}

	return out
}

// Extent returns the reach of the images' grid: a pixel whose center lies lo
// to hi columns and rows from the source, column first, is within it, and
// beyond it [StampPRF.Template] holds the grid's edge values.
func (s *StampPRF) Extent() (lo, hi [2]float64) {
	rows, cols := s.spline.rows.x, s.spline.cols.x

	return [2]float64{cols[0], rows[0]}, [2]float64{cols[len(cols)-1], rows[len(rows)-1]}
}
