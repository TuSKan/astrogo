package plan_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/catalog/resolve"
	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/internal/remotetest"
	"github.com/TuSKan/astrogo/internal/testutil"
	"github.com/TuSKan/astrogo/plan"
	"github.com/TuSKan/astrogo/remote"
	"github.com/TuSKan/astrogo/unit"
)

// stars is a source of the named targets.
func stars(targets ...resolve.Target) []resolve.BrightObjectSearcher {
	return []resolve.BrightObjectSearcher{&mockBrightSource{targets: targets}}
}

// hours is the window of n hours from start.
func hours(start epoch.Time, n float64) plan.Window {
	return plan.Window{Start: start, End: start.Add(unit.Hours(n))}
}

// starAt is a star of magnitude v at (ra, dec) degrees.
func starAt(name string, ra, dec, v float64) resolve.Target {
	return resolve.Target{
		ID: name, Name: name, Kind: resolve.KindStar, Catalog: "test",
		Coord: coord.NewICRS(angle.Deg(ra), angle.Deg(dec)), HasCoord: true, VMag: v, HasVMag: true,
	}
}

// siteAtLat is a sea-level site on the Greenwich meridian.
func siteAtLat(t *testing.T, lat float64) *plan.Site {
	t.Helper()

	site, err := plan.NewSite(fmt.Sprintf("%g°", lat), angle.LatDeg(lat), angle.LonDeg(0), 0)
	if err != nil {
		t.Fatalf("NewSite: %v", err)
	}

	return site
}

// TestVisibleDuringNeedsNoDarkness: at 60° north in June there is no
// astronomical night, so VisibleTonight has no answer. VisibleDuring takes the
// twilight there is, and Vega is up all through it.
func TestVisibleDuringNeedsNoDarkness(t *testing.T) {
	t.Parallel()

	site := siteAtLat(t, 60)
	noon := epoch.Date(2026, time.June, 21, 12, 0, 0, 0, time.UTC)

	if _, err := plan.VisibleTonight(t.Context(), site, noon, stars(vega), nil, 1); !errors.Is(err, plan.ErrNoTwilight) {
		t.Fatalf("precondition: VisibleTonight returned %v, want ErrNoTwilight", err)
	}

	w := hours(noon.Add(unit.Hours(11)), 2)

	got, err := plan.VisibleDuring(t.Context(), site, w, stars(vega), nil, 1)
	if err != nil {
		t.Fatalf("VisibleDuring: %v", err)
	}

	found, ok := findByName(got, "Vega")
	if !ok {
		t.Fatalf("Vega is not listed; got %d objects", len(got))
	}

	if v := best(t, found); v.Start != w.Start || v.End != w.End {
		t.Errorf("Vega's window is [%v, %v], want all of [%v, %v]", v.Start, v.End, w.Start, w.End)
	}
}

// TestVisibleDuringKnowsNothingOfDaylight: a search over noon lists the bright
// stars that are up, as its doc says, and a Sun ceiling is what takes them out.
func TestVisibleDuringKnowsNothingOfDaylight(t *testing.T) {
	t.Parallel()

	site := quintaCalixtoSite(t)
	w := hours(epoch.Date(2026, time.August, 1, 13, 0, 0, 0, time.UTC), 2)

	day, err := plan.VisibleDuring(t.Context(), site, w, stars(sirius), nil, 1)
	if err != nil {
		t.Fatalf("VisibleDuring: %v", err)
	}

	if _, ok := findByName(day, "Sirius"); !ok {
		t.Error("Sirius is up at 10:00 local time and is not listed")
	}

	dark, err := plan.VisibleDuring(t.Context(), site, w, stars(sirius), nil, 1,
		plan.WithConstraints(plan.Sun{Threshold: angle.Deg(-6)}))
	if err != nil {
		t.Fatalf("VisibleDuring under a Sun ceiling: %v", err)
	}

	if len(dark) != 0 {
		t.Errorf("%d objects are visible in daylight under a Sun ceiling of −6°, want none", len(dark))
	}
}

// TestVisibleDuringGivesEveryNightItsOwnWindow: over three nights Vega clears
// the horizon three times. Each is a window of its own, with its own rise,
// transit and set, a sidereal day after the last.
func TestVisibleDuringGivesEveryNightItsOwnWindow(t *testing.T) {
	t.Parallel()

	site := quintaCalixtoSite(t)
	w := hours(epoch.Date(2026, time.August, 1, 15, 0, 0, 0, time.UTC), 72)

	got, err := plan.VisibleDuring(t.Context(), site, w, stars(vega), nil, 2)
	if err != nil {
		t.Fatalf("VisibleDuring: %v", err)
	}

	found, ok := findByName(got, "Vega")
	if !ok || len(found.Windows) != 3 {
		t.Fatalf("Vega has %d windows over three nights, want 3", len(found.Windows))
	}

	const sidereal = 86164.09

	for i, v := range found.Windows {
		order := []epoch.Time{v.RiseTime, v.TransitTime, v.SetTime}
		if slices.ContainsFunc(order, epoch.Time.IsZero) || !v.RiseTime.Before(v.TransitTime) || !v.TransitTime.Before(v.SetTime) {
			t.Errorf("night %d: rise %v, transit %v, set %v; want all three, in order", i, v.RiseTime, v.TransitTime, v.SetTime)
		}

		if v.PeakTime.Before(v.Start) || v.PeakTime.After(v.End) {
			t.Errorf("night %d: peak %v is outside [%v, %v]", i, v.PeakTime, v.Start, v.End)
		}

		if d := math.Abs(v.PeakTime.Sub(v.TransitTime).Seconds()); d > 60 {
			t.Errorf("night %d: peak and transit are %.0f s apart", i, d)
		}

		if i == 0 {
			continue
		}

		last := found.Windows[i-1]

		for _, c := range []struct {
			name      string
			now, then epoch.Time
		}{
			{"peak", v.PeakTime, last.PeakTime},
			{"rise", v.RiseTime, last.RiseTime},
			{"transit", v.TransitTime, last.TransitTime},
			{"set", v.SetTime, last.SetTime},
		} {
			if d := c.now.Sub(c.then).Seconds(); math.Abs(d-sidereal) > 5 {
				t.Errorf("night %d: the %s is %.1f s after the last one, want a sidereal day, %.1f", i, c.name, d, sidereal)
			}
		}
	}
}

// TestVisibleTonightJudgesEachPassOfItsOwn: from 35° north in January Vega sets
// after dusk and rises before dawn. In the evening it is a magnitude 0.78 low in
// the west, and in the morning 0.46 and higher. A limit between the two leaves
// the morning, and one fainter than both puts the morning first.
func TestVisibleTonightJudgesEachPassOfItsOwn(t *testing.T) {
	t.Parallel()

	site := siteAtLat(t, 35)
	noon := epoch.Date(2027, time.January, 5, 12, 0, 0, 0, time.UTC)
	midnight := noon.Add(unit.Hours(12))

	for _, c := range []struct {
		limit float64
		n     int
	}{{0.7, 1}, {4, 2}} {
		got, err := plan.VisibleTonight(t.Context(), site, noon, stars(vega), nil, c.limit)
		if err != nil {
			t.Fatalf("VisibleTonight: %v", err)
		}

		found, ok := findByName(got, "Vega")
		if !ok || len(found.Windows) != c.n {
			t.Errorf("to magnitude %g Vega is listed: %v, with %d windows; want %d", c.limit, ok, len(found.Windows), c.n)

			continue
		}

		if v := best(t, found); v.PeakTime.Before(midnight) || math.Abs(v.ApparentMag-0.46) > 0.02 {
			t.Errorf("to magnitude %g Vega is best at %v, magnitude %.3f; want the morning, 0.46", c.limit, v.PeakTime, v.ApparentMag)
		}
	}
}

// TestVisibleDuringPlacesACircumpolarStar: a star that never sets has one
// window over two days and crosses the meridian twice in it. It has no rise
// and no set, and its transit is the one its peak is at.
func TestVisibleDuringPlacesACircumpolarStar(t *testing.T) {
	t.Parallel()

	w := hours(epoch.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC), 48)

	got, err := plan.VisibleDuring(t.Context(), siteAtLat(t, 60), w, stars(starAt("Circumpolar", 165, 62, 1.8)), nil, 2.5)
	if err != nil {
		t.Fatalf("VisibleDuring: %v", err)
	}

	found, ok := findByName(got, "Circumpolar")
	if !ok || len(found.Windows) != 1 {
		t.Fatalf("listed: %v, with %d windows; want one", ok, len(found.Windows))
	}

	v := found.Windows[0]
	if !v.RiseTime.IsZero() || !v.SetTime.IsZero() {
		t.Errorf("a circumpolar star has rise %v and set %v, want neither", v.RiseTime, v.SetTime)
	}

	if v.TransitTime.IsZero() || math.Abs(v.PeakTime.Sub(v.TransitTime).Seconds()) > 60 {
		t.Errorf("transit %v, want the crossing at the peak %v", v.TransitTime, v.PeakTime)
	}
}

// TestVisibleDuringAnInstant: a window of no length asks what is up at that
// instant, and the peak is the instant.
func TestVisibleDuringAnInstant(t *testing.T) {
	t.Parallel()

	at := epoch.Date(2026, time.August, 2, 0, 0, 0, 0, time.UTC)

	got, err := plan.VisibleDuring(t.Context(), quintaCalixtoSite(t), plan.Window{Start: at, End: at}, stars(vega, polaris), nil, 3)
	if err != nil {
		t.Fatalf("VisibleDuring: %v", err)
	}

	found, ok := findByName(got, "Vega")
	if !ok {
		t.Fatal("Vega is up and not listed")
	}

	if v := best(t, found); v.PeakTime != at || v.PeakAltitude.Degrees() <= 0 {
		t.Errorf("peak %.2f° at %v, want it at %v and above the horizon", v.PeakAltitude.Degrees(), v.PeakTime, at)
	}

	if _, ok := findByName(got, "Polaris"); ok {
		t.Error("Polaris is listed from 22° south")
	}
}

