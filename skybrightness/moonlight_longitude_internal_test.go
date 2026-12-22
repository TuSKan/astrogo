package skybrightness

import (
	"math"
	"testing"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/coord"
	eph "github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/magnitude"
	"github.com/TuSKan/astrogo/unit"
	"github.com/TuSKan/astrogo/vector"
)

// horizonsSunOnTheMoon is the Sun's selenographic longitude, in degrees east,
// from JPL Horizons for an observer at the Earth's center: every row, of the
// geocentric table plan/libration_test.go holds its librations to, with the Sun
// within ROLO's 97 degrees of the meridian.
var horizonsSunOnTheMoon = []struct{ jdTT, longitude float64 }{
	{2451796.37, 55.910790},
	{2452299.11, 49.518890},
	{2452801.85, 40.833194},
	{2453304.59, 29.598517},
	{2453807.33, 24.340417},
	{2454310.07, 13.117779},
	{2454812.81, 4.365081},
	{2455315.55, 358.054520 - 360},
	{2455818.29, 345.822230 - 360},
	{2456321.03, 339.597996 - 360},
	{2456823.77, 330.658628 - 360},
	{2457326.51, 319.579824 - 360},
	{2457829.25, 314.327490 - 360},
	{2458331.99, 302.918123 - 360},
	{2458834.73, 294.414771 - 360},
}

// TestMoonlightKnowsWhichHalfOfTheMoonIsLit holds the light the component
// takes from the Moon to ROLO's at the Sun's selenographic longitude from JPL
// Horizons.
//
// The component takes the longitude's size from the phase angle. That leaves
// out up to 8 degrees of libration, worth under 1 per cent of the light in this
// band. The sign has to be the longitude's own, positive before full Moon: the
// phase angle's, which Kieffer & Stone write negative there, makes the waxing
// Moon 4 to 9 per cent too faint with the Sun 30 to 56 degrees from the
// meridian, and the waning Moon 7 to 11 too bright at 40 to 66.
func TestMoonlightKnowsWhichHalfOfTheMoonIsLit(t *testing.T) {
	t.Parallel()

	const (
		band      = 11 // 553.8 nm
		tolerance = 0.015
	)

	m := flatMoonlight(t)

	solar := make([]float64, len(magnitude.ROLOBands()))
	for i := range solar {
		solar[i] = 1
	}

	for _, row := range horizonsSunOnTheMoon {
		at := epoch.FromJD(row.jdTT, epoch.TT)
		scene, geom := moonUpSomewhere(t, m, at)
		in := eph.At(scene.Ephemeris, at)

		moon, err := in.Geometric(eph.Moon, eph.Earth)
		if err != nil {
			t.Fatalf("JD %v: Moon: %v", row.jdTT, err)
		}

		sun, err := in.Geometric(eph.Sun, eph.Earth)
		if err != nil {
			t.Fatalf("JD %v: Sun: %v", row.jdTT, err)
		}

		longitude := solarSelenographicLongitude(moon.Pos, sun.Pos, phaseAngleAt(moon.Pos, sun.Pos, vector.Vec3{}))
		if d := math.Abs(longitude.Degrees() - row.longitude); d > 8.5 {
			t.Errorf("JD %v: the Sun's longitude on the Moon is %+.2f degrees, Horizons has %+.2f",
				row.jdTT, longitude.Degrees(), row.longitude)
		}

		ctx, err := coord.NewContext(at, scene.Observer, scene.Atmosphere.Refraction())
		if err != nil {
			t.Fatalf("JD %v: NewContext: %v", row.jdTT, err)
		}

		want := make([]float64, len(solar))

		err = magnitude.ROLOReflectance(want, magnitude.ROLOGeometry{
			PhaseAngle:     geom.phaseAngle,
			SolarLongitude: angle.Deg(row.longitude),
		})
		if err != nil {
			t.Fatalf("JD %v: ROLOReflectance: %v", row.jdTT, err)
		}

		err = magnitude.ROLOIrradiance(want, want, solar,
			unit.AU(moon.Pos.Sub(sun.Pos).Norm()), unit.AU(moon.Pos.Sub(ctx.ObsVec()).Norm()))
		if err != nil {
			t.Fatalf("JD %v: ROLOIrradiance: %v", row.jdTT, err)
		}

		if rel := geom.irradiance[band]*roloVelikodskyScale/want[band] - 1; math.Abs(rel) > tolerance {
			t.Errorf("JD %v, the Sun at %+.1f degrees on the Moon: moonlight is %+.1f%% off ROLO's",
				row.jdTT, row.longitude, 100*rel)
		}
	}
}

// moonUpSomewhere returns a scene on the equator with the Moon well up at the
// given time, and the component's geometry for it.
func moonUpSomewhere(t *testing.T, m *ScatteredMoonlight, at epoch.Time) (*Scene, *moonGeometry) {
	t.Helper()

	scene := paranalMoonScene(t, 0, 0)
	scene.Time = at.ToGo()

	for lon := -180.0; lon < 180; lon += 45 {
		loc, err := coord.NewGeodetic(angle.LatDeg(0), angle.LonDeg(lon), 0)
		if err != nil {
			t.Fatalf("NewGeodetic: %v", err)
		}

		scene.Observer = loc

		geom, err := m.computeGeometry(scene)
		if err != nil {
			t.Fatalf("computeGeometry: %v", err)
		}

		if geom.direction.Alt().Degrees() > 30 {
			return scene, geom
		}
	}

	t.Fatal("the Moon is up nowhere on the equator")

	return nil, nil
}
