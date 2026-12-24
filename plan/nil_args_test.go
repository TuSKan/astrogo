package plan_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/coord"
	eph "github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/plan"
	"github.com/TuSKan/astrogo/unit"
)

// errPanicked marks an error noPanic made from a panic.
var errPanicked = errors.New("panicked")

// noPanic runs call and turns a panic into an error wrapping errPanicked, so
// a table of calls reports every one that panics rather than stopping at the
// first.
func noPanic(call func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%w: %v", errPanicked, r)
		}
	}()

	return call()
}

// TestConstraintsRefuseANilSiteOrTarget: every built-in constraint's Check
// refuses a nil site with ErrNilSite, and every one that reads its target
// refuses a nil one with ErrNilTarget, from Check and from CheckCtx. They
// used to panic on both (#1186). The constraints that read no target, the
// Sun's altitude, the Moon's illumination and a time window, answer for a nil
// one as for any other.
func TestConstraintsRefuseANilSiteOrTarget(t *testing.T) {
	t.Parallel()

	site, err := plan.NewSite("Paranal", angle.LatDeg(-24.6272), angle.LonDeg(-70.4045), unit.Meters(2635))
	if err != nil {
		t.Fatal(err)
	}

	at := epoch.Date(2026, time.June, 15, 4, 0, 0, 0, time.UTC)
	ctx := mustContext(t, at, site.Location(), site.Refraction())

	for _, c := range []struct {
		constraint  plan.ConstraintCtx
		readsTarget bool
	}{
		{plan.Altitude{}, true},
		{plan.Airmass{}, true},
		{plan.Sun{}, false},
		{plan.MoonSep{}, true},
		{plan.MoonIllum{}, false},
		{plan.SunSep{}, true},
		{plan.GalacticLatitude{}, true},
		{plan.TimeWindow{}, false},
		{plan.Horizon{}, true},
		{plan.LimitingMagnitudeConstraint{}, true},
		{plan.TargetIllumination{}, true},
	} {
		name := fmt.Sprintf("%T", c.constraint)
		star := plan.NewStar("Vega", angle.Deg(279.23), angle.Deg(38.78))

		if err := noPanic(func() error { return errOf(c.constraint.Check(star, nil, at)) }); !errors.Is(err, plan.ErrNilSite) {
			t.Errorf("%s.Check with a nil site: %v, want ErrNilSite", name, err)
		}

		for _, via := range []struct {
			name  string
			check func() error
		}{
			{"Check", func() error { return errOf(c.constraint.Check(nil, site, at)) }},
			{"CheckCtx", func() error { return errOf(c.constraint.CheckCtx(nil, site, at, ctx)) }},
		} {
			err := noPanic(via.check)

			switch {
			case c.readsTarget && !errors.Is(err, plan.ErrNilTarget):
				t.Errorf("%s.%s with a nil target: %v, want ErrNilTarget", name, via.name, err)
			case !c.readsTarget && (errors.Is(err, plan.ErrNilTarget) || errors.Is(err, errPanicked)):
				t.Errorf("%s.%s with a nil target, which it does not read: %v", name, via.name, err)
			}
		}
	}
}

// TestSearchesRefuseANilSiteOrTarget: IsObservable, RankObservables and the
// interval searches that take a *Site refuse a nil one with ErrNilSite, and
// IsObservable, the rankings and FilterObservable a nil target with
// ErrNilTarget; SatellitePasses refuses a nil observer with
// coord.ErrNilGeodetic. Each used to panic (#1186).
func TestSearchesRefuseANilSiteOrTarget(t *testing.T) {
	t.Parallel()

	site, err := plan.NewSite("Paranal", angle.LatDeg(-24.6272), angle.LonDeg(-70.4045), unit.Meters(2635))
	if err != nil {
		t.Fatal(err)
	}

	start := epoch.Date(2026, time.June, 15, 0, 0, 0, 0, time.UTC)
	end := start.Add(unit.Hours(6))
	star := plan.NewStar("Vega", angle.Deg(279.23), angle.Deg(38.78))
	vega := fixedObject{coord.NewICRS(angle.Deg(279.23), angle.Deg(38.78))}

	planner, err := plan.NewPlanner(site, nil)
	if err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		name string
		call func() error
		want error
	}{
		{"IsObservable, nil target", func() error { return errOf(plan.IsObservable(nil, site, start)) }, plan.ErrNilTarget},
		{"IsObservable, nil site", func() error { return errOf(plan.IsObservable(star, nil, start)) }, plan.ErrNilSite},
		{"RankObservables", func() error {
			return errOf(plan.RankObservables([]plan.Observable{star}, nil, start))
		}, plan.ErrNilSite},
		{"RankObservables, nil target", func() error {
			return errOf(plan.RankObservables([]plan.Observable{star, nil}, site, start))
		}, plan.ErrNilTarget},
		{"Planner.FilterObservable, nil target", func() error {
			return errOf(planner.FilterObservable([]plan.Observable{star, nil}, start))
		}, plan.ErrNilTarget},
		{"Planner.RankObservable, nil target", func() error {
			return errOf(planner.RankObservable([]plan.Observable{star, nil}, plan.Window{Start: start, End: end}))
		}, plan.ErrNilTarget},
		{"IsVisible", func() error { return errOf(plan.IsVisible(vega, nil, start, angle.Deg(10))) }, plan.ErrNilSite},
		{"VisibleIntervals", func() error {
			return errOf(plan.VisibleIntervals(vega, nil, plan.Window{Start: start, End: end}, unit.Minutes(5), angle.Deg(10)))
		}, plan.ErrNilSite},
		{"TransitEstimate", func() error { return errOf2(plan.TransitEstimate(vega, nil, plan.Window{Start: start, End: end})) }, plan.ErrNilSite},
		{"Find", func() error { return errOf(plan.Find(vega, nil, plan.Window{Start: start, End: end}, unit.Minutes(5))) }, plan.ErrNilSite},
		{"ObservableWindows", func() error {
			return errOf(plan.ObservableWindows(star, nil, plan.Window{Start: start, End: end}, unit.Minutes(5)))
		}, plan.ErrNilSite},
		{"SatellitePasses", func() error {
			return errOf(plan.SatellitePasses(plan.NewSatellite("Moon", eph.Moon, eph.Default()), nil, plan.Window{Start: start, End: end}, plan.WithMinElevation(angle.Deg(10))))
		}, plan.ErrNilSite},
	} {
		if err := noPanic(c.call); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
}