// TestVisibleDuringRefusesWhatNoSearchCouldAnswer: what would fail every
// candidate alike fails the call, before any source is asked.
func TestVisibleDuringRefusesWhatNoSearchCouldAnswer(t *testing.T) {
	t.Parallel()

	site := quintaCalixtoSite(t)
	w := hours(testNight, 12)

	for _, c := range []struct {
		name string
		site *plan.Site
		w    plan.Window
		opts []plan.VisibleOption
		want error
	}{
		{"no site", nil, w, nil, plan.ErrNilSite},
		{"a window that ends first", site, plan.Window{Start: w.End, End: w.Start}, nil, plan.ErrReversedInterval},
		{"no step", site, w, []plan.VisibleOption{plan.WithStep(0)}, plan.ErrStepNotPositive},
		{"a step that skips a pass", site, w, []plan.VisibleOption{plan.WithStep(unit.Hours(1))}, plan.ErrStepTooLarge},
		{"no constraint", site, w, []plan.VisibleOption{plan.WithConstraints(plan.Sun{}, nil)}, plan.ErrNilConstraint},
		{"a nil pointer", site, w, []plan.VisibleOption{plan.WithConstraints((*plan.MoonSep)(nil))}, plan.ErrNilConstraint},
		{"no lowest altitude", site, w, []plan.VisibleOption{plan.WithMinAltitude(angle.Deg(math.NaN()))}, plan.ErrInvalidThreshold},
		{"no threshold", site, w, []plan.VisibleOption{plan.WithConstraints(plan.TimeWindow{}, &plan.MoonSep{Threshold: angle.Deg(math.NaN())})}, plan.ErrInvalidThreshold},
	} {
		src := &countingBrightSource{}

		got, err := plan.VisibleDuring(t.Context(), c.site, c.w, []resolve.BrightObjectSearcher{src}, nil, 2, c.opts...)
		if !errors.Is(err, c.want) || errors.Is(err, plan.ErrIncomplete) || got != nil {
			t.Errorf("%s: %d objects and %v, want none and %v", c.name, len(got), err, c.want)
		}

		if n := src.asked(); len(n) != 0 {
			t.Errorf("%s: a source was asked %d times", c.name, len(n))
		}
	}
}

// TestBestWindow: brightest first, then highest, then earliest, and nothing
// for an object with no window.
func TestBestWindow(t *testing.T) {
	t.Parallel()

	t0 := testNight

	win := func(mag, alt, hour float64) plan.VisibleWindow {
		return plan.VisibleWindow{ApparentMag: mag, PeakAltitude: angle.Deg(alt), PeakTime: t0.Add(unit.Hours(hour))}
	}

	for _, c := range []struct {
		name    string
		windows []plan.VisibleWindow
		want    int
	}{
		{"the brightest", []plan.VisibleWindow{win(1, 80, 0), win(0.5, 20, 5)}, 1},
		{"the highest of two as bright", []plan.VisibleWindow{win(1, 30, 0), win(1, 60, 5), win(1, 40, 9)}, 1},
		{"the earliest of two as bright and as high", []plan.VisibleWindow{win(1, 30, 9), win(1, 30, 2)}, 1},
		{"the only one", []plan.VisibleWindow{win(7, -1, 0)}, 0},
	} {
		got, ok := plan.VisibleObject{Windows: c.windows}.BestWindow()
		if !ok || got != c.windows[c.want] {
			t.Errorf("%s: got %+v, %v; want %+v", c.name, got, ok, c.windows[c.want])
		}
	}

	if got, ok := (plan.VisibleObject{}).BestWindow(); ok || got != (plan.VisibleWindow{}) {
		t.Errorf("no windows: got %+v, %v; want nothing", got, ok)
	}
}

// TestVisibleDuringSortsByBestWindow: brightest first, whatever order the
// sources give, and two stars nothing else tells apart by name.
func TestVisibleDuringSortsByBestWindow(t *testing.T) {
	t.Parallel()

	// Zeta and Alpha are one place and one magnitude, so only the name is left
	// to order them by.
	targets := []resolve.Target{starAt("Zeta", 290, -20, 2), starAt("Bright", 300, -25, 0), starAt("Alpha", 290, -20, 2)}
	w := hours(epoch.Date(2026, time.August, 1, 22, 0, 0, 0, time.UTC), 6)

	for range 2 {
		got, err := plan.VisibleDuring(t.Context(), quintaCalixtoSite(t), w, stars(targets...), nil, 3, plan.WithResolution(0))
		if err != nil {
			t.Fatalf("VisibleDuring: %v", err)
		}

		var names []string

		for i, r := range got {
			if i > 0 && best(t, got[i-1]).ApparentMag > best(t, r).ApparentMag {
				t.Errorf("%s is listed before the brighter %s", got[i-1].Target.Name, r.Target.Name)
			}

			if r.Target.Kind == resolve.KindStar {
				names = append(names, r.Target.Name)
			}
		}

		if want := []string{"Bright", "Alpha", "Zeta"}; !slices.Equal(names, want) {
			t.Errorf("stars are in order %q, want %q", names, want)
		}

		slices.Reverse(targets)
	}
}

// nightlySky is a sky it has a depth for until an instant, and none after it:
// a model whose data covers the first night and not the second.
type nightlySky struct {
	until epoch.Time
	asked atomic.Int64
}

func (s *nightlySky) LimitingMagnitudeAt(t epoch.Time, _, _ angle.Angle) (float64, error) {
	s.asked.Add(1)

	if t.After(s.until) {
		return 0, fmt.Errorf("nightlySky: %w", plan.ErrSkyDomainLimit)
	}

	return 6, nil
}

// TestVisibleDuringMarksOnlyTheWindowNothingVerified: a sky model that covers
// the first night and not the second leaves the second's window unverified and
// the first's as it was.
func TestVisibleDuringMarksOnlyTheWindowNothingVerified(t *testing.T) {
	t.Parallel()

	start := epoch.Date(2026, time.August, 1, 15, 0, 0, 0, time.UTC)
	w := hours(start, 48)
	sky := &nightlySky{until: start.Add(unit.Hours(24))}

	got, err := plan.VisibleDuring(t.Context(), quintaCalixtoSite(t), w, stars(vega), nil, 2,
		plan.WithConstraints(plan.LimitingMagnitudeConstraint{Sky: sky, Boolean: true}))
	if err != nil {
		t.Fatalf("VisibleDuring: %v", err)
	}

	found, ok := findByName(got, "Vega")
	if !ok || len(found.Windows) != 2 {
		t.Fatalf("Vega has %d windows over two nights, want 2", len(found.Windows))
	}

	if a, b := found.Windows[0].Unverified, found.Windows[1].Unverified; a || !b {
		t.Errorf("unverified: first night %v, second %v; want false and true", a, b)
	}

	if sky.asked.Load() == 0 {
		t.Error("precondition: the sky model was never asked")
	}
}

// nightModel is a sky model of the night, which has no answer while the Sun is
// higher than 18° below the horizon, and says so with err. It keeps the instants
// it had none for.
type nightModel struct {
	site *plan.Site
	err  error

	mu      sync.Mutex
	refused []epoch.Time
}

func (s *nightModel) LimitingMagnitudeAt(t epoch.Time, _, _ angle.Angle) (float64, error) {
	res, err := plan.Sun{Threshold: angle.Deg(-18)}.Check(nil, s.site, t)
	if err != nil {
		return 0, fmt.Errorf("nightModel: %w", err)
	}

	if !res.Pass {
		s.mu.Lock()
		defer s.mu.Unlock()

		s.refused = append(s.refused, t)

		return 0, s.err
	}

	return 6, nil
}

var errNoTwilightModel = errors.New("no twilight in this model")

// TestVisibleDuringAsksANightSkyOnlyAtNight: a Sun ceiling keeps a sky model
// that knows only the night from being asked about anything else, the edges of
// the night among it. An edge is refined to a fraction of a millisecond and can
// be on the wrong side by that much, which is enough for a model to have no
// answer: the window was then unverified, or the object lost.
func TestVisibleDuringAsksANightSkyOnlyAtNight(t *testing.T) {
	t.Parallel()

	site := siteAtLat(t, 40)
	w := hours(epoch.Date(2026, time.March, 20, 12, 0, 0, 0, time.UTC), 24*7)
	targets := stars(starAt("Never sets", 100, 80, 1), starAt("Evening", 60, 10, 1), starAt("Morning", 250, -10, 1))

	for _, broken := range []error{plan.ErrSkyDomainLimit, errNoTwilightModel} {
		sky := &nightModel{site: site, err: broken}

		got, err := plan.VisibleDuring(t.Context(), site, w, targets, nil, 3, plan.WithConstraints(
			plan.Sun{Threshold: angle.Deg(-18)}, plan.LimitingMagnitudeConstraint{Boolean: true, Sky: sky}))
		if err != nil {
			t.Errorf("%v: %v", broken, err)
		}

		for _, name := range []string{"Never sets", "Evening", "Morning"} {
			found, ok := findByName(got, name)
			if !ok || len(found.Windows) != 7 {
				t.Errorf("%v: %s has %d windows in seven nights", broken, name, len(found.Windows))
			}

			for _, v := range found.Windows {
				if v.Unverified {
					t.Errorf("%v: %s is unverified in [%v, %v], all of it night", broken, name, v.Start, v.End)
				}
			}
		}

		if len(sky.refused) > 0 {
			t.Errorf("%v: the model was asked about %d instants that are not night, %v first", broken, len(sky.refused), sky.refused[0])
		}
	}
}

// TestVisibleDuringEndsAWindowAtTheTopOfABand: a star that passes within a
// degree of the zenith is there for under nine minutes, which can fall between
// two samples. The window still ends at the band's top and another begins there.
func TestVisibleDuringEndsAWindowAtTheTopOfABand(t *testing.T) {
	t.Parallel()

	const top = 89.0

	band, err := plan.AltitudeBand(angle.Deg(20), angle.Deg(top))
	if err != nil {
		t.Fatal(err)
	}

	// A sky that ends there is found out in the same way, though it is asked
	// after every other constraint.
	sky := []plan.Constraint{
		plan.Altitude{Threshold: angle.Deg(20)},
		plan.LimitingMagnitudeConstraint{Boolean: true, Sky: skyBelow(top)},
	}

	for name, constraints := range map[string][]plan.Constraint{"a band": {band}, "a sky": sky} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			testWindowsEndBelow(t, top, constraints...)
		})
	}
}

