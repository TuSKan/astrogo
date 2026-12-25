package plan_test

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/plan"
	"github.com/TuSKan/astrogo/unit"
	"github.com/TuSKan/astrogo/vector"
)

// check is c's result for obj from site at an instant.
func check(t *testing.T, c plan.Constraint, obj plan.Observable, site *plan.Site, at epoch.Time) plan.Result {
	t.Helper()

	res, err := c.Check(obj, site, at)
	if err != nil {
		t.Fatalf("%T: %v", c, err)
	}

	return res
}

// TestAltitudeBand: a target passes from the bottom to the top of the band,
// edges included, and a top of zero is a real one. What an Altitude without a
// top gives is what it always gave.
func TestAltitudeBand(t *testing.T) {
	t.Parallel()

	site := quintaCalixtoSite(t)
	at := epoch.Date(2026, time.August, 2, 0, 0, 0, 0, time.UTC)
	star := plan.NewStar("Vega", vega.Coord.RA(), vega.Coord.Dec())

	alt := check(t, plan.Altitude{}, star, site, at).Value

	for _, c := range []struct {
		name        string
		bottom, top float64
		pass        bool
		reason      string
	}{
		{"inside", alt - 1, alt + 1, true, ""},
		{"above the top", alt - 2, alt - 1, false, "above maximum"},
		{"below the bottom", alt + 1, alt + 2, false, "below"},
		{"above a top at the horizon", -5, 0, false, "above maximum"},
	} {
		band, err := plan.AltitudeBand(angle.Deg(c.bottom), angle.Deg(c.top))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}

		res := check(t, band, star, site, at)
		if res.Pass != c.pass || res.Value != alt || !strings.Contains(res.Reason, c.reason) || (c.pass && res.Reason != "") {
			t.Errorf("%s: %+v at %.3f°, want pass %v, the altitude and a reason with %q", c.name, res, alt, c.pass, c.reason)
		}
	}

	if res := check(t, plan.Altitude{Threshold: angle.Deg(alt - 40)}, star, site, at); !res.Pass {
		t.Errorf("an Altitude with no top refuses a star 40° above its threshold: %+v", res)
	}
}

// TestHorizonBand: a target passes while its clearance over the terrain is in
// the band. Value stays the clearance above the lower margin, as a Horizon's
// always was, and a horizon that bounds nothing bounds no band.
func TestHorizonBand(t *testing.T) {
	t.Parallel()

	at := epoch.Date(2026, time.August, 2, 0, 0, 0, 0, time.UTC)
	star := plan.NewStar("Vega", vega.Coord.RA(), vega.Coord.Dec())
	base := quintaCalixtoSite(t)
	alt := check(t, plan.Altitude{}, star, base, at).Value

	over := func(terrain float64) *plan.Site {
		site, err := plan.NewSite("Ridge", base.Location().Lat(), base.Location().Lon(), base.Height(),
			plan.WithHorizonProfile(func(angle.Angle) angle.Angle { return angle.Deg(terrain) }))
		if err != nil {
			t.Fatalf("NewSite: %v", err)
		}

		return site
	}

	for _, c := range []struct {
		name           string
		site           *plan.Site
		least, most    float64
		pass, hasValue bool
		reason         string
	}{
		{"inside", over(alt - 5), 1, 10, true, true, ""},
		{"above the band", over(alt - 15), 1, 10, false, true, "above the band"},
		{"under the lower margin", over(alt - 0.5), 1, 10, false, true, ""},
		{"behind the terrain", over(alt + 3), 0, 10, false, true, ""},
		{"a band under the skyline", over(alt + 3), -5, 0, true, true, ""},
		{"no terrain at all", over(math.Inf(-1)), 0, 10, false, false, "nothing bounds"},
	} {
		band, err := plan.HorizonBand(angle.Deg(c.least), angle.Deg(c.most))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}

		res := check(t, band, star, c.site, at)
		if res.Pass != c.pass || !strings.Contains(res.Reason, c.reason) {
			t.Errorf("%s: %+v, want pass %v and a reason with %q", c.name, res, c.pass, c.reason)
		}

		if !c.hasValue {
			continue
		}

		if want := check(t, plan.Horizon{Margin: angle.Deg(c.least)}, star, c.site, at).Value; res.Value != want {
			t.Errorf("%s: Value %v, want what a Horizon with that margin gives, %v", c.name, res.Value, want)
		}
	}
}

