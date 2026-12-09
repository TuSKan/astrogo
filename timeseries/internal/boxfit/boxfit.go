// Package boxfit fits the depth of a box-shaped dip over a local line, the
// measurement timeseries/vet makes of each transit and timeseries/pixel of
// each pixel, and holds what else both share: the robust statistics, the
// check of an ephemeris, and the combination of the events' depths.
package boxfit

import (
	"math"
	"slices"
)

// Depth fits flux = c0 + c1·x/window − depth·box by weighted least squares,
// where box is the fraction of each exposure inside the dip and x its time
// from the dip's center, in any unit window shares. Each error is raised to
// at least floor, and a missing, non-finite or non-positive one is taken as
// floor. The depth's error is inflated by the reduced χ², inflation, when that
// exceeds one. A singular fit is refused.
func Depth(x, box, flux, sigma []float64, floor, window float64) (depth, depthSigma, inflation float64, ok bool) {
	var normal [3][3]float64

	var rhs [3]float64

	w := make([]float64, len(x))
	for i := range x {
		s := sigma[i]
		if !finite(s) || s <= 0 {
			s = floor
		}

		s = max(s, floor)
		w[i] = 1 / (s * s)

		f := [3]float64{1, x[i] / window, -box[i]}
		for j := range 3 {
			rhs[j] += w[i] * f[j] * flux[i]
			for k := range 3 {
				normal[j][k] += w[i] * f[j] * f[k]
			}
		}
	}

	cov, ok := invert3(normal)
	if !ok {
		return 0, 0, 0, false
	}

	var beta [3]float64

	for j := range 3 {
		for k := range 3 {
			beta[j] += cov[j][k] * rhs[k]
		}
	}

	var chi2 float64

	for i := range x {
		res := flux[i] - (beta[0] + beta[1]*x[i]/window - beta[2]*box[i])
		chi2 += w[i] * res * res
	}

	inflation = max(1, chi2/float64(max(1, len(x)-3)))

	return beta[2], math.Sqrt(cov[2][2] * inflation), inflation, true
}

// Overlap is the fraction of an exposure of length exposure, centered at x
// from the center of a dip lasting duration, that falls inside the dip.
func Overlap(x, exposure, duration float64) float64 {
	return max(0, min(x+exposure/2, duration/2)-max(x-exposure/2, -duration/2)) / exposure
}

// invert3 inverts a 3×3 matrix by its cofactors, refusing a singular one.
func invert3(m [3][3]float64) ([3][3]float64, bool) {
	var inv [3][3]float64

	for i := range 3 {
		for j := range 3 {
			a, b := (j+1)%3, (j+2)%3
			c, d := (i+1)%3, (i+2)%3
			inv[i][j] = m[a][c]*m[b][d] - m[a][d]*m[b][c]
		}
	}

	det := m[0][0]*inv[0][0] + m[0][1]*inv[1][0] + m[0][2]*inv[2][0]
	if det == 0 || !finite(det) {
		return inv, false
	}

	for i := range 3 {
		for j := range 3 {
			inv[i][j] /= det
		}
	}

	return inv, true
}

// Median is the median of xs, the mean of the middle two for an even count.
// xs must not be empty.
func Median(xs []float64) float64 {
	s := slices.Clone(xs)
	slices.Sort(s)

	m := len(s) / 2
	if len(s)%2 == 0 {
		return (s[m-1] + s[m]) / 2
	}

	return s[m]
}

// MAD is the median absolute deviation of xs scaled to a Gaussian's sigma,
// 1.4826 times the median of |x − median|. xs must not be empty.
func MAD(xs []float64) float64 {
	m := Median(xs)

	dev := make([]float64, len(xs))
	for i, x := range xs {
		dev[i] = math.Abs(x - m)
	}

	return 1.4826 * Median(dev)
}

// SuccessiveScatter is the scatter of successive differences of xs over √2,
// MAD of the differences: the white noise of a series whose trend varies
// slowly next to its sampling. It is 0 for fewer than two values.
func SuccessiveScatter(xs []float64) float64 {
	if len(xs) < 2 {
		return 0
	}

	diffs := make([]float64, len(xs)-1)
	for i := range diffs {
		diffs[i] = xs[i+1] - xs[i]
	}

	return MAD(diffs) / math.Sqrt2
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }
