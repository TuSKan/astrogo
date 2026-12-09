package pixel

import (
	"fmt"
	"math"
	"slices"
)

// PRF is a pixel response function for one stamp: how the flux of a point
// source spreads over the stamp's pixels.
type PRF interface {
	// Template returns the share of a source's flux that each pixel
	// collects, for a source at column at[0] and row at[1] of the stamp:
	// one value per pixel, numbered as in [Stamp].
	Template(at [2]float64) []float64

	// Extent returns how far from a source the PRF was measured: a pixel
	// whose center lies lo to hi columns and rows from the source, column
	// first, is within the measurement, and Template's value beyond it is
	// extrapolated.
	Extent() (lo, hi [2]float64)
}

// PRFFit is a [PRF] fitted to a [DifferenceImage].
//
// Offset corrects every source's position, in columns and rows. Sources
// holds each source's fit at its corrected position, in the order given, nil
// where its PRF reaches no valid pixel within its [PRF.Extent] or the fit
// fails. Free is the PRF fitted with its position free, nil where that fit
// fails.
type PRFFit struct {
	Offset  [2]float64
	Sources []*PositionFit
	Free    *PositionFit
}

// PositionFit is the PRF of a source at Center, its column and row on the
// stamp, fitted with a constant to a difference image's depths over the
// valid pixels, each weighted by its error. Amplitude scales the PRF's
// template, so for a PRF that integrates to 1 it is the source's dip in the
// flux's units. AmplitudeSigma is its formal error and Chi2 the fit's χ².
type PositionFit struct {
	Center                          [2]float64
	Amplitude, AmplitudeSigma, Chi2 float64
}

// FitPRF fits a PRF to a difference image, as Planethunt's pixel_localize.py
// does, for sources at the given stamp positions, column and row.
//
// The offset comes first. Within half a pixel each way, it best fits the
// image's Mean with the PRFs of the anchors, each at its corrected position,
// and a constant, each valid pixel weighted by its PointNoise. The anchors
// are the sources, by index, whose light dominates the stamp, such as its
// target star. Each source's PRF is then fitted at its corrected position,
// with a constant, to Depth, each valid pixel weighted by its Sigma. So is
// the PRF with its position free, from the first anchor's corrected position,
// anywhere from column and row −2 to column Columns + 1 and row Rows + 1, one
// and a half pixels beyond the stamp's edges.
//
// Each of these linear fits is solved by Householder QR. A fit fails on fewer
// valid pixels than unknowns, or templates that are not independent to
// within its rounding, a diagonal element of R no larger than ε·pixels·‖A‖,
// as NumPy's lstsq cuts singular values. The offset and the free position
// minimize the fit's χ² by Levenberg and Marquardt's method, with a
// central-difference Jacobian, held to their bounds. A minimization stops
// where no step lowers the χ², and fails after 500 steps.
//
// FitPRF refuses with [ErrInvalidInput] a nil PRF, an image whose values do
// not cover its Rows × Columns pixels, a valid pixel without a finite Depth
// and Mean or without a positive, finite Sigma and PointNoise, a source
// position that is not finite, no anchor, an anchor out of range or given
// twice, a template that does not cover the stamp, and an extent that is not
// finite or not ordered. It refuses with [ErrNotMeasured] an image with no
// valid pixel, and an offset it cannot fit.
func FitPRF(img DifferenceImage, prf PRF, sources [][2]float64, anchors []int) (PRFFit, error) {
	lo, hi, err := checkFit(img, prf, sources, anchors)
	if err != nil {
		return PRFFit{}, err
	}

	pixels := img.Rows * img.Columns
	template := func(at [2]float64) ([]float64, bool) {
		t := prf.Template(at)

		return t, len(t) == pixels
	}

	constant := make([]float64, pixels)
	for k := range constant {
		constant[k] = 1
	}

	offset, ok := minimize2(func(z [2]float64) ([]float64, bool) {
		columns := make([][]float64, 0, len(anchors)+1)

		for _, i := range anchors {
			t, ok := template([2]float64{sources[i][0] + z[0], sources[i][1] + z[1]})
			if !ok {
				return nil, false
			}

			columns = append(columns, t)
		}

		fit, ok := weightedFit(append(columns, constant), img.Mean, img.PointNoise, img.Valid)

		return fit.residuals, ok
	}, [2]float64{}, [2]float64{-.5, -.5}, [2]float64{.5, .5})
	if !ok {
		return PRFFit{}, fmt.Errorf("%w: no offset fits the image's mean", ErrNotMeasured)
	}

	fitAt := func(at [2]float64) (*PositionFit, []float64, bool) {
		t, ok := template(at)
		if !ok {
			return nil, nil, false
		}

		fit, ok := weightedFit([][]float64{t, constant}, img.Depth, img.Sigma, img.Valid)
		if !ok {
			return nil, nil, false
		}

		return &PositionFit{Center: at, Amplitude: fit.beta[0], AmplitudeSigma: math.Sqrt(fit.cov[0][0]), Chi2: fit.chi2},
			fit.residuals, true
	}

	f := PRFFit{Offset: offset, Sources: make([]*PositionFit, len(sources))}

	for i, s := range sources {
		if at := [2]float64{s[0] + offset[0], s[1] + offset[1]}; img.reaches(at, lo, hi) {
			f.Sources[i], _, _ = fitAt(at)
		}
	}

	start := [2]float64{sources[anchors[0]][0] + offset[0], sources[anchors[0]][1] + offset[1]}
	f.Free = freeFit(fitAt, start, [2]float64{-2, -2}, [2]float64{float64(img.Columns) + 1, float64(img.Rows) + 1})

	return f, nil
}

