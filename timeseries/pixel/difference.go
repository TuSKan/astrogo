package pixel

import (
	"fmt"
	"math"
	"slices"

	"github.com/TuSKan/astrogo/timeseries/internal/boxfit"
	"github.com/TuSKan/astrogo/timeseries/vet"
	"github.com/TuSKan/astrogo/unit"
)

// DifferenceImage is a transit's depth in each pixel of a stamp of Rows ×
// Columns pixels, in the flux's units, one value per pixel, numbered as in
// [Stamp].
//
// Cycles are the transits measured, in periods from the ephemeris's
// midpoint, and EventDepths and EventSigmas each one's depth in every pixel
// and its error, NaN where the event did not measure the pixel. Depth combines
// the events by inverse variance, and Sigma is the larger of its formal error
// and the error robust to the events' scatter, which treats them as
// independent clusters. Valid marks a pixel measured in more than 90% of the
// exposures whose Depth and Sigma are finite with Sigma positive, and
// ValidPixels counts them; elsewhere Depth and Sigma may be NaN.
//
// Mean is each pixel's median flux over the exposures that measured it, and
// PointNoise its median error, at least 1 in the flux's units, which is
// Planethunt's floor of 1 e⁻/s for Kepler's calibrated flux. Both are NaN for
// a pixel never measured.
type DifferenceImage struct {
	Rows, Columns            int
	Cycles                   []int
	Depth, Sigma             []float64
	Mean, PointNoise         []float64
	Valid                    []bool
	ValidPixels              int
	EventDepths, EventSigmas [][]float64
}

// Difference measures the transit's depth in each pixel of the stamp, as
// Planethunt's pixel_localize.py does.
//
// A predicted transit is an event if at least 15 exposures lie within 0.4 day
// of its midpoint, two of them overlapping the transit and four each more than
// a duration before and after it. In each pixel measured in more than 90% of
// the exposures, the event's exposures with a finite flux and a positive
// error, if there are at least 12, are fitted as flux = c0 + c1·t −
// depth·box by weighted least squares, box being the fraction of each
// exposure, of length exposure, inside the transit. Each error is raised to
// the pixel's point-to-point scatter over the window, 1.4826 times the median
// absolute deviation of successive fluxes' differences, over √2, and the
// depth's error is inflated by the fit's reduced χ² when that exceeds one.
// The events are combined as [DifferenceImage] describes; the robust error
// divides by N − 1 for all N events, as Planethunt does, including those that
// did not measure the pixel.
//
// It returns an error wrapping [ErrInvalidInput] for a stamp, exposure or
// ephemeris it cannot use, and one wrapping [ErrNotMeasured] for fewer than
// two events.
func Difference(s Stamp, exposure unit.Duration, e vet.Ephemeris) (DifferenceImage, error) {
	if err := check(s, e); err != nil {
		return DifferenceImage{}, err
	}

	if !(exposure > 0) || !finite(float64(exposure)) {
		return DifferenceImage{}, fmt.Errorf("%w: an exposure of %v", ErrInvalidInput, exposure)
	}

	pixels := s.Rows * s.Columns
	usable := make([]bool, pixels)

	for k := range usable {
		measured := 0

		for _, image := range s.Flux {
			if !math.IsNaN(image[k]) {
				measured++
			}
		}

		usable[k] = float64(measured) > .9*float64(len(s.Flux))
	}

	var cycles []int

	for _, t := range s.TimeOffsets {
		if n := cycleOf(t, e); !slices.Contains(cycles, n) {
			cycles = append(cycles, n)
		}
	}

	slices.Sort(cycles)

	img := DifferenceImage{Rows: s.Rows, Columns: s.Columns}

	for _, n := range cycles {
		depth, sigma, ok := pixelEvent(s, usable, exposure, e.Midpoint+unit.Duration(n)*e.Period, e.Duration)
		if !ok {
			continue
		}

		img.Cycles = append(img.Cycles, n)
		img.EventDepths = append(img.EventDepths, depth)
		img.EventSigmas = append(img.EventSigmas, sigma)
	}

	if len(img.Cycles) < 2 {
		return DifferenceImage{}, fmt.Errorf("%w: a difference image needs two events, not %d", ErrNotMeasured, len(img.Cycles))
	}

	img.combine(usable)
	img.Mean, img.PointNoise = nanPixels(pixels), nanPixels(pixels)

	for k := range pixels {
		var flux, sigma []float64

		for i, image := range s.Flux {
			if !math.IsNaN(image[k]) {
				flux = append(flux, image[k])
			}

			if !math.IsNaN(s.FluxSigma[i][k]) {
				sigma = append(sigma, s.FluxSigma[i][k])
			}
		}

		if len(flux) > 0 {
			img.Mean[k] = boxfit.Median(flux)
		}

		if len(sigma) > 0 {
			img.PointNoise[k] = max(boxfit.Median(sigma), 1)
		}
	}

	return img, nil
}

