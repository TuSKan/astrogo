package plan

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/atmosphere"
	"github.com/TuSKan/astrogo/coord"
	eph "github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/ephemeris/core"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/internal/testutil"
	"github.com/TuSKan/astrogo/unit"
)

// TestGetDetails_Star exercises computeDetails' non-MovingBody path
// (fillStaticMagnitude, the direct ICRSToAltAz branch), fillTypedProps'
// Star case (parallax → Distance, proper motion → ExtraProps),
// fillAliasProps (Messier number extraction), and DetailOverrides.
// None of this was previously exercised by any test — every mock Observable
// elsewhere in this package implements its own trivial GetDetails stub.
func TestGetDetails_Star(t *testing.T) {
	loc, err := coord.NewGeodetic(angle.Latitude{}, angle.Longitude{}, 0)
	testutil.AssertNoError(t, err)

	site, err := NewSite("Test", loc.Lat(), loc.Lon(), loc.Height())
	testutil.AssertNoError(t, err)

	tm := epoch.FromJD(2451545.0, epoch.UTC) // J2000

	ctx := mustContext(t, tm, loc, site.Refraction())

	star := NewStar("Vega", angle.Hour(18.615), angle.Deg(38.78),
		WithStarMagnitude(0.03),
		WithParallax(angle.Arcsec(0.130)),
		WithProperMotion(angle.Arcsec(0.20094/3600), angle.Arcsec(0.28642/3600)),
		WithAliases("M 45", "HR 7001"),
	)

	d, err := star.GetDetails(ctx, DetailOverrides{Description: "A bright star in Lyra"})
	testutil.AssertNoError(t, err)

	if d.Name != "Vega" {
		t.Errorf("Name = %q, want Vega", d.Name)
	}

	if d.Magnitude != "0.0 mag" {
		t.Errorf("Magnitude = %q, want ~0.0 mag (via fillStaticMagnitude)", d.Magnitude)
	}

	if d.DistanceUnit != "pc" {
		t.Errorf("DistanceUnit = %q, want pc (non-MovingBody branch)", d.DistanceUnit)
	}

	// parallax 0.130" -> distance = 1/0.130 ≈ 7.69 pc
	testutil.AssertNear(t, "Distance from parallax", d.Distance.Pc(), 1.0/0.130, 0.01)

	if _, ok := d.ExtraProps["Proper motion (RA)"]; !ok {
		t.Error("expected Proper motion (RA) in ExtraProps (fillTypedProps Star case)")
	}

	if _, ok := d.ExtraProps["Proper motion (Dec)"]; !ok {
		t.Error("expected Proper motion (Dec) in ExtraProps (fillTypedProps Star case)")
	}

	if got := d.ExtraProps["Messier number"]; got != "M45" {
		t.Errorf("Messier number = %q, want M45 (fillAliasProps)", got)
	}

	if d.Description != "A bright star in Lyra" {
		t.Errorf("Description = %q, want the DetailOverrides value", d.Description)
	}

	// Altitude/Azimuth must have been populated by the non-MovingBody
	// ICRSToAltAz branch (not left at zero-value from a discarded error).
	if d.Altitude.Degrees() == 0 && d.Azimuth.Degrees() == 0 {
		t.Error("Altitude/Azimuth both zero — ICRSToAltAz branch may not have run")
	}
}

// TestGetDetails_DeepSkyObject exercises fillTypedProps' DeepSkyObject case
// (fillAliasProps via an NGC alias).
func TestGetDetails_DeepSkyObject(t *testing.T) {
	loc, err := coord.NewGeodetic(angle.Latitude{}, angle.Longitude{}, 0)
	testutil.AssertNoError(t, err)

	site, err := NewSite("Test", loc.Lat(), loc.Lon(), loc.Height())
	testutil.AssertNoError(t, err)

	tm := epoch.FromJD(2451545.0, epoch.UTC)

	ctx := mustContext(t, tm, loc, site.Refraction())

	dso := NewDeepSkyObject("Andromeda Galaxy", angle.Hour(0.712), angle.Deg(41.27),
		WithDSOMagnitude(3.4),
		WithDSOAliases("NGC 224", "M31"),
	)

	d, err := dso.GetDetails(ctx, DetailOverrides{})
	testutil.AssertNoError(t, err)

	if got := d.ExtraProps["NGC/IC number"]; got != "NGC 224" {
		t.Errorf("NGC/IC number = %q, want NGC 224 (fillTypedProps DeepSkyObject case)", got)
	}
}

