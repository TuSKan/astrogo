package transit

import (
	"math"
	"slices"
)

// Estimate covariance from baseline samples at actual time separations and
// propagate it through the profiled midpoint influences. Triangular tapering
// limits the contribution of poorly estimated long lags.
func (d data) stationaryVariance(center, halfDuration, depth, info float64, g, slope []float64) float64 {
	const bins = 90

	gaps := make([]float64, len(d.p)-1)
	for i := range gaps {
		gaps[i] = d.p[i+1].t - d.p[i].t
	}

	slices.Sort(gaps)
	width := gaps[len(gaps)/2]

	maxLag := min(1800., float64(bins)*width)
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

	var (
		cov, prop [bins + 1]float64
		pairs     [bins + 1]int
	)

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
