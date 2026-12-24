package plan

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/atmosphere"
	"github.com/TuSKan/astrogo/coord"
	eph "github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/internal/testutil"
	"github.com/TuSKan/astrogo/unit"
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
		LimitingMagnitudeConstraint{Sky: fixedDepth(20), Boolean: true}, TargetIllumination{max: 1},
	}

	for name, s := range sites {
		for _, obj := range []Observable{up, down, NewMoon(eph.Default())} {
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
// runs, and a scheduler does not. A star has no phase wherever it is, so a
// TargetIllumination is asked about the moving body alone.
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

	c := TargetIllumination{max: 1}
	if got, err := c.CheckCtx(targets["a moving body"], site, ctx.Time(), ctx); !errors.Is(err, coord.ErrNotFinite) {
		t.Errorf("a moving body: %T gives %+v, %v; want coord.ErrNotFinite", c, got, err)
	}
}

// brokenAir is a caller's refraction model that gives this angle, in degrees,
// for every altitude.
type brokenAir float64

func (a brokenAir) RefractFromTrue(angle.Angle, atmosphere.Refraction) angle.Angle {
	return angle.Deg(float64(a))
}

func (a brokenAir) RefractFromApparent(angle.Angle, atmosphere.Refraction) angle.Angle {
	return angle.Deg(float64(a))
}

// TestObservedAltAzRefusesAnAltitudeThatIsNotFinite holds both of its paths,
// the star's and the moving body's, to an error for a refraction model that
// gives no angle, and to one that does not blame the target alone.
func TestObservedAltAzRefusesAnAltitudeThatIsNotFinite(t *testing.T) {
	t.Parallel()

	star, site, good := skyConstraintFixture(t, 12)

	pos, err := star.Position(good.Time())
	if err != nil {
		t.Fatalf("Position: %v", err)
	}

	for _, deg := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		bent := mustContext(t, good.Time(), site.Location(), atmosphere.Refraction{
			Model: brokenAir(deg), Pressure: 1010, Temperature: 10,
		})

		for _, target := range []Observable{star, NewMars(eph.Default())} {
			aa, err := observedAltAz(target, bent.Time(), bent, pos)
			if !errors.Is(err, coord.ErrNotFinite) || !strings.Contains(err.Error(), "refraction model") {
				t.Errorf("%s with a refraction of %v gives %v, %v; want coord.ErrNotFinite naming the refraction model",
					target.Name(), deg, aa, err)
			}
		}
	}
}

// TestATargetWithNoPlaceIsNotObservable: with no constraint to measure from its
// position, a target that is nowhere is an error all the same, from every
// search and every strategy, and from its details. It is not one the site can
// observe, nor one with a quiet sky.
func TestATargetWithNoPlaceIsNotObservable(t *testing.T) {
	t.Parallel()

	_, site, ctx := skyConstraintFixture(t, 12)
	at := ctx.Time()
	w := Window{Start: at, End: at.Add(unit.Hours(6))}

	planner, err := NewPlanner(site, nil)
	if err != nil {
		t.Fatalf("NewPlanner: %v", err)
	}

	for _, target := range []Observable{
		NewStar("nowhere", angle.Hour(math.NaN()), angle.Deg(10)),
		lostBody{NewPlanet("lost", eph.Mars, eph.Default())},
	} {
		calls := map[string]func() error{
			"IsObservable": func() error {
				_, err := IsObservable(target, site, at)

				return err
			},
			"isAboveHorizon": func() error {
				_, err := isAboveHorizon(target, site, at)

				return err
			},
			"IsVisible": func() error {
				_, err := IsVisible(asObject(target), site, at, 0)

				return err
			},
			"VisibleIntervals": func() error {
				_, err := VisibleIntervals(asObject(target), site, w, unit.Minutes(10), 0)

				return err
			},
			"TransitEstimate": func() error {
				_, _, err := TransitEstimate(asObject(target), site, w)

				return err
			},
			"ObservableWindows": func() error {
				_, err := ObservableWindows(target, site, w, unit.Minutes(10))

				return err
			},
			"Find": func() error {
				_, err := Find(asObject(target), site, w, unit.Minutes(10))

				return err
			},
			"VisibilityEvents": func() error {
				_, err := VisibilityEvents(target, site, w)

				return err
			},
			"Episode": func() error {
				_, _, err := Episode(target, site, w)

				return err
			},
			// Not GetDetails, which lostBody takes from the planet it embeds.
			"computeDetails": func() error {
				_, err := computeDetails(target, ctx, DetailOverrides{})

				return err
			},
		}

		for _, strategy := range []Strategy{&GreedyStrategy{}, &PriorityStrategy{}, &SwapOptimizedStrategy{}} {
			for _, transition := range []TransitionModel{nil, &BasicTransitionModel{}} {
				calls[fmt.Sprintf("%T with transitions %T", strategy, transition)] = func() error {
					_, err := NewScheduler(planner, strategy, transition).
						BuildSchedule(w, []*Block{{ID: "B1", Target: target, Duration: unit.Minutes(10)}})

					return err
				}
			}
		}

		for name, call := range calls {
			if err := call(); !errors.Is(err, coord.ErrNotFinite) {
				t.Errorf("%s of %s: %v, want coord.ErrNotFinite", name, target.Name(), err)
			}
		}
	}
}