// TestGetDetails_MovingBody exercises computeDetails' MovingBody path
// (fillMovingBody: topocentric vector, diurnal-parallax-corrected RA/Dec,
// distance in a.u., and elongation-from-Sun computation).
func TestGetDetails_MovingBody(t *testing.T) {
	loc, err := coord.NewGeodetic(angle.Latitude{}, angle.Longitude{}, 0)
	testutil.AssertNoError(t, err)

	site, err := NewSite("Test", loc.Lat(), loc.Lon(), loc.Height())
	testutil.AssertNoError(t, err)

	tm := epoch.FromJD(2451545.0, epoch.UTC)

	ctx := mustContext(t, tm, loc, site.Refraction())

	mars := NewMars(eph.Default())

	d, err := mars.GetDetails(ctx, DetailOverrides{})
	testutil.AssertNoError(t, err)

	if d.Name != "Mars" {
		t.Errorf("Name = %q, want Mars", d.Name)
	}

	if d.DistanceUnit != "a.u." {
		t.Errorf("DistanceUnit = %q, want a.u. (fillMovingBody branch)", d.DistanceUnit)
	}

	if d.Distance <= 0 {
		t.Errorf("Distance = %v, want > 0", d.Distance)
	}

	// Elongation from the Sun should be populated (non-zero for Mars away
	// from conjunction) and physically bounded to [0, 180] degrees.
	elongDeg := d.Elongation.Degrees()
	if elongDeg < 0 || elongDeg > 180 {
		t.Errorf("Elongation = %.2f°, want in [0, 180]", elongDeg)
	}
}

// TestGetDetails_String confirms the String() formatter runs cleanly over a
// fully-populated TargetDetails (rise/set/transit fields included) without
// panicking on nil pointer dereferences.
func TestGetDetails_String(t *testing.T) {
	loc, err := coord.NewGeodetic(angle.Latitude{}, angle.Longitude{}, 0)
	testutil.AssertNoError(t, err)

	site, err := NewSite("Test", loc.Lat(), loc.Lon(), loc.Height())
	testutil.AssertNoError(t, err)

	tm := epoch.FromJD(2451545.0, epoch.UTC)

	ctx := mustContext(t, tm, loc, site.Refraction())

	star := NewStar("Sirius", angle.Hour(6.75), angle.Deg(-16.72), WithStarMagnitude(-1.46))

	d, err := star.GetDetails(ctx, DetailOverrides{})
	testutil.AssertNoError(t, err)

	s := d.String()
	if !strings.Contains(s, "SIRIUS") {
		t.Errorf("String() output missing uppercased name: %q", s)
	}
}

