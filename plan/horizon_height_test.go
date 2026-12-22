package plan_test

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/plan"
	"github.com/TuSKan/astrogo/unit"
)

// sunriseSunset returns site's first sunrise and sunset in the 24 hours from
// start.
func sunriseSunset(t *testing.T, site *plan.Site, start epoch.Time) (rise, set epoch.Time) {
	t.Helper()

	events, err := plan.SunEvents(site, plan.Window{Start: start, End: start.Add(unit.Hours(24))}, ephemeris.Default())
	if err != nil {
		t.Fatalf("SunEvents: %v", err)
	}

	var haveRise, haveSet bool

	for _, ev := range events {
		switch {
		case ev.Kind == plan.EventRise && !haveRise:
			rise, haveRise = ev.Time, true
		case ev.Kind == plan.EventSet && !haveSet:
			set, haveSet = ev.Time, true
		}
	}

	if !haveRise || !haveSet {
		t.Fatalf("%s: no sunrise or sunset in %v", site.Name(), events)
	}

	return rise, set
}

// TestAHeightAloneDoesNotDipTheHorizon (#1185): a site's height above the
// ellipsoid used to dip its rise and set horizon by a sea horizon's 1.76′·√h,
// always, so a city on a plateau rose the Sun minutes before USNO, whose
// rise and set ignore height. Entered at their real heights, Denver and
// Madrid now rise and set the Sun on USNO's printed minute, retrieved from
// the USNO API (rstt/oneday, 2026-11-14, UTC). With WithHorizonHeight, the
// option for a site that does look down on its horizon, the old dip returns:
// minutes earlier at sunrise and later at sunset.
func TestAHeightAloneDoesNotDipTheHorizon(t *testing.T) {
	t.Parallel()

	start := epoch.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC)
	at := func(h, m int) epoch.Time { return epoch.Date(2026, 11, 14, h, m, 0, 0, time.UTC) }

	for _, c := range []struct {
		name                     string
		latDeg, lonDeg, heightM  float64
		usnoRise, usnoSet        epoch.Time
		dipEarlierAtLeastMinutes float64
	}{
		{"Denver", 39.7392, -104.9903, 1609, at(13, 44), at(23, 45), 6},
		{"Madrid", 40.4168, -3.7038, 667, at(7, 0), at(16, 58), 4},
	} {
		loc, err := coord.NewGeodetic(angle.LatDeg(c.latDeg), angle.LonDeg(c.lonDeg), unit.Meters(c.heightM))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}

		site, err := plan.NewSite(c.name, loc.Lat(), loc.Lon(), loc.Height())
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}

		if dip := site.HorizonDip(); dip.Radians() != 0 {
			t.Errorf("%s at %g m: dip %v with no height above the horizon, want none", c.name, c.heightM, dip)
		}

		rise, set := sunriseSunset(t, site, start)

		// USNO prints the nearest minute, so the time is within 30 s of it;
		// a minute is the README's claim.
		for _, e := range []struct {
			what      string
			got, usno epoch.Time
		}{{"sunrise", rise, c.usnoRise}, {"sunset", set, c.usnoSet}} {
			if off := math.Abs(e.got.Sub(e.usno).Seconds()); off > 60 {
				t.Errorf("%s at %g m: %s %s, %.0f s from USNO's %s", c.name, c.heightM, e.what,
					e.got.Format("15:04:05"), off, e.usno.Format("15:04"))
			}
		}

		dipped, err := plan.NewSite(c.name, loc.Lat(), loc.Lon(), loc.Height(), plan.WithHorizonHeight(unit.Meters(c.heightM)))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}

		dRise, dSet := sunriseSunset(t, dipped, start)
		if earlier := rise.Sub(dRise).Minutes(); earlier < c.dipEarlierAtLeastMinutes {
			t.Errorf("%s with WithHorizonHeight(%g m): sunrise %.1f min earlier, want at least %g",
				c.name, c.heightM, earlier, c.dipEarlierAtLeastMinutes)
		}

		if later := dSet.Sub(set).Minutes(); later < c.dipEarlierAtLeastMinutes {
			t.Errorf("%s with WithHorizonHeight(%g m): sunset %.1f min later, want at least %g",
				c.name, c.heightM, later, c.dipEarlierAtLeastMinutes)
		}
	}
}