// TestConstraintsRefuseABrokenInput: a Value stays finite whatever refraction
// model or ephemeris the caller plugs in.
func TestConstraintsRefuseABrokenInput(t *testing.T) {
	t.Parallel()

	star, site, good := skyConstraintFixture(t, 12)

	check := func(c ConstraintCtx, ctx *coord.Context, name string) {
		t.Helper()

		if got, err := c.CheckCtx(star, site, ctx.Time(), ctx); !errors.Is(err, coord.ErrNotFinite) {
			t.Errorf("%T with %s gives %+v, %v; want coord.ErrNotFinite", c, name, got, err)
		}
	}

	sun, moon := vector.Vec3{X: 1}, vector.Vec3{Y: 0.0026}
	nan, inf := vector.Vec3{X: math.NaN()}, vector.Vec3{X: math.Inf(1)}

	check(MoonIllum{Provider: twoBodyProvider{sun: nan, moon: moon}}, good, "a NaN Sun")
	check(MoonIllum{Provider: twoBodyProvider{sun: inf, moon: moon}}, good, "an infinite Sun")
	check(MoonIllum{Provider: twoBodyProvider{sun: sun, moon: nan}}, good, "a NaN Moon")
	check(SunSep{Provider: twoBodyProvider{sun: nan, moon: moon}}, good, "a NaN Sun")

	for _, deg := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		bent := mustContext(t, good.Time(), site.Location(), atmosphere.Refraction{
			Model: brokenAir(deg), Pressure: 1010, Temperature: 10,
		})

		for _, c := range []ConstraintCtx{
			Altitude{}, Airmass{Threshold: 2}, Horizon{}, Sun{}, LimitingMagnitudeConstraint{Sky: unaskedDepth{t}},
		} {
			check(c, bent, fmt.Sprintf("a refraction of %v", deg))
		}
	}
}

