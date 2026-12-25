// Package main plans a photograph: when, after sunset, does a nearly full Moon
// stand just clear of the skyline?
// plan.VisibleDuring searches one evening, dusk included, with the skyline, the
// Moon's phase and the Sun's depth as constraints.
package main

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/coord"
	eph "github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/examples/internal/show"
	"github.com/TuSKan/astrogo/plan"
	"github.com/TuSKan/astrogo/unit"
)

// skyline is the horizon as measured from the tripod: the azimuth and the
// altitude of what stands there, in degrees. Buildings to the east, open to
// the north and west.
const skyline = `
  0   2
 60   3
 80   5
 90   7
100   4
140   3
270   1
`

func main() {
	// This example runs offline, so it uses no Earth-orientation data (UT1 =
	// UTC, no polar motion). That moves an event by at most about a second,
	// below the minute these times are read to. For full accuracy, drop the
	// RegisterModel line below: Earth orientation then loads on first need.
	epoch.RegisterModel(epoch.ZeroModel{})

	zone, err := time.LoadLocation("America/Sao_Paulo")
	if err != nil {
		log.Fatalf("time zone: %v", err)
	}

	horizon, err := plan.ParseHorizonProfile(strings.NewReader(skyline))
	if err != nil {
		log.Fatalf("skyline: %v", err)
	}

	site, err := plan.NewSite("São Paulo", angle.LatDeg(-23.5505), angle.LonDeg(-46.6333), unit.Meters(760),
		plan.WithTimeZone(zone), plan.WithHorizonProfile(horizon))
	if err != nil {
		log.Fatalf("site: %v", err)
	}

	// The evening of the full Moon of 26 September 2026. The Sun sets a little
	// after 18:00, so this window is twilight almost to its end.
	evening := plan.Window{
		Start: epoch.Date(2026, time.September, 26, 17, 45, 0, 0, zone),
		End:   epoch.Date(2026, time.September, 26, 19, 30, 0, 0, zone),
	}

	// Within 10° of the skyline, wherever the skyline is at that azimuth.
	low, err := plan.HorizonBand(0, angle.Deg(10))
	if err != nil {
		log.Fatalf("horizon band: %v", err)
	}

	// At least 95% lit.
	full, err := plan.NewTargetIllumination(0.95, 1)
	if err != nil {
		log.Fatalf("illumination: %v", err)
	}

	// The Sun has set: its center is a semidiameter below a level horizon. The
	// almanac's 0.833° is that and 0.567° of refraction, which plan.Sun has
	// already counted.
	set := plan.Sun{Threshold: angle.Deg(-0.267)}

	// There is no catalog to ask: the Moon and the planets come from the
	// ephemeris. The step is short because the Moon crosses the band in under
	// an hour.
	found, err := plan.VisibleDuring(context.Background(), site, evening, nil, eph.Default(), 0,
		plan.WithConstraints(set, low, full), plan.WithStep(unit.Minutes(2)))
	if err != nil {
		log.Fatalf("search: %v", err)
	}

	show.Title("A low full Moon over "+site.Name(),
		fmt.Sprintf("%s, %s to %s", evening.Start.Format("2 January 2006"), evening.Start.Format("15:04"), evening.End.Format("15:04")))

	for _, obj := range found {
		show.Section(obj.Target.Name)

		for _, w := range obj.Windows {
			if err := printWindow(site, full, w, zone); err != nil {
				log.Fatalf("%s: %v", obj.Target.Name, err)
			}
		}
	}

	fmt.Println()
}

// printWindow shows one of the Moon's windows: when, in the site's local time,
// and what the camera sees at the end of it, when the Moon is highest.
func printWindow(site *plan.Site, phase plan.TargetIllumination, w plan.VisibleWindow, zone *time.Location) error {
	clock := func(at epoch.Time) string { return at.In(zone).Format("15:04") }
	moon := plan.NewMoon(eph.Default())

	ctx, err := coord.NewContext(w.PeakTime, site.Location(), site.Refraction())
	if err != nil {
		return fmt.Errorf("context: %w", err)
	}

	lit, err := phase.CheckCtx(moon, site, w.PeakTime, ctx)
	if err != nil {
		return fmt.Errorf("illumination: %w", err)
	}

	size, err := plan.AngularDiameter(moon, w.PeakTime, ctx)
	if err != nil {
		return fmt.Errorf("angular diameter: %w", err)
	}

	// How dark the sky behind it gets: astronomical twilight ends at −18°.
	first, err := plan.Altitude{}.Check(plan.NewSun(eph.Default()), site, w.Start)
	if err != nil {
		return fmt.Errorf("sun: %w", err)
	}

	last, err := plan.Altitude{}.Check(plan.NewSun(eph.Default()), site, w.End)
	if err != nil {
		return fmt.Errorf("sun: %w", err)
	}

	show.Fields(
		show.KV("Rises on a level horizon", "%s", clock(w.RiseTime)),
		show.KV("Stands low over the skyline", "%s to %s", clock(w.Start), clock(w.End)),
		show.KV("Highest", "%s, %.1f° up at azimuth %.1f° (%s)",
			clock(w.PeakTime), w.PeakAltitude.Degrees(), w.PeakAzimuth.Degrees(), w.Direction),
		show.KV("Skyline there", "%.1f°", site.HorizonProfile()(w.PeakAzimuth).Degrees()),
		show.KV("Illuminated", "%.1f%%", 100*lit.Value),
		show.KV("Angular diameter", "%.1f′", 60*size.Degrees()),
		show.KV("Sun meanwhile", "%.1f° to %.1f°", first.Value, last.Value),
	)

	return nil
}
