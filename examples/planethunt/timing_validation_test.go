//go:build validation

package main

import (
	"fmt"
	"math"
	"slices"
	"testing"

	"github.com/TuSKan/astrogo/timeseries/transit"
)

// TestTimingCalibration derives the interval factors in wasp4-timing.json and
// checks them on trials they were not derived from. For each cadence and
// noise group, 80 calibration trials give the ratios |error|/Sigma; the 61st
// and 79th of them in order are upper bounds, at about 92% and 91%
// confidence, on the ratios' 68.27th and 95th percentiles. A cadence's factor
// is the larger of its two noise groups' bounds, rounded up to 0.01, and the
// fixture must hold exactly that, to within the rounding.
//
// Then 80 holdout trials per group, on other seeds, must not cover the truth
// demonstrably less often than nominal: at least 42 inside the 68.27%
// interval and 69 inside the 95% one, the counts a binomial distribution at
// the nominal rate falls below with probability under 0.135%, its 3σ lower
// tail. The holdout's mean error must lie within three standard errors of
// zero, since masked detrending should not bias a midpoint.
func TestTimingCalibration(t *testing.T) {
	t.Parallel()

	const n = 80

	cfg, model := wasp4Timing(t)

	for _, cad := range []int{20, 120} {
		var (
			cal            intervalCalibration
			need68, need95 float64
		)

		for _, c := range cfg.Calibration {
			if c.CadenceSeconds == float64(cad) {
				cal = c
			}
		}

		for _, red := range []bool{false, true} {
			name := fmt.Sprintf("cadence %d s, red noise %t", cad, red)

			var ratios, errors []float64

			hits68, hits95 := 0, 0

			for stage := range 2 {
				for i := range n {
					m, truth := injected(t, cfg, model, cad, red, timingSeed(cad, red, stage, i), false)
					if m.Status != transit.Measured {
						t.Errorf("%s, stage %d, trial %d: not measured: %s", name, stage, i, m.Status)
						continue
					}

					delta := m.Offset.Seconds() - truth
					ratio := math.Abs(delta) / m.Sigma.Seconds()

					if stage == 0 {
						ratios = append(ratios, ratio)
						continue
					}

					errors = append(errors, delta)

					if ratio <= cal.Factor68 {
						hits68++
					}

					if ratio <= cal.Factor95 {
						hits95++
					}
				}
			}

			if len(ratios) != n || len(errors) != n {
				continue
			}

			slices.Sort(ratios)
			need68, need95 = max(need68, ratios[60]), max(need95, ratios[78])

			mean, sd := 0., 0.
			for _, d := range errors {
				mean += d / n
			}

			for _, d := range errors {
				sd += (d - mean) * (d - mean) / (n - 1)
			}

			se := math.Sqrt(sd / n)
			t.Logf("%s: calibration bounds %.3f and %.3f; holdout %d/%d inside 68.27%%, %d/%d inside 95%%; mean error %.2f s, 95%% CI [%.2f, %.2f] s, scatter %.2f s",
				name, ratios[60], ratios[78], hits68, n, hits95, n, mean, mean-1.96*se, mean+1.96*se, math.Sqrt(sd))

			if hits68 < 42 || hits95 < 69 {
				t.Errorf("%s: holdout coverage %d/%d and %d/%d, below the 3σ binomial bounds 42 and 69", name, hits68, n, hits95, n)
			}

			if math.Abs(mean) > 3*se {
				t.Errorf("%s: holdout mean error %.2f s, more than three standard errors (%.2f s) from zero", name, mean, se)
			}
		}

		want68, want95 := math.Ceil(need68*100)/100, math.Ceil(need95*100)/100
		t.Logf("cadence %d s: Factor68 %.2f, Factor95 %.2f", cad, want68, want95)

		if math.Abs(cal.Factor68-want68) > .0100001 || math.Abs(cal.Factor95-want95) > .0100001 {
			t.Errorf("cadence %d s: fixture factors %.2f and %.2f, calibration gives %.2f and %.2f", cad, cal.Factor68, cal.Factor95, want68, want95)
		}
	}
}
