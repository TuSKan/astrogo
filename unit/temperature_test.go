package unit_test

import (
	"math"
	"testing"

	"github.com/TuSKan/astrogo/unit"
)

// TestTemperatureScales: the Celsius scale is the kelvin scale less 273.15,
// exactly, by definition. Each fixed point converts both ways, and a value
// comes back from a round trip to within the rounding of one addition.
func TestTemperatureScales(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		celsius unit.TemperatureC
		kelvin  unit.TemperatureK
	}{
		{"absolute zero", -273.15, 0},
		{"the ice point", 0, 273.15},
		{"the ISA sea level", 15, 288.15},
		{"where the scales meet Fahrenheit", -40, 233.15},
		{"the steam point", 100, 373.15},
	} {
		if got := tc.celsius.Kelvin(); math.Abs(float64(got-tc.kelvin)) > 1e-12 {
			t.Errorf("%s: %g °C is %.15g K, want %g K", tc.name, tc.celsius, got, tc.kelvin)
		}

		if got := tc.kelvin.Celsius(); math.Abs(float64(got-tc.celsius)) > 1e-12 {
			t.Errorf("%s: %g K is %.15g °C, want %g °C", tc.name, tc.kelvin, got, tc.celsius)
		}

		if back := tc.celsius.Kelvin().Celsius(); math.Abs(float64(back-tc.celsius)) > 1e-12 {
			t.Errorf("%s: %g °C came back from kelvin as %.15g °C", tc.name, tc.celsius, back)
		}
	}

	// The ice point is exact both ways: 273.15 is added and taken off, with
	// nothing to round.
	if got := unit.TemperatureC(0).Kelvin(); got != 273.15 {
		t.Errorf("0 °C is %.17g K, want exactly 273.15", got)
	}

	if got := unit.TemperatureK(273.15).Celsius(); got != 0 {
		t.Errorf("273.15 K is %.17g °C, want exactly 0", got)
	}

	// Neither conversion hides a value that is not a temperature.
	if got := unit.TemperatureC(math.NaN()).Kelvin(); !math.IsNaN(float64(got)) {
		t.Errorf("NaN °C is %g K, want NaN", got)
	}

	if got := unit.TemperatureK(math.Inf(1)).Celsius(); !math.IsInf(float64(got), 1) {
		t.Errorf("+Inf K is %g °C, want +Inf", got)
	}
}