// TestConstraintsRefuseANaNThreshold: a threshold no number compares with is an
// error, before anything is asked of the target. That holds for a target that
// is nowhere, and for the Sun and the Moon, which some of these constraints
// pass without looking. An infinite threshold is one every target meets, or
// none.
func TestConstraintsRefuseANaNThreshold(t *testing.T) {
	t.Parallel()

	star, site, ctx := skyConstraintFixture(t, 12)

	targets := []Observable{
		star, NewSun(eph.Default()), NewMoon(eph.Default()),
		lostBody{NewPlanet("lost", eph.Mars, eph.Default())},
	}

	for name, c := range map[string]struct {
		at func(threshold float64) ConstraintCtx

		// strictest is the infinity that no target meets. The other one
		// every target does.
		strictest float64
	}{
		"Altitude": {func(v float64) ConstraintCtx { return Altitude{Threshold: angle.Deg(v)} }, math.Inf(1)},
		"Airmass":  {func(v float64) ConstraintCtx { return Airmass{Threshold: v} }, math.Inf(-1)},
		"Sun":      {func(v float64) ConstraintCtx { return Sun{Threshold: angle.Deg(v)} }, math.Inf(-1)},
		"MoonSep":  {func(v float64) ConstraintCtx { return MoonSep{Threshold: angle.Deg(v)} }, math.Inf(1)},
		"MoonIllum": {
			func(v float64) ConstraintCtx { return MoonIllum{Threshold: v} }, math.Inf(-1),
		},
		"SunSep": {func(v float64) ConstraintCtx { return SunSep{Threshold: angle.Deg(v)} }, math.Inf(1)},
		"GalacticLatitude": {
			func(v float64) ConstraintCtx { return GalacticLatitude{Threshold: angle.Deg(v)} }, math.Inf(1),
		},
	} {
		for _, target := range targets {
			bad := c.at(math.NaN())

			if got, err := bad.CheckCtx(target, site, ctx.Time(), ctx); !errors.Is(err, ErrInvalidThreshold) {
				t.Errorf("%s.CheckCtx of %s: %+v, %v; want ErrInvalidThreshold", name, target.Name(), got, err)
			}

			if got, err := bad.Check(target, site, ctx.Time()); !errors.Is(err, ErrInvalidThreshold) {
				t.Errorf("%s.Check of %s: %+v, %v; want ErrInvalidThreshold", name, target.Name(), got, err)
			}
		}

		for threshold, pass := range map[float64]bool{c.strictest: false, -c.strictest: true} {
			got, err := c.at(threshold).CheckCtx(star, site, ctx.Time(), ctx)
			if err != nil || got.Pass != pass || got.Unknown {
				t.Errorf("%s with a threshold of %v: %+v, %v; want Pass %v", name, threshold, got, err, pass)
			}
		}
	}
}

// TestAConstraintSetUpWrongIsFoundAtOnce: a search and a schedule ask nothing
// more of an instant once one constraint has failed, so a mistake in the next
// one went unseen for as long as the target was not up. It is the caller's
// mistake and not the target's, so it is an error without the target's name.
func TestAConstraintSetUpWrongIsFoundAtOnce(t *testing.T) {
	t.Parallel()

	star, site, ctx := skyConstraintFixture(t, 12)
	w := Window{Start: ctx.Time(), End: ctx.Time().Add(unit.Hours(2))}
	never := Altitude{Threshold: angle.Deg(91)}
	nan := angle.Deg(math.NaN())

	schedule := func(s Strategy, planners, blocks Constraint) error {
		planner, err := NewPlanner(site, []Constraint{never, planners})
		if err != nil {
			t.Fatalf("NewPlanner: %v", err)
		}

		_, err = NewScheduler(planner, s, nil).BuildSchedule(w, []*Block{
			{ID: "B1", Target: star, Duration: unit.Minutes(10), Constraints: []Constraint{blocks}},
		})

		return err
	}

	calls := func(c Constraint) map[string]func() error {
		return map[string]func() error{
			"ObservableWindows": func() error {
				_, err := ObservableWindows(star, site, w, unit.Minutes(10), never, c)

				return err
			},
			"Find": func() error {
				_, err := Find(asObject(star), site, w, unit.Minutes(10), never, c)

				return err
			},
			// The next transit is five days after the window.
			"ObserveTransits": func() error {
				e := TransitEphemeris{Epoch: w.End.TDB().Add(unit.Days(5)), Period: unit.Days(20), Duration: unit.Hours(2)}
				_, err := ObserveTransits(e, star, site, w, TransitWindow{}, nil, never, c)

				return err
			},
			"a planner's schedule": func() error { return schedule(&GreedyStrategy{}, c, never) },
			"a block's schedule":   func() error { return schedule(&PriorityStrategy{}, never, c) },
			"a caller's own base": func() error {
				return schedule(&SwapOptimizedStrategy{Base: seedStrategy{&Schedule{Site: site, Window: w}}}, never, c)
			},
		}
	}

	for _, c := range []struct {
		bad  Constraint
		want error
	}{
		{Altitude{Threshold: nan}, ErrInvalidThreshold},
		{Airmass{Threshold: math.NaN()}, ErrInvalidThreshold},
		{Sun{Threshold: nan}, ErrInvalidThreshold},
		{&MoonSep{Threshold: nan}, ErrInvalidThreshold},
		{MoonIllum{Threshold: math.NaN()}, ErrInvalidThreshold},
		{SunSep{Threshold: nan}, ErrInvalidThreshold},
		{GalacticLatitude{Threshold: nan}, ErrInvalidThreshold},
		{Horizon{Margin: angle.Deg(math.Inf(1))}, ErrInvalidThreshold},
		{TimeWindow{Start: epoch.FromJD(math.NaN(), epoch.UTC)}, ErrNonFiniteInterval},
		{TimeWindow{End: epoch.FromJD(math.NaN(), epoch.UTC)}, ErrNonFiniteInterval},
		{LimitingMagnitudeConstraint{}, ErrNoSkyDepth},
		{nil, ErrNilConstraint},
		{(*Altitude)(nil), ErrNilConstraint},
	} {
		for name, call := range calls(c.bad) {
			if err := call(); !errors.Is(err, c.want) || strings.Contains(err.Error(), star.Name()) {
				t.Errorf("%s with %T: %v, want %v, without the target's name", name, c.bad, err, c.want)
			}
		}
	}

	for name, call := range calls(TimeWindow{Start: w.Start.Add(unit.Hours(-1))}) {
		if err := call(); err != nil {
			t.Errorf("%s with a window left open at one end: %v", name, err)
		}
	}
}

