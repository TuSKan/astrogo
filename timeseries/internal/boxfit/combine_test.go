package boxfit

import (
	"errors"
	"math"
	"testing"

	"github.com/TuSKan/astrogo/timeseries"
	"github.com/TuSKan/astrogo/unit"
)

// TestCheckEphemeris: an ephemeris passes with a finite midpoint and period
// and a positive duration under 0.23 of the period, and fails otherwise.
func TestCheckEphemeris(t *testing.T) {
	good := timeseries.Ephemeris{Period: unit.Days(10), Midpoint: unit.Days(-3), Duration: unit.Hours(5)}
	if err := CheckEphemeris(good); err != nil {
		t.Fatalf("a good ephemeris: %v", err)
	}

	if err := CheckEphemeris(timeseries.Ephemeris{Period: unit.Days(10), Duration: unit.Days(2.2999)}); err != nil {
		t.Errorf("a duration just under 0.23 of the period: %v", err)
	}

	for _, tc := range []struct {
		name string
		edit func(*timeseries.Ephemeris)
	}{
		{"no duration", func(e *timeseries.Ephemeris) { e.Duration = 0 }},
		{"a negative duration", func(e *timeseries.Ephemeris) { e.Duration = -e.Duration }},
		{"a duration of 0.23 period", func(e *timeseries.Ephemeris) { e.Duration = .23 * e.Period }},
		{"a NaN duration", func(e *timeseries.Ephemeris) { e.Duration = unit.Duration(math.NaN()) }},
		{"a negative period", func(e *timeseries.Ephemeris) { e.Period = -e.Period }},
		{"a NaN period", func(e *timeseries.Ephemeris) { e.Period = unit.Duration(math.NaN()) }},
		{"an infinite period", func(e *timeseries.Ephemeris) { e.Period = unit.Duration(math.Inf(1)) }},
		{"a NaN midpoint", func(e *timeseries.Ephemeris) { e.Midpoint = unit.Duration(math.NaN()) }},
		{"an infinite midpoint", func(e *timeseries.Ephemeris) { e.Midpoint = unit.Duration(math.Inf(-1)) }},
	} {
		e := good
		tc.edit(&e)

		if err := CheckEphemeris(e); !errors.Is(err, ErrEphemeris) {
			t.Errorf("%s: %v, want ErrEphemeris", tc.name, err)
		}
	}
}

// TestCombine: the mean, formal error and cluster-robust error agree with the
// same estimator written as Planethunt's vetting writes it, each weight
// divided by their sum first; a NaN depth or error is skipped but counts
// toward n; and with n under 2 the cluster-robust error is the formal one.
func TestCombine(t *testing.T) {
	depths, sigmas := []float64{1.3e-3, 2.1e-3, 4.7e-4, 1.9e-3, 8e-4}, []float64{4e-4, 9e-4, 3e-4, 5e-4, 6e-4}

	var total float64
	for _, s := range sigmas {
		total += 1 / (s * s)
	}

	var wantMean, spread float64
	for i, d := range depths {
		wantMean += d / (sigmas[i] * sigmas[i]) / total
	}

	for i, d := range depths {
		a := 1 / (sigmas[i] * sigmas[i]) / total
		spread += (a * (d - wantMean)) * (a * (d - wantMean))
	}

	wantWhite, wantCluster := 1/math.Sqrt(total), math.Sqrt(spread*5/4)

	mean, white, cluster := Combine(depths, sigmas, len(depths))
	for _, c := range []struct {
		name      string
		got, want float64
	}{{"mean", mean, wantMean}, {"formal error", white, wantWhite}, {"cluster-robust error", cluster, wantCluster}} {
		if math.Abs(c.got-c.want) > 1e-14*math.Abs(c.want) {
			t.Errorf("%s %.17g, want %.17g", c.name, c.got, c.want)
		}
	}

	// Depths 1 and 3, each ±1: mean 2, formal error 1/√2, and a spread of
	// (½)² + (½)² that the count scales by n/(n − 1).
	for _, tc := range []struct {
		name           string
		depths, sigmas []float64
		n              int
		cluster        float64
	}{
		{"a NaN depth counted", []float64{1, math.NaN(), 3}, []float64{1, 1, 1}, 3, math.Sqrt(.75)},
		{"a NaN error counted", []float64{1, 2, 3}, []float64{1, math.NaN(), 1}, 3, math.Sqrt(.75)},
		{"nothing skipped", []float64{1, 3}, []float64{1, 1}, 2, 1},
	} {
		mean, white, cluster := Combine(tc.depths, tc.sigmas, tc.n)
		if mean != 2 || math.Abs(white-math.Sqrt(.5)) > 1e-16 || math.Abs(cluster-tc.cluster) > 1e-15 {
			t.Errorf("%s: %v ± %v, cluster-robust %v, want 2 ± %v and %v", tc.name, mean, white, cluster, math.Sqrt(.5), tc.cluster)
		}
	}

	if mean, white, cluster := Combine([]float64{5}, []float64{2}, 1); mean != 5 || white != 2 || cluster != 2 {
		t.Errorf("one event: %v ± %v, cluster-robust %v, want 5 ± 2 twice", mean, white, cluster)
	}

	if mean, white, _ := Combine([]float64{math.NaN(), 1}, []float64{1, math.NaN()}, 2); !math.IsNaN(mean) || !math.IsInf(white, 1) {
		t.Errorf("nothing measured: %v ± %v, want NaN ± +Inf", mean, white)
	}
}
