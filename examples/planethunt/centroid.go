package main

import (
	"math"
	"slices"
)

// centroidSource is one source the centroid test is checked against: where
// it falls on the stamp, 0-based column and row, and the shift a dip on it
// would give.
type centroidSource struct {
	Name             string
	Pixel, Predicted [2]float64
	Chi2             float64
}

// centroidShift is one quarter's flux-weighted centroid test, as
// Planethunt's validation runs it on the raw pixels.
//
// The summed flux is over the pixels measured in every exposure with a
// positive median flux, and Center is the median of its centroid. Each event
// is measured against a line fitted to its exposures more than half a
// duration and 0.03 day from the midpoint, within 0.4 day, over those within
// 0.4 duration of it. Depth is the mean fractional dip of the summed flux and
// Shift the mean centroid shift, column and row, each with its standard
// error over the events.
//
// A dip on a source at x would shift the centroid by −Depth·(x − Center), to
// first order; Chi2 compares that with the measured shift.
type centroidShift struct {
	Events, Pixels    int
	Depth, DepthSigma float64
	Shift, ShiftSigma [2]float64
	Center            [2]float64
	NoShiftChi2       float64
	Sources           []centroidSource
}

// centroidShiftOf measures the centroid test in one quarter. It needs three
// events, each with two exposures in transit and eight outside it.
func centroidShiftOf(tp targetPixels, e ephemeris) (centroidShift, bool) {
	var c centroidShift

	var pixels []int

	for k := range tp.Rows * tp.Columns {
		flux := make([]float64, len(tp.flux))

		measured := true

		for i, image := range tp.flux {
			flux[i] = image[k]
			measured = measured && finite(image[k])
		}

		if measured && median(flux) > 0 {
			pixels = append(pixels, k)
		}
	}

	c.Pixels = len(pixels)
	if c.Pixels == 0 {
		return c, false
	}

	n := len(tp.times)
	sum, cx, cy := make([]float64, n), make([]float64, n), make([]float64, n)

	for i, image := range tp.flux {
		var sx, sy float64

		for _, k := range pixels {
			sum[i] += image[k]
			sx += image[k] * float64(k%tp.Columns)
			sy += image[k] * float64(k/tp.Columns)
		}

		cx[i], cy[i] = sx/sum[i], sy/sum[i]
	}

	level := median(sum)
	normalized := make([]float64, n)

	for i, s := range sum {
		normalized[i] = s / level
	}

	period, epoch, duration := e.PeriodDays, e.MidBTJD, e.DurationHours/24
	cycle, offset := make([]int, n), make([]float64, n)

	var cycles []int

	for i, t := range tp.times {
		cycle[i] = int(math.RoundToEven((t - epoch) / period))
		offset[i] = t - (epoch + float64(cycle[i])*period)

		if !slices.Contains(cycles, cycle[i]) {
			cycles = append(cycles, cycle[i])
		}
	}

	slices.Sort(cycles)

	var depths, shiftX, shiftY []float64

	for _, m := range cycles {
		var in, out []int

		for i := range n {
			if cycle[i] != m || math.Abs(offset[i]) >= .4 {
				continue
			}

			if math.Abs(offset[i]) < duration*.4 {
				in = append(in, i)
			}

			if math.Abs(offset[i]) > duration/2+.03 {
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

	c.Events = len(depths)
	if c.Events < 3 {
		return c, false
	}

	c.Depth, c.DepthSigma = meanAndError(depths)
	c.Shift[0], c.ShiftSigma[0] = meanAndError(shiftX)
	c.Shift[1], c.ShiftSigma[1] = meanAndError(shiftY)
	c.Center = [2]float64{median(cx), median(cy)}
	c.NoShiftChi2 = c.chi2([2]float64{})

	return c, true
}

// addSource predicts and scores the shift a dip on a source at pixel would
// give.
func (c *centroidShift) addSource(name string, pixel [2]float64) {
	s := centroidSource{Name: name, Pixel: pixel}

	for j := range 2 {
		s.Predicted[j] = -c.Depth * (pixel[j] - c.Center[j])
	}

	s.Chi2 = c.chi2(s.Predicted)
	c.Sources = append(c.Sources, s)
}

func (c *centroidShift) chi2(predicted [2]float64) float64 {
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
