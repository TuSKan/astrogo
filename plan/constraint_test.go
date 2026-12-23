package plan

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/atmosphere"
	"github.com/TuSKan/astrogo/coord"
	eph "github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/internal/testutil"
	"github.com/TuSKan/astrogo/vector"

	"github.com/TuSKan/astrogo/epoch"
)

func TestConstraints(t *testing.T) {
	loc, _ := coord.NewGeodetic(angle.Latitude{}, angle.Longitude{}, 0)
	site, _ := NewSite("Test", loc.Lat(), loc.Lon(), loc.Height())
	// Equinox 2000
	tm := epoch.FromJD(2451545.0, epoch.UTC)

	t.Run("Altitude", func(t *testing.T) {
		c := Altitude{Threshold: angle.Deg(20)}
		// Target near zenith at Greenwich
		obj := NewStar("T", angle.Hour(18.69), angle.Deg(0))
		res, err := c.Check(obj, site, tm)
		testutil.AssertNoError(t, err)

		if !res.Pass {
			t.Errorf("Expected PASS for high altitude, got %v", res)
		}

		c2 := Altitude{Threshold: angle.Deg(95)}

		res2, _ := c2.Check(obj, site, tm)
		if res2.Pass {
			t.Errorf("Expected FAIL for extreme threshold, got %v", res2)
		}
	})

	t.Run("Airmass", func(t *testing.T) {
		c := Airmass{Threshold: 2.0}
		obj := NewStar("T", angle.Hour(18.69), angle.Deg(0))
		res, err := c.Check(obj, site, tm)
		testutil.AssertNoError(t, err)

		if !res.Pass {
			t.Errorf("Expected PASS for low airmass, got %v", res)
		}

		// Below horizon target
		obj2 := NewStar("T", angle.Deg(0), angle.Deg(45))
		res2, err := c.Check(obj2, site, tm)
		testutil.AssertNoError(t, err)

		if res2.Pass {
			t.Error("Expected FAIL for target below horizon")
		}
	})
}