// skyBelow is a sky with no light in it above an altitude in degrees.
type skyBelow float64

func (s skyBelow) LimitingMagnitudeAt(_ epoch.Time, alt, _ angle.Angle) (float64, error) {
	if alt.Degrees() > float64(s) {
		return 0, nil
	}

	return 6, nil
}

func testWindowsEndBelow(t *testing.T, top float64, constraints ...plan.Constraint) {
	t.Helper()

	site := siteAtLat(t, 20)
	w := hours(epoch.Date(2026, time.March, 20, 12, 0, 0, 0, time.UTC), 96)

	targets := make([]resolve.Target, 0, 12)
	for i := range cap(targets) {
		targets = append(targets, starAt(fmt.Sprintf("s%d", i), float64(30*i), 20, 1))
	}

	got, err := plan.VisibleDuring(t.Context(), site, w, stars(targets...), nil, 3,
		plan.WithConstraints(constraints...), plan.WithStep(unit.Minutes(15)))
	if err != nil {
		t.Fatal(err)
	}

	seen := 0

	for _, vo := range got {
		if vo.Target.Kind != resolve.KindStar {
			continue
		}

		seen++

		for i, v := range vo.Windows {
			if alt := v.PeakAltitude.Degrees(); alt > top+1e-5 {
				t.Errorf("%s: [%v, %v] peaks at %.4f°, above the band", vo.Target.Name, v.Start, v.End, alt)
			}

			if i == 0 {
				continue
			}

			// Across the zenith, if not across the day, by the angle the star
			// turns through above the top: 8.5 minutes.
			gap := v.Start.Sub(vo.Windows[i-1].End).Minutes()
			if gap < 60 && math.Abs(gap-8.5) > 0.2 {
				t.Errorf("%s: %.2f minutes pass between two windows, want 8.5", vo.Target.Name, gap)
			}
		}

		// At this step a star is over the top between two samples on several
		// of the days, so one search has to find it there more than once.
		if len(vo.Windows) < 8 {
			t.Errorf("%s has %d windows in four days, want one on each side of the zenith on each", vo.Target.Name, len(vo.Windows))
		}
	}

	if seen != len(targets) {
		t.Errorf("%d stars are listed, want %d", seen, len(targets))
	}
}

// TestVisibleDuringEndsAWindowAtEveryTop: a circumpolar star passes the zenith
// once a day, all in one window. Each time is a top of its path, however little
// lower than the highest of them, and none of them is in the band.
func TestVisibleDuringEndsAWindowAtEveryTop(t *testing.T) {
	t.Parallel()

	const top, days = 89.5, 7

	site := siteAtLat(t, 50)
	star := starAt("s", 30, 49.9, 1)

	// From here no sample falls in the first pass, so the window that rises to it
	// is cut and not found cut.
	w := hours(epoch.Date(2026, time.March, 20, 12, 4, 0, 0, time.UTC), 24*days)

	band, err := plan.AltitudeBand(angle.Deg(2), angle.Deg(top))
	if err != nil {
		t.Fatal(err)
	}

	// At fifteen minutes a pass can fall whole between two samples, and at ten
	// each has one near its top.
	for _, step := range []unit.Duration{unit.Minutes(10), unit.Minutes(15)} {
		got, err := plan.VisibleDuring(t.Context(), site, w, stars(star), nil, 3, plan.WithConstraints(band), plan.WithStep(step))
		if err != nil {
			t.Fatal(err)
		}

		vo, ok := findByName(got, star.Name)
		if !ok || len(vo.Windows) != days+1 {
			t.Fatalf("listed: %v, with %d windows; want one before each of %d passes and one after the last", ok, len(vo.Windows), days)
		}

		for i, v := range vo.Windows {
			if v.PeakAltitude.Degrees() > top+1e-5 || v.PeakTime.Before(v.Start) || v.PeakTime.After(v.End) {
				t.Errorf("[%v, %v] peaks at %v, %.4f° up; want an instant of it no higher than the band", v.Start, v.End, v.PeakTime, v.PeakAltitude.Degrees())
			}

			// Each is highest where it meets the top of the band.
			if v.PeakAltitude.Degrees() < top-1e-3 {
				t.Errorf("[%v, %v] peaks %.4f° up, want the top of the band", v.Start, v.End, v.PeakAltitude.Degrees())
			}

			for at := v.Start.Add(unit.Seconds(1)); at.Before(v.End); at = at.Add(unit.Minutes(2)) {
				if alt := altitudeAt(t, site, star, at); alt > top {
					t.Errorf("[%v, %v] holds %v, %.4f° up", v.Start, v.End, at, alt)

					break
				}
			}

			if i == 0 {
				continue
			}

			// The angle it turns through above the top is the same every day.
			if gap := v.Start.Sub(vo.Windows[i-1].End).Minutes(); gap < 1 || gap > 10 {
				t.Errorf("%.2f minutes pass between windows %d and %d", gap, i, i+1)
			}
		}
	}
}

// TestVisibleDuringPeaksAtAnEdge: an object that rises all through the window is
// highest at its end, and one that sets at its start: there, and not a second
// inside it.
func TestVisibleDuringPeaksAtAnEdge(t *testing.T) {
	t.Parallel()

	site := siteAtLat(t, 45)
	star := starAt("s", 30, 20, 1)
	day := hours(epoch.Date(2026, time.August, 1, 12, 0, 0, 0, time.UTC), 24)

	peak := func(w plan.Window) epoch.Time {
		got, err := plan.VisibleDuring(t.Context(), site, w, stars(star), nil, 3)
		if err != nil {
			t.Fatal(err)
		}

		vo, ok := findByName(got, star.Name)
		if !ok {
			t.Fatalf("from %v to %v it is not listed", w.Start, w.End)
		}

		best, _ := vo.BestWindow()

		return best.PeakTime
	}

	top := peak(day)

	for _, w := range []plan.Window{hours(top.Add(unit.Hours(-4)), 2.03), hours(top.Add(unit.Hours(-3)), 0.1)} {
		if got := peak(w); got != w.End {
			t.Errorf("rising from %v to %v it peaks at %v, want the end", w.Start, w.End, got)
		}
	}

	for _, w := range []plan.Window{hours(top.Add(unit.Hours(2)), 2.03), hours(top.Add(unit.Hours(3)), 0.1)} {
		if got := peak(w); got != w.Start {
			t.Errorf("setting from %v to %v it peaks at %v, want the start", w.Start, w.End, got)
		}
	}

	// And a top less than a step inside an edge is a top still.
	for _, w := range []plan.Window{hours(top.Add(unit.Minutes(-3)), 2.03), hours(top.Add(unit.Minutes(-125)), 128./60)} {
		if got := peak(w); math.Abs(got.Sub(top).Seconds()) > 5 {
			t.Errorf("from %v to %v it peaks at %v, want %v", w.Start, w.End, got, top)
		}
	}
}

// TestVisibleDuringGivesNoPassToWhatIsNotUp: a search can look below the
// horizon. What it finds there crosses the meridian every day, and is in no pass
// over the site, however long the search and whether or not there is one later.
func TestVisibleDuringGivesNoPassToWhatIsNotUp(t *testing.T) {
	t.Parallel()

	site := siteAtLat(t, 45)
	start := epoch.Date(2026, time.August, 1, 12, 0, 0, 0, time.UTC)
	down, up := starAt("down", 30, -60, 1), starAt("up", 30, 10, 1)

	for _, days := range []float64{1, 12} {
		got, err := plan.VisibleDuring(t.Context(), site, hours(start, 24*days), stars(down, up), nil, 9,
			plan.WithMinAltitude(angle.Deg(-40)))
		if err != nil {
			t.Fatal(err)
		}

		vo, ok := findByName(got, down.Name)
		if !ok {
			t.Fatalf("over %g days the star under the horizon is not listed", days)
		}

		for _, v := range vo.Windows {
			if v.PeakAltitude.Degrees() > -10 {
				t.Fatalf("precondition: it is %.1f° up", v.PeakAltitude.Degrees())
			}

			if !v.RiseTime.IsZero() || !v.TransitTime.IsZero() || !v.SetTime.IsZero() {
				t.Errorf("over %g days, under the horizon: rise %v, transit %v, set %v; want none", days, v.RiseTime, v.TransitTime, v.SetTime)
			}
		}

		// The same search gives a star that does rise all three.
		if vo, ok = findByName(got, up.Name); !ok {
			t.Fatalf("over %g days the star that rises is not listed", days)
		}

		if v, _ := vo.BestWindow(); v.TransitTime.IsZero() || v.RiseTime.IsZero() && v.SetTime.IsZero() {
			t.Errorf("over %g days, a star that is up: rise %v, transit %v, set %v", days, v.RiseTime, v.TransitTime, v.SetTime)
		}
	}
}

// TestVisibleDuringAddsConstraints: a second WithConstraints adds to the first.
func TestVisibleDuringAddsConstraints(t *testing.T) {
	t.Parallel()

	w := hours(epoch.Date(2026, time.August, 1, 15, 0, 0, 0, time.UTC), 24)
	first := plan.TimeWindow{Start: w.Start, End: w.Start.Add(unit.Hours(10))}
	second := plan.TimeWindow{Start: w.Start.Add(unit.Hours(9)), End: w.End}

	got, err := plan.VisibleDuring(t.Context(), quintaCalixtoSite(t), w, stars(vega), nil, 2,
		plan.WithConstraints(first), plan.WithConstraints(second))
	if err != nil {
		t.Fatal(err)
	}

	found, ok := findByName(got, "Vega")
	if !ok {
		t.Fatal("Vega is not listed")
	}

	if v := best(t, found); v.Start.Before(second.Start.Add(unit.Seconds(-1))) || v.End.After(first.End.Add(unit.Seconds(1))) {
		t.Errorf("Vega's window is [%v, %v], want it inside both of the constraints'", v.Start, v.End)
	}
}

