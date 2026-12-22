package plan_test

import (
	"errors"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/atmosphere"
	eph "github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/plan"
	"github.com/TuSKan/astrogo/unit"
)

// TestDetailsRiseAndSetOnTheSitesHorizon: with DetailOverrides.Site, GetDetails
// rises and sets a target on that site's horizon, as the event functions do.
// It used to know the site's coordinates only, and from La Palma, 2396 m above
// the sea, its sunrise was 6.5 minutes after SunEvents' and its sunset 6.6
// before.
//
// Without one they are a plain site's there, at 2396 m as at sea level.
//
// The tolerance is TestDetailsRiseAndSetAreTheEventAPIs's 2 s. Each site's
// horizon has to move a rise by more than that, or the test would prove
// nothing, and by less than ten minutes, or it is another day's rise: the
// horizons here move one by 21 s to 7.5 minutes.
func TestDetailsRiseAndSetOnTheSitesHorizon(t *testing.T) {
	t.Parallel()

	prov := eph.Default()
	sirius := plan.NewStar("Sirius", angle.Deg(101.2875), angle.Deg(-16.7161))
	at := epoch.Date(2026, time.March, 20, 12, 0, 0, 0, time.UTC)
	window := plan.Window{Start: at.Add(unit.Hours(-24)), End: at.Add(unit.Hours(48))}

	newSite := func(opts ...plan.SiteOption) *plan.Site {
		site, err := plan.NewSite("La Palma", angle.LatDeg(28.7606), angle.LonDeg(-17.8816), unit.Meters(2396), opts...)
		if err != nil {
			t.Fatalf("NewSite: %v", err)
		}

		return site
	}

	plain := newSite()
	height := plan.WithHorizonHeight(unit.Meters(2396))
	air := plan.WithHorizonRefraction(atmosphere.Refraction{Pressure: 1030, Temperature: -20})

	for _, h := range []struct {
		name string
		site *plan.Site
	}{
		{"height", newSite(height)},
		{"air", newSite(air)},
		{"height and air", newSite(height, air)},
	} {
		ctx := mustContext(t, at, h.site.Location(), atmosphere.Refraction{})

		for _, c := range []struct {
			name   string
			target plan.Observable
			events func(*plan.Site) ([]plan.Event, error)
		}{
			{"Sun", plan.NewSun(prov), func(s *plan.Site) ([]plan.Event, error) { return plan.SunEvents(s, window, prov) }},
			{"Moon", plan.NewMoon(prov), func(s *plan.Site) ([]plan.Event, error) { return plan.MoonEvents(s, window, prov) }},
			{"Sirius", sirius, func(s *plan.Site) ([]plan.Event, error) { return plan.VisibilityEvents(sirius, s, window) }},
		} {
			events, err := c.events(h.site)
			if err != nil {
				t.Fatalf("%s, %s: events: %v", h.name, c.name, err)
			}

			plainEvents, err := c.events(plain)
			if err != nil {
				t.Fatalf("%s: plain site's events: %v", c.name, err)
			}

			d, err := c.target.GetDetails(ctx, plan.DetailOverrides{Site: h.site})
			if err != nil {
				t.Fatalf("%s, %s: GetDetails: %v", h.name, c.name, err)
			}

			almanac, err := c.target.GetDetails(ctx, plan.DetailOverrides{})
			if err != nil {
				t.Fatalf("%s, %s: GetDetails without a site: %v", h.name, c.name, err)
			}

			for _, f := range []struct {
				kind       plan.EventKind
				got, plain *epoch.Time
			}{
				{plan.EventRise, d.RiseTime, almanac.RiseTime},
				{plan.EventSet, d.SetTime, almanac.SetTime},
			} {
				if f.got == nil || f.plain == nil {
					t.Fatalf("%s, %s: no %v: %v with the site, %v without", h.name, c.name, f.kind, f.got, f.plain)
				}

				if gap := nearestEvent(t, events, f.kind, *f.got); gap > unit.Seconds(2) {
					t.Errorf("%s, %s: %v is %v from the event function's", h.name, c.name, f.kind, gap)
				}

				if gap := nearestEvent(t, plainEvents, f.kind, *f.plain); gap > unit.Seconds(2) {
					t.Errorf("%s without a site: %v is %v from the plain site's", c.name, f.kind, gap)
				}

				if moved := f.got.Sub(*f.plain).Abs(); moved < unit.Seconds(10) || moved > unit.Minutes(10) {
					t.Errorf("%s, %s: the site moves %v by %v, want 10 s to 10 minutes", h.name, c.name, f.kind, moved)
				}
			}
		}
	}
}

// nearestEvent is how far at is from the nearest event of kind.
func nearestEvent(t *testing.T, events []plan.Event, kind plan.EventKind, at epoch.Time) unit.Duration {
	t.Helper()

	nearest := unit.Days(1)

	for _, e := range events {
		if gap := e.Time.Sub(at).Abs(); e.Kind == kind && gap < nearest {
			nearest = gap
		}
	}

	return nearest
}

// TestDetailsRefusesASiteElsewhere: the details are the Context's, seen from
// its location, so a site somewhere else is an error rather than a rise and
// set for one place beside an altitude for another.
func TestDetailsRefusesASiteElsewhere(t *testing.T) {
	t.Parallel()

	here, err := plan.NewSite("here", angle.LatDeg(28.7606), angle.LonDeg(-17.8816), unit.Meters(2396))
	if err != nil {
		t.Fatalf("NewSite: %v", err)
	}

	ctx := mustContext(t, epoch.Date(2026, time.March, 20, 12, 0, 0, 0, time.UTC), here.Location(), atmosphere.Refraction{})
	vega := plan.NewStar("Vega", angle.Deg(279.2347), angle.Deg(38.7837))

	for _, c := range []struct {
		name     string
		lat, lon float64
		height   float64
		want     error
	}{
		{"the same place, built again", 28.7606, -17.8816, 2396, nil},
		{"the same place, its longitude past 180", 28.7606, 342.1184, 2396, nil},
		{"another latitude", 28.77, -17.8816, 2396, plan.ErrSiteElsewhere},
		{"another longitude", 28.7606, -17.89, 2396, plan.ErrSiteElsewhere},
		{"another height", 28.7606, -17.8816, 0, plan.ErrSiteElsewhere},
	} {
		site, err := plan.NewSite(c.name, angle.LatDeg(c.lat), angle.LonDeg(c.lon), unit.Meters(c.height))
		if err != nil {
			t.Fatalf("%s: NewSite: %v", c.name, err)
		}

		d, err := vega.GetDetails(ctx, plan.DetailOverrides{Site: site})
		if !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
		}

		if (d == nil) != (c.want != nil) {
			t.Errorf("%s: details = %v with err = %v", c.name, d, err)
		}
	}

	// A Site literal has no location at all.
	if _, err := vega.GetDetails(ctx, plan.DetailOverrides{Site: &plan.Site{}}); !errors.Is(err, plan.ErrSiteElsewhere) {
		t.Errorf("a site without a location: err = %v, want ErrSiteElsewhere", err)
	}
}
