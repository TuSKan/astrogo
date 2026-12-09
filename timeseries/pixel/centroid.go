package pixel

import (
	"fmt"
	"math"
	"slices"

	"github.com/TuSKan/astrogo/timeseries/internal/boxfit"
	"github.com/TuSKan/astrogo/timeseries/vet"
	"github.com/TuSKan/astrogo/unit"
)

// CentroidShift is a stamp's flux-weighted centroid test. Positions are in
// pixels on the stamp, column first, as [Stamp] numbers them.
//
// The summed flux is over the Pixels pixels measured in every exposure with
// a positive median flux, and Center is the median of its flux-weighted
// centroid. Events transits were measured. Depth is the mean fractional dip of
// the summed flux over them, and Shift the mean shift of its centroid, each
// with its standard error over the events.
//
// A dip on a source at x would shift the centroid by −Depth·(x − Center), to
// first order. Sources holds, for each source asked about, that shift and its
// χ² against the measured shift, and NoShiftChi2 is the χ² of no shift at
// all. Each χ² has two degrees of freedom.
type CentroidShift struct {
	Events, Pixels    int
	Depth, DepthSigma float64
	Shift, ShiftSigma [2]float64
	Center            [2]float64
	NoShiftChi2       float64
	Sources           []SourceShift
}

// SourceShift is the centroid shift a dip on a source would give, column and
// row, and its χ² against the measured shift.
type SourceShift struct {
	Predicted [2]float64
	Chi2      float64
}

// Centroid measures the stamp's flux-weighted centroid test, as Planethunt's
// kcentroid_tpf.py does, and scores a dip on each of the sources, given as
// stamp positions, column first.
//
// Each transit is measured against a line fitted to its exposures within 0.4
// day of the midpoint but more than half a duration and 0.03 day from it,
// over its exposures within 0.4 duration of the midpoint: the mean residual of
// the summed flux, as a fraction of the line at the midpoint, and of the
// centroid's column and row. A transit needs two exposures in transit and
// eight outside it, and the test needs three transits.
//
// It returns an error wrapping [ErrInvalidInput] for a stamp, ephemeris or
// source position it cannot use, and one wrapping [ErrNotMeasured] for no
// pixel to sum or fewer than three events.
func Centroid(s Stamp, e vet.Ephemeris, sources [][2]float64) (CentroidShift, error) {
	if err := check(s, e); err != nil {
		return CentroidShift{}, err
	}

	for i, at := range sources {
		if !finite(at[0]) || !finite(at[1]) {
			return CentroidShift{}, fmt.Errorf("%w: source %d is at %v", ErrInvalidInput, i, at)
		}
	}

	pixels := summed(s)
	if len(pixels) == 0 {
		return CentroidShift{}, fmt.Errorf("%w: no pixel is measured in every exposure with a positive median flux", ErrNotMeasured)
	}

	n := len(s.TimeOffsets)
	sum, cx, cy := make([]float64, n), make([]float64, n), make([]float64, n)

	for i, image := range s.Flux {
		var sx, sy float64

		for _, k := range pixels {
			sum[i] += image[k]
			sx += image[k] * float64(k%s.Columns)
			sy += image[k] * float64(k/s.Columns)
		}

		cx[i], cy[i] = sx/sum[i], sy/sum[i]
	}

	level := boxfit.Median(sum)
	normalized := make([]float64, n)

	for i, f := range sum {
		normalized[i] = f / level
	}

	depths, shiftX, shiftY := centroidEvents(s.TimeOffsets, e, normalized, cx, cy)
	if len(depths) < 3 {
		return CentroidShift{}, fmt.Errorf("%w: the centroid test needs three events, not %d", ErrNotMeasured, len(depths))
	}

	c := CentroidShift{Events: len(depths), Pixels: len(pixels)}
	c.Depth, c.DepthSigma = meanAndError(depths)
	c.Shift[0], c.ShiftSigma[0] = meanAndError(shiftX)
	c.Shift[1], c.ShiftSigma[1] = meanAndError(shiftY)
	c.Center = [2]float64{boxfit.Median(cx), boxfit.Median(cy)}
	c.NoShiftChi2 = c.chi2([2]float64{})

	for _, at := range sources {
		var p SourceShift

		for j := range 2 {
			p.Predicted[j] = -c.Depth * (at[j] - c.Center[j])
		}

		p.Chi2 = c.chi2(p.Predicted)
		c.Sources = append(c.Sources, p)
	}

	return c, nil
}