// TestVisibleDuringHoldsToASkylineWhenAsked: the search's own floor is a level
// horizon. One the site was given counts when a Horizon asks for it.
func TestVisibleDuringHoldsToASkylineWhenAsked(t *testing.T) {
	t.Parallel()

	w := hours(epoch.Date(2026, time.August, 1, 15, 0, 0, 0, time.UTC), 24)

	for name, opt := range map[string]plan.SiteOption{
		"a horizon": plan.WithHorizon(angle.Deg(80)),
		"a profile": plan.WithHorizonProfile(func(angle.Angle) angle.Angle { return angle.Deg(80) }),
	} {
		base := quintaCalixtoSite(t)

		site, err := plan.NewSite("Well", base.Location().Lat(), base.Location().Lon(), base.Height(), opt)
		if err != nil {
			t.Fatal(err)
		}

		for _, c := range []struct {
			opts []plan.VisibleOption
			want bool
		}{{nil, true}, {[]plan.VisibleOption{plan.WithConstraints(plan.Horizon{})}, false}} {
			got, err := plan.VisibleDuring(t.Context(), site, w, stars(vega), nil, 4, c.opts...)
			if err != nil {
				t.Fatal(err)
			}

			if _, ok := findByName(got, "Vega"); ok != c.want {
				t.Errorf("under %s at 80°, with %d options, Vega is listed: %v, want %v", name, len(c.opts), ok, c.want)
			}
		}
	}
}

// TestVisibleDuringGivesATransitOfItsOwnPass: from Tromsø in January the Moon
// crosses the meridian below the horizon a day before it rises. That crossing
// is not the pass's, which ends with the search before it has one.
func TestVisibleDuringGivesATransitOfItsOwnPass(t *testing.T) {
	t.Parallel()

	site, err := plan.NewSite("Tromsø", angle.LatDeg(69.65), angle.LonDeg(18.96), 0)
	if err != nil {
		t.Fatal(err)
	}

	w := hours(epoch.Date(2026, time.January, 17, 12, 0, 0, 0, time.UTC), 72)

	got, err := plan.VisibleDuring(t.Context(), site, w, nil, nil, -2)
	if err != nil {
		t.Fatal(err)
	}

	moon, ok := findByName(got, "Moon")
	if !ok || len(moon.Windows) != 1 {
		t.Fatalf("the Moon is listed: %v, with %d windows; want one", ok, len(moon.Windows))
	}

	if v := moon.Windows[0]; v.RiseTime.IsZero() || !v.TransitTime.IsZero() || !v.SetTime.IsZero() {
		t.Errorf("rise %v, transit %v, set %v; want a rise alone", v.RiseTime, v.TransitTime, v.SetTime)
	}
}

// TestObservableWindowsAsksInOrder: an instant one constraint rejects is not put
// to the next, so an error shows only where a constraint is reached.
func TestObservableWindowsAsksInOrder(t *testing.T) {
	t.Parallel()

	site := siteAtLat(t, 40)
	noon := hours(epoch.Date(2026, time.June, 1, 10, 0, 0, 0, time.UTC), 2)
	star := plan.NewStar("Star", angle.Deg(60), angle.Deg(30))
	dark, broken := plan.Sun{Threshold: angle.Deg(-18)}, unanswerable{}

	if got, err := plan.ObservableWindows(star, site, noon, unit.Minutes(10), dark, broken); err != nil || len(got) != 0 {
		t.Errorf("after a Sun ceiling at noon: %d windows and %v, want none", len(got), err)
	}

	if _, err := plan.ObservableWindows(star, site, noon, unit.Minutes(10), broken, dark); !errors.Is(err, errUnanswerable) {
		t.Errorf("before a Sun ceiling: %v, want errUnanswerable", err)
	}
}

// unanswerable is a constraint that gives an error whenever it is asked.
type unanswerable struct{}

var errUnanswerable = errors.New("visible_during_test: no answer")

func (unanswerable) Check(plan.Observable, *plan.Site, epoch.Time) (plan.Result, error) {
	return plan.Result{}, errUnanswerable
}

// optional and unset are constraints of a caller's own around one of the
// package's, with two ways to say that there is no limit. Neither may be judged
// by what it embeds.
type (
	optional struct{ *plan.Altitude }
	unset    struct{ plan.Altitude }
)

func (c optional) Check(obj plan.Observable, site *plan.Site, t epoch.Time) (plan.Result, error) {
	if c.Altitude == nil {
		return plan.Result{Pass: true}, nil
	}

	return c.Altitude.Check(obj, site, t) //nolint:wrapcheck // a test's constraint
}

func (c optional) CheckCtx(obj plan.Observable, site *plan.Site, t epoch.Time, _ *coord.Context) (plan.Result, error) {
	return c.Check(obj, site, t)
}

func (c unset) Check(obj plan.Observable, site *plan.Site, t epoch.Time) (plan.Result, error) {
	if math.IsNaN(c.Threshold.Degrees()) {
		return plan.Result{Pass: true}, nil
	}

	return c.Altitude.Check(obj, site, t) //nolint:wrapcheck // a test's constraint
}

func (c unset) CheckCtx(obj plan.Observable, site *plan.Site, t epoch.Time, _ *coord.Context) (plan.Result, error) {
	return c.Check(obj, site, t)
}

// TestACallersConstraintAnswersForItself: a type that embeds one of the
// package's constraints has its own idea of what is wrong with it.
func TestACallersConstraintAnswersForItself(t *testing.T) {
	t.Parallel()

	site := quintaCalixtoSite(t)
	w := hours(testNight, 12)
	star := plan.NewStar("Sirius", sirius.Coord.RA(), sirius.Coord.Dec())

	for _, c := range []plan.Constraint{optional{}, unset{plan.Altitude{Threshold: angle.Deg(math.NaN())}}} {
		if got, err := plan.ObservableWindows(star, site, w, unit.Minutes(10), c); err != nil || len(got) != 1 {
			t.Errorf("ObservableWindows with %T: %v and %v, want the whole window", c, got, err)
		}

		got, err := plan.VisibleDuring(t.Context(), site, w, stars(sirius), nil, 2, plan.WithConstraints(c))
		if _, ok := findByName(got, "Sirius"); err != nil || !ok {
			t.Errorf("VisibleDuring with %T: Sirius listed %v, and %v", c, ok, err)
		}
	}
}

// TestVisibleDuringConstraintsSetTheHorizon: the site's own horizon is the
// floor until WithMinAltitude moves it, and an Altitude or a Horizon among the
// constraints is the floor instead of either. Any other constraint leaves it.
func TestVisibleDuringConstraintsSetTheHorizon(t *testing.T) {
	t.Parallel()

	base := quintaCalixtoSite(t)

	site, err := plan.NewSite("Ridge", base.Location().Lat(), base.Location().Lon(), base.Height(),
		plan.WithHorizonHeight(base.Height()),
		plan.WithHorizonProfile(func(angle.Angle) angle.Angle { return angle.Deg(15) }))
	if err != nil {
		t.Fatalf("NewSite: %v", err)
	}

	w := hours(epoch.Date(2026, time.August, 1, 15, 0, 0, 0, time.UTC), 24)

	band, err := plan.AltitudeBand(angle.Deg(5), angle.Deg(20))
	if err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		name  string
		opts  []plan.VisibleOption
		floor float64
		n     int
	}{
		{"the site's horizon", nil, -site.HorizonDip().Degrees(), 1},
		{"WithMinAltitude", []plan.VisibleOption{plan.WithMinAltitude(angle.Deg(10))}, 10, 1},
		{"an Altitude", []plan.VisibleOption{plan.WithMinAltitude(angle.Deg(10)), plan.WithConstraints(plan.Altitude{Threshold: angle.Deg(3)})}, 3, 1},
		{"a *Altitude", []plan.VisibleOption{plan.WithMinAltitude(angle.Deg(10)), plan.WithConstraints(&plan.Altitude{Threshold: angle.Deg(3)})}, 3, 1},
		{"an AltitudeBand, crossed twice", []plan.VisibleOption{plan.WithConstraints(band)}, 5, 2},
		{"a Horizon", []plan.VisibleOption{plan.WithMinAltitude(angle.Deg(20)), plan.WithConstraints(plan.Horizon{Margin: angle.Deg(1)})}, 16, 1},
		{"another constraint", []plan.VisibleOption{
			plan.WithMinAltitude(angle.Deg(10)), plan.WithConstraints(plan.TimeWindow(w)),
		}, 10, 1},
	} {
		got, err := plan.VisibleDuring(t.Context(), site, w, stars(vega), nil, 4, c.opts...)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}

		found, ok := findByName(got, "Vega")
		if !ok || len(found.Windows) != c.n {
			t.Errorf("%s: Vega has %d windows, want %d", c.name, len(found.Windows), c.n)

			continue
		}

		if alt := altitudeAt(t, site, vega, found.Windows[0].Start); math.Abs(alt-c.floor) > 0.01 {
			t.Errorf("%s: the window opens at %.3f°, want %.3f°", c.name, alt, c.floor)
		}
	}
}

// altitudeAt is the observed altitude of tgt from site at an instant, degrees.
func altitudeAt(t *testing.T, site *plan.Site, tgt resolve.Target, at epoch.Time) float64 {
	t.Helper()

	res, err := plan.Altitude{}.Check(plan.NewStar(tgt.Name, tgt.Coord.RA(), tgt.Coord.Dec()), site, at)
	if err != nil {
		t.Fatalf("Altitude: %v", err)
	}

	return res.Value
}

// countingBrightSource answers with targets, or fails on the dates fail says,
// and keeps the dates it was asked about.
type countingBrightSource struct {
	targets func(at epoch.Time) []resolve.Target
	fail    func(at epoch.Time) error
	// fixed says that the answer is the same for every date.
	fixed bool

	mu    sync.Mutex
	dates []epoch.Time
	limit float64
}

func (s *countingBrightSource) Capabilities() []resolve.Capability {
	if s.fixed {
		return []resolve.Capability{resolve.CapMagnitudeBrowse, resolve.CapFixedObjects}
	}

	return []resolve.Capability{resolve.CapMagnitudeBrowse}
}