func TestSunMoonConstraints(t *testing.T) {
	loc, _ := coord.NewGeodetic(angle.Latitude{}, angle.Longitude{}, 0)
	site, _ := NewSite("Test", loc.Lat(), loc.Lon(), loc.Height())

	// Night time (Sun below horizon)
	tmNight := epoch.FromJD(2451545.5, epoch.UTC)

	t.Run("Sun", func(t *testing.T) {
		c := Sun{Threshold: angle.Deg(-12)}
		res, err := c.Check(nil, site, tmNight)
		testutil.AssertNoError(t, err)

		if !res.Pass {
			t.Errorf("Expected PASS during night, got %v", res)
		}
	})

	t.Run("MoonSep", func(t *testing.T) {
		c := MoonSep{Threshold: angle.Deg(30)}
		// Target at (0,0)
		obj := NewStar("T", angle.Deg(0), angle.Deg(0))
		res, err := c.Check(obj, site, tmNight)
		testutil.AssertNoError(t, err)
		// Moon position at tmNight is roughly RA=19h, Dec=-16deg.
		// Separation should be > 30 deg from (0,0).
		if !res.Pass {
			t.Errorf("Expected PASS for far moon, got %v", res)
		}
	})

	// Regression: MoonSep.CheckCtx previously had a signature
	// (obj, ctx) that didn't match the ConstraintCtx interface
	// (obj, t, site, ctx), so it silently never satisfied ConstraintCtx
	// and never got the hot-path Context-reuse benefit.
	t.Run("MoonSep satisfies ConstraintCtx", func(t *testing.T) {
		var c ConstraintCtx = MoonSep{Threshold: angle.Deg(30)}

		obj := NewStar("T", angle.Deg(0), angle.Deg(0))

		ctx, err := coord.NewContext(tmNight, site.Location(), site.Refraction())
		if err != nil {
			t.Fatal(err)
		}

		want, err := MoonSep{Threshold: angle.Deg(30)}.Check(obj, site, tmNight)
		testutil.AssertNoError(t, err)

		got, err := c.CheckCtx(obj, site, tmNight, ctx)
		testutil.AssertNoError(t, err)

		if got.Pass != want.Pass || got.Value != want.Value {
			t.Errorf("CheckCtx result %+v does not match Check result %+v", got, want)
		}
	})

	t.Run("MoonIllum passes below threshold", func(t *testing.T) {
		obj := NewStar("T", angle.Deg(0), angle.Deg(0))

		frac, _, err := MoonIllumination(tmNight, eph.Default())
		testutil.AssertNoError(t, err)

		c := MoonIllum{Threshold: frac + 0.1} // comfortably above the real value
		res, err := c.Check(obj, site, tmNight)
		testutil.AssertNoError(t, err)

		if !res.Pass {
			t.Errorf("expected PASS for a threshold above the real illumination, got %v", res)
		}

		if res.Value != frac {
			t.Errorf("Result.Value = %v, want %v (the real illumination fraction)", res.Value, frac)
		}
	})

	t.Run("MoonIllum fails above threshold", func(t *testing.T) {
		obj := NewStar("T", angle.Deg(0), angle.Deg(0))

		frac, _, err := MoonIllumination(tmNight, eph.Default())
		testutil.AssertNoError(t, err)

		c := MoonIllum{Threshold: frac - 0.1} // comfortably below the real value
		if c.Threshold < 0 {
			t.Skip("test setup: real illumination too low to construct a valid sub-zero threshold")
		}

		res, err := c.Check(obj, site, tmNight)
		testutil.AssertNoError(t, err)

		if res.Pass {
			t.Errorf("expected FAIL for a threshold below the real illumination, got %v", res)
		}

		if res.Reason == "" {
			t.Error("expected a non-empty Reason on failure")
		}
	})

	t.Run("MoonIllum always passes for the Moon itself", func(t *testing.T) {
		moon := NewMoon(eph.Default())

		c := MoonIllum{Threshold: 0} // impossible to satisfy on illumination alone
		res, err := c.Check(moon, site, tmNight)
		testutil.AssertNoError(t, err)

		if !res.Pass {
			t.Errorf("expected PASS when observing the Moon itself regardless of threshold, got %v", res)
		}
	})

	// Regression: mirrors the MoonSep ConstraintCtx signature-drift
	// regression above -- CheckCtx must match ConstraintCtx exactly.
	t.Run("MoonIllum satisfies ConstraintCtx", func(t *testing.T) {
		var c ConstraintCtx = MoonIllum{Threshold: 0.5}

		obj := NewStar("T", angle.Deg(0), angle.Deg(0))

		ctx, err := coord.NewContext(tmNight, site.Location(), site.Refraction())
		if err != nil {
			t.Fatal(err)
		}

		want, err := MoonIllum{Threshold: 0.5}.Check(obj, site, tmNight)
		testutil.AssertNoError(t, err)

		got, err := c.CheckCtx(obj, site, tmNight, ctx)
		testutil.AssertNoError(t, err)

		if got.Pass != want.Pass || got.Value != want.Value {
			t.Errorf("CheckCtx result %+v does not match Check result %+v", got, want)
		}
	})

	t.Run("MoonIllum nil Provider defaults to eph.Default()", func(t *testing.T) {
		obj := NewStar("T", angle.Deg(0), angle.Deg(0))

		withNil, err := MoonIllum{Threshold: 1}.Check(obj, site, tmNight)
		testutil.AssertNoError(t, err)

		withDefault, err := MoonIllum{Threshold: 1, Provider: eph.Default()}.Check(obj, site, tmNight)
		testutil.AssertNoError(t, err)

		if withNil.Value != withDefault.Value {
			t.Errorf("nil Provider gave %v, eph.Default() gave %v -- should be identical", withNil.Value, withDefault.Value)
		}
	})

	t.Run("MoonIllum propagates a provider error", func(t *testing.T) {
		obj := NewStar("T", angle.Deg(0), angle.Deg(0))

		c := MoonIllum{Threshold: 0.5, Provider: errStateProvider{}}

		_, err := c.Check(obj, site, tmNight)
		if !errors.Is(err, errMoonPhaseTestProvider) {
			t.Errorf("Check error = %v, want it to wrap errMoonPhaseTestProvider", err)
		}
	})
}