// undemanding is a constraint whose methods take a pointer and read nothing
// through it.
type undemanding struct{}

func (*undemanding) Check(plan.Observable, *plan.Site, epoch.Time) (plan.Result, error) {
	return plan.Result{Pass: true}, nil
}

// TestANilPointerThatCanAnswerIsAConstraint: only a pointer whose methods need
// what it points to is refused for being nil.
func TestANilPointerThatCanAnswerIsAConstraint(t *testing.T) {
	t.Parallel()

	site, err := plan.NewSite("Paranal", angle.LatDeg(-24.6272), angle.LonDeg(-70.4045), unit.Meters(2635))
	if err != nil {
		t.Fatal(err)
	}

	w := hours(epoch.Date(2026, time.June, 15, 0, 0, 0, 0, time.UTC), 6)
	star := plan.NewStar("Vega", angle.Deg(279.23), angle.Deg(38.78))

	var c *undemanding

	if got, err := plan.ObservableWindows(star, site, w, unit.Minutes(5), c); err != nil || len(got) != 1 {
		t.Errorf("ObservableWindows: %d windows and %v, want all of it", len(got), err)
	}

	if got, err := plan.IsObservable(star, site, w.Start, c); err != nil || !got.Observable {
		t.Errorf("IsObservable: %v and %v, want true", got.Observable, err)
	}
}

// TestEverythingRefusesANilConstraint: a nil constraint is an error wherever
// constraints are given, at one instant too. It used to panic, and in a ranking
// or a filter on another goroutine, where a caller's recover does not reach.
func TestEverythingRefusesANilConstraint(t *testing.T) {
	t.Parallel()

	site, err := plan.NewSite("Paranal", angle.LatDeg(-24.6272), angle.LonDeg(-70.4045), unit.Meters(2635))
	if err != nil {
		t.Fatal(err)
	}

	w := hours(epoch.Date(2026, time.June, 15, 0, 0, 0, 0, time.UTC), 6)
	star := plan.NewStar("Vega", angle.Deg(279.23), angle.Deg(38.78))
	some := []plan.Observable{star}

	for name, c := range map[string]plan.Constraint{"nil": nil, "a nil *Altitude": (*plan.Altitude)(nil)} {
		planner, err := plan.NewPlanner(site, []plan.Constraint{plan.Altitude{}, c})
		if err != nil {
			t.Fatal(err)
		}

		for call, run := range map[string]func() error{
			"IsObservable":    func() error { return errOf(plan.IsObservable(star, site, w.Start, plan.Altitude{}, c)) },
			"RankObservables": func() error { return errOf(plan.RankObservables(some, site, w.Start, plan.Altitude{}, c)) },
			"Scorer.Score": func() error {
				return errOf(plan.Scorer{Site: site, Constraints: planner.Constraints}.Score(star, w.Start))
			},
			"Planner.Observable":       func() error { return errOf(planner.Observable(star, w.Start)) },
			"Planner.FilterObservable": func() error { return errOf(planner.FilterObservable(some, w.Start)) },
			"Planner.RankObservable":   func() error { return errOf(planner.RankObservable(some, w)) },
			"ObservableWindows": func() error {
				return errOf(plan.ObservableWindows(star, site, w, unit.Minutes(5), plan.Altitude{}, c))
			},
		} {
			if err := noPanic(run); !errors.Is(err, plan.ErrNilConstraint) {
				t.Errorf("%s with %s: %v, want ErrNilConstraint", call, name, err)
			}
		}

		// The error says once whose it is.
		_, err = plan.ObservableWindows(star, site, w, unit.Minutes(5), c)
		if err == nil || strings.Count(err.Error(), "plan:") > 1 {
			t.Errorf("ObservableWindows with %s: %v", name, err)
		}
	}
}