func (s *countingBrightSource) SearchBright(_ context.Context, req resolve.BrightRequest) resolve.SeqIterator[resolve.Target] {
	s.mu.Lock()
	s.dates, s.limit = append(s.dates, req.At), req.MaxVMag
	s.mu.Unlock()

	return func(yield func(resolve.Target, error) bool) {
		if s.targets != nil {
			for _, tgt := range s.targets(req.At) {
				if !yield(tgt, nil) {
					return
				}
			}
		}

		if s.fail != nil {
			if err := s.fail(req.At); err != nil {
				yield(resolve.Target{}, err)
			}
		}
	}
}

func (s *countingBrightSource) asked() []epoch.Time {
	s.mu.Lock()
	defer s.mu.Unlock()

	return slices.Clone(s.dates)
}

// TestVisibleDuringAsksASourceOnceADay: a day or less is one question, about
// its middle. A longer window is one a day and one for its end, at a limit a
// magnitude fainter, and an object only a later day's answer names is found,
// once, however many days name it.
func TestVisibleDuringAsksASourceOnceADay(t *testing.T) {
	t.Parallel()

	site := quintaCalixtoSite(t)
	start := epoch.Date(2026, time.August, 1, 15, 0, 0, 0, time.UTC)

	short := &countingBrightSource{}
	if _, err := plan.VisibleDuring(t.Context(), site, hours(start, 24), []resolve.BrightObjectSearcher{short}, nil, 2); err != nil {
		t.Fatalf("VisibleDuring over a day: %v", err)
	}

	if got := short.asked(); len(got) != 1 || got[0] != start.Add(unit.Hours(12)) || short.limit != 2 {
		t.Errorf("a day was asked about at %v to magnitude %g, want its middle to 2", got, short.limit)
	}

	long := &countingBrightSource{targets: func(at epoch.Time) []resolve.Target {
		if at.Sub(start) < unit.Days(2) {
			return []resolve.Target{sirius}
		}

		return []resolve.Target{sirius, vega}
	}}

	got, err := plan.VisibleDuring(t.Context(), site, hours(start, 60), []resolve.BrightObjectSearcher{long}, nil, 2)
	if err != nil {
		t.Fatalf("VisibleDuring over 60 hours: %v", err)
	}

	want := []epoch.Time{start, start.Add(unit.Days(1)), start.Add(unit.Days(2)), start.Add(unit.Hours(60))}
	if asked := long.asked(); !slices.Equal(asked, want) || long.limit != 3 {
		t.Errorf("60 hours were asked about at %v to magnitude %g, want %v to 3", asked, long.limit, want)
	}

	// Candidates have to do for a search of any part of the day, and an hour more.
	kept := &countingBrightSource{}
	if _, err := plan.GatherVisibleCandidates(t.Context(), hours(start, 24), []resolve.BrightObjectSearcher{kept}, nil, 2); err != nil {
		t.Fatalf("GatherVisibleCandidates over a day: %v", err)
	}

	early := start.Add(unit.Hours(-1))

	want = []epoch.Time{early, early.Add(unit.Days(1)), start.Add(unit.Hours(24)).Add(unit.Hours(1))}
	if asked := kept.asked(); !slices.Equal(asked, want) || kept.limit != 3 {
		t.Errorf("a day's candidates were asked about at %v to magnitude %g, want %v to 3", asked, kept.limit, want)
	}

	kept = &countingBrightSource{}
	if _, err := plan.GatherVisibleCandidates(t.Context(), hours(start, 6), []resolve.BrightObjectSearcher{kept}, nil, 2); err != nil {
		t.Fatalf("GatherVisibleCandidates over six hours: %v", err)
	}

	want = []epoch.Time{early, start.Add(unit.Hours(6)).Add(unit.Hours(1))}
	if asked := kept.asked(); !slices.Equal(asked, want) || kept.limit != 3 {
		t.Errorf("six hours' candidates were asked about at %v to magnitude %g, want %v to 3", asked, kept.limit, want)
	}

	for _, name := range []string{"Sirius", "Vega"} {
		n := 0

		for _, r := range got {
			if r.Target.Name == name {
				n++
			}
		}

		if n != 1 {
			t.Errorf("%s is listed %d times, want once", name, n)
		}
	}
}

// TestVisibleDuringAsksForFixedObjectsOnce: a source whose answer does not
// depend on the date is asked for one, and for nothing fainter than the caller's
// limit, whether or not its answer is whole. SIMBAD's list of a magnitude more
// than was asked for is one it cuts, and says so.
func TestVisibleDuringAsksForFixedObjectsOnce(t *testing.T) {
	t.Parallel()

	w := hours(epoch.Date(2026, time.August, 1, 15, 0, 0, 0, time.UTC), 24*30)
	always := func(epoch.Time) []resolve.Target { return []resolve.Target{sirius} }

	for _, broken := range []error{nil, errSourceUnreachable} {
		src := &countingBrightSource{fixed: true, targets: always, fail: func(epoch.Time) error { return broken }}

		vc, err := plan.GatherVisibleCandidates(t.Context(), w, []resolve.BrightObjectSearcher{src}, nil, 2)
		if !errors.Is(err, broken) || broken == nil && err != nil {
			t.Errorf("GatherVisibleCandidates: %v, want %v", err, broken)
		}

		if n := len(src.asked()); n != 1 || src.limit != 2 {
			t.Errorf("the source was asked %d times, last to magnitude %g; want once, to 2", n, src.limit)
		}

		got, _ := plan.VisibleDuring(t.Context(), quintaCalixtoSite(t), hours(w.Start, 48), nil, nil, 2, plan.WithCandidates(vc))
		if _, ok := findByName(got, "Sirius"); !ok {
			t.Error("Sirius is not listed")
		}
	}
}

// TestVisibleDuringTakesTheBrightestRecord: a source can give a nova as too
// faint on the first day and bright on the third. It is one object, and one that
// can be seen.
func TestVisibleDuringTakesTheBrightestRecord(t *testing.T) {
	t.Parallel()

	start := epoch.Date(2026, time.August, 1, 15, 0, 0, 0, time.UTC)

	unseen := math.Inf(1)

	for name, mags := range map[string][]float64{
		"brightens": {6.5, 6.5, 2}, "fades": {2, 6.5, 6.5}, "flares": {6.5, 2, 6.5},
		"appears and brightens": {unseen, 6.5, 2},
	} {
		src := &countingBrightSource{targets: func(at epoch.Time) []resolve.Target {
			day := int(math.Round(at.Sub(start).Days()))
			nova := vega
			nova.VMag = mags[min(day, len(mags)-1)]

			// The same star with no magnitude on it is not a brighter one.
			bare := nova
			bare.VMag, bare.HasVMag = 0, false

			if nova.VMag == unseen {
				return []resolve.Target{sirius}
			}

			return []resolve.Target{sirius, nova, bare}[:2+day%2]
		}}

		got, err := plan.VisibleDuring(t.Context(), quintaCalixtoSite(t), hours(start, 72), []resolve.BrightObjectSearcher{src}, nil, 6)
		if err != nil {
			t.Fatal(err)
		}

		vo, ok := findByName(got, vega.Name)
		if !ok {
			t.Errorf("%s: it is not listed", name)

			continue
		}

		if vo.Target.VMag != 2 {
			t.Errorf("%s: it is listed at magnitude %g, want 2", name, vo.Target.VMag)
		}

		if _, ok := findByName(got, sirius.Name); !ok {
			t.Errorf("%s: Sirius, which the source gives every day, is not listed", name)
		}
	}
}

// TestVisibleDuringStopsAskingOnceItIsStopped: a source need not look at the
// context. One that does not is asked about the day it was on, and no other.
func TestVisibleDuringStopsAskingOnceItIsStopped(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	src := &countingBrightSource{targets: func(epoch.Time) []resolve.Target {
		cancel()

		return []resolve.Target{vega}
	}}

	w := hours(epoch.Date(2026, time.August, 1, 15, 0, 0, 0, time.UTC), 24*30)

	got, err := plan.VisibleDuring(ctx, quintaCalixtoSite(t), w, []resolve.BrightObjectSearcher{src}, nil, 2)
	if !errors.Is(err, context.Canceled) || got != nil {
		t.Errorf("%d objects and %v, want none and context.Canceled", len(got), err)
	}

	if n := len(src.asked()); n != 1 {
		t.Errorf("the source was asked %d times, want once", n)
	}
}

// TestVisibleDuringTellsNamelessObjectsApart: a source need not name what it
// lists. A second object without an ID or a name, given on a later day, is
// another object and not the first again.
func TestVisibleDuringTellsNamelessObjectsApart(t *testing.T) {
	t.Parallel()

	start := epoch.Date(2026, time.August, 1, 15, 0, 0, 0, time.UTC)
	named := func(ra float64) resolve.Target {
		s := starAt("Nova", ra, -20, 1)
		s.ID = ""

		return s
	}
	nameless := func(ra float64) resolve.Target {
		s := named(ra)
		s.Name = ""

		return s
	}

	src := &countingBrightSource{targets: func(at epoch.Time) []resolve.Target {
		if at == start {
			return []resolve.Target{nameless(200), named(20)}
		}

		// Two of one name are two as well, and the one given again is not.
		return []resolve.Target{nameless(200), nameless(300), named(20), named(20), named(120)}
	}}

	got, err := plan.VisibleDuring(t.Context(), quintaCalixtoSite(t), hours(start, 72), []resolve.BrightObjectSearcher{src}, nil, 2)
	if err != nil {
		t.Fatal(err)
	}

	var ras []float64

	for _, vo := range got {
		if vo.Target.Kind == resolve.KindStar {
			ras = append(ras, math.Round(vo.Target.Coord.RA().Degrees()))
		}
	}

	slices.Sort(ras)

	if !slices.Equal(ras, []float64{20, 120, 200, 300}) {
		t.Errorf("stars are listed at RA %v, want one at each of 20, 120, 200 and 300", ras)
	}
}