// summed lists the pixels measured in every exposure with a positive median
// flux.
func summed(s Stamp) []int {
	var pixels []int

	flux := make([]float64, len(s.Flux))

	for k := range s.Rows * s.Columns {
		measured := true

		for i, image := range s.Flux {
			flux[i] = image[k]
			measured = measured && !math.IsNaN(image[k])
		}

		if measured && boxfit.Median(flux) > 0 {
			pixels = append(pixels, k)
		}
	}

	return pixels
}

// centroidEvents measures each transit's fractional dip and centroid shift.
func centroidEvents(times []unit.Duration, e vet.Ephemeris, normalized, cx, cy []float64) (depths, shiftX, shiftY []float64) {
	n := len(times)
	cycle, offset := make([]int, n), make([]float64, n)

	var cycles []int

	for i, t := range times {
		cycle[i] = cycleOf(t, e)
		offset[i] = float64(t - (e.Midpoint + unit.Duration(cycle[i])*e.Period))

		if !slices.Contains(cycles, cycle[i]) {
			cycles = append(cycles, cycle[i])
		}
	}

	slices.Sort(cycles)

	inside, outside := float64(e.Duration)*.4, float64(e.Duration/2+unit.Days(.03))

	for _, m := range cycles {
		var in, out []int

		for i := range n {
			if cycle[i] != m || math.Abs(offset[i]) >= float64(window) {
				continue
			}

			if math.Abs(offset[i]) < inside {
				in = append(in, i)
			}

			if math.Abs(offset[i]) > outside {
				out = append(out, i)
			}
		}

		if len(in) < 2 || len(out) < 8 {
			continue
		}

		for _, v := range []struct {
			series []float64
			to     *[]float64
			dip    bool
		}{{normalized, &depths, true}, {cx, &shiftX, false}, {cy, &shiftY, false}} {
			intercept, slope := lineFit(offset, v.series, out)

			var residual float64
			for _, i := range in {
				residual += v.series[i] - (slope*offset[i] + intercept)
			}

			residual /= float64(len(in))

			if v.dip {
				residual = -residual / intercept
			}

			*v.to = append(*v.to, residual)
		}
	}

	return depths, shiftX, shiftY
}

// chi2 is the measured shift's χ² against a predicted one.
func (c *CentroidShift) chi2(predicted [2]float64) float64 {
	var chi2 float64

	for j := range 2 {
		z := (c.Shift[j] - predicted[j]) / c.ShiftSigma[j]
		chi2 += z * z
	}

	return chi2
}

// lineFit fits y = intercept + slope·x by least squares over the rows given.
func lineFit(x, y []float64, rows []int) (intercept, slope float64) {
	var mx, my float64

	for _, i := range rows {
		mx += x[i]
		my += y[i]
	}

	mx /= float64(len(rows))
	my /= float64(len(rows))

	var sxy, sxx float64

	for _, i := range rows {
		sxy += (x[i] - mx) * (y[i] - my)
		sxx += (x[i] - mx) * (x[i] - mx)
	}

	slope = sxy / sxx

	return my - slope*mx, slope
}

// meanAndError is the mean of xs and its standard error, from the sample
// standard deviation.
func meanAndError(xs []float64) (mean, sigma float64) {
	for _, x := range xs {
		mean += x
	}

	mean /= float64(len(xs))

	var ss float64

	for _, x := range xs {
		ss += (x - mean) * (x - mean)
	}

	return mean, math.Sqrt(ss/float64(len(xs)-1)) / math.Sqrt(float64(len(xs)))
}
