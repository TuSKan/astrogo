package transit

import (
	"math"
	"slices"
)

// stationaryVariance propagates the residuals' autocovariance through the
// midpoint's per-exposure influence. The autocovariance is estimated from the
// baseline exposures, binned at multiples of the median exposure spacing, at
// lags up to the transit duration: the longest separation between two
// exposures that both bear on the midpoint, an ingress and an egress. A
// triangular (Bartlett) taper, falling to zero at that lag, limits the weight
// of the poorly sampled long lags. With irregular sampling the result can
// fall below the white-noise variance, or below zero, which is why Fit takes
// the largest of its estimates. It returns zero when the exposures are too
// sparse to estimate any lag: a spacing as long as the transit, fewer than 12
// baseline exposures, or fewer than 8 pairs at every lag.
func (d data) stationaryVariance(center, halfDuration, depth, info float64, g, slope []float64) float64 {
	gaps := make([]float64, len(d.p)-1)
	for i := range gaps {
		gaps[i] = d.p[i+1].t - d.p[i].t
	}

	slices.Sort(gaps)
	width := gaps[len(gaps)/2]

	maxLag := 2 * halfDuration
	if maxLag <= width {
		return 0
	}

	type value struct {
		res, coeff float64
		baseline   bool
	}

	values := make([]value, len(d.p))

	var baselineMean float64

	count := 0

	for i, p := range d.p {
		sq := math.Sqrt(p.w)
		v := value{(p.y + depth*g[i]) * sq, slope[i] * sq / info, math.Abs(p.t-center) > halfDuration+p.width/2}

		values[i] = v
		if v.baseline {
			baselineMean += v.res
			count++
		}
	}

	if count < 12 {
		return 0
	}

	baselineMean /= float64(count)

	bins := int(math.Ceil(maxLag/width)) + 1
	cov, prop := make([]float64, bins), make([]float64, bins)
	pairs := make([]int, bins)

	for i, a := range values {
		for j := i; j < len(values); j++ {
			lag := d.p[j].t - d.p[i].t
			if lag >= maxLag {
				break
			}

			k := int(math.Round(lag / width))
			b := values[j]

			mult := 2.
			if j == i {
				mult = 1
			}

			prop[k] += mult * a.coeff * b.coeff * (1 - lag/maxLag)
			if a.baseline && b.baseline {
				cov[k] += (a.res - baselineMean) * (b.res - baselineMean)
				pairs[k]++
			}
		}
	}

	variance := 0.

	for k, n := range pairs {
		if n >= 8 {
			variance += prop[k] * cov[k] / float64(n)
		}
	}

	return variance
}
