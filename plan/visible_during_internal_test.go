package plan

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/catalog/resolve"
	"github.com/TuSKan/astrogo/coord"
	eph "github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/internal/remotetest"
	"github.com/TuSKan/astrogo/internal/testutil"
	"github.com/TuSKan/astrogo/remote"
	"github.com/TuSKan/astrogo/unit"
)

// TestScreens: a body is judged on every day of a window and at its end, with a
// margin. So is what a source is asked for, but over a day at most, when it is
// the middle and the limit itself.
func TestScreens(t *testing.T) {
	t.Parallel()

	start := runSkyStart()
	at := func(h float64) epoch.Time { return start.Add(unit.Hours(h)) }

	for _, c := range []struct {
		hours           float64
		bodies, sources screen
	}{
		{0, screen{[]epoch.Time{start}, 7}, screen{[]epoch.Time{start}, 6}},
		{10, screen{[]epoch.Time{start, at(10)}, 7}, screen{[]epoch.Time{at(5)}, 6}},
		{24, screen{[]epoch.Time{start, at(24)}, 7}, screen{[]epoch.Time{at(12)}, 6}},
		{24.5, screen{[]epoch.Time{start, at(24), at(24.5)}, 7}, screen{[]epoch.Time{start, at(24), at(24.5)}, 7}},
		{48, screen{[]epoch.Time{start, at(24), at(48)}, 7}, screen{[]epoch.Time{start, at(24), at(48)}, 7}},
	} {
		w := Window{Start: start, End: at(c.hours)}

		for _, s := range []struct {
			name      string
			got, want screen
		}{{"bodies", screenOf(w, 6), c.bodies}, {"sources", screenSources(w, 6), c.sources}} {
			if !slices.Equal(s.got.at, s.want.at) || s.got.limit != s.want.limit {
				t.Errorf("%g hours, %s: %v, want %v", c.hours, s.name, s.got, s.want)
			}
		}
	}
}

// byInstant is a body with a magnitude, or an error, for each instant.
type byInstant map[epoch.Time]any

func (b byInstant) ApparentMagnitude(t epoch.Time) (float64, error) {
	switch v := b[t].(type) {
	case float64:
		return v, nil
	case error:
		return 0, v
	}

	return math.Inf(1), nil
}

func (b byInstant) ApparentMagnitudeCtx(t epoch.Time, _ *coord.Context) (float64, error) {
	return b.ApparentMagnitude(t)
}

// TestScreenPasses: one bright instant is enough, whatever else failed, and a
// body that was never seen bright but could not always be seen is not known to
// be faint.
func TestScreenPasses(t *testing.T) {
	t.Parallel()

	a, b, c := runSkyStart(), runSkyStart().Add(unit.Hours(1)), runSkyStart().Add(unit.Hours(2))
	at := []epoch.Time{a, b, c}

	for _, tc := range []struct {
		name   string
		body   byInstant
		bright bool
		fails  error
	}{
		{"bright on the last day", byInstant{a: 9.0, b: 7.0, c: 5.0}, true, nil},
		{"at the limit is not brighter", byInstant{a: 6.0, b: 6.0, c: 6.0}, false, nil},
		{"bright after a failure", byInstant{a: errPositionUnavailable, b: 5.0}, true, nil},
		{"faint but for a failure", byInstant{a: 9.0, b: errPositionUnavailable, c: 9.0}, false, errPositionUnavailable},
		{"not a number", byInstant{a: math.NaN()}, false, coord.ErrNotFinite},
	} {
		bright, err := screen{at: at, limit: 6}.passes(tc.body)
		if bright != tc.bright || !errors.Is(err, tc.fails) {
			t.Errorf("%s: %v and %v, want %v and %v", tc.name, bright, err, tc.bright, tc.fails)
		}
	}
}

// TestPlaceInPass gives each window the events of the pass its peak is in, and
// none that belong to another.
func TestPlaceInPass(t *testing.T) {
	t.Parallel()

	start := runSkyStart()
	at := func(h float64) epoch.Time { return start.Add(unit.Hours(h)) }
	ev := func(k EventKind, h float64) Event { return Event{Kind: k, Time: at(h)} }

	// Up from 2 to 12, and again a day later.
	twoPasses := []Event{
		ev(EventRise, 2), ev(EventTransit, 7), ev(EventSet, 12),
		ev(EventRise, 26), ev(EventTransit, 31), ev(EventSet, 36),
	}

	for _, c := range []struct {
		name             string
		events           []Event
		start, peak, end float64
		want             [3]float64 // rise, transit, set; −1 for none
	}{
		{"the first pass", twoPasses, 2, 7, 12, [3]float64{2, 7, 12}},
		{"the second", twoPasses, 26, 31, 36, [3]float64{26, 31, 36}},
		{"part of a pass", twoPasses, 9, 9, 10, [3]float64{2, 7, 12}},
		{"up at the start", []Event{ev(EventTransit, 1), ev(EventSet, 5), ev(EventRise, 20)}, 0, 1, 5, [3]float64{-1, 1, 5}},
		{"still up at the end", []Event{ev(EventSet, 5), ev(EventRise, 20), ev(EventTransit, 26)}, 20, 26, 28, [3]float64{20, 26, -1}},
		{"already past its transit", []Event{ev(EventSet, 5), ev(EventRise, 20)}, 0, 0, 5, [3]float64{-1, -1, 5}},
		{"never sets", []Event{ev(EventTransit, 3), ev(EventTransit, 27), ev(EventTransit, 51)}, 0, 27.001, 60, [3]float64{-1, 27, -1}},
		// The Moon at a high latitude: it crosses the meridian below the horizon
		// a day before it rises, and is up when the search ends, before it does
		// so again.
		{"a transit before the rise", []Event{ev(EventTransit, 23), ev(EventRise, 46)}, 46, 48, 48, [3]float64{46, -1, -1}},
		{"a transit before the rise and one after", []Event{ev(EventTransit, 23), ev(EventRise, 46), ev(EventTransit, 70)}, 46, 46, 47, [3]float64{46, 70, -1}},
		{"sets at its peak", []Event{ev(EventRise, 1), ev(EventSet, 4)}, 1, 4, 4, [3]float64{1, -1, 4}},
		{"no events", nil, 0, 3, 6, [3]float64{-1, -1, -1}},
	} {
		w := VisibleWindow{Start: at(c.start), End: at(c.end), PeakTime: at(c.peak)}

		// The order they come in is the solver's business.
		events := slices.Clone(c.events)

		for range 2 {
			w.RiseTime, w.TransitTime, w.SetTime = epoch.Time{}, epoch.Time{}, epoch.Time{}
			w.placeInPass(events)

			for i, got := range []epoch.Time{w.RiseTime, w.TransitTime, w.SetTime} {
				want := epoch.Time{}
				if c.want[i] >= 0 {
					want = at(c.want[i])
				}

				if got != want {
					t.Errorf("%s: event %d is %v, want %v", c.name, i, got, want)
				}
			}

			slices.Reverse(events)
		}
	}
}

