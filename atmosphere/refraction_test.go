package atmosphere

import (
	"errors"
	"math"
	"testing"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/unit"
)

// ── Refraction Correctness ───────────────────────────────────────────────────

func TestRefractionBennett_KnownValues(t *testing.T) {
	model := RefractionBennett{}
	env := StandardRefraction()

	tests := []struct {
		name   string
		alt    float64 // degrees
		minRef float64 // minimum refraction in arcminutes
		maxRef float64 // maximum refraction in arcminutes
	}{
		{"zenith_90", 90, 0.0, 0.01},
		{"high_45", 45, 0.9, 1.1},
		{"medium_20", 20, 2.4, 2.8},
		{"low_10", 10, 5.0, 5.6},
		{"horizon_0", 0, 28.0, 40.0},
		// A line of sight well into the ground is not refracted.
		{"below_-10", -10, 0.0, 0.0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ref := model.RefractFromTrue(angle.Deg(tt.alt), env)

			// Signed, deliberately. This used to take math.Abs before
			// comparing, which made the bracket blind to the sign of every
			// row: -0.114 arcsec at the zenith passed the [0, 0.01] arcmin
			// case below, and -34.6 arcsec would have passed the 60-degree
			// one. Refraction is never negative, so let the bracket say so.
			refArcmin := ref.Degrees() * 60.0
			if refArcmin < tt.minRef || refArcmin > tt.maxRef {
				t.Errorf("altitude=%g°: refraction=%.3f arcmin, want [%.1f, %.1f]",
					tt.alt, refArcmin, tt.minRef, tt.maxRef)
			}
		})
	}
}

// TestRefractionBennettRoundTripsExactly: the true-to-observed direction is
// the observed-to-true formula inverted, so going there and back returns the
// altitude. The two directions used to be separate fits, Saemundsson's and
// Bennett's, 38 arcseconds apart at a true altitude of −1° (#588).
func TestRefractionBennettRoundTripsExactly(t *testing.T) {
	env := StandardRefraction()

	for h := -6.0; h <= 90; h += 0.25 {
		r := RefractionBennett{}.RefractFromTrue(angle.Deg(h), env)
		back := RefractionBennett{}.RefractFromApparent(angle.Deg(h)+r, env)

		if d := (back - r).Arcseconds(); math.Abs(d) > 1e-6 {
			t.Errorf("true %.2f°: %.6f″ forward, %.6f″ back, %+.2e″ apart",
				h, r.Arcseconds(), back.Arcseconds(), d)
		}
	}
}

// TestRefractionBennettTapersBelowItsTurnover: below an apparent altitude of
// √7.32 − 4.32 ≈ −1.61° the formula's argument grows again, and it would fall
// from 52.5′ to 3′ at −4° and then through its pole at −4.32°. Instead it
// tapers smoothly to zero, at −4.24° at 10 °C and 1010 hPa, so a line of
// sight into the ground is not refracted. Until #588 the old pair of formulas
// fell through that region and then dropped to zero at a cutoff of −4°.
//
// Three properties: the refraction is continuous across the turnover and the
// taper, it is zero below the taper, and the apparent altitude rises with the
// true one all the way down, so the forward direction can be inverted. The
// last is checked in the coldest, densest air the taper has to survive and
// at SOFA's shortest wavelength, which double the refraction.
func TestRefractionBennettTapersBelowItsTurnover(t *testing.T) {
	turnover := math.Sqrt(7.32) - 4.32

	for _, env := range []Refraction{
		{Pressure: 1010, Temperature: 10},
		{Pressure: 1080, Temperature: -60, Wavelength: 0.1},
	} {
		at := func(h float64) float64 {
			return RefractionBennett{}.RefractFromApparent(angle.Deg(h), env).Arcminutes()
		}

		if d := math.Abs(at(turnover+1e-9) - at(turnover-1e-9)); d > 1e-6 {
			t.Errorf("%+v: the refraction steps by %.2e′ at the turnover", env, d)
		}

		r0 := at(turnover)
		zero := turnover - 3*r0/60

		if got := at(zero - 0.01); got != 0 {
			t.Errorf("%+v: %.4f′ at %.2f°, below the taper's end at %.2f°; want 0", env, got, zero-0.01, zero)
		}

		if got := at(zero + 0.01); got <= 0 {
			t.Errorf("%+v: %.4f′ at %.2f°, just inside the taper; want it still positive", env, got, zero+0.01)
		}

		prevApparent := math.Inf(-1)

		for h := -30.0; h <= 20; h += 0.001 {
			apparent := h + RefractionBennett{}.RefractFromTrue(angle.Deg(h), env).Degrees()
			if apparent <= prevApparent {
				t.Fatalf("%+v: true %.3f°: apparent %.5f° is not above the %.5f° of the true altitude below it",
					env, h, apparent, prevApparent)
			}

			prevApparent = apparent
		}
	}
}