func TestResultString(t *testing.T) {
	t.Parallel()

	cases := []struct {
		want string
		res  Result
	}{
		{"PASS (value=41.50)", Result{Pass: true, Value: 41.5}},
		{"FAIL: too low (value=12.00)", Result{Reason: "too low", Value: 12}},
		{"PASS (unverified): no magnitude", Result{Pass: true, Unknown: true, Reason: "no magnitude"}},
		{"FAIL (unknown): no magnitude", Result{Unknown: true, Reason: "no magnitude"}},
		{"PASS (unverified)", Result{Pass: true, Unknown: true}},
		{"FAIL (unknown)", Result{Unknown: true}},
	}

	for _, c := range cases {
		if got := c.res.String(); got != c.want {
			t.Errorf("%+v prints %q, want %q", c.res, got, c.want)
		}
	}
}

func TestMissingDataPolicyString(t *testing.T) {
	t.Parallel()

	var zero MissingDataPolicy

	cases := map[MissingDataPolicy]string{
		zero:                  "default",
		MissingDefault:        "default",
		MissingFailClosed:     "fail-closed",
		MissingPassUnverified: "pass-unverified",
		MissingDataPolicy(-1): "default",
		MissingDataPolicy(99): "default",
	}

	for p, want := range cases {
		if got := p.String(); got != want {
			t.Errorf("MissingDataPolicy(%d) prints %q, want %q", int(p), got, want)
		}
	}
}

// TestConstraintValuesAreFinite holds every built-in constraint to what Result
// promises where the infinities used to come from: a target below the horizon,
// a horizon profile with a gap, and one shut in on every side.
// TestConstraintsRefuseATargetWithNoPlace has the targets that are nowhere.
func TestConstraintValuesAreFinite(t *testing.T) {
	t.Parallel()

	up, site, ctx := skyConstraintFixture(t, 12)
	down := NewStar("down", angle.Hour(0), angle.Deg(89.9), WithStarMagnitude(2))

	withHorizon := func(alt float64) *Site {
		loc := site.Location()

		s, err := NewSite("Paranal", loc.Lat(), loc.Lon(), loc.Height(),
			WithHorizonProfile(func(angle.Angle) angle.Angle { return angle.Deg(alt) }))
		if err != nil {
			t.Fatalf("NewSite: %v", err)
		}

		return s
	}

	sites := map[string]*Site{
		"clean horizon": site,
		"no horizon":    withHorizon(math.NaN()),
		"shut in":       withHorizon(math.Inf(1)),
	}

	constraints := []Constraint{
		Altitude{Threshold: angle.Deg(30)}, Airmass{Threshold: 2}, Horizon{}, Sun{}, SunSep{}, MoonSep{},
		MoonIllum{Threshold: 0.5}, GalacticLatitude{}, TimeWindow{}, TimeWindow{Start: ctx.Time()},
		LimitingMagnitudeConstraint{Sky: fixedDepth(20), Boolean: true},
	}

	for name, s := range sites {
		for _, obj := range []Observable{up, down} {
			eval, err := IsObservable(obj, s, ctx.Time(), constraints...)
			if err != nil {
				t.Fatalf("%s, %s: %v", name, obj.Name(), err)
			}

			for i, r := range eval.Results {
				if math.IsNaN(r.Value) || math.IsInf(r.Value, 0) || (r.Unknown && r.Value != 0) {
					t.Errorf("%s, %s: %T gives %+v", name, obj.Name(), constraints[i], r)
				}
			}

			if _, err := json.Marshal(eval); err != nil {
				t.Errorf("%s, %s: Marshal: %v", name, obj.Name(), err)
			}
		}
	}
}

// lostBody is a moving body whose ephemeris gives NaN instead of an error.
type lostBody struct{ *Planet }

func (lostBody) Position(epoch.Time) (coord.ICRS, error) {
	return coord.NewICRS(angle.Deg(math.NaN()), angle.Deg(math.NaN())), nil
}

func (lostBody) GeocentricVec(epoch.Time) (vector.Vec3, error) {
	return vector.Vec3{X: math.NaN(), Y: math.NaN(), Z: math.NaN()}, nil
}