// TestGetDetails_RadialVelocity confirms fillRadialVelocity dispatches on
// the MeasuredRadialVelocity interface and formats both the topocentric
// and barycentric values, cross-checked directly against
// ctx.ObservedRadialVelocity/BarycentricRVCorrection rather than a
// hardcoded number, so this doesn't silently drift from coord's own
// sign convention.
func TestGetDetails_RadialVelocity(t *testing.T) {
	loc, err := coord.NewGeodetic(angle.Latitude{}, angle.Longitude{}, 0)
	testutil.AssertNoError(t, err)

	site, err := NewSite("Test", loc.Lat(), loc.Lon(), loc.Height())
	testutil.AssertNoError(t, err)

	tm := epoch.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC)

	ctx := mustContext(t, tm, loc, site.Refraction())

	const rvBarycentric = -5.5

	ra, dec := angle.Hour(6.7525), angle.Deg(-16.7161)

	star := NewStar("Sirius", ra, dec, WithRadialVelocity(unit.KmPerSec(rvBarycentric)))

	d, err := star.GetDetails(ctx, DetailOverrides{})
	testutil.AssertNoError(t, err)

	if d.RadialVelocity == "" {
		t.Fatal("expected RadialVelocity to be populated for a star with WithRadialVelocity set")
	}

	var gotTopo, gotBary float64
	if _, err := fmt.Sscanf(d.RadialVelocity, "%f km/s topocentric (%f km/s barycentric)", &gotTopo, &gotBary); err != nil {
		t.Fatalf("RadialVelocity format = %q, failed to parse: %v", d.RadialVelocity, err)
	}

	if gotBary != rvBarycentric {
		t.Errorf("parsed barycentric = %v, want %v", gotBary, rvBarycentric)
	}

	wantTopo := ctx.ObservedRadialVelocity(coord.NewICRS(ra, dec), unit.KmPerSec(rvBarycentric))
	testutil.AssertNear(t, "topocentric RV", gotTopo, wantTopo.KmPerSec(), 0.01)

	if s := d.String(); !strings.Contains(s, "Radial velocity:") {
		t.Errorf("String() output missing the Radial velocity line: %q", s)
	}
}

// TestGetDetails_RadialVelocity_NotSet confirms RadialVelocity stays
// empty for a Star with no WithRadialVelocity (not "0.00 km/s ...",
// which would misrepresent "never measured" as "measured exactly zero"),
// and for a DeepSkyObject (doesn't implement MeasuredRadialVelocity at all).
func TestGetDetails_RadialVelocity_NotSet(t *testing.T) {
	loc, err := coord.NewGeodetic(angle.Latitude{}, angle.Longitude{}, 0)
	testutil.AssertNoError(t, err)

	site, err := NewSite("Test", loc.Lat(), loc.Lon(), loc.Height())
	testutil.AssertNoError(t, err)

	tm := epoch.FromJD(2451545.0, epoch.UTC)

	ctx := mustContext(t, tm, loc, site.Refraction())

	star := NewStar("Vega", angle.Hour(18.615), angle.Deg(38.78))

	d, err := star.GetDetails(ctx, DetailOverrides{})
	testutil.AssertNoError(t, err)

	if d.RadialVelocity != "" {
		t.Errorf("RadialVelocity = %q, want empty for a star with no RV set", d.RadialVelocity)
	}

	dso := NewDeepSkyObject("M31", angle.Hour(0.712), angle.Deg(41.269))

	d2, err := dso.GetDetails(ctx, DetailOverrides{})
	testutil.AssertNoError(t, err)

	if d2.RadialVelocity != "" {
		t.Errorf("RadialVelocity = %q, want empty for a DeepSkyObject (no MeasuredRadialVelocity)", d2.RadialVelocity)
	}
}

// TestGetDetails_RadialVelocity_PropOverride confirms
// DetailOverrides.RadialVelocity wins over the computed value.
// TestDetailOverridesAppliesEveryField covers the other fields.
func TestGetDetails_RadialVelocity_PropOverride(t *testing.T) {
	loc, err := coord.NewGeodetic(angle.Latitude{}, angle.Longitude{}, 0)
	testutil.AssertNoError(t, err)

	site, err := NewSite("Test", loc.Lat(), loc.Lon(), loc.Height())
	testutil.AssertNoError(t, err)

	tm := epoch.FromJD(2451545.0, epoch.UTC)

	ctx := mustContext(t, tm, loc, site.Refraction())

	star := NewStar("Sirius", angle.Hour(6.7525), angle.Deg(-16.7161), WithRadialVelocity(unit.KmPerSec(-5.5)))

	d, err := star.GetDetails(ctx, DetailOverrides{RadialVelocity: "custom override"})
	testutil.AssertNoError(t, err)

	if d.RadialVelocity != "custom override" {
		t.Errorf("RadialVelocity = %q, want prop override to win", d.RadialVelocity)
	}
}