// TestSkipsSummary: one line however many were skipped, the commonest reason
// first, each by the error at the bottom of its chain.
func TestSkipsSummary(t *testing.T) {
	t.Parallel()

	var s skips

	if n, reasons := s.summary(); n != 0 || reasons != "" {
		t.Errorf("nothing skipped: %d and %q", n, reasons)
	}

	s.add("small body", "433 Eros", fmt.Errorf("kernel: %w", errConstraintUnavailable))

	for i := range 3 {
		// Two errors wrapped at once: the first is the sentinel.
		s.add("candidate", fmt.Sprintf("s%d", i), fmt.Errorf("position: %w: %w", errPositionUnavailable, errConstraintUnavailable))
	}

	n, reasons := s.summary()
	if want := "3 candidate: " + errPositionUnavailable.Error() + "; 1 small body: " + errConstraintUnavailable.Error(); n != 4 || reasons != want {
		t.Errorf("summary is %d, %q; want 4, %q", n, reasons, want)
	}

	for i := range 9 {
		s.add(fmt.Sprintf("stage %d", i), "x", errPositionUnavailable)
	}

	n, reasons = s.summary()
	if parts := strings.Split(reasons, "; "); n != 13 || len(parts) != maxSkipReasons+1 || parts[maxSkipReasons] != "and 6 more reasons" {
		t.Errorf("summary is %d, %q; want 13 and %d reasons and the count of the rest", n, reasons, maxSkipReasons)
	}
}

// severalErrors is an error over others, any of which may be nil.
type severalErrors []error

func (e severalErrors) Error() string { return "several" }

func (e severalErrors) Unwrap() []error { return e }

// TestRootCauseStepsOverNil: an error type of the caller's may hold a nil child,
// as errors.Is allows, and the search that logs it is not to panic for it.
func TestRootCauseStepsOverNil(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		err  error
		want string
	}{
		{severalErrors{nil, errPositionUnavailable}, errPositionUnavailable.Error()},
		{severalErrors{nil, nil}, "several"},
		{severalErrors{}, "several"},
		{fmt.Errorf("a source: %w", severalErrors{nil, errPositionUnavailable}), errPositionUnavailable.Error()},
	} {
		if got := rootCause(c.err).Error(); got != c.want {
			t.Errorf("the root cause of %#v is %q, want %q", c.err, got, c.want)
		}
	}
}

// probe is a constraint that passes while its function does, and keeps the
// instants it was asked about.
type probe struct {
	holds func(epoch.Time) Result
	asked *[]epoch.Time
}

func (p probe) Check(_ Observable, _ *Site, t epoch.Time) (Result, error) {
	if p.asked != nil {
		*p.asked = append(*p.asked, t)
	}

	return p.holds(t), nil
}

// deepSky is a sky of one depth that keeps the instants it was asked about,
// and does not know its own depth between two of them.
type deepSky struct {
	depth        func(epoch.Time) float64
	asked        *[]epoch.Time
	blind, sight epoch.Time
}

func (s deepSky) LimitingMagnitudeAt(t epoch.Time, _, _ angle.Angle) (float64, error) {
	*s.asked = append(*s.asked, t)

	if !t.Before(s.blind) && t.Before(s.sight) {
		return 0, ErrSkyDomainLimit
	}

	return s.depth(t), nil
}