// TestAConstraintErrorNamesItsTarget: one target's error ends the filtering or
// the ranking of them all, so it has to say which one to drop, and once is
// enough. That is so of a constraint's error and of a target's own.
func TestAConstraintErrorNamesItsTarget(t *testing.T) {
	t.Parallel()

	good, site, ctx := skyConstraintFixture(t, 12)
	at := ctx.Time()
	w := Window{Start: at, End: at.Add(unit.Hours(6))}

	planner, err := NewPlanner(site, []Constraint{Altitude{}})
	if err != nil {
		t.Fatalf("NewPlanner: %v", err)
	}

	// This package's own bodies, whose errors name them already.
	planet := NewPlanet("Unread", eph.Mars, errStateProvider{})
	asteroid := NewAsteroid("Unread", 2000001, errStateProvider{})
	comet := NewComet("Unread", 1000001, errStateProvider{}, 5, 4)
	generic := NewGenericBody("Unread", 2000001, errStateProvider{})
	satellite := NewSatellite("Unread", 25544, errStateProvider{})

	// At the geocenter, a satellite is read and has no direction.
	centered := NewSatellite("Centered", 25544, &testEphProvider{targetID: 25544})

	for _, c := range []struct {
		bad  Observable
		want error
	}{
		{lostBody{NewPlanet("lost", eph.Mars, eph.Default())}, coord.ErrNotFinite},
		{NewStar("nowhere", angle.Hour(math.NaN()), angle.Deg(10)), coord.ErrNotFinite},
		{unreachableTarget{}, errPositionUnavailable},
		{planet, errMoonPhaseTestProvider},
		{asteroid, errMoonPhaseTestProvider},
		{comet, errMoonPhaseTestProvider},
		{generic, errMoonPhaseTestProvider},
		{satellite, errMoonPhaseTestProvider},
		{centered, eph.ErrZeroVector},
	} {
		objs := []Observable{good, c.bad}

		for name, call := range map[string]func() error{
			"FilterObservable": func() error {
				_, err := planner.FilterObservable(objs, at)

				return err
			},
			"RankObservable": func() error {
				_, err := planner.RankObservable(objs, w)

				return err
			},
			"RankObservables": func() error {
				_, err := RankObservables(objs, site, at, Altitude{})

				return err
			},
			"ObservableWindows": func() error {
				_, err := ObservableWindows(c.bad, site, w, unit.Minutes(15), Altitude{})

				return err
			},
		} {
			err := call()
			if !errors.Is(err, c.want) {
				t.Errorf("%s of %s: %v, want %v", name, c.bad.Name(), err, c.want)

				continue
			}

			if n := strings.Count(err.Error(), c.bad.Name()+": "); n != 1 {
				t.Errorf("%s: %q names %s %d times, want once", name, err, c.bad.Name(), n)
			}
		}
	}

	// Position fails first above, so the errors of the two other ways to place a
	// body are looked at on their own.
	for _, body := range []MovingBody{planet, asteroid, comet, generic, satellite} {
		_, vecErr := body.GeocentricVec(at)
		_, placeErr := observedPlace(body, at, ctx)

		for _, err := range []error{vecErr, placeErr} {
			err = targetError(body, "place", err)
			if !errors.Is(err, errMoonPhaseTestProvider) || strings.Count(err.Error(), "Unread: ") != 1 {
				t.Errorf("%T: %v, want errMoonPhaseTestProvider naming it once", body, err)
			}
		}
	}

	// A target whose place is good and whose constraint cannot be evaluated,
	// which RankObservable finds out only once it has the peak altitude.
	planner.Constraints = []Constraint{failingConstraint{}}

	_, err = planner.RankObservable([]Observable{good}, w)
	if !errors.Is(err, errConstraintUnavailable) || strings.Count(err.Error(), good.Name()+": ") != 1 {
		t.Errorf("RankObservable with a failing constraint: %v, want errConstraintUnavailable naming %s once",
			err, good.Name())
	}

	// A cause that does not name the target is given its name, whatever words
	// or other body it does name.
	_, marsErr := NewMars(errStateProvider{}).Position(at)

	for _, c := range []struct {
		name  string
		cause error
	}{
		{"target", errDepth},
		{"target", fmt.Errorf("the target is not in the table: %w", errDepth)},
		{"3", fmt.Errorf("status 503: %w", errDepth)},
		{"503", fmt.Errorf("status 503: %w", errDepth)},
		{"31", fmt.Errorf("while reading M31: %w", errDepth)},
		{"target", fmt.Errorf("%w: %w", errDepth, marsErr)},
	} {
		dim := computedMagnitude{
			Star: NewStar(c.name, angle.Hour(16.5), angle.Deg(-24.6272)),
			err:  c.cause,
		}

		_, err := IsObservable(dim, site, at, LimitingMagnitudeConstraint{Sky: unaskedDepth{t}})
		if !errors.Is(err, errDepth) || !strings.HasPrefix(err.Error(), "plan: "+c.name+": constraint check: ") {
			t.Errorf("a cause of %q gives %v; want errDepth, and first the name %q", c.cause, err, c.name)
		}
	}
}