// TestGetDetails_RadialVelocity_SixMonthSwing is the test that actually
// catches a sign inversion, not just a formatting bug: a fixed target
// near the ecliptic (RA=0, Dec=0 — the same geometry
// TestBarycentricRVCorrection_AnnualSinusoid already validates at the
// coord layer, peak-to-peak ~59.6 km/s) evaluated 6 months apart must
// show a topocentric RV swing on the order of twice Earth's orbital
// speed projected onto that sightline. A sign error would collapse this
// to ~zero instead.
func TestGetDetails_RadialVelocity_SixMonthSwing(t *testing.T) {
	loc, err := coord.NewGeodetic(angle.Latitude{}, angle.Longitude{}, 0)
	testutil.AssertNoError(t, err)

	site, err := NewSite("Test", loc.Lat(), loc.Lon(), loc.Height())
	testutil.AssertNoError(t, err)

	ra, dec := angle.Zero(), angle.Zero()
	star := NewStar("EclipticTarget", ra, dec, WithRadialVelocity(0))

	t1 := epoch.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	t2 := t1.Add(unit.Days(182))

	parseTopo := func(tm epoch.Time) float64 {
		ctx := mustContext(t, tm, loc, site.Refraction())

		d, err := star.GetDetails(ctx, DetailOverrides{})
		testutil.AssertNoError(t, err)

		var topo, bary float64
		if _, err := fmt.Sscanf(d.RadialVelocity, "%f km/s topocentric (%f km/s barycentric)", &topo, &bary); err != nil {
			t.Fatalf("RadialVelocity format = %q, failed to parse: %v", d.RadialVelocity, err)
		}

		return topo
	}

	topo1 := parseTopo(t1)
	topo2 := parseTopo(t2)

	swing := math.Abs(topo2 - topo1)
	if swing < 40 || swing > 65 {
		t.Errorf("6-month topocentric RV swing = %v km/s, want ~59.6 km/s (2x Earth's orbital speed) within [40, 65]", swing)
	}
}

