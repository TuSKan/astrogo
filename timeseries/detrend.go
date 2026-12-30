package timeseries

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/TuSKan/astrogo/unit"
)

// ErrInvalidInput reports a light curve or a parameter [Detrend] cannot use.
var ErrInvalidInput = errors.New("timeseries: invalid input")

// Detrend divides each measurement's Flux and FluxSigma by the median raw flux
// around it, then subtracts one from the flux, so a steady star reads zero and
// a dip its fractional depth. The median is over the measurements of the same
// segment within width/2 of its time, both ends included, up to the first gap
// longer than gap between consecutive times of that segment on either side.
// Measurements for which mask is true are normalized but left out of every
// median, so a known transit does not lower the baseline around it; a nil
// mask leaves none out. Every median is of raw flux, so normalizing one
// measurement never changes another's.
//
// A measurement is dropped if its window holds fewer than minSamples
// measurements outside the mask, or its median is not positive. Detrend
// returns the others in input order, keeping their Segments if c has them,
// and their indices in c. The measurements may come in any order. Times,
// fluxes and errors must be finite, Segments and mask nil or one per
// measurement, width positive, gap non-negative and minSamples at least one;
// otherwise the error wraps [ErrInvalidInput]. Detrend neither mutates nor
// retains c or mask.
func Detrend(c LightCurve, width, gap unit.Duration, minSamples int, mask []bool) (LightCurve, []int, error) {
	n := len(c.TimeOffsets)
	if len(c.Flux) != n || len(c.FluxSigma) != n || (c.Segments != nil && len(c.Segments) != n) || (mask != nil && len(mask) != n) {
		return LightCurve{}, nil, fmt.Errorf("%w: %d times, %d fluxes, %d errors, %d segment labels and %d mask entries",
			ErrInvalidInput, n, len(c.Flux), len(c.FluxSigma), len(c.Segments), len(mask))
	}

	if !(width > 0) || !(gap >= 0) || minSamples < 1 {
		return LightCurve{}, nil, fmt.Errorf("%w: window width %v, gap %v and minimum sample count %d",
			ErrInvalidInput, width, gap, minSamples)
	}

	for i, t := range c.TimeOffsets {
		for _, x := range []float64{t.Seconds(), c.Flux[i], c.FluxSigma[i]} {
			if math.IsNaN(x) || math.IsInf(x, 0) {
				return LightCurve{}, nil, fmt.Errorf("%w: measurement %d has a time, flux or error that is not finite", ErrInvalidInput, i)
			}
		}
	}

	segment := func(i int) int {
		if c.Segments == nil {
			return 0
		}

		return c.Segments[i]
	}

	order := make([]int, n)
	for i := range order {
		order[i] = i
	}

	slices.SortStableFunc(order, func(a, b int) int {
		return cmp.Or(cmp.Compare(segment(a), segment(b)), cmp.Compare(c.TimeOffsets[a], c.TimeOffsets[b]))
	})

	half := width / 2
	medians := make([]float64, n)

	var window []float64 // the unmasked fluxes of the window, ascending

	// Each pass takes one stretch of a segment without a gap, in time order.
	for first := 0; first < n; {
		last := first + 1
		for last < n && segment(order[last]) == segment(order[first]) &&
			c.TimeOffsets[order[last]]-c.TimeOffsets[order[last-1]] <= gap {
			last++
		}

		window = window[:0]

		lo, hi := first, first
		for _, i := range order[first:last] {
			t := c.TimeOffsets[i]
			for ; hi < last && c.TimeOffsets[order[hi]] <= t+half; hi++ {
				if k := order[hi]; mask == nil || !mask[k] {
					at, _ := slices.BinarySearch(window, c.Flux[k])
					window = slices.Insert(window, at, c.Flux[k])
				}
			}

			for ; c.TimeOffsets[order[lo]] < t-half; lo++ {
				if k := order[lo]; mask == nil || !mask[k] {
					at, _ := slices.BinarySearch(window, c.Flux[k])
					window = slices.Delete(window, at, at+1)
				}
			}

			medians[i] = math.NaN()

			if len(window) >= minSamples {
				m := len(window) / 2
				if medians[i] = window[m]; len(window)%2 == 0 {
					medians[i] = .5*window[m-1] + .5*window[m]
				}
			}
		}

		first = last
	}

	var (
		out  LightCurve
		kept []int
	)

	for i, m := range medians {
		// NaN marks a window with too few measurements.
		if !(m > 0) {
			continue
		}

		kept = append(kept, i)
		out.TimeOffsets = append(out.TimeOffsets, c.TimeOffsets[i])
		out.Flux = append(out.Flux, c.Flux[i]/m-1)
		out.FluxSigma = append(out.FluxSigma, c.FluxSigma[i]/m)

		if c.Segments != nil {
			out.Segments = append(out.Segments, c.Segments[i])
		}
	}

	return out, kept, nil
}