// TestRankObservableBlamesNoTargetForItsWindowOrSite: a window or a site that
// no target can be ranked in is an error that names none, since dropping the
// one it named would not help. With nothing to rank there is no error.
func TestRankObservableBlamesNoTargetForItsWindowOrSite(t *testing.T) {
	t.Parallel()

	good, site, ctx := skyConstraintFixture(t, 12)
	start := ctx.Time()
	end := start.Add(unit.Hours(6))

	for _, c := range []struct {
		name string
		site *Site
		w    Window
		want error
	}{
		{"a reversed window", site, Window{Start: end, End: start}, ErrReversedInterval},
		{"a window with a NaN end", site, Window{Start: start, End: epoch.FromJD(math.NaN(), epoch.UTC)}, ErrNonFiniteInterval},
		{"no site", nil, Window{Start: start, End: end}, ErrNilSite},
	} {
		planner := &Planner{Site: c.site}

		for _, objs := range [][]Observable{{good}, {nil}} {
			_, err := planner.RankObservable(objs, c.w)
			if !errors.Is(err, c.want) || strings.Contains(err.Error(), good.Name()+": ") {
				t.Errorf("%s, ranking %v: %v; want %v, naming no target", c.name, objs, err, c.want)
			}
		}

		if ranked, err := planner.RankObservable(nil, c.w); err != nil || len(ranked) != 0 {
			t.Errorf("%s, ranking nothing: %v, %v; want nothing and no error", c.name, ranked, err)
		}
	}
}