// TestObservableWindowsAsksTheSkyLast: the sky's depth is asked only inside the
// windows every other constraint leaves, at the samples in them and at their
// edges, and the windows are the ones asking everything everywhere would find.
func TestObservableWindowsAsksTheSkyLast(t *testing.T) {
	t.Parallel()

	site := runSkySite(t)
	start := runSkyStart()
	end := start.Add(unit.Hours(24))
	step := unit.Minutes(10)
	obj := NewStar("never sets here", angle.Deg(150), angle.Deg(80), WithStarMagnitude(2))

	between := func(a, b float64) func(epoch.Time) bool {
		return func(t epoch.Time) bool {
			return !t.Before(start.Add(unit.Hours(a))) && t.Before(start.Add(unit.Hours(b)))
		}
	}

	hours := func(t epoch.Time) float64 { return t.Sub(start).Hours() }
	firstNight, secondNight := between(1.03, 6.51), between(20.02, 30)
	dark := func(t epoch.Time) float64 {
		if h := hours(t); h > 3.33 && h < 4.21 {
			return 0 // a searchlight
		}

		return 5
	}

	var asked []epoch.Time

	sky := LimitingMagnitudeConstraint{Boolean: true, Sky: deepSky{
		depth: dark, asked: &asked, blind: start.Add(unit.Hours(21)), sight: start.Add(unit.Hours(21.5)),
	}}
	gate := probe{holds: func(t epoch.Time) Result { return Result{Pass: firstNight(t) || secondNight(t)} }}

	ctxAt := mustMoving(t, start, site.Location(), site.Refraction())

	check := newConstraintCheck(obj, site, ctxAt, nil, []Constraint{&sky, gate})

	windows, err := check.windows(t.Context(), start, end, step)
	if err != nil {
		t.Fatal(err)
	}

	// What the search asked, and not what the checks below do.
	bySearch := slices.Clone(asked)

	want := [][2]float64{{1.03, 3.33}, {4.21, 6.51}, {20.02, 24}}
	if len(windows) != len(want) {
		t.Fatalf("%d windows, want %d: %v", len(windows), len(want), windows)
	}

	for i, w := range windows {
		if a, b := hours(w.Start), hours(w.End); math.Abs(a-want[i][0]) > 1e-3 || math.Abs(b-want[i][1]) > 1e-3 {
			t.Errorf("window %d is [%.4f, %.4f] h, want [%g, %g]", i, a, b, want[i][0], want[i][1])
		}

		if got, want := check.unverified(w.Window), i == 2; got != want {
			t.Errorf("window %d is unverified: %v, want %v; the sky was blind for half an hour of the last", i, got, want)
		}

		for _, at := range []epoch.Time{w.first, w.last} {
			if ok, err := check.holds(at); err != nil || !ok || at.Before(w.Start) || at.After(w.End) {
				t.Errorf("window %d, [%v, %v]: nothing holds at %v, its first or last instant (%v)", i, w.Start, w.End, at, err)
			}
		}
	}

	for _, at := range bySearch {
		if !firstNight(at) && !secondNight(at) {
			t.Errorf("the sky was asked about %.9f h, when nothing else held", hours(at))
		}
	}

	// 33 and 24 samples in the two nights, their four edges, and twenty probes
	// for each side of the searchlight: none that closes on a night's edge.
	if n := len(bySearch); n < 90 || n > 105 {
		t.Errorf("the sky was asked %d times, want about 100", n)
	}

	// Not at an edge of a night, but beside it: whatever else finds the Sun
	// finds it on the same side of its limit.
	for _, edge := range []float64{1.03, 6.51, 20.02} {
		if slices.ContainsFunc(bySearch, func(at epoch.Time) bool { return math.Abs(hours(at)-edge)*3600 < 0.9 }) {
			t.Errorf("the sky was asked about within a second of %g h, where the night begins or ends", edge)
		}
	}
}

// TestAnAltitudeBandHoldsBothItsEdges: a band of the one altitude a target is
// at passes it.
func TestAnAltitudeBandHoldsBothItsEdges(t *testing.T) {
	t.Parallel()

	site := runSkySite(t)
	at := runSkyStart()
	star := NewStar("S", angle.Deg(150), angle.Deg(80))

	ctx, err := siteContext(at, site)
	if err != nil {
		t.Fatal(err)
	}

	aa, err := skyAltAzCtx(star, at, ctx)
	if err != nil {
		t.Fatal(err)
	}

	band, err := AltitudeBand(aa.Alt(), aa.Alt())
	if err != nil {
		t.Fatal(err)
	}

	if res, err := band.CheckCtx(star, site, at, ctx); err != nil || !res.Pass {
		t.Errorf("%+v and %v, want a pass", res, err)
	}
}

// TestCulminationsFindsATopJustBeforeTheEnd: over a whole number of steps the
// last one can fall short of the end by the rounding of the steps before it. The
// two samples are then equally high, and a top minutes before them has to be
// found all the same.
func TestCulminationsFindsATopJustBeforeTheEnd(t *testing.T) {
	t.Parallel()

	for _, hour := range []int{0, 3, 6, 9, 12, 15, 18, 21} {
		start := epoch.Date(2026, time.August, 1, hour, 0, 0, 0, time.UTC)

		for _, hours := range []float64{1, 6, 12} {
			end := start.Add(unit.Hours(hours))

			for before := 20.0; before < 600; before += 20 {
				top := end.Add(unit.Seconds(-before))

				// About as a star culminates 65° up.
				altAt := func(at epoch.Time) (float64, error) {
					turned := at.Sub(top).Hours() * 15 * math.Pi / 180

					return 65 - 44*turned*turned, nil
				}

				tops, err := culminations(neverEnds, altAt, start, end)
				if err != nil || len(tops) != 1 || math.Abs(tops[0].t.Sub(top).Seconds()) > 5 {
					t.Errorf("%g hours from %v, a top %g s before the end: %v and %v", hours, start, before, tops, err)
				}
			}
		}
	}
}

// TestAPeakIsWhereTheConstraintsHold: a star culminates behind a mast, with a
// building a few minutes before it, each too narrow for a sample to see. The mast
// is found, since the constraints are asked at the top. What is left before it
// ends at the mast and not inside the building, where nothing may be seen.
func TestAPeakIsWhereTheConstraintsHold(t *testing.T) {
	t.Parallel()

	site := runSkySite(t)
	star := NewStar("S", angle.Deg(150), angle.Deg(20), WithStarMagnitude(1))

	top, _, err := TransitEstimate(asObject(star), site, Window{Start: runSkyStart(), End: runSkyStart().Add(unit.Hours(12))})
	if err != nil {
		t.Fatal(err)
	}

	minutes := func(m float64) epoch.Time { return top.Add(unit.Minutes(m)) }

	mast := Window{Start: minutes(-1), End: minutes(1)}
	behind := func(w Window, t epoch.Time) bool { return t.After(w.Start) && t.Before(w.End) }

	for name, building := range map[string]Window{
		"a building before the mast": {Start: minutes(-11), End: minutes(-4)},
		"a building after the mast":  {Start: minutes(9), End: minutes(17)},
	} {
		skyline := probe{holds: func(t epoch.Time) Result { return Result{Pass: !behind(building, t) && !behind(mast, t)} }}

		// The samples are at -12, -2 and 8 minutes, and at 18.
		w := Window{Start: minutes(-122), End: minutes(98)}

		search, err := newVisibleSearch(site, w, eph.Default(), 6, newVisibleConfig(site, []VisibleOption{WithConstraints(skyline)}))
		if err != nil {
			t.Fatal(err)
		}

		got := search.run(t.Context(), []visibleCandidate{{obj: star}}, &skips{})
		if len(got) != 1 || len(got[0].vo.Windows) != 2 {
			t.Fatalf("%s: %d objects, want one in two windows", name, len(got))
		}

		before, after := got[0].vo.Windows[0], got[0].vo.Windows[1]
		if d := before.End.Sub(mast.Start).Seconds(); math.Abs(d) > 1 {
			t.Errorf("%s: the first window ends %.1f s after the mast begins", name, d)
		}

		if d := after.Start.Sub(mast.End).Seconds(); math.Abs(d) > 1 {
			t.Errorf("%s: the second window begins %.1f s after the mast ends", name, d)
		}

		for _, v := range got[0].vo.Windows {
			if behind(building, v.PeakTime) || behind(mast, v.PeakTime) {
				t.Errorf("%s: it peaks at %v, where it cannot be seen", name, v.PeakTime)
			}
		}
	}
}