// TestBandsRefuseEdgesThatMakeNone: an edge that is not a finite angle, or the
// lower above the upper. A band of one angle is a band.
func TestBandsRefuseEdgesThatMakeNone(t *testing.T) {
	t.Parallel()

	nan, inf := math.NaN(), math.Inf(1)

	for _, c := range []struct {
		lo, hi float64
		ok     bool
	}{
		{5, 5, true}, {-10, -5, true}, {5, 4.999, false},
		{nan, 5, false}, {5, nan, false}, {-inf, 5, false}, {5, inf, false},
	} {
		if _, err := plan.AltitudeBand(angle.Deg(c.lo), angle.Deg(c.hi)); (err == nil) != c.ok || (!c.ok && !errors.Is(err, plan.ErrInvalidAltitudeBand)) {
			t.Errorf("AltitudeBand(%v, %v): %v, want it accepted: %v", c.lo, c.hi, err, c.ok)
		}

		if _, err := plan.HorizonBand(angle.Deg(c.lo), angle.Deg(c.hi)); (err == nil) != c.ok || (!c.ok && !errors.Is(err, plan.ErrInvalidHorizonBand)) {
			t.Errorf("HorizonBand(%v, %v): %v, want it accepted: %v", c.lo, c.hi, err, c.ok)
		}
	}

	for _, c := range []struct {
		lo, hi float64
		ok     bool
	}{
		{0, 1, true}, {0.5, 0.5, true}, {0, 0, true}, {1, 1, true},
		{0.6, 0.5, false}, {-0.01, 1, false}, {0, 1.01, false}, {nan, 1, false}, {0, nan, false},
	} {
		if _, err := plan.NewTargetIllumination(c.lo, c.hi); (err == nil) != c.ok || (!c.ok && !errors.Is(err, plan.ErrInvalidIlluminationRange)) {
			t.Errorf("NewTargetIllumination(%v, %v): %v, want it accepted: %v", c.lo, c.hi, err, c.ok)
		}
	}
}

// lit is obj's illuminated fraction from site at an instant, and whether a
// range of everything passes it.
func lit(t *testing.T, obj plan.Observable, site *plan.Site, at epoch.Time) plan.Result {
	t.Helper()

	c, err := plan.NewTargetIllumination(0, 1)
	if err != nil {
		t.Fatal(err)
	}

	return check(t, c, obj, site, at)
}

// TestTargetIlluminationOfTheMoon is held to MoonIllumination, the geocentric
// phase, through a month: they agree to the parallax of a site on the Earth's
// surface, which turns the line of sight to the Moon by at most 61.5′, and so
// the fraction by at most sin(i)/2 of that, 0.0089 at the quarters.
func TestTargetIlluminationOfTheMoon(t *testing.T) {
	t.Parallel()

	site := siteAtLat(t, 0)
	worst := 0.0

	for h := range 30 * 8 {
		at := epoch.Date(2026, time.August, 1, 0, 0, 0, 0, time.UTC).Add(unit.Hours(3 * float64(h)))

		geocentric, i, err := plan.MoonIllumination(at, nil)
		if err != nil {
			t.Fatal(err)
		}

		d := math.Abs(lit(t, plan.NewMoon(nil), site, at).Value - geocentric)
		if bound := math.Sin(i.Radians())/2*0.0179 + 1e-4; d > bound {
			t.Errorf("%v: %.5f from the geocentric fraction %.4f, want within %.5f", at, d, geocentric, bound)
		}

		worst = max(worst, d)
	}

	if worst < 0.005 {
		t.Errorf("the site's phase is never more than %.5f from the geocentric one: it is not the site's", worst)
	}
}

// TestTargetIlluminationAgainstHorizons: JPL Horizons' illuminated fraction
// (quantity 10) of the Moon, Venus and Mars as Cerro Paranal sees them, center
// 309@399, fetched 2026-12-23. The dates take the Moon through its phases, new
// to 0.03% and full to 99.84% among them.
//
// The two differ by up to 0.0063%, which is 12 to 30 arcsec of phase angle, the
// order of the aberration of light. A [plan.TargetIllumination]'s angle is
// between where the bodies are and leaves aberration out.
func TestTargetIlluminationAgainstHorizons(t *testing.T) {
	t.Parallel()

	site, err := plan.NewSite("Paranal", angle.LatDeg(-24.6272128), angle.LonDeg(289.5957-360), unit.Meters(2635.14))
	if err != nil {
		t.Fatalf("NewSite: %v", err)
	}

	for _, c := range []struct {
		at                epoch.Time
		moon, venus, mars float64 // percent
	}{
		{epoch.Date(2026, time.August, 1, 0, 0, 0, 0, time.UTC), 94.05049, 55.92034, 93.55301},
		{epoch.Date(2026, time.August, 6, 3, 0, 0, 0, time.UTC), 49.06314, 53.43026, 93.28200},
		{epoch.Date(2026, time.August, 12, 22, 30, 0, 0, time.UTC), 0.02778, 49.94649, 92.92014},
		{epoch.Date(2026, time.August, 20, 12, 0, 0, 0, time.UTC), 53.94107, 45.80752, 92.51701},
		{epoch.Date(2026, time.September, 26, 21, 30, 0, 0, time.UTC), 99.84040, 18.73680, 90.63061},
		{epoch.Date(2026, time.December, 1, 9, 0, 0, 0, time.UTC), 48.66968, 28.07562, 89.90143},
	} {
		for _, b := range []struct {
			body *plan.Planet
			want float64
		}{{plan.NewMoon(nil), c.moon}, {plan.NewVenus(nil), c.venus}, {plan.NewMars(nil), c.mars}} {
			got := 100 * lit(t, b.body, site, c.at).Value
			t.Logf("%s %s: %.5f%%, %+.5f from Horizons", c.at.Format("2006-01-02"), b.body.Name(), got, got-b.want)

			if math.Abs(got-b.want) > 0.01 {
				t.Errorf("%s at %v is %.5f%% lit, Horizons has %.5f%%", b.body.Name(), c.at, got, b.want)
			}
		}
	}
}