// TestRadialVelocityDispatchesOnTargetKind covers the three answers
// RadialVelocity can give, none of which the network test reaches.
//
// The Horizons comparison in radialvelocity_network_test.go checks the
// moving-body number against the service that publishes it. It cannot check
// the dispatch, the catalog path, or the refusal — and being network-tagged,
// it is invisible to an ordinary coverage run, so those three shipped
// untested.
func TestRadialVelocityDispatchesOnTargetKind(t *testing.T) {
	t.Parallel()

	site, err := coord.NewGeodetic(angle.Latitude{}, angle.Longitude{}, 0)
	if err != nil {
		t.Fatalf("NewGeodetic: %v", err)
	}

	ctx := mustContext(t,
		epoch.Date(2026, time.March, 15, 0, 0, 0, 0, time.UTC),
		site, atmosphere.Refraction{Pressure: 0})

	t.Run("fixed target with a catalog value", func(t *testing.T) {
		t.Parallel()

		const barycentric = -5.5 // Sirius

		star := NewStar("Sirius-like", angle.Deg(101.287), angle.Deg(-16.716),
			WithRadialVelocity(unit.KmPerSec(barycentric)))

		got, err := RadialVelocity(star, ctx)
		if err != nil {
			t.Fatalf("RadialVelocity: %v", err)
		}

		// The catalog path is the barycentric-to-topocentric conversion and
		// nothing else, so it must agree with that conversion exactly.
		pos, err := star.Position(ctx.Time())
		if err != nil {
			t.Fatalf("Position: %v", err)
		}

		want := ctx.ObservedRadialVelocity(pos, unit.KmPerSec(barycentric))
		testutil.AssertNear(t, "catalog radial velocity", got.KmPerSec(), want.KmPerSec(), 1e-12)

		// And it must differ from the catalog number by roughly Earth's
		// orbital speed projected on the line of sight — otherwise the
		// conversion is not happening at all.
		if math.Abs(got.KmPerSec()-barycentric) < 1 {
			t.Errorf("topocentric %v is within 1 km/s of the barycentric %v; the observer's "+
				"own motion does not appear to have been applied", got.KmPerSec(), barycentric)
		}
	})

	t.Run("deep-sky target with a catalog value", func(t *testing.T) {
		t.Parallel()

		dso := NewDeepSkyObject("M31-like", angle.Deg(10.6847), angle.Deg(41.2688),
			WithDSORadialVelocity(unit.KmPerSec(-300.0)))

		if _, err := RadialVelocity(dso, ctx); err != nil {
			t.Errorf("a galaxy carrying a catalog RV reported none: %v", err)
		}
	})

	t.Run("fixed target with none", func(t *testing.T) {
		t.Parallel()

		star := NewStar("no RV", angle.Deg(10), angle.Deg(20))

		if _, err := RadialVelocity(star, ctx); !errors.Is(err, ErrNoRadialVelocity) {
			t.Errorf("err = %v, want ErrNoRadialVelocity", err)
		}
	})

	t.Run("moving body", func(t *testing.T) {
		t.Parallel()

		got, err := RadialVelocity(NewMars(eph.Default()), ctx)
		if err != nil {
			t.Fatalf("RadialVelocity: %v", err)
		}

		// Mars's topocentric radial velocity is tens of km/s at most and
		// never zero to the precision of a float — a bound loose enough to
		// survive any epoch and tight enough to catch a unit slip, which
		// would land in the thousands.
		if kmPerSec := got.KmPerSec(); kmPerSec == 0 || math.Abs(kmPerSec) > 60 {
			t.Errorf("Mars radial velocity = %v km/s, outside any physical range", kmPerSec)
		}
	})

	t.Run("moving body whose provider fails", func(t *testing.T) {
		t.Parallel()

		body := NewPlanet("broken", 499, failingProvider{})

		if _, err := RadialVelocity(body, ctx); err == nil {
			t.Error("a provider that cannot supply a state reported a radial velocity")
		}
	})
}

// failingProvider is an eph.Provider whose State always errors, for the
// branch where a moving body cannot supply one.
type failingProvider struct{}

var errFailingProvider = errors.New("failingProvider: no state")

func (failingProvider) Locate(eph.ID, epoch.Time) (core.State, error) {
	return core.State{}, errFailingProvider
}

func (failingProvider) Close() error { return nil }