// freeFit fits the PRF free to move within lo to hi, from start, and is nil
// where the fit fails.
func freeFit(fitAt func([2]float64) (*PositionFit, []float64, bool), start, lo, hi [2]float64) *PositionFit {
	center, ok := minimize2(func(at [2]float64) ([]float64, bool) {
		_, residuals, ok := fitAt(at)

		return residuals, ok
	}, start, lo, hi)
	if !ok {
		return nil
	}

	fit, _, _ := fitAt(center)

	return fit
}

// reaches reports whether a PRF measured lo to hi from a source at position p
// reaches the center of a valid pixel, rather than only through its values
// beyond.
func (img *DifferenceImage) reaches(p, lo, hi [2]float64) bool {
	for k, ok := range img.Valid {
		dc, dr := float64(k%img.Columns)-p[0], float64(k/img.Columns)-p[1]
		if ok && dc >= lo[0] && dc <= hi[0] && dr >= lo[1] && dr <= hi[1] {
			return true
		}
	}

	return false
}

// checkFit refuses what FitPRF cannot fit, and returns the PRF's extent.
func checkFit(img DifferenceImage, prf PRF, sources [][2]float64, anchors []int) (lo, hi [2]float64, err error) {
	if prf == nil {
		return lo, hi, fmt.Errorf("%w: no PRF", ErrInvalidInput)
	}

	if img.Rows <= 0 || img.Columns <= 0 {
		return lo, hi, fmt.Errorf("%w: an image of %d × %d pixels", ErrInvalidInput, img.Rows, img.Columns)
	}

	pixels := img.Rows * img.Columns
	if len(img.Depth) != pixels || len(img.Sigma) != pixels || len(img.Mean) != pixels ||
		len(img.PointNoise) != pixels || len(img.Valid) != pixels {
		return lo, hi, fmt.Errorf("%w: an image of %d pixels with %d depths, %d errors, %d means, %d point noises and %d flags",
			ErrInvalidInput, pixels, len(img.Depth), len(img.Sigma), len(img.Mean), len(img.PointNoise), len(img.Valid))
	}

	valid := 0

	for k, ok := range img.Valid {
		if !ok {
			continue
		}

		if !finite(img.Depth[k]) || !finite(img.Mean[k]) || !(img.Sigma[k] > 0) || !finite(img.Sigma[k]) ||
			!(img.PointNoise[k] > 0) || !finite(img.PointNoise[k]) {
			return lo, hi, fmt.Errorf("%w: valid pixel %d has depth %v ± %v and mean %v with point noise %v",
				ErrInvalidInput, k, img.Depth[k], img.Sigma[k], img.Mean[k], img.PointNoise[k])
		}

		valid++
	}

	for i, s := range sources {
		if !finite(s[0]) || !finite(s[1]) {
			return lo, hi, fmt.Errorf("%w: source %d is at %v", ErrInvalidInput, i, s)
		}
	}

	if len(anchors) == 0 {
		return lo, hi, fmt.Errorf("%w: no anchor", ErrInvalidInput)
	}

	for j, i := range anchors {
		if i < 0 || i >= len(sources) || slices.Contains(anchors[:j], i) {
			return lo, hi, fmt.Errorf("%w: anchor %d is source %d of %d, or given twice", ErrInvalidInput, j, i, len(sources))
		}
	}

	if n := len(prf.Template(sources[anchors[0]])); n != pixels {
		return lo, hi, fmt.Errorf("%w: a template of %d values for %d pixels", ErrInvalidInput, n, pixels)
	}

	lo, hi = prf.Extent()
	if !finite(lo[0]) || !finite(lo[1]) || !finite(hi[0]) || !finite(hi[1]) || lo[0] > hi[0] || lo[1] > hi[1] {
		return lo, hi, fmt.Errorf("%w: an extent from %v to %v", ErrInvalidInput, lo, hi)
	}

	if valid == 0 {
		return lo, hi, fmt.Errorf("%w: no valid pixel", ErrNotMeasured)
	}

	return lo, hi, nil
}