// TestWithHorizonHeightRefusesWhatIsNotALength: a negative or non-finite
// height above the horizon would dip every rise and set by a negative amount
// or by NaN without an error.
func TestWithHorizonHeightRefusesWhatIsNotALength(t *testing.T) {
	t.Parallel()

	loc, err := coord.NewGeodetic(angle.LatDeg(19.8263), angle.LonDeg(-155.47441), unit.Meters(4145))
	if err != nil {
		t.Fatal(err)
	}

	for _, h := range []float64{-1, math.NaN(), math.Inf(1)} {
		if _, err := plan.NewSite("x", loc.Lat(), loc.Lon(), loc.Height(), plan.WithHorizonHeight(unit.Meters(h))); !errors.Is(err, plan.ErrInvalidHorizonHeight) {
			t.Errorf("WithHorizonHeight(%g m): err = %v, want ErrInvalidHorizonHeight", h, err)
		}
	}

	site, err := plan.NewSite("Mauna Kea over the sea", loc.Lat(), loc.Lon(), loc.Height(), plan.WithHorizonHeight(unit.Meters(4145)))
	if err != nil {
		t.Fatalf("WithHorizonHeight(4145 m): %v", err)
	}

	// 1.76′·√4145 = 113.3′.
	if got := site.HorizonDip().Degrees() * 60; math.Abs(got-1.76*math.Sqrt(4145)) > 1e-9 {
		t.Errorf("dip from 4145 m above the sea = %.4f′, want 1.76′·√4145", got)
	}

	// Two sites that differ only in the height above their horizon rise and
	// set things at different times, so they are not equal.
	level, err := plan.NewSite("Mauna Kea over the sea", loc.Lat(), loc.Lon(), loc.Height())
	if err != nil {
		t.Fatal(err)
	}

	if site.Equal(level) {
		t.Error("a site with a height above its horizon equals one without")
	}
}

// TestSiteCopiesKeepTheDip: a copy of a site that looks down on its horizon
// looks down on it too. WithTimeZone and WithHorizon used to drop the height
// above the horizon, so choosing a time zone moved sunrise and sunset.
func TestSiteCopiesKeepTheDip(t *testing.T) {
	t.Parallel()

	const height = 2000.0

	site, err := plan.NewSite("a summit over the sea", angle.LatDeg(28.7606), angle.LonDeg(-17.8816), unit.Meters(height),
		plan.WithHorizonHeight(unit.Meters(height)))
	if err != nil {
		t.Fatalf("NewSite: %v", err)
	}

	withHorizon, err := site.WithHorizon(angle.Deg(10))
	if err != nil {
		t.Fatalf("WithHorizon: %v", err)
	}

	start := epoch.Date(2026, time.March, 20, 0, 0, 0, 0, time.UTC)
	rise, set := sunriseSunset(t, site, start)

	// 1.76′·√2000 = 78.7′, under the almanacs' 34′.
	dip := 1.76 * math.Sqrt(height) / 60

	for _, c := range []struct {
		method string
		site   *plan.Site
	}{
		{"WithTimeZone", site.WithTimeZone(time.FixedZone("WET", 0))},
		{"WithHorizon", withHorizon},
	} {
		if got := c.site.HorizonDip().Degrees(); math.Abs(got-dip) > 1e-9 {
			t.Errorf("%s: dip %.4f°, want %.4f°", c.method, got, dip)
		}

		if got, want := c.site.RiseSetThreshold().Degrees(), -0.5667-dip; math.Abs(got-want) > 1e-9 {
			t.Errorf("%s: rise and set threshold %.4f°, want %.4f°", c.method, got, want)
		}

		gotRise, gotSet := sunriseSunset(t, c.site, start)
		if d := gotRise.Sub(rise).Seconds(); d != 0 {
			t.Errorf("%s moved sunrise by %.1f s", c.method, d)
		}

		if d := gotSet.Sub(set).Seconds(); d != 0 {
			t.Errorf("%s moved sunset by %.1f s", c.method, d)
		}
	}
}