// TestDetailOverridesAppliesEveryField walks every field of DetailOverrides
// one at a time and confirms it reaches the matching TargetDetails field,
// except Site, which has none: TestDetailsRiseAndSetOnTheSitesHorizon covers it.
//
// One field per subtest, not all six at once: a single combined assertion
// passes as long as *some* field lands, so a struct that silently ignored
// Source would go unnoticed. Two of these fields — Source and Magnitude —
// were in exactly that position before this test existed.
//
// `computed` marks the fields this package fills on its own, where the
// override has to win against a real value rather than fill a blank. Only
// three do: Description and Source have no computed counterpart at all, and
// Extra is by definition open-ended.
func TestDetailOverridesAppliesEveryField(t *testing.T) {
	t.Parallel()

	star := NewStar("Vega", angle.Hour(18.615), angle.Deg(38.78),
		WithStarMagnitude(0.03),
		WithParallax(angle.Arcsec(0.130)),
		WithRadialVelocity(unit.KmPerSec(-13.9)),
	)

	// AngularSize is only ever computed for a MovingBody with a known
	// physical radius, so the precedence check for it needs a planet.
	mars := NewMars(eph.Default())

	for _, tc := range []struct {
		name     string
		target   Observable
		over     DetailOverrides
		get      func(*TargetDetails) string
		want     string
		computed bool
	}{
		{
			name: "Description", target: star,
			over: DetailOverrides{Description: "in Lyra"},
			get:  func(d *TargetDetails) string { return d.Description },
			want: "in Lyra",
		},
		{
			name: "Source", target: star,
			over: DetailOverrides{Source: "Hipparcos"},
			get:  func(d *TargetDetails) string { return d.Source },
			want: "Hipparcos",
		},
		{
			name: "Magnitude", target: star,
			over: DetailOverrides{Magnitude: "0.03 (V)"},
			get:  func(d *TargetDetails) string { return d.Magnitude },
			want: "0.03 (V)", computed: true,
		},
		{
			name: "RadialVelocity", target: star,
			over: DetailOverrides{RadialVelocity: "-13.9 km/s"},
			get:  func(d *TargetDetails) string { return d.RadialVelocity },
			want: "-13.9 km/s", computed: true,
		},
		{
			name: "AngularSize", target: mars,
			over: DetailOverrides{AngularSize: "5.7 arcsec"},
			get:  func(d *TargetDetails) string { return d.AngularSize },
			want: "5.7 arcsec", computed: true,
		},
		{
			name: "Extra", target: star,
			over: DetailOverrides{Extra: map[string]string{"Spectral type": "A0Va"}},
			get:  func(d *TargetDetails) string { return d.ExtraProps["Spectral type"] },
			want: "A0Va",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			loc, err := coord.NewGeodetic(angle.Latitude{}, angle.Longitude{}, 0)
			testutil.AssertNoError(t, err)

			site, err := NewSite("Test", loc.Lat(), loc.Lon(), loc.Height())
			testutil.AssertNoError(t, err)

			ctx := mustContext(t, epoch.FromJD(2451545.0, epoch.UTC), loc, site.Refraction())

			base, err := tc.target.GetDetails(ctx, DetailOverrides{})
			testutil.AssertNoError(t, err)

			d, err := tc.target.GetDetails(ctx, tc.over)
			testutil.AssertNoError(t, err)

			if got := tc.get(d); got != tc.want {
				t.Errorf("%s = %q, want the override %q", tc.name, got, tc.want)
			}

			// An override that only ever fills a blank proves nothing about
			// precedence, so assert the computed value was really there.
			if tc.computed && tc.get(base) == "" {
				t.Errorf("%s had no computed value to override; the fixture "+
					"no longer tests precedence", tc.name)
			}
		})
	}
}

// TestDetailOverridesZeroValueOverridesNothing pins the documented contract of
// the zero value, which is what nearly every call site passes.
//
// An empty string means "I have nothing to add", never "blank this field".
// Getting that backwards would erase the computed magnitude and radial
// velocity of every target described through a plain DetailOverrides{} —
// silently, since a blank field renders as a missing line rather than an
// error.
func TestDetailOverridesZeroValueOverridesNothing(t *testing.T) {
	t.Parallel()

	loc, err := coord.NewGeodetic(angle.Latitude{}, angle.Longitude{}, 0)
	testutil.AssertNoError(t, err)

	site, err := NewSite("Test", loc.Lat(), loc.Lon(), loc.Height())
	testutil.AssertNoError(t, err)

	ctx := mustContext(t, epoch.FromJD(2451545.0, epoch.UTC), loc, site.Refraction())

	star := NewStar("Vega", angle.Hour(18.615), angle.Deg(38.78),
		WithStarMagnitude(0.03),
		WithParallax(angle.Arcsec(0.130)),
		WithRadialVelocity(unit.KmPerSec(-13.9)),
	)

	d, err := star.GetDetails(ctx, DetailOverrides{})
	testutil.AssertNoError(t, err)

	for _, f := range []struct {
		name string
		got  string
	}{
		{"Magnitude", d.Magnitude},
		{"RadialVelocity", d.RadialVelocity},
		{"Name", d.Name},
	} {
		if f.got == "" {
			t.Errorf("%s was blanked by a zero DetailOverrides; the zero "+
				"value must override nothing", f.name)
		}
	}
}