func TestRefraction_ZeroPressure(t *testing.T) {
	env := Refraction{Pressure: 0, Temperature: 15, Humidity: 0.5, Wavelength: 0.55}

	for _, model := range []RefractionModel{RefractionBennett{}, RefractionSOFA{}} {
		for _, alt := range []float64{-2, 0, 3, 45} {
			if ref := model.RefractFromTrue(angle.Deg(alt), env); ref != 0 {
				t.Errorf("%T at %g°: zero pressure should produce zero refraction, got %v", model, alt, ref)
			}

			if ref := model.RefractFromApparent(angle.Deg(alt), env); ref != 0 {
				t.Errorf("%T at apparent %g°: zero pressure should produce zero refraction, got %v", model, alt, ref)
			}
		}
	}
}

func TestRefraction_WavelengthDependence(t *testing.T) {
	envBlue := Refraction{Pressure: 1013.25, Temperature: 15, Humidity: 0.5, Wavelength: 0.40}
	envRed := Refraction{Pressure: 1013.25, Temperature: 15, Humidity: 0.5, Wavelength: 0.70}

	for _, model := range []RefractionModel{RefractionBennett{}, RefractionSOFA{}} {
		for _, alt := range []float64{0, 3, 20} {
			refBlue := model.RefractFromTrue(angle.Deg(alt), envBlue)
			refRed := model.RefractFromTrue(angle.Deg(alt), envRed)

			// Shorter wavelength (blue) should refract MORE than longer wavelength (red).
			if refBlue.Degrees() <= refRed.Degrees() {
				t.Errorf("%T at %g°: blue (λ=0.40μm) should refract more than red (λ=0.70μm): blue=%.4f° red=%.4f°",
					model, alt, refBlue.Degrees(), refRed.Degrees())
			}
		}
	}
}

func TestRefractionNone(t *testing.T) {
	model := RefractionNone{}
	env := StandardRefraction()

	ref := model.RefractFromTrue(angle.Deg(10), env)
	if ref != 0 {
		t.Errorf("RefractionNone should return 0, got %v", ref)
	}

	ref = model.RefractFromApparent(angle.Deg(10), env)
	if ref != 0 {
		t.Errorf("RefractionNone should return 0, got %v", ref)
	}
}

// ── Airmass Correctness ─────────────────────────────────────────────────────

func TestAirmass_KnownValues(t *testing.T) {
	tests := []struct {
		alt     float64
		wantMin float64
		wantMax float64
	}{
		{90, 0.99, 1.01}, // Zenith: X = 1.0
		{30, 1.95, 2.05}, // X ≈ 2.0
		{0, 35.0, 42.0},  // Horizon: X ≈ 38 (Pickering)
	}

	for _, tt := range tests {
		am, err := Airmass(angle.Deg(tt.alt))
		if err != nil {
			t.Errorf("altitude=%g°: unexpected error: %v", tt.alt, err)
			continue
		}

		if am < tt.wantMin || am > tt.wantMax {
			t.Errorf("altitude=%g°: airmass=%.2f, want [%.1f, %.1f]",
				tt.alt, am, tt.wantMin, tt.wantMax)
		}
	}
}

// TestAirmassIsPickeringsFormula holds Airmass to pvlib 0.16.1's independent
// implementation of the same formula (#623):
//
//	pvlib.atmosphere.get_relative_airmass(90 - h, model='pickering2002')
//
// They agree to every printed digit. The formula is Pickering's, DIO 12 ‡1
// (2002), footnote 39; TestAirmass_KnownValues only bounds it, at 35 to 42
// on the horizon, which is all the "1e-4" VALIDATION.md claimed rested on.
func TestAirmassIsPickeringsFormula(t *testing.T) {
	t.Parallel()

	for _, c := range []struct{ alt, want float64 }{
		{0, 38.7493987557804},
		{0.5, 31.742308559173},
		{1, 26.6437693976408},
		{2, 19.6426549580359},
		{5, 10.3337055993756},
		{10, 5.58073714868189},
		{20, 2.90014300920293},
		{30, 1.99315384641457},
		{45, 1.4123696442557},
		{60, 1.15405792057335},
		{90, 1.00000019617134},
	} {
		got, err := Airmass(angle.Deg(c.alt))
		if err != nil {
			t.Fatalf("Airmass(%g°): %v", c.alt, err)
		}

		if rel := math.Abs(got-c.want) / c.want; rel > 1e-12 {
			t.Errorf("Airmass(%g°) = %.15g, pvlib %.15g, relative difference %.2g", c.alt, got, c.want, rel)
		}
	}
}

