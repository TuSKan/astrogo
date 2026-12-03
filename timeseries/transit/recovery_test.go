package transit

import (
	"math"
	"testing"

	"github.com/TuSKan/astrogo/unit"
)

// A symmetric signal on a sloping baseline has a known midpoint, even with
// symmetric correlated residuals. The center is offset from the ephemeris seed.
func TestFitRecoversMidpointWithCorrelatedNoise(t *testing.T) {
	t.Parallel()

	template, err := NewTemplate(Geometry{Period: unit.Days(1.34), RadiusRatio: .15, ScaledSemimajorAxis: 5.45, Impact: .1, U1: .38, U2: .21})
	if err != nil {
		t.Fatal(err)
	}

	const shift, cadence, depth = 83., 120., .025

	var clean, correlated []Exposure

	for i := -150; i <= 150; i++ {
		offset := float64(i) * cadence
		r := Exposure{
			Offset: unit.Seconds(offset + shift), Width: unit.Seconds(cadence),
			Flux: 1 + offset*1e-7 - depth*template.average(offset, cadence), Sigma: .001,
		}
		clean = append(clean, r)
		r.Flux += .002 * math.Cos(2*math.Pi*offset/1180)
		correlated = append(correlated, r)
	}

	measure := func(rows []Exposure) Measurement {
		t.Helper()

		m, err := template.Fit(rows, unit.Minutes(20))
		if err != nil || m.Status != Measured {
			t.Fatalf("Fit returned %+v, error %v", m, err)
		}

		if math.Abs(m.Offset.Seconds()-shift) > .1 || !(m.Sigma > 0) {
			t.Fatalf("midpoint %g +/- %g seconds, want %g", m.Offset.Seconds(), m.Sigma.Seconds(), shift)
		}

		return m
	}

	first := measure(clean)
	second := measure(correlated)

	if math.Abs(first.Depth-depth) > 1e-6 || !(second.Sigma > first.Sigma && second.ChiSquare > first.ChiSquare) {
		t.Fatalf("clean and correlated measurements: %+v, %+v", first, second)
	}

	// Cut the event at conjunction. Ingress alone cannot establish the midpoint.
	partial, err := template.Fit(clean[:len(clean)/2], unit.Minutes(20))
	if err != nil || partial.Status != "insufficient coverage" || partial.Sigma != 0 {
		t.Fatalf("partial transit returned %+v, error %v", partial, err)
	}
}