// pixelEvent fits the transit centered at center in each usable pixel, or
// reports that its window does not make an event.
func pixelEvent(s Stamp, usable []bool, exposure, center, duration unit.Duration) (depth, sigma []float64, ok bool) {
	var rows []int

	var x, box []float64

	inBox, before, after := 0, 0, 0

	for i, t := range s.TimeOffsets {
		d := t - center
		if math.Abs(float64(d)) >= float64(window) {
			continue
		}

		b := boxfit.Overlap(float64(d), float64(exposure), float64(duration))

		rows, x, box = append(rows, i), append(x, float64(d)), append(box, b)

		if b > 0 {
			inBox++
		}

		if d < -duration {
			before++
		} else if d > duration {
			after++
		}
	}

	if len(rows) < 15 || inBox < 2 || before < 4 || after < 4 {
		return nil, nil, false
	}

	depth, sigma = nanPixels(len(usable)), nanPixels(len(usable))

	for k, use := range usable {
		if !use {
			continue
		}

		var xs, bs, ys, es []float64

		for j, i := range rows {
			if y, e := s.Flux[i][k], s.FluxSigma[i][k]; !math.IsNaN(y) && e > 0 {
				xs, bs, ys, es = append(xs, x[j]), append(bs, box[j]), append(ys, y), append(es, e)
			}
		}

		if len(ys) < 12 {
			continue
		}

		if d, e, _, fitted := boxfit.Depth(xs, bs, ys, es, boxfit.SuccessiveScatter(ys), float64(window)); fitted {
			depth[k], sigma[k] = d, e
		}
	}

	return depth, sigma, true
}

// combine weights each pixel's events by inverse variance.
func (img *DifferenceImage) combine(usable []bool) {
	pixels := len(usable)
	img.Depth, img.Sigma = nanPixels(pixels), nanPixels(pixels)
	img.Valid = make([]bool, pixels)
	n := float64(len(img.EventDepths))

	for k, use := range usable {
		var sw, swd float64

		for e, depths := range img.EventDepths {
			if s := img.EventSigmas[e][k]; !math.IsNaN(depths[k]) && !math.IsNaN(s) {
				w := 1 / (s * s)
				sw += w
				swd += w * depths[k]
			}
		}

		mu := swd / sw

		var spread float64

		for e, depths := range img.EventDepths {
			if s := img.EventSigmas[e][k]; !math.IsNaN(depths[k]) && !math.IsNaN(s) {
				a := (depths[k] - mu) * (1 / (s * s)) / sw
				spread += a * a
			}
		}

		sigma := max(math.Sqrt(1/sw), math.Sqrt(spread*n/(n-1)))
		img.Depth[k], img.Sigma[k] = mu, sigma

		img.Valid[k] = use && finite(mu) && finite(sigma) && sigma > 0
		if img.Valid[k] {
			img.ValidPixels++
		}
	}
}

// nanPixels is n values, each NaN.
func nanPixels(n int) []float64 {
	v := make([]float64, n)
	for k := range v {
		v[k] = math.NaN()
	}

	return v
}