// TestConstraintsRefuseATargetWithNoPlace: every constraint that measures from
// the target's position gives an error for one whose position is not finite. It
// calls CheckCtx because IsObservable refuses such a star before any constraint
// runs, and a scheduler does not.
func TestConstraintsRefuseATargetWithNoPlace(t *testing.T) {
	t.Parallel()

	_, site, ctx := skyConstraintFixture(t, 12)

	targets := map[string]Observable{
		"NaN right ascension":      NewStar("x", angle.Hour(math.NaN()), angle.Deg(10)),
		"NaN declination":          NewStar("x", angle.Hour(16.5), angle.Deg(math.NaN())),
		"infinite right ascension": NewStar("x", angle.Hour(math.Inf(1)), angle.Deg(10)),
		"infinite declination":     NewStar("x", angle.Hour(16.5), angle.Deg(math.Inf(-1))),
		"a moving body":            lostBody{NewPlanet("lost", eph.Mars, eph.Default())},
	}

	constraints := []ConstraintCtx{
		Altitude{}, Airmass{Threshold: 2}, Horizon{}, SunSep{}, MoonSep{}, GalacticLatitude{},
		LimitingMagnitudeConstraint{Sky: unaskedDepth{t}, Required: unaskedMagnitude(t)},
	}

	for name, target := range targets {
		for _, c := range constraints {
			if got, err := c.CheckCtx(target, site, ctx.Time(), ctx); !errors.Is(err, coord.ErrNotFinite) {
				t.Errorf("%s: %T gives %+v, %v; want coord.ErrNotFinite", name, c, got, err)
			}
		}
	}
}

// brokenAir is a caller's refraction model that gives no finite angle.
type brokenAir struct{}

func (brokenAir) RefractFromTrue(angle.Angle, atmosphere.Refraction) angle.Angle {
	return angle.Deg(math.Inf(1))
}

func (brokenAir) RefractFromApparent(angle.Angle, atmosphere.Refraction) angle.Angle {
	return angle.Deg(math.Inf(1))
}

// TestConstraintsRefuseABrokenInput: a Value stays finite whatever refraction
// model or ephemeris the caller plugs in.
func TestConstraintsRefuseABrokenInput(t *testing.T) {
	t.Parallel()

	star, site, good := skyConstraintFixture(t, 12)
	bent := mustContext(t, good.Time(), site.Location(), atmosphere.Refraction{
		Model: brokenAir{}, Pressure: 1010, Temperature: 10,
	})

	sun, moon := vector.Vec3{X: 1}, vector.Vec3{Y: 0.0026}
	nan, inf := vector.Vec3{X: math.NaN()}, vector.Vec3{X: math.Inf(1)}

	cases := []struct {
		c    ConstraintCtx
		ctx  *coord.Context
		name string
	}{
		{Altitude{}, bent, "infinite refraction"},
		{Horizon{}, bent, "infinite refraction"},
		{MoonIllum{Provider: twoBodyProvider{sun: nan, moon: moon}}, good, "a NaN Sun"},
		{MoonIllum{Provider: twoBodyProvider{sun: inf, moon: moon}}, good, "an infinite Sun"},
		{MoonIllum{Provider: twoBodyProvider{sun: sun, moon: nan}}, good, "a NaN Moon"},
		{SunSep{Provider: twoBodyProvider{sun: nan, moon: moon}}, good, "a NaN Sun"},
	}

	for _, tc := range cases {
		if got, err := tc.c.CheckCtx(star, site, tc.ctx.Time(), tc.ctx); !errors.Is(err, coord.ErrNotFinite) {
			t.Errorf("%T with %s gives %+v, %v; want coord.ErrNotFinite", tc.c, tc.name, got, err)
		}
	}
}

// TestAConstraintErrorNamesItsTarget: one target's error ends the filtering of
// them all, so it has to say which one to drop.
func TestAConstraintErrorNamesItsTarget(t *testing.T) {
	t.Parallel()

	good, site, ctx := skyConstraintFixture(t, 12)

	planner, err := NewPlanner(site, []Constraint{Altitude{}})
	if err != nil {
		t.Fatalf("NewPlanner: %v", err)
	}

	for _, bad := range []Observable{
		lostBody{NewPlanet("lost", eph.Mars, eph.Default())},
		NewStar("nowhere", angle.Hour(math.NaN()), angle.Deg(10)),
	} {
		_, err := planner.FilterObservable([]Observable{good, bad}, ctx.Time())
		if !errors.Is(err, coord.ErrNotFinite) || !strings.Contains(err.Error(), bad.Name()+": ") {
			t.Errorf("FilterObservable: %v; want coord.ErrNotFinite naming %q", err, bad.Name())
		}
	}
}