// TestVisibleDuringStopsAskingASourceThatIsDown: a source with nothing but an
// error is not asked about the days left, and one that answers is, its one
// complaint being reported once and not every day.
func TestVisibleDuringStopsAskingASourceThatIsDown(t *testing.T) {
	t.Parallel()

	w := hours(epoch.Date(2026, time.August, 1, 15, 0, 0, 0, time.UTC), 96)
	broken := func(epoch.Time) error { return errSourceUnreachable }
	down := &countingBrightSource{fail: broken}
	ragged := &countingBrightSource{fail: broken, targets: func(epoch.Time) []resolve.Target { return []resolve.Target{sirius} }}

	vc, err := plan.GatherVisibleCandidates(t.Context(), w, []resolve.BrightObjectSearcher{down, ragged}, nil, 2)
	if !errors.Is(err, plan.ErrIncomplete) || !errors.Is(err, errSourceUnreachable) {
		t.Fatalf("GatherVisibleCandidates: %v, want ErrIncomplete and the source's error", err)
	}

	if a, b := len(down.asked()), len(ragged.asked()); a != 1 || b != 6 {
		t.Errorf("the source that is down was asked %d times and the other %d, want 1 and 6", a, b)
	}

	if joined := errorCount(err, errSourceUnreachable); joined != 2 {
		t.Errorf("the error names %d failures, want one for each source:\n%v", joined, err)
	}

	// A search among them has the same holes, and says so.
	got, err := plan.VisibleDuring(t.Context(), quintaCalixtoSite(t), w, nil, nil, 2, plan.WithCandidates(vc))
	if !errors.Is(err, plan.ErrIncomplete) || !errors.Is(err, errSourceUnreachable) {
		t.Errorf("VisibleDuring among them: %v, want ErrIncomplete and the source's error", err)
	}

	if _, ok := findByName(got, "Sirius"); !ok {
		t.Error("Sirius, which the second source did give, is not listed")
	}
}

// errorCount is how many times target is at the bottom of err's tree.
func errorCount(err, target error) int {
	switch e := err.(type) { //nolint:errorlint // walks the tree itself
	case interface{ Unwrap() []error }:
		n := 0
		for _, child := range e.Unwrap() {
			n += errorCount(child, target)
		}

		return n
	case interface{ Unwrap() error }:
		return errorCount(e.Unwrap(), target)
	}

	if err == target { //nolint:errorlint,err113 // the bottom of the tree itself
		return 1
	}

	return 0
}

// TestVisibleDuringFindsAMoonThatWaxesIntoIt: the Moon is new in the middle of
// this window, too faint for the limit there and at no other point asked about
// once, and bright at both ends. Judged on every day, it is found.
func TestVisibleDuringFindsAMoonThatWaxesIntoIt(t *testing.T) {
	t.Parallel()

	const limit = -9.0

	newMoon := epoch.Date(2026, time.August, 12, 17, 37, 0, 0, time.UTC)

	m, err := plan.NewMoon(nil).ApparentMagnitude(newMoon)
	if err != nil {
		t.Fatal(err)
	}

	if m < limit {
		t.Fatalf("precondition: the new Moon is at %.1f, brighter than the limit %.1f", m, limit)
	}

	w := plan.Window{Start: newMoon.Add(unit.Days(-8)), End: newMoon.Add(unit.Days(8))}

	got, err := plan.VisibleDuring(t.Context(), quintaCalixtoSite(t), w, nil, nil, limit)
	if err != nil {
		t.Fatalf("VisibleDuring: %v", err)
	}

	moon, ok := findByName(got, "Moon")
	if !ok {
		t.Fatal("the Moon is not listed, and is bright at both ends of the window")
	}

	for _, v := range moon.Windows {
		if v.ApparentMag >= limit {
			t.Errorf("the window at %v has the Moon at %.1f, fainter than the limit", v.PeakTime, v.ApparentMag)
		}

		if v.SkyNote != "" {
			t.Errorf("the Moon has a note about itself: %q", v.SkyNote)
		}
	}
}

// TestVisibleDuringFindsACometThatIsFaintInTheMiddle: a comet a source names
// only for the dates it is bright on, as SBDB does, near perihelion at the end
// of an 80-day window and two magnitudes too faint in its middle.
func TestVisibleDuringFindsACometThatIsFaintInTheMiddle(t *testing.T) {
	t.Parallel()

	const limit = 7.0

	perihelion := epoch.FromJDParts(2460581.240845175775, 0, epoch.TDB)
	tgt := resolve.Target{
		Name: "C/2023 A3 (Tsuchinshan-ATLAS)", ID: "1004083", SPKID: "1004083",
		Kind: resolve.KindComet, HasElements: true,
		Epoch:              epoch.FromJDParts(2460448.5, 0, epoch.TDB),
		Eccentricity:       1.000095368540586,
		SemiMajorAxis:      unit.AU(-4104.394095058612),
		MeanAnomaly:        angle.Deg(-0.0004975480989684438),
		PerihelionDistance: unit.AU(0.3914300748355564),
		PerihelionTime:     perihelion,
		Inclination:        angle.Deg(139.112109080566),
		AscendingNode:      angle.Deg(21.55947897244586),
		ArgPeriapsis:       angle.Deg(308.4917649633916),
		M1:                 8.9, K1: 5.5, HasM1: true,
	}

	obj, err := plan.FromCatalog(tgt, nil)
	if err != nil {
		t.Fatal(err)
	}

	comet, ok := obj.(plan.MagnitudeComputer)
	if !ok {
		t.Fatal("precondition: the comet has no magnitude")
	}

	bright := func(at epoch.Time) bool {
		m, err := comet.ApparentMagnitude(at)

		return err == nil && m < limit+1
	}

	w := plan.Window{Start: perihelion.Add(unit.Days(-75)), End: perihelion.Add(unit.Days(5))}
	if bright(w.Start.Add(w.Duration() / 2)) {
		t.Fatal("precondition: the comet is bright in the middle of the window")
	}

	src := &countingBrightSource{targets: func(at epoch.Time) []resolve.Target {
		if bright(at) {
			return []resolve.Target{tgt}
		}

		return nil
	}}

	vc, err := plan.GatherVisibleCandidates(t.Context(), w, []resolve.BrightObjectSearcher{src}, nil, limit)
	if err != nil {
		t.Fatal(err)
	}

	week := plan.Window{Start: perihelion.Add(unit.Days(-3)), End: perihelion.Add(unit.Days(4))}

	got, err := plan.VisibleDuring(t.Context(), siteAtLat(t, -20), week, nil, nil, limit, plan.WithCandidates(vc))
	if err != nil {
		t.Fatal(err)
	}

	found, ok := findByName(got, tgt.Name)
	if !ok {
		t.Fatal("the comet is not listed")
	}

	if v := best(t, found); v.ApparentMag >= limit {
		t.Errorf("the comet is at magnitude %.2f, fainter than the limit", v.ApparentMag)
	}
}

// TestGatherVisibleCandidatesHoldsForEveryPartOfADay: the Moon fades and
// brightens by more than a magnitude in a day near new, and by enough at any
// other time to cross a limit. A search inside the day finds it wherever it
// would on its own, given the candidates of the whole day.
func TestGatherVisibleCandidatesHoldsForEveryPartOfADay(t *testing.T) {
	t.Parallel()

	quito, err := plan.NewSite("Quito", angle.LatDeg(-0.18), angle.LonDeg(-78.47), unit.Meters(2850))
	if err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		month time.Month
		day   int
		limit float64
		from  float64
	}{
		{time.February, 17, -5, 21},
		{time.January, 16, -6, 0},
		{time.March, 20, -7, 21},
	} {
		day := hours(epoch.Date(2026, c.month, c.day, 17, 0, 0, 0, time.UTC), 24)
		part := hours(day.Start.Add(unit.Hours(c.from)), 3)

		alone, err := plan.VisibleDuring(t.Context(), quito, part, nil, nil, c.limit)
		if err != nil {
			t.Fatal(err)
		}

		if _, ok := findByName(alone, "Moon"); !ok {
			t.Fatalf("%v: precondition: a search of its own does not find the Moon", part.Start)
		}

		vc, err := plan.GatherVisibleCandidates(t.Context(), day, nil, nil, c.limit)
		if err != nil {
			t.Fatal(err)
		}

		among, err := plan.VisibleDuring(t.Context(), quito, part, nil, nil, c.limit, plan.WithCandidates(vc))
		if err != nil {
			t.Fatal(err)
		}

		if !reflect.DeepEqual(among, alone) {
			t.Errorf("%v: %d objects among the day's candidates and %d alone, or they differ", part.Start, len(among), len(alone))
		}

		// Nor does a search of the whole day miss what one of a part finds.
		all, err := plan.VisibleDuring(t.Context(), quito, day, nil, nil, c.limit)
		if err != nil {
			t.Fatal(err)
		}

		if _, ok := findByName(all, "Moon"); !ok {
			t.Errorf("%v: a search of the whole day does not find the Moon", day.Start)
		}
	}
}

// endingPlanets is a provider whose data end at last.
type endingPlanets struct {
	ephemeris.Provider

	last epoch.Time
}

var errNoData = errors.New("no data after the end")

func (p endingPlanets) Locate(id ephemeris.ID, t epoch.Time) (ephemeris.State, error) {
	if t.After(p.last) {
		return ephemeris.State{}, errNoData
	}

	return p.Provider.Locate(id, t) //nolint:wrapcheck // the provider's own answer
}

// TestGatherVisibleCandidatesNeedsNoDataPastTheWindow: a provider with data for
// all of the caller's window has all that a search of it needs. The hour that is
// gathered beyond it is not to be reported as missing.
func TestGatherVisibleCandidatesNeedsNoDataPastTheWindow(t *testing.T) {
	t.Parallel()

	w := hours(testNight, 12)
	planets := endingPlanets{ephemeris.Default(), w.End.Add(unit.Seconds(1))}

	// Uranus and Neptune are fainter than this, so they are judged at every
	// instant there is.
	vc, err := plan.GatherVisibleCandidates(t.Context(), w, stars(sirius), planets, 1)
	if err != nil {
		t.Fatalf("GatherVisibleCandidates: %v", err)
	}

	alone, err := plan.VisibleDuring(t.Context(), quintaCalixtoSite(t), w, stars(sirius), planets, 1)
	if err != nil || len(alone) == 0 {
		t.Fatalf("precondition: a search of its own gives %d objects and %v", len(alone), err)
	}

	among, err := plan.VisibleDuring(t.Context(), quintaCalixtoSite(t), w, nil, planets, 1, plan.WithCandidates(vc))
	if err != nil || !reflect.DeepEqual(among, alone) {
		t.Errorf("%d objects among the candidates and %d alone, or they differ, and %v", len(among), len(alone), err)
	}
}