// TestAHorizonBandHoldsBothItsEdges: so does one of the one clearance a target
// has over the terrain.
func TestAHorizonBandHoldsBothItsEdges(t *testing.T) {
	t.Parallel()

	site := runSkySite(t)
	at := runSkyStart()
	star := NewStar("S", angle.Deg(150), angle.Deg(80))

	ctx, err := siteContext(at, site)
	if err != nil {
		t.Fatal(err)
	}

	over, err := Horizon{}.CheckCtx(star, site, at, ctx)
	if err != nil || !over.Pass {
		t.Fatalf("precondition: %+v and %v, want a clearance", over, err)
	}

	for _, c := range []struct {
		lo, hi float64
		pass   bool
	}{
		// To a billionth of a degree: where a multiplication and a subtraction are
		// one instruction, as on ARM64, the clearance is not this value to the bit.
		{over.Value - 1e-9, over.Value + 1e-9, true},
		{over.Value - 1, over.Value + 1e-9, true},
		{over.Value - 1e-9, over.Value + 1, true},
		{over.Value - 1, over.Value - 1e-9, false},
		{over.Value + 1e-9, over.Value + 1, false},
	} {
		band, err := HorizonBand(angle.Deg(c.lo), angle.Deg(c.hi))
		if err != nil {
			t.Fatal(err)
		}

		if res, err := band.CheckCtx(star, site, at, ctx); err != nil || res.Pass != c.pass {
			t.Errorf("%.9f° over the terrain, in a band from %.9f° to %.9f°: %+v and %v, want pass %v",
				over.Value, c.lo, c.hi, res, err, c.pass)
		}
	}

	// Over a level horizon nothing is subtracted, and the clearance is the
	// altitude to the bit. A band that ends there still holds it.
	level, err := NewSite("level", site.Latitude(), site.Longitude(), site.Height())
	if err != nil {
		t.Fatal(err)
	}

	aa, err := skyAltAzCtx(star, at, ctx)
	if err != nil {
		t.Fatal(err)
	}

	band, err := HorizonBand(angle.Zero(), aa.Alt())
	if err != nil {
		t.Fatal(err)
	}

	if res, err := band.CheckCtx(star, level, at, ctx); err != nil || !res.Pass || res.Value != aa.Alt().Degrees() {
		t.Errorf("at the very top of a band to %v: %+v and %v, want a pass", aa.Alt(), res, err)
	}
}

// lostStar is a star nobody can place.
type lostStar struct{ *Star }

var errLost = errors.New("lost")

func (lostStar) Position(epoch.Time) (coord.ICRS, error) { return coord.ICRS{}, errLost }

// TestObservableWindowsNeedsAPlaceInTheSky: a target that cannot be placed is
// an error even where no constraint asks where it is.
func TestObservableWindowsNeedsAPlaceInTheSky(t *testing.T) {
	t.Parallel()

	start := runSkyStart()
	always := probe{holds: func(epoch.Time) Result { return Result{Pass: true} }}

	for _, c := range []struct {
		star Observable
		want error
	}{
		{lostStar{NewStar("Lost Star", angle.Deg(150), angle.Deg(80))}, errLost},
		{NewStar("Nowhere", angle.Deg(math.NaN()), angle.Deg(80)), coord.ErrNotFinite},
	} {
		got, err := ObservableWindows(c.star, runSkySite(t), Window{Start: start, End: start.Add(unit.Hours(1))}, unit.Minutes(10), always)
		if !errors.Is(err, c.want) || !strings.Contains(err.Error(), c.star.Name()) {
			t.Errorf("%d windows and %v, want %v, and whose it is: %s", len(got), err, c.want, c.star.Name())
		}
	}
}

// TestFindGivesAnEmptyList: with nothing found, Find's list is empty and not nil,
// which a caller can tell apart once it is written as JSON.
func TestFindGivesAnEmptyList(t *testing.T) {
	t.Parallel()

	star, site, ctx := skyConstraintFixture(t, 12)
	w := Window{Start: ctx.Time(), End: ctx.Time().Add(unit.Hours(1))}

	got, err := Find(asObject(star), site, w, unit.Minutes(10), Altitude{Threshold: angle.Deg(91)})
	if err != nil || got == nil || len(got) != 0 {
		t.Errorf("%#v and %v, want an empty list", got, err)
	}
}