// oneBody is a provider that knows where one small body is and where the Earth
// is, and has no Sun of its own to give.
type oneBody struct {
	id  ephemeris.ID
	pos vector.Vec3 // from the barycenter
}

func (p oneBody) Locate(id ephemeris.ID, at epoch.Time) (ephemeris.State, error) {
	switch id { //nolint:exhaustive // it has nothing else
	case p.id:
		return ephemeris.State{Pos: p.pos, Frame: ephemeris.FrameICRS, Center: ephemeris.SolarSystemBarycenter}, nil
	case ephemeris.Sun:
		return ephemeris.State{}, errNoSun
	}

	// About the barycenter: about the Sun, it would have to be asked for one.
	st, err := ephemeris.At(ephemeris.Default(), at).Geometric(id, ephemeris.SolarSystemBarycenter)
	if err != nil {
		return st, fmt.Errorf("oneBody: %w", err)
	}

	return st, nil
}

func (oneBody) Close() error { return nil }

var errNoSun = errors.New("constraint_band_test: a provider without the Sun")

// TestTargetIlluminationReadsTheSunElsewhere: a body whose own provider has no
// Sun takes the Sun from the reference, and the fraction is the one of the
// triangle they make.
func TestTargetIlluminationReadsTheSunElsewhere(t *testing.T) {
	t.Parallel()

	const id = ephemeris.ID(20000433)

	at := epoch.Date(2026, time.March, 20, 0, 0, 0, 0, time.UTC)

	// The body is put as far from the Sun as the Earth is, 90° around it, so
	// the triangle is right at the Sun with two equal sides and the phase angle
	// is 45°.
	in := ephemeris.At(ephemeris.Default(), at)

	earth, err := in.Geometric(ephemeris.Earth, ephemeris.Sun)
	if err != nil {
		t.Fatal(err)
	}

	sun, err := in.Geometric(ephemeris.Sun, ephemeris.SolarSystemBarycenter)
	if err != nil {
		t.Fatal(err)
	}

	e := earth.Pos
	beside := vector.Vec3{X: -e.Y, Y: e.X}
	beside = beside.MulScalar(e.Norm() / beside.Norm())

	body := oneBody{id: id, pos: sun.Pos.Add(beside)}
	want := (1 + math.Cos(math.Pi/4)) / 2

	for _, obj := range []plan.Observable{
		plan.NewAsteroid("Eros", id, body), plan.NewComet("C/1", id, body, 5, 10),
	} {
		if got := lit(t, obj, siteAtLat(t, 0), at).Value; math.Abs(got-want) > 1e-3 {
			t.Errorf("%s is %.5f lit, want %.5f", obj.Name(), got, want)
		}
	}
}

// TestTargetIlluminationOfWhatHasNoPhase: a star and the Sun shine by their
// own light. They fail, with no error, and say why.
func TestTargetIlluminationOfWhatHasNoPhase(t *testing.T) {
	t.Parallel()

	site := quintaCalixtoSite(t)

	for _, obj := range []plan.Observable{
		plan.NewStar("Vega", vega.Coord.RA(), vega.Coord.Dec()), plan.NewSun(nil),
	} {
		if res := lit(t, obj, site, testNight); res.Pass || res.Value != 0 || res.Unknown || !strings.Contains(res.Reason, "no reflected phase") {
			t.Errorf("%s: %+v, want a failure that says it has no phase", obj.Name(), res)
		}
	}

	c, err := plan.NewTargetIllumination(0, 1)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := c.Check(nil, site, testNight); !errors.Is(err, plan.ErrNilTarget) {
		t.Errorf("no target: %v, want ErrNilTarget", err)
	}
}

// TestTargetIlluminationRange: the edges are in, and each side of the range
// says which it is.
func TestTargetIlluminationRange(t *testing.T) {
	t.Parallel()

	site := quintaCalixtoSite(t)
	moon := plan.NewMoon(nil)
	k := lit(t, moon, site, testNight).Value

	for _, c := range []struct {
		least, most float64
		pass        bool
		reason      string
	}{
		{k, k, true, ""},
		{math.Nextafter(k, 1), 1, false, "is below"},
		{0, math.Nextafter(k, 0), false, "is above"},
	} {
		con, err := plan.NewTargetIllumination(c.least, c.most)
		if err != nil {
			t.Fatal(err)
		}

		res := check(t, con, moon, site, testNight)
		if res.Pass != c.pass || res.Value != k || !strings.Contains(res.Reason, c.reason) {
			t.Errorf("[%v, %v]: %+v, want pass %v with Value %v and a reason with %q", c.least, c.most, res, c.pass, k, c.reason)
		}
	}
}