// countingPlanets counts what a search asks its planet provider.
type countingPlanets struct {
	ephemeris.Provider

	calls atomic.Int64
}

func (p *countingPlanets) Locate(id ephemeris.ID, t epoch.Time) (ephemeris.State, error) {
	p.calls.Add(1)

	st, err := p.Provider.Locate(id, t)
	if err != nil {
		return st, fmt.Errorf("countingPlanets: %w", err)
	}

	return st, nil
}

// TestVisibleDuringReusesCandidates: candidates gathered once answer for any
// site and any window inside theirs without asking a source again, with what a
// search of its own gives.
func TestVisibleDuringReusesCandidates(t *testing.T) {
	t.Parallel()

	start := epoch.Date(2026, time.August, 1, 15, 0, 0, 0, time.UTC)
	all := hours(start, 72)
	three := func(epoch.Time) []resolve.Target { return []resolve.Target{sirius, vega, polaris} }
	src := &countingBrightSource{targets: three}
	planets := &countingPlanets{Provider: ephemeris.Default()}

	vc, err := plan.GatherVisibleCandidates(t.Context(), all, []resolve.BrightObjectSearcher{src}, planets, 4)
	if err != nil {
		t.Fatalf("GatherVisibleCandidates: %v", err)
	}

	gathered := len(src.asked())
	used := planets.calls.Load()

	for _, site := range []*plan.Site{quintaCalixtoSite(t), siteAtLat(t, 45)} {
		for _, w := range []plan.Window{all, hours(start.Add(unit.Hours(30)), 10)} {
			got, err := plan.VisibleDuring(t.Context(), site, w, []resolve.BrightObjectSearcher{src}, nil, 3, plan.WithCandidates(vc))
			if err != nil {
				t.Fatalf("VisibleDuring among them: %v", err)
			}

			own := []resolve.BrightObjectSearcher{&countingBrightSource{targets: three}}

			want, err := plan.VisibleDuring(t.Context(), site, w, own, nil, 3)
			if err != nil {
				t.Fatalf("VisibleDuring: %v", err)
			}

			if len(want) == 0 || !reflect.DeepEqual(got, want) {
				t.Errorf("%s: %d objects among gathered candidates and %d without, or they differ", site.Name(), len(got), len(want))
			}
		}
	}

	if n := len(src.asked()); n != gathered {
		t.Errorf("the source was asked %d more times by searches given their candidates", n-gathered)
	}

	if n := planets.calls.Load(); n != used {
		t.Errorf("the candidates kept hold of the provider they were gathered with: %d more calls", n-used)
	}

	// The planets are placed by the provider the search is given, and not by
	// any other: with one that knows none of them, each is missing, and named.
	got, err := plan.VisibleDuring(t.Context(), quintaCalixtoSite(t), all, nil, noPlanets{ephemeris.Default()}, 3, plan.WithCandidates(vc))
	if !errors.Is(err, plan.ErrIncomplete) || errorCount(err, errNoPlanets) < 5 {
		t.Errorf("with a provider that places nothing: %v, want ErrIncomplete naming the Moon and the planets", err)
	}

	for _, vo := range got {
		if vo.Target.Catalog == "ephemeris" {
			t.Errorf("%s is listed, and the provider cannot place it", vo.Target.Name)
		}
	}
}

var errNoPlanets = errors.New("no planets here")

// noPlanets places nothing.
type noPlanets struct{ ephemeris.Provider }

func (noPlanets) Locate(ephemeris.ID, epoch.Time) (ephemeris.State, error) {
	return ephemeris.State{}, errNoPlanets
}

// TestCandidatesOfANightServeItFromAnyInstant: the edges of a night are found
// from the instant the caller gives, and differ by a fraction of a second from
// one to the next. What was gathered over the night found from one instant has to
// do for the night found from any other.
func TestCandidatesOfANightServeItFromAnyInstant(t *testing.T) {
	t.Parallel()

	for _, lat := range []float64{-22, 45} {
		t.Run(fmt.Sprintf("%g", lat), func(t *testing.T) {
			t.Parallel()

			site := siteAtLat(t, lat)
			noon := epoch.Date(2026, time.August, 1, 12, 0, 0, 0, time.UTC)

			dark, err := plan.NightOf(site, noon, nil, plan.AstronomicalTwilight)
			if err != nil {
				t.Fatal(err)
			}

			night := plan.Window{Start: dark.Dusk, End: dark.Dawn}

			vc, err := plan.GatherVisibleCandidates(t.Context(), night, stars(sirius, vega, polaris), nil, 3)
			if err != nil {
				t.Fatal(err)
			}

			moved := 0

			// Every instant whose night reaches past the first one would do, and
			// the first few are enough.
			for i := 0; i < 60 && moved < 4; i++ {
				at := noon.Add(unit.Minutes(23 * float64(i)))

				other, err := plan.NightOf(site, at, nil, plan.AstronomicalTwilight)
				if err != nil {
					t.Fatal(err)
				}

				if math.Abs(other.Dusk.Sub(night.Start).Hours()) > 1 {
					break // the next night
				}

				if !other.Dusk.Before(night.Start) && !other.Dawn.After(night.End) {
					continue
				}

				moved++

				got, err := plan.VisibleTonight(t.Context(), site, at, nil, nil, 3, plan.WithCandidates(vc))
				if err != nil {
					t.Errorf("from %v: %v", at, err)

					continue
				}

				want, err := plan.VisibleTonight(t.Context(), site, at, stars(sirius, vega, polaris), nil, 3)
				if err != nil {
					t.Fatal(err)
				}

				if len(want) == 0 || !reflect.DeepEqual(got, want) {
					t.Errorf("from %v: %d objects among the candidates and %d without, or they differ", at, len(got), len(want))
				}
			}

			if moved == 0 {
				t.Error("precondition: no other instant gives a night that reaches past the first one")
			}
		})
	}
}

// TestCandidatesGatheredWithMoonsServeASearchForThem, with every moon's kernel
// refused: they are gigabytes, and that they are missing is reported and is no
// reason to refuse the rest.
func TestCandidatesGatheredWithMoonsServeASearchForThem(t *testing.T) {
	t.Cleanup(remote.Capture(remote.NAIFSPK).Restore)
	remotetest.RefuseDownloads(t, remote.NAIFSPK)
	remote.SetDataDir(testutil.FileURL(t, t.TempDir()))

	w := hours(testNight, 12)

	moons, err := plan.GatherVisibleCandidates(t.Context(), w, stars(sirius), nil, 3, plan.WithPlanetaryMoons())
	if !errors.Is(err, plan.ErrIncomplete) {
		t.Fatalf("GatherVisibleCandidates with moons: %v, want the refused kernels", err)
	}

	got, err := plan.VisibleDuring(t.Context(), quintaCalixtoSite(t), w, nil, nil, 3, plan.WithPlanetaryMoons(), plan.WithCandidates(moons))
	if _, ok := findByName(got, sirius.Name); !ok || !errors.Is(err, plan.ErrIncomplete) {
		t.Errorf("Sirius listed: %v, %v; want it listed, and the kernels reported", ok, err)
	}
}

// TestVisibleDuringRefusesCandidatesThatDoNotCoverIt: a search that could find
// something the candidates were never asked for is refused, not answered short.
func TestVisibleDuringRefusesCandidatesThatDoNotCoverIt(t *testing.T) {
	t.Parallel()

	site := quintaCalixtoSite(t)
	w := hours(testNight, 12)

	vc, err := plan.GatherVisibleCandidates(t.Context(), w, stars(sirius), nil, 3)
	if err != nil {
		t.Fatalf("GatherVisibleCandidates: %v", err)
	}

	kernels, err := plan.GatherVisibleCandidates(t.Context(), w, stars(sirius), nil, 3, plan.WithSmallBodyKernels())
	if err != nil {
		t.Fatalf("GatherVisibleCandidates with kernels: %v", err)
	}

	hour, second := unit.Hours(1), unit.Seconds(1)

	for _, c := range []struct {
		name  string
		vc    plan.VisibleCandidates
		w     plan.Window
		limit float64
		opts  []plan.VisibleOption
		ok    bool
	}{
		{"the same window and limit", vc, w, 3, nil, true},
		{"a window inside, a brighter limit", vc, plan.Window{Start: w.Start.Add(second), End: w.End.Add(-second)}, 1, nil, true},
		{"an hour more", vc, plan.Window{Start: w.Start.Add(-hour), End: w.End.Add(hour)}, 3, nil, true},
		{"nothing gathered", plan.VisibleCandidates{}, w, 3, nil, false},
		{"a fainter limit", vc, w, 3.01, nil, false},
		{"a limit that is not a number", vc, w, math.NaN(), nil, false},
		{"an earlier start", vc, plan.Window{Start: w.Start.Add(-hour - second), End: w.End}, 3, nil, false},
		{"a later end", vc, plan.Window{Start: w.Start, End: w.End.Add(hour + second)}, 3, nil, false},
		{"moons nobody asked for", vc, w, 3, []plan.VisibleOption{plan.WithPlanetaryMoons()}, false},
		{"kernels nobody asked for", vc, w, 3, []plan.VisibleOption{plan.WithSmallBodyKernels()}, false},
		{"the kernels asked for", kernels, w, 3, []plan.VisibleOption{plan.WithSmallBodyKernels()}, true},
		{"no word on the kernels asked for", kernels, w, 3, nil, true},
	} {
		got, err := plan.VisibleDuring(t.Context(), site, c.w, nil, nil, c.limit, append(c.opts, plan.WithCandidates(c.vc))...)

		switch {
		case c.ok && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case !c.ok && (!errors.Is(err, plan.ErrCandidateEnvelope) || got != nil):
			t.Errorf("%s: %d objects and %v, want none and ErrCandidateEnvelope", c.name, len(got), err)
		}
	}

	// Both windows are in the error, to the second they differ by.
	late := plan.Window{Start: w.Start, End: w.End.Add(hour + second)}

	_, err = plan.VisibleDuring(t.Context(), site, late, nil, nil, 3, plan.WithCandidates(vc))
	for _, at := range []epoch.Time{late.Start, late.End, w.Start.Add(-hour), w.End.Add(hour)} {
		if s := at.Format(time.RFC3339); err == nil || !strings.Contains(err.Error(), s) {
			t.Errorf("the error is %v, want it to give %s", err, s)
		}
	}

	// To the second these are the same window, so the error says how far apart
	// they are.
	late.End = w.End.Add(hour + unit.Seconds(0.25))

	_, err = plan.VisibleDuring(t.Context(), site, late, nil, nil, 3, plan.WithCandidates(vc))
	if err == nil || !strings.Contains(err.Error(), ", 0.25 s beyond the ") {
		t.Errorf("the error is %v, want it to give the 0.25 s", err)
	}

	// The zero value's window is the zero one, which a caller did not ask for
	// and would not understand being told of.
	_, err = plan.VisibleDuring(t.Context(), site, w, nil, nil, 3, plan.WithCandidates(plan.VisibleCandidates{}))
	if err == nil || !strings.Contains(err.Error(), "none were gathered") {
		t.Errorf("with nothing gathered the error is %v, want it to say so", err)
	}
}