func TestAirmass_BelowHorizon(t *testing.T) {
	_, err := Airmass(angle.Deg(-5))
	if !errors.Is(err, ErrBelowHorizon) {
		t.Errorf("expected ErrBelowHorizon for alt=-5°, got %v", err)
	}
}

func TestAirmass_Monotonic(t *testing.T) {
	// Airmass should increase monotonically as altitude decreases.
	prev := 0.0

	for alt := 89.0; alt >= 1.0; alt -= 1.0 {
		am, err := Airmass(angle.Deg(alt))
		if err != nil {
			t.Fatalf("altitude=%g°: %v", alt, err)
		}

		if am <= prev {
			t.Errorf("airmass not monotonic: X(%.0f°)=%.3f <= X(%.0f°)=%.3f",
				alt, am, alt+1, prev)
		}

		prev = am
	}
}

// ── AtAltitude Correctness ──────────────────────────────────────────────────

func TestAtAltitude_SeaLevel(t *testing.T) {
	atm := AtAltitude(0)
	if math.Abs(float64(atm.Pressure)-1013.25) > 0.01 {
		t.Errorf("sea level pressure: got %.2f, want 1013.25", atm.Pressure)
	}

	if math.Abs(float64(atm.Temperature)-15.0) > 0.01 {
		t.Errorf("sea level temperature: got %.2f, want 15.0", atm.Temperature)
	}
	// Model must be nil so SOFA handles refraction.
	if atm.Model != nil {
		t.Error("AtAltitude(0) should return nil Model for SOFA refraction")
	}
}

func TestAtAltitude_Pressure_Decreases(t *testing.T) {
	prev := AtAltitude(0).Pressure
	for _, h := range []float64{500, 1000, 2000, 3000, 5000, 8000} {
		atm := AtAltitude(unit.Meters(h))
		if atm.Pressure >= prev {
			t.Errorf("pressure not decreasing: P(%.0fm)=%.2f >= P(prev)=%.2f", h, atm.Pressure, prev)
		}

		prev = atm.Pressure
	}
}

func TestAtAltitude_Everest(t *testing.T) {
	// Everest summit (~8849m): pressure should be ~315 hPa, temp ~-42°C
	atm := AtAltitude(8849)
	if atm.Pressure < 300 || atm.Pressure > 340 {
		t.Errorf("Everest pressure: got %.1f hPa, want ~315 hPa", atm.Pressure)
	}

	if atm.Temperature < -48 || atm.Temperature > -38 {
		t.Errorf("Everest temperature: got %.1f°C, want ~-42.5°C", atm.Temperature)
	}
}

func TestAtAltitude_ModelAlwaysNil(t *testing.T) {
	for _, h := range []float64{-100, 0, 100, 2000, 5000} {
		atm := AtAltitude(unit.Meters(h))
		if atm.Model != nil {
			t.Errorf("AtAltitude(%.0f): Model should be nil, got %T", h, atm.Model)
		}
	}
}

// ── HorizonDip ──────────────────────────────────────────────────────────────

func TestHorizonDip(t *testing.T) {
	// Sea level: no dip.
	dip := HorizonDip(0)
	if dip.Degrees() != 0 {
		t.Errorf("HorizonDip(0) = %v, want 0", dip)
	}

	// 100m: dip ≈ 0.29°
	dip100 := HorizonDip(100)
	if dip100.Degrees() < 0.25 || dip100.Degrees() > 0.35 {
		t.Errorf("HorizonDip(100m) = %.4f°, want ~0.29°", dip100.Degrees())
	}

	// Monotonically increasing.
	prev := 0.0

	for _, h := range []float64{10, 50, 100, 500, 1000, 5000} {
		d := HorizonDip(unit.Meters(h)).Degrees()
		if d <= prev {
			t.Errorf("dip not increasing: HorizonDip(%.0fm)=%.4f° <= prev=%.4f°", h, d, prev)
		}

		prev = d
	}
}

// ── ZenithDistance ───────────────────────────────────────────────────────────

func TestZenithDistance(t *testing.T) {
	zd := ZenithDistance(angle.Deg(30))
	if math.Abs(zd.Degrees()-60.0) > 0.001 {
		t.Errorf("ZenithDistance(30°) = %v, want 60°", zd)
	}

	zd90 := ZenithDistance(angle.Deg(90))
	if math.Abs(zd90.Degrees()) > 0.001 {
		t.Errorf("ZenithDistance(90°) = %v, want 0°", zd90)
	}
}