// TestGatheringStagesKernelsForItsWholeWindow: candidates answer for an hour more
// at either end than was asked for, so a small body's kernel has to hold that
// hour too, with the day candidateFromTarget adds and the light time.
func TestGatheringStagesKernelsForItsWholeWindow(t *testing.T) {
	t.Cleanup(remote.Capture(remote.NAIFSPK, remote.JPLHorizonsSPK).Restore)
	remote.SetDataDir(testutil.FileURL(t, t.TempDir()))

	naif := testutil.FileURL(t, t.TempDir())

	source, err := remote.OpenFS(t.Context(), naif)
	if err != nil {
		t.Fatal(err)
	}

	if err := remote.WriteFile(t.Context(), source, "planets/de440s.bsp", bytes.NewReader(testutil.SegmentKernel(3, 0, 1))); err != nil {
		t.Fatal(err)
	}

	if err := remote.SetURL(remote.NAIFSPK, naif); err != nil {
		t.Fatal(err)
	}

	var asked testutil.Recorded[string]

	horizons := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Set(r.URL.Query().Get("START_TIME") + " to " + r.URL.Query().Get("STOP_TIME"))

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"error":"no kernel today"}`))
	}))
	t.Cleanup(horizons.Close)

	if err := remote.SetURL(remote.JPLHorizonsSPK, horizons.URL); err != nil {
		t.Fatal(err)
	}

	// The hour more is on the other side of noon at both ends, where the whole
	// days a kernel is asked for by change.
	w := Window{
		Start: epoch.FromJD(2461309, epoch.TDB).Add(unit.Minutes(30)),
		End:   epoch.FromJD(2461310, epoch.TDB).Add(unit.Minutes(-30)),
	}
	pallas := resolve.Target{Name: "2 Pallas", ID: "20000002", SPKID: "20000002", Kind: resolve.KindAsteroid, HasH: true, H: 4.1}

	if _, err := GatherVisibleCandidates(t.Context(), w, []resolve.BrightObjectSearcher{listed{pallas}}, nil, 15); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("GatherVisibleCandidates: %v, want the refused kernel", err)
	}

	if days := asked.Get(); days != "'JD2461306' to 'JD2461312'" {
		t.Errorf("a kernel was asked for from %q, want 2461306 to 2461312", days)
	}
}

// TestNarrowedWindowsKeepTheirEdges: what is asked last is asked a second inside
// a window, and that must not move an edge it does not decide. An edge it does
// decide is its own.
func TestNarrowedWindowsKeepTheirEdges(t *testing.T) {
	t.Parallel()

	site := runSkySite(t)
	start := runSkyStart()
	end := start.Add(unit.Hours(8))
	obj := NewStar("never sets here", angle.Deg(150), angle.Deg(80), WithStarMagnitude(2))
	at := func(h float64) epoch.Time { return start.Add(unit.Hours(h)) }

	for _, c := range []struct {
		name        string
		gate        Window
		sky         Window
		opens, ends bool // whether the edge is the gate's
	}{
		{"all night", Window{Start: at(1.03), End: at(6.51)}, Window{Start: at(0), End: at(8)}, true, true},
		{"from later on", Window{Start: at(1.03), End: at(6.51)}, Window{Start: at(2.2), End: at(8)}, false, true},
		{"until earlier", Window{Start: at(1.03), End: at(6.51)}, Window{Start: at(0), End: at(5.3)}, true, false},
		// Around the sample at three hours, too short to be asked a second in.
		{"for a moment", Window{Start: at(3).Add(unit.Seconds(-0.2)), End: at(3).Add(unit.Seconds(0.5))}, Window{Start: at(0), End: at(8)}, true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			within := func(w Window) func(epoch.Time) bool {
				return func(t epoch.Time) bool { return !t.Before(w.Start) && !t.After(w.End) }
			}

			var asked []epoch.Time

			ctxAt := mustMoving(t, start, site.Location(), site.Refraction())
			gate := probe{holds: func(t epoch.Time) Result { return Result{Pass: within(c.gate)(t)} }}
			sky := LimitingMagnitudeConstraint{Boolean: true, Sky: deepSky{asked: &asked, depth: func(t epoch.Time) float64 {
				if within(c.sky)(t) {
					return 5
				}

				return 0
			}}}

			search := func(constraints ...Constraint) heldWindow {
				got, err := newConstraintCheck(obj, site, ctxAt, nil, constraints).windows(t.Context(), start, end, unit.Minutes(10))
				if err != nil || len(got) != 1 {
					t.Fatalf("%d windows and %v, want one", len(got), err)
				}

				return got[0]
			}

			gated, got := search(gate), search(gate, sky)

			if same := got.Start == gated.Start && got.first == gated.first; same != c.opens {
				t.Errorf("it opens at %v, holding from %v; the gate's window at %v, from %v", got.Start, got.first, gated.Start, gated.first)
			}

			if same := got.End == gated.End && got.last == gated.last; same != c.ends {
				t.Errorf("it ends at %v, holding until %v; the gate's window at %v, until %v", got.End, got.last, gated.End, gated.last)
			}

			if !c.opens && math.Abs(got.Start.Sub(c.sky.Start).Seconds()) > 1e-2 {
				t.Errorf("it opens at %v, want %v", got.Start, c.sky.Start)
			}

			if !c.ends && math.Abs(got.End.Sub(c.sky.End).Seconds()) > 1e-2 {
				t.Errorf("it ends at %v, want %v", got.End, c.sky.End)
			}

			if i := slices.IndexFunc(asked, func(t epoch.Time) bool { return !within(c.gate)(t) }); i >= 0 {
				t.Errorf("the sky was asked about %v, outside the gate", asked[i])
			}
		})
	}
}

// TestObservableWindowsStopsAtTheFirstThatFails: an instant one constraint
// rejects is not put to the ones after it.
func TestObservableWindowsStopsAtTheFirstThatFails(t *testing.T) {
	t.Parallel()

	site := runSkySite(t)
	start := runSkyStart()

	var asked []epoch.Time

	never := probe{holds: func(epoch.Time) Result { return Result{} }}
	after := probe{holds: func(epoch.Time) Result { return Result{Pass: true} }, asked: &asked}

	check := newConstraintCheck(NewStar("S", 0, 0), site, mustMoving(t, start, site.Location(), site.Refraction()), nil,
		[]Constraint{never, after})

	windows, err := check.windows(t.Context(), start, start.Add(unit.Hours(5)), unit.Minutes(10))
	if err != nil || len(windows) != 0 {
		t.Fatalf("%d windows and %v, want none", len(windows), err)
	}

	if len(asked) != 0 {
		t.Errorf("a constraint after one that always fails was asked %d times", len(asked))
	}
}

// TestObservableWindowsStopsWithItsContext: once its context ends, a search
// makes no further check.
func TestObservableWindowsStopsWithItsContext(t *testing.T) {
	t.Parallel()

	site := runSkySite(t)
	start := runSkyStart()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var asked []epoch.Time

	stop := probe{asked: &asked, holds: func(epoch.Time) Result {
		if len(asked) == 7 {
			cancel()
		}

		return Result{Pass: true}
	}}

	check := newConstraintCheck(NewStar("S", 0, 0), site, mustMoving(t, start, site.Location(), site.Refraction()), nil,
		[]Constraint{stop})

	windows, err := check.windows(ctx, start, start.Add(unit.Hours(24)), unit.Minutes(10))
	if !errors.Is(err, context.Canceled) || windows != nil {
		t.Errorf("%d windows and %v, want none and context.Canceled", len(windows), err)
	}

	if len(asked) != 7 {
		t.Errorf("%d checks were made, want the 7 up to the end of the context", len(asked))
	}
}

// TestSearchedPutsTheSharedConstraintsFirst: what every object shares comes
// before what places it, the lowest altitude between them, and the caller's
// own horizon takes that one's place.
func TestSearchedPutsTheSharedConstraintsFirst(t *testing.T) {
	t.Parallel()

	floor := Altitude{Threshold: angle.Deg(3)}
	cfg := visibleConfig{minAltitude: floor.Threshold}
	air := Airmass{Threshold: 2}
	day := TimeWindow{Start: runSkyStart(), End: runSkyStart().Add(unit.Hours(1))}

	for _, c := range []struct {
		given, want []Constraint
	}{
		{nil, []Constraint{floor}},
		{[]Constraint{air, Sun{}, day}, []Constraint{Sun{}, day, floor, air}},
		{[]Constraint{Altitude{}, &Sun{}}, []Constraint{&Sun{}, Altitude{}}},
		{[]Constraint{air, &Horizon{}, MoonIllum{}}, []Constraint{MoonIllum{}, air, &Horizon{}}},
	} {
		cfg.constraints = c.given

		got := cfg.searched()
		if len(got) != len(c.want) {
			t.Errorf("%#v is searched as %#v, want %#v", c.given, got, c.want)

			continue
		}

		for i := range got {
			if fmt.Sprintf("%#v", got[i]) != fmt.Sprintf("%#v", c.want[i]) {
				t.Errorf("constraint %d is %#v, want %#v", i, got[i], c.want[i])
			}
		}
	}
}

// TestWarmedSkyAnswersAsAFreshOne: warm keeps the Sun and Moon at every
// instant a search samples, the last one included, exactly as computing them
// there does, and from then on the record neither grows nor is wrong about an
// instant it does not hold.
func TestWarmedSkyAnswersAsAFreshOne(t *testing.T) {
	t.Parallel()

	site := runSkySite(t)
	start := runSkyStart()
	end, step := start.Add(unit.Minutes(95)), unit.Minutes(10)

	sky := newRunSky(false)
	sky.warm(t.Context(), start, end, step, mustMoving(t, start, site.Location(), site.Refraction()),
		[]Constraint{Altitude{}, &Sun{}, MoonSep{}, MoonIllum{}})

	if a, b, c := len(sky.sunAlt), len(sky.moonTopo), len(sky.moonIllum); a != 11 || b != 11 || c != 11 {
		t.Fatalf("the record holds %d Suns, %d Moons and %d phases; want 11 of each", a, b, c)
	}

	ctxAt := mustMoving(t, start, site.Location(), site.Refraction())

	var none *runSky

	for _, m := range []float64{0, 10, 90, 95, 33.3} {
		at := start.Add(unit.Minutes(m))
		ctx := ctxAt(at)

		got, err := sky.sunAltitude(at, ctx)
		if err != nil {
			t.Fatal(err)
		}

		want, err := none.sunAltitude(at, ctx)
		if err != nil {
			t.Fatal(err)
		}

		// The record's Context and this one took different ways here, which
		// moves the last bits; see TestRunSkyAnswersAsTheConstraintsDo.
		if d := math.Abs(got.Arcsec() - want.Arcsec()); d > 0.01 {
			t.Errorf("%g min: the Sun is %g arcsec from where it is computed", m, d)
		}

		gotMoon, err := sky.moonTopocentric(at, ctx)
		if err != nil {
			t.Fatal(err)
		}

		wantMoon, err := none.moonTopocentric(at, ctx)
		if err != nil {
			t.Fatal(err)
		}

		if d := coord.Separation(gotMoon, wantMoon).Arcsec(); d > 0.01 {
			t.Errorf("%g min: the Moon is %g arcsec from where it is computed", m, d)
		}
	}

	if n := len(sky.sunAlt); n != 11 {
		t.Errorf("a frozen record grew to %d instants", n)
	}
}

// TestWarmAsksOnlyForWhatIsUsed: nothing is computed for constraints that read
// neither the Sun nor the Moon from the record, a caller's own ephemeris among
// them, nor once the context has ended.
func TestWarmAsksOnlyForWhatIsUsed(t *testing.T) {
	t.Parallel()

	site := runSkySite(t)
	start := runSkyStart()
	end := start.Add(unit.Hours(1))

	for _, c := range []struct {
		name  string
		ended bool
		cs    []Constraint
	}{
		{"an altitude", false, []Constraint{Altitude{}}},
		{"a phase from the caller's ephemeris", false, []Constraint{MoonIllum{Provider: twoPointProvider{}}}},
		{"an ended context", true, []Constraint{Sun{}, MoonSep{}, MoonIllum{}}},
	} {
		ctx, cancel := context.WithCancel(t.Context())
		if c.ended {
			cancel()
		}

		sky := newRunSky(false)
		sky.warm(ctx, start, end, unit.Minutes(10), mustMoving(t, start, site.Location(), site.Refraction()), c.cs)
		cancel()

		if n := len(sky.sunAlt) + len(sky.moonTopo) + len(sky.moonIllum); n != 0 || !sky.frozen {
			t.Errorf("%s: the record holds %d answers, frozen %v; want none and true", c.name, n, sky.frozen)
		}
	}
}

// variable is a star whose magnitude is computed for the instant.
type variable struct {
	*Star

	mag float64
	err error
}

func (v variable) ApparentMagnitude(epoch.Time) (float64, error) { return v.mag, v.err }

func (v variable) ApparentMagnitudeCtx(epoch.Time, *coord.Context) (float64, error) {
	return v.mag, v.err
}

// TestASearchRefusesAMagnitudeThatIsNotANumber: a NaN is under no limit and
// over none, so left alone it would be listed, ahead of the Moon.
func TestASearchRefusesAMagnitudeThatIsNotANumber(t *testing.T) {
	t.Parallel()

	site := runSkySite(t)
	start := runSkyStart()
	w := Window{Start: start, End: start.Add(unit.Hours(12))}

	search, err := newVisibleSearch(site, w, eph.Default(), 6, newVisibleConfig(site, nil))
	if err != nil {
		t.Fatal(err)
	}

	up := NewStar("S", angle.Deg(150), angle.Deg(20))

	var dropped skips

	got := search.run(t.Context(), []visibleCandidate{
		{obj: variable{up, math.NaN(), nil}},
		{obj: variable{up, math.Inf(1), nil}},
		{obj: variable{up, 0, ErrNoMagnitude}},
		{obj: variable{up, 3, nil}},
	}, &dropped)

	if len(got) != 1 {
		t.Errorf("%d objects are visible, want the one with a magnitude", len(got))
	}

	// A body that sends no light is a finding, and so is one with no magnitude to
	// compute. Neither is a failure.
	if n, _ := dropped.summary(); n != 1 || !errors.Is(dropped.err(), coord.ErrNotFinite) {
		t.Errorf("recorded %v, want coord.ErrNotFinite, once", dropped.err())
	}
}

// countedStar counts the times it is placed, and calls end at one of them.
type countedStar struct {
	*Star

	placed *int
	endAt  int
	end    func()
}

func (s countedStar) Position(t epoch.Time) (coord.ICRS, error) {
	if *s.placed++; *s.placed == s.endAt {
		s.end()
	}

	return s.Star.Position(t)
}

// TestASearchStopsWhereverItIs: the constraints, the peak and the rise and set
// are each a pass over the whole window, seconds long over a year, and a context
// that ends in any of them ends the search within one bisection.
func TestASearchStopsWhereverItIs(t *testing.T) {
	t.Parallel()

	site := runSkySite(t)
	start := runSkyStart()

	search, err := newVisibleSearch(site, Window{Start: start, End: start.Add(unit.Days(20))}, eph.Default(), 6, newVisibleConfig(site, nil))
	if err != nil {
		t.Fatal(err)
	}

	all := 0
	star := NewStar("S", angle.Deg(150), angle.Deg(80), WithStarMagnitude(1))

	if got := search.run(t.Context(), []visibleCandidate{{obj: countedStar{Star: star, placed: &all}}}, &skips{}); len(got) != 1 {
		t.Fatalf("%d objects are visible, want 1", len(got))
	}

	// It never sets, so each pass is over all twenty days: 2881 samples of the
	// constraints, as many of the altitude and then 1921 of rise and set.
	for part := 1; part < 20; part++ {
		ctx, cancel := context.WithCancel(t.Context())

		var dropped skips

		n, endAt := 0, all*part/20

		got := search.run(ctx, []visibleCandidate{{obj: countedStar{Star: star, placed: &n, endAt: endAt, end: cancel}}}, &dropped)
		if len(got) != 0 || !errors.Is(dropped.err(), context.Canceled) {
			t.Errorf("%d objects and %v, want none and context.Canceled", len(got), dropped.err())
		}

		if n > endAt+30 {
			t.Errorf("ended at place %d of %d, the search went on for %d more", endAt, all, n-endAt)
		}
	}
}

// TestCandidatesKeepTheirChoiceOfKernels: a small body gathered with
// WithSmallBodyKernels is placed by its kernel in every search, and not by the
// elements it also has. Offline, with no kernel in the cache, that is a skip.
func TestCandidatesKeepTheirChoiceOfKernels(t *testing.T) {
	site := runSkySite(t)
	start := runSkyStart()
	w := Window{Start: start, End: start.Add(unit.Hours(24))}

	t.Cleanup(remote.Capture(remote.JPLHorizonsSPK).Restore)
	remotetest.RefuseDownloads(t, remote.JPLHorizonsSPK)
	remote.SetDataDir(testutil.FileURL(t, t.TempDir()))

	ceres := resolve.Target{
		Name: "1 Ceres", ID: "20000001", SPKID: "20000001", Kind: resolve.KindAsteroid,
		HasElements: true, Epoch: start, SemiMajorAxis: unit.AU(2.77), Eccentricity: 0.08,
		Inclination: angle.Deg(10.6), AscendingNode: angle.Deg(80.2), ArgPeriapsis: angle.Deg(73.3),
		MeanAnomaly: angle.Deg(274), HasH: true, H: 3.3, G: 0.12,
	}
	bare := ceres
	bare.Name, bare.ID, bare.SPKID, bare.HasElements = "2 Pallas", "20000002", "20000002", false

	for _, kernels := range []bool{false, true} {
		vc := VisibleCandidates{valid: true, window: w, magLimit: 15, targets: []resolve.Target{ceres}, smallBodyKernels: kernels}

		got, err := VisibleDuring(t.Context(), site, w, nil, nil, 15, WithCandidates(vc))
		if found := len(got) == 1; found == kernels || errors.Is(err, ErrIncomplete) != kernels {
			t.Errorf("with kernels %v: %d objects and %v; want Ceres from its elements only without", kernels, len(got), err)
		}
	}

	// A body whose kernel could not be had is reported by the gathering and by
	// each search, once, and no search asks for it again.
	src := []resolve.BrightObjectSearcher{listed{ceres, bare}}

	vc, err := GatherVisibleCandidates(t.Context(), w, src, nil, 15)
	if !errors.Is(err, remote.ErrOffline) && !errors.Is(err, remote.ErrDownloadDenied) {
		t.Fatalf("GatherVisibleCandidates: %v, want the refused kernel", err)
	}

	if len(vc.targets) != 1 || vc.targets[0].Name != ceres.Name || len(vc.skipped) != 1 {
		t.Errorf("gathered %d small bodies and %d skips, want Ceres and Pallas's", len(vc.targets), len(vc.skipped))
	}

	got, again := VisibleDuring(t.Context(), site, w, nil, nil, 15, WithCandidates(vc))
	if again == nil || again.Error() != err.Error() {
		t.Errorf("a search among them reports\n%v\nwant what the gathering did\n%v", again, err)
	}

	if !slices.ContainsFunc(got, func(vo VisibleObject) bool { return vo.Target.Name == ceres.Name }) {
		t.Error("Ceres, which has elements, is not listed")
	}
}

// listed is a source of these targets.
type listed []resolve.Target

func (listed) Capabilities() []resolve.Capability {
	return []resolve.Capability{resolve.CapMagnitudeBrowse, resolve.CapFixedObjects}
}

func (l listed) SearchBright(context.Context, resolve.BrightRequest) resolve.SeqIterator[resolve.Target] {
	return func(yield func(resolve.Target, error) bool) {
		for _, tgt := range l {
			if !yield(tgt, nil) {
				return
			}
		}
	}
}

// closingProvider counts how often it is closed.
type closingProvider struct {
	eph.Provider

	closed *int
}

func (p closingProvider) Close() error {
	*p.closed++

	return nil
}

// TestASearchClosesTheKernelsItsCandidatesOwn: once each, whether or not the
// candidate turned out visible and even when the search was over before it
// began.
func TestASearchClosesTheKernelsItsCandidatesOwn(t *testing.T) {
	t.Parallel()

	site := runSkySite(t)
	start := runSkyStart()

	search, err := newVisibleSearch(site, Window{Start: start, End: start.Add(unit.Hours(2))}, eph.Default(), 6, newVisibleConfig(site, nil))
	if err != nil {
		t.Fatal(err)
	}

	ended, cancel := context.WithCancel(t.Context())
	cancel()

	for _, ctx := range []context.Context{t.Context(), ended} {
		closed := make([]int, 3)
		candidates := make([]visibleCandidate, len(closed))

		for i, obj := range []Observable{NewStar("up", angle.Deg(150), angle.Deg(20), WithStarMagnitude(1)), NewStar("faint", 0, 0, WithStarMagnitude(9)), brightUnreachableTarget{}} {
			candidates[i] = visibleCandidate{obj: obj, closer: closingProvider{twoPointProvider{}, &closed[i]}}
		}

		search.run(ctx, candidates, &skips{})

		if !slices.Equal(closed, []int{1, 1, 1}) {
			t.Errorf("the kernels were closed %v times, want once each", closed)
		}
	}
}

// TestGroupLightIsAddedWindowByWindow: a group's row takes the brightest star's
// windows, and in each the light of the others that are up in it too.
func TestGroupLightIsAddedWindowByWindow(t *testing.T) {
	t.Parallel()

	start := runSkyStart()
	win := func(mag, from, to float64, unverified bool) VisibleWindow {
		at := func(h float64) epoch.Time { return start.Add(unit.Hours(h)) }

		return VisibleWindow{
			Start: at(from), End: at(to), PeakTime: at((from + to) / 2),
			ApparentMag: mag, Unverified: unverified,
		}
	}

	a, b := star("a", 10, 20, 0), star("b", 10, 20+10.0/3600, 0)
	a.vo.Windows = []VisibleWindow{win(1, 0, 5, false), win(1.5, 24, 29, false)}

	// b is up twice within a's first window, and not at all in its second.
	b.vo.Windows = []VisibleWindow{win(9, 0, 1, false), win(2, 1.5, 4, true)}

	rows := observingGroups([]placedObject{b, a}, eyeResolution)
	if len(rows) != 1 || rows[0].Target.ID != "a" || len(rows[0].Windows) != 2 {
		t.Fatalf("got %d rows, want a's with its two windows", len(rows))
	}

	both := -2.5 * math.Log10(math.Pow(10, -0.4)+math.Pow(10, -0.8))
	first, second := rows[0].Windows[0], rows[0].Windows[1]

	if math.Abs(first.ApparentMag-both) > 1e-12 || !first.Unverified {
		t.Errorf("the first window is at %v, unverified %v; want %v, with b's window nearest a's peak, which is unverified",
			first.ApparentMag, first.Unverified, both)
	}

	if second.ApparentMag != 1.5 || second.Unverified {
		t.Errorf("the second window is at %v, unverified %v; want a's own 1.5", second.ApparentMag, second.Unverified)
	}

	if m := rows[0].Members[0].Windows[0]; m.ApparentMag != 1 || m.Unverified {
		t.Errorf("a's own window among the members is at %v, unverified %v; want it as it was", m.ApparentMag, m.Unverified)
	}
}