// TestVisibleDuringCandidatesAreNotShared: a caller who edits a result edits
// neither the candidates nor what the next search returns.
func TestVisibleDuringCandidatesAreNotShared(t *testing.T) {
	t.Parallel()

	site := quintaCalixtoSite(t)
	w := hours(testNight, 24)

	named := sirius
	named.Aliases = []string{"Dog Star"}

	vc, err := plan.GatherVisibleCandidates(t.Context(), w, stars(named), nil, 2)
	if err != nil {
		t.Fatalf("GatherVisibleCandidates: %v", err)
	}

	// The source may still hold the record, and change it.
	named.Aliases[0] = "edited by the source"

	for range 2 {
		got, err := plan.VisibleDuring(t.Context(), site, w, nil, nil, 2, plan.WithCandidates(vc))
		if err != nil {
			t.Fatalf("VisibleDuring: %v", err)
		}

		found, ok := findByName(got, "Sirius")
		if !ok || !slices.Contains(found.Target.Aliases, "Dog Star") {
			t.Fatalf("Sirius is listed: %v, with aliases %q; want Dog Star among them", ok, found.Target.Aliases)
		}

		for i := range found.Target.Aliases {
			found.Target.Aliases[i] = "edited"
		}

		found.Windows[0].ApparentMag = 99
	}
}

// endAfter is a constraint that ends ctx after n checks, and counts them.
type endAfter struct {
	end   context.CancelFunc
	n     int64
	count *atomic.Int64
}

func (c endAfter) Check(plan.Observable, *plan.Site, epoch.Time) (plan.Result, error) {
	if c.count.Add(1) == c.n {
		c.end()
	}

	return plan.Result{Pass: true}, nil
}

// TestVisibleDuringStopsWithItsContext: a context that ends mid-search ends
// it at the next sample of each object under way, and the caller gets the
// context's error and no results, not a list that is quietly short.
func TestVisibleDuringStopsWithItsContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var checks atomic.Int64

	targets := make([]resolve.Target, 200)
	for i := range targets {
		targets[i] = starAt(fmt.Sprintf("s%d", i), float64(i), -20, 1)
	}

	w := hours(testNight, 24*30)

	got, err := plan.VisibleDuring(ctx, quintaCalixtoSite(t), w, stars(targets...), nil, 2,
		plan.WithConstraints(endAfter{end: cancel, n: 50, count: &checks}))
	if !errors.Is(err, context.Canceled) || errors.Is(err, plan.ErrIncomplete) || got != nil {
		t.Errorf("%d objects and %v, want none and context.Canceled", len(got), err)
	}

	// 200 stars over 30 days are some 860,000 samples. What is under way when
	// it ends may finish refining one boundary each.
	if n := checks.Load(); n > 5000 {
		t.Errorf("%d checks were made of a search that ended at 50", n)
	}

	ended, cancel := context.WithCancel(t.Context())
	cancel()

	if vc, err := plan.GatherVisibleCandidates(ended, w, stars(sirius), nil, 2); !errors.Is(err, context.Canceled) ||
		!reflect.DeepEqual(vc, plan.VisibleCandidates{}) {
		t.Errorf("GatherVisibleCandidates returned %v on an ended context, want context.Canceled and nothing gathered", err)
	}
}

// TestVisibleDuringIsTheSameFromManyGoroutines: searches that share their
// candidates, their site and their constraints, all at once, each give what one
// alone gives. Under the race detector it is also the test that they share
// nothing they write to.
func TestVisibleDuringIsTheSameFromManyGoroutines(t *testing.T) {
	t.Parallel()

	site := quintaCalixtoSite(t)
	w := hours(epoch.Date(2026, time.August, 1, 15, 0, 0, 0, time.UTC), 24)

	vc, err := plan.GatherVisibleCandidates(t.Context(), w, stars(sirius, vega, polaris, starAt("Low", 180, -60, 1.5)), nil, 5)
	if err != nil {
		t.Fatalf("GatherVisibleCandidates: %v", err)
	}

	search := func() ([]plan.VisibleObject, error) {
		return plan.VisibleDuring(t.Context(), site, w, nil, nil, 5, plan.WithCandidates(vc), plan.WithConstraints(
			plan.Sun{Threshold: angle.Deg(-6)},
			plan.MoonSep{Threshold: angle.Deg(1)},
			&plan.MoonIllum{Threshold: 1},
		))
	}

	want, err := search()
	if err != nil || len(want) == 0 {
		t.Fatalf("VisibleDuring: %d objects, %v", len(want), err)
	}

	var wg sync.WaitGroup

	for range 8 {
		wg.Go(func() {
			got, err := search()
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("a concurrent search gave %d objects and %v, or they differ from the %d of one alone", len(got), err, len(want))
			}
		})
	}

	wg.Wait()
}

// passes answers for a caller's own constraint: everything will do. The other
// types are what such a constraint can be made around, whose sky a search works
// out once for all of its targets.
type (
	passes       struct{}
	sunValue     struct{ plan.Sun }
	sunPointer   struct{ *plan.Sun }
	sepValue     struct{ plan.MoonSep }
	sepPointer   struct{ *plan.MoonSep }
	illumValue   struct{ plan.MoonIllum }
	illumPointer struct{ *plan.MoonIllum }
)

func (passes) Check(plan.Observable, *plan.Site, epoch.Time) (plan.Result, error) {
	return plan.Result{Pass: true}, nil
}

func (passes) CheckCtx(plan.Observable, *plan.Site, epoch.Time, *coord.Context) (plan.Result, error) {
	return plan.Result{Pass: true}, nil
}

// objectStar is a star as Find takes one.
type objectStar struct{ *plan.Star }

func (s objectStar) ICRS(t epoch.Time) (coord.ICRS, error) {
	return s.Position(t) //nolint:wrapcheck // the star's own answer
}

// TestACallersConstraintIsNotTheOneInsideIt: a type around a Sun, a MoonSep or a
// MoonIllum has a Check of its own. What is inside it rejects every instant, or
// is a nil pointer, and is not to be asked.
func TestACallersConstraintIsNotTheOneInsideIt(t *testing.T) {
	t.Parallel()

	site := quintaCalixtoSite(t)
	w := hours(testNight, 12)
	star := plan.NewStar("Sirius", sirius.Coord.RA(), sirius.Coord.Dec())

	for name, c := range map[string]plan.Constraint{
		"a Sun": struct {
			passes
			sunValue
		}{sunValue: sunValue{plan.Sun{Threshold: angle.Deg(-90)}}},
		"a nil *Sun": struct {
			passes
			sunPointer
		}{},
		"a MoonSep": struct {
			passes
			sepValue
		}{sepValue: sepValue{plan.MoonSep{Threshold: angle.Deg(181)}}},
		"a nil *MoonSep": struct {
			passes
			sepPointer
		}{},
		"a MoonIllum": struct {
			passes
			illumValue
		}{illumValue: illumValue{plan.MoonIllum{Threshold: -1}}},
		"a nil *MoonIllum": struct {
			passes
			illumPointer
		}{},
	} {
		// The one inside, where there is one, would let nothing through.
		windows := map[string]func() ([]plan.Window, error){
			"ObservableWindows": func() ([]plan.Window, error) {
				return plan.ObservableWindows(star, site, w, unit.Minutes(10), c)
			},
			"Find": func() ([]plan.Window, error) {
				return plan.Find(objectStar{star}, site, w, unit.Minutes(10), c)
			},
			"VisibleDuring": func() (ws []plan.Window, err error) {
				got, err := plan.VisibleDuring(t.Context(), site, w, stars(sirius), nil, 2, plan.WithConstraints(c))
				if err != nil {
					return nil, fmt.Errorf("VisibleDuring: %w", err)
				}

				if vo, ok := findByName(got, "Sirius"); ok {
					for _, vw := range vo.Windows {
						ws = append(ws, vw.Window)
					}
				}

				return ws, nil
			},
			"a schedule": func() (ws []plan.Window, err error) {
				planner, err := plan.NewPlanner(site, []plan.Constraint{c})
				if err != nil {
					return nil, fmt.Errorf("NewPlanner: %w", err)
				}

				got, err := plan.NewScheduler(planner, &plan.GreedyStrategy{}, nil).
					BuildSchedule(w, []*plan.Block{{ID: "B1", Target: star, Duration: unit.Minutes(30)}})
				if err != nil {
					return nil, fmt.Errorf("BuildSchedule: %w", err)
				}

				for range got.Blocks {
					ws = append(ws, w)
				}

				return ws, nil
			},
		}

		for call, find := range windows {
			var got []plan.Window

			err := noPanic(func() (err error) {
				got, err = find()

				return err
			})
			if err != nil || len(got) != 1 {
				t.Errorf("%s with a constraint around %s: %d windows and %v, want one", call, name, len(got), err)
			}
		}
	}
}
