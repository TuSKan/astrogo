package kplr

import (
	"fmt"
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
