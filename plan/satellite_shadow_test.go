package plan

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/coord"
	eph "github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/ephemeris/satellite"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/magnitude"
	"github.com/TuSKan/astrogo/unit"
	"github.com/TuSKan/astrogo/vector"
)

// skyfieldShadowTransition is one instant at which Skyfield 1.55's
// is_sunlit changed for the ISS element set issLine1/issLine2, found by
// find_discrete to 0.1 ms with the Sun from de440s:
//
//	sat = EarthSatellite(issLine1, issLine2, 'ISS', ts)
//	f = lambda t: sat.at(t).is_sunlit(eph); f.step_days = 1/1440
//	find_discrete(ts.utc(2026,4,19,12), ts.utc(2026,4,20,12), f, epsilon=1e-4/86400)
//
// sunlit is the state the satellite enters.
type skyfieldShadowTransition struct {
	day, hour, minute, second int
	millisecond               float64
	sunlit                    bool
}

var skyfieldISSShadow = []skyfieldShadowTransition{
	{19, 12, 54, 30, 705.589, false},
	{19, 13, 30, 21, 927.958, true},
	{19, 14, 27, 28, 832.927, false},
	{19, 15, 3, 20, 643.344, true},
	{19, 16, 0, 26, 951.373, false},
	{19, 16, 36, 19, 332.658, true},
	{19, 17, 33, 25, 61.170, false},
	{19, 18, 9, 17, 996.263, true},
	{19, 19, 6, 23, 162.437, false},
	{19, 19, 42, 16, 634.281, true},
	{19, 20, 39, 21, 255.416, false},
	{19, 21, 15, 15, 246.911, true},
	{19, 22, 12, 19, 340.267, false},
	{19, 22, 48, 13, 834.274, true},
	{19, 23, 45, 17, 417.233, false},
	{20, 0, 21, 12, 396.653, true},
	{20, 1, 18, 15, 486.435, false},
	{20, 1, 54, 10, 934.168, true},
	{20, 2, 51, 13, 548.152, false},
	{20, 3, 27, 9, 446.939, true},
	{20, 4, 24, 11, 602.548, false},
	{20, 5, 0, 7, 935.249, true},
	{20, 5, 57, 9, 649.781, false},
	{20, 6, 33, 6, 399.218, true},
	{20, 7, 30, 7, 690.095, false},
	{20, 8, 6, 4, 839.046, true},
	{20, 9, 3, 5, 723.610, false},
	{20, 9, 39, 3, 254.896, true},
	{20, 10, 36, 3, 750.606, false},
	{20, 11, 12, 1, 646.928, true},
}

// TestSatelliteShadowAgreesWithSkyfield finds every shadow entry and exit of
// the ISS over a day and holds each to Skyfield's. Until #562 astrogo had no
// shadow test at all, and gave the ISS a magnitude of −3.9 on a pass spent
// entirely in Earth's shadow.
func TestSatelliteShadowAgreesWithSkyfield(t *testing.T) {
	t.Parallel()

	prov, err := satellite.NewFromTLE("ISS (ZARYA)", issLine1, issLine2)
	if err != nil {
		t.Fatalf("NewFromTLE: %v", err)
	}

	sun := eph.Default()

	eclipsed := func(tm epoch.Time) bool {
		satSt, err := eph.At(prov, tm).Geometric(prov.ID(), eph.Earth)
		if err != nil {
			t.Fatalf("satellite state at %v: %v", tm, err)
		}

		sunSt, err := eph.At(sun, tm).Geometric(eph.Sun, eph.Earth)
		if err != nil {
			t.Fatalf("sun state at %v: %v", tm, err)
		}

		return satelliteEclipsed(satSt.Pos, sunSt.Pos)
	}

	type transition struct {
		at     epoch.Time
		sunlit bool
	}

	start := epoch.Date(2026, 4, 19, 12, 0, 0, 0, time.UTC)
	end := epoch.Date(2026, 4, 20, 12, 0, 0, 0, time.UTC)
	step := unit.Seconds(60)

	var found []transition

	prev, prevIn := start, eclipsed(start)

	for tm := start.Add(step); !tm.After(end); tm = tm.Add(step) {
		in := eclipsed(tm)
		if in == prevIn {
			prev = tm

			continue
		}

		lo, hi := prev, tm
		for hi.Sub(lo).Seconds() > 1e-4 {
			mid := lo.Add(hi.Sub(lo) / 2)
			if eclipsed(mid) == prevIn {
				lo = mid
			} else {
				hi = mid
			}
		}

		found = append(found, transition{at: hi, sunlit: !in})
		prev, prevIn = tm, in
	}

	if len(found) != len(skyfieldISSShadow) {
		t.Fatalf("found %d shadow transitions, Skyfield finds %d", len(found), len(skyfieldISSShadow))
	}

	worst := 0.0

	for i, want := range skyfieldISSShadow {
		wantAt := epoch.Date(2026, 4, want.day, want.hour, want.minute, want.second,
			int(math.Round(want.millisecond*1e6)), time.UTC)

		if found[i].sunlit != want.sunlit {
			t.Errorf("transition %d at %v: entering sunlit=%v, Skyfield says %v",
				i, wantAt, found[i].sunlit, want.sunlit)
		}

		// Measured within 0.35 ms: the same SGP4, a Sun a few arcseconds
		// apart, and a radius 0.4 m larger than Skyfield's ERAD. 10 ms is
		// still small against the 36 minutes of a pass in Earth's shadow.
		diff := math.Abs(found[i].at.Sub(wantAt).Seconds())
		worst = math.Max(worst, diff)

		if diff > 0.01 {
			t.Errorf("transition %d: %v, Skyfield %v, %.3f s apart", i, found[i].at, wantAt, diff)
		}
	}

	t.Logf("worst disagreement with Skyfield: %.4f s over %d transitions", worst, len(found))
}

// TestSatelliteEclipsedGeometry checks satelliteEclipsed on positions whose
// answer needs no reference: Earth's shadow is a cylinder of Earth's radius
// pointing away from the Sun, and nothing on the Sun's side of Earth is in it.
func TestSatelliteEclipsedGeometry(t *testing.T) {
	t.Parallel()

	radius := earthEquatorialRadiusKm / auKm
	sun := vector.Vec3{X: 1}

	cases := []struct {
		name string
		sat  vector.Vec3
		want bool
	}{
		{"between Earth and the Sun", vector.Vec3{X: 2 * radius}, false},
		{"directly behind Earth", vector.Vec3{X: -2 * radius}, true},
		{"far behind Earth, inside the cylinder", vector.Vec3{X: -50 * radius, Y: 0.99 * radius}, true},
		{"behind Earth, just outside the cylinder", vector.Vec3{X: -2 * radius, Z: 1.01 * radius}, false},
		{"beside Earth, over the terminator", vector.Vec3{Y: 1.01 * radius}, false},
		{"beside Earth, just behind the terminator", vector.Vec3{X: -0.2 * radius, Y: 0.99 * radius}, true},
		{"inside Earth", vector.Vec3{X: 0.5 * radius}, true},
	}

	for _, c := range cases {
		if got := satelliteEclipsed(c.sat, sun); got != c.want {
			t.Errorf("%s: eclipsed = %v, want %v", c.name, got, c.want)
		}
	}
}

// issOverSaoPaulo is the ISS with a standard magnitude, the observing site
// from #562, and a context at the given instant.
func issOverSaoPaulo(t *testing.T, tm epoch.Time) (*Satellite, *Site, *coord.Context) {
	t.Helper()

	prov, err := satellite.NewFromTLE("ISS (ZARYA)", issLine1, issLine2)
	if err != nil {
		t.Fatalf("NewFromTLE: %v", err)
	}

	site, err := NewSite("São Paulo", angle.LatDeg(-23.55), angle.LonDeg(-46.63), unit.Meters(760))
	if err != nil {
		t.Fatalf("NewSite: %v", err)
	}

	sat := NewSatellite("ISS", prov.ID(), prov, WithStdMag(-1.3, magnitude.ConventionMcCants))

	return sat, site, mustContext(t, tm, site.Location(), site.Refraction())
}

// TestEclipsedSatelliteHasNoMagnitude is #562's reproduction. The ISS passes
// at 79° over São Paulo at 03:07 UTC entirely in Earth's shadow, between
// Skyfield's entry at 02:51:13 and exit at 03:27:09, and was given −3.89.
// The sunlit pass at 17:17 the day before keeps its magnitude.
func TestEclipsedSatelliteHasNoMagnitude(t *testing.T) {
	t.Parallel()

	dark := epoch.Date(2026, 4, 20, 3, 7, 0, 0, time.UTC)
	sat, _, ctx := issOverSaoPaulo(t, dark)

	m, err := sat.ApparentMagnitudeCtx(dark, ctx)
	if !errors.Is(err, ErrSatelliteEclipsed) {
		t.Errorf("ApparentMagnitudeCtx in Earth's shadow = %.2f, %v; want ErrSatelliteEclipsed", m, err)
	}

	d, err := sat.GetDetails(ctx, DetailOverrides{})
	if err != nil {
		t.Fatalf("GetDetails: %v", err)
	}

	if d.Magnitude != "" {
		t.Errorf("details in Earth's shadow give magnitude %q, want none", d.Magnitude)
	}

	lit := epoch.Date(2026, 4, 19, 17, 17, 0, 0, time.UTC)
	sat, _, ctx = issOverSaoPaulo(t, lit)

	m, err = sat.ApparentMagnitudeCtx(lit, ctx)
	if err != nil {
		t.Fatalf("ApparentMagnitudeCtx in sunlight: %v", err)
	}

	if m < -8 || m > 15 {
		t.Errorf("ApparentMagnitudeCtx in sunlight = %.2f, out of plausible range", m)
	}
}

// ownSatellite is a caller's own type around a Satellite, as one that gives it
// a priority would be.
type ownSatellite struct{ *Satellite }

// Priority implements Prioritized.
func (ownSatellite) Priority() float64 { return 1 }

// flaringSatellite is a caller's own type around a Satellite that supplies a
// magnitude and says nothing of the shadow.
type flaringSatellite struct{ *Satellite }

func (flaringSatellite) ApparentMagnitude(epoch.Time) (float64, error) { return -2, nil }

func (flaringSatellite) ApparentMagnitudeCtx(epoch.Time, *coord.Context) (float64, error) {
	return -2, nil
}

// darkBody is a target that is no Satellite and says it is in shadow through
// its magnitude.
type darkBody struct{ *Star }

func (darkBody) ApparentMagnitude(epoch.Time) (float64, error) { return 0, ErrSatelliteEclipsed }

func (darkBody) ApparentMagnitudeCtx(epoch.Time, *coord.Context) (float64, error) {
	return 0, fmt.Errorf("own shadow: %w", ErrSatelliteEclipsed)
}

// TestLimitingMagnitudeRejectsAnEclipsedSatellite holds the constraint to the
// difference between a target with no photometry, which passes as unknown, and
// a satellite in Earth's shadow, which is dark: no sky is deep enough for it.
// That is so whatever is known of its magnitude, so a satellite with no
// standard magnitude and one the caller has a requirement for are as dark, and
// so is a type that embeds one.
func TestLimitingMagnitudeRejectsAnEclipsedSatellite(t *testing.T) {
	t.Parallel()

	dark := epoch.Date(2026, 4, 20, 3, 7, 0, 0, time.UTC)
	measured, site, ctx := issOverSaoPaulo(t, dark)
	unmeasured := NewSatellite("ISS", measured.EphID(), measured.Provider())

	// Near the zenith of São Paulo at that instant, so the horizon has no say.
	aa, err := observedAltAz(measured, dark, ctx, coord.ICRS{})
	if err != nil {
		t.Fatalf("observedAltAz: %v", err)
	}

	overhead, err := ctx.AltAzToICRS(aa)
	if err != nil {
		t.Fatalf("AltAzToICRS: %v", err)
	}

	cases := []struct {
		name     string
		target   Observable
		required bool
	}{
		{"with a standard magnitude", measured, false},
		{"with a standard magnitude and a requirement", measured, true},
		{"with no standard magnitude", unmeasured, false},
		{"with only a requirement", unmeasured, true},
		{"embedded", ownSatellite{measured}, false},
		{"embedded, with a requirement", ownSatellite{measured}, true},
		{"embedded, with no standard magnitude", ownSatellite{unmeasured}, false},
		{"embedded, with a magnitude of its own", flaringSatellite{measured}, false},
		{"of another type", darkBody{NewStar("dark", overhead.RA(), overhead.Dec())}, false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			hard := LimitingMagnitudeConstraint{Sky: unaskedDepth{t}, Boolean: true}
			if c.required {
				hard.Required = unaskedMagnitude(t)
			}

			got, err := hard.CheckCtx(c.target, site, dark, ctx)
			if err != nil {
				t.Fatalf("CheckCtx: %v", err)
			}

			if want := (Result{Reason: "the target sends no light to detect"}); got != want {
				t.Errorf("a satellite in Earth's shadow gives %+v, want %+v", got, want)
			}

			if _, err := json.Marshal(got); err != nil {
				t.Errorf("Marshal: %v", err)
			}

			soft := hard
			soft.Boolean = false

			score, err := soft.ScoreMultiplier(c.target, ctx)
			if err != nil {
				t.Fatalf("ScoreMultiplier: %v", err)
			}

			if score != 0 {
				t.Errorf("score for a satellite in Earth's shadow is %.4f, want 0", score)
			}
		})
	}
}

// TestSatelliteInShadowReturnsItsProviderError: a satellite whose place cannot
// be read is neither lit nor dark.
func TestSatelliteInShadowReturnsItsProviderError(t *testing.T) {
	t.Parallel()

	sat, _, ctx := issOverSaoPaulo(t, epoch.Date(2026, 4, 20, 3, 7, 0, 0, time.UTC))
	lost := NewSatellite("ISS", sat.EphID(), &failingOnceProvider{Provider: sat.Provider()})

	if dark, err := lost.inShadow(ctx); !errors.Is(err, errFailingOnce) {
		t.Errorf("inShadow = %v, %v; want the provider's own error", dark, err)
	}
}

// TestLimitingMagnitudeAsksTheHorizonFirst: a satellite in Earth's shadow and
// under the horizon is under the horizon, and nobody is asked for its
// magnitude or the sky's.
func TestLimitingMagnitudeAsksTheHorizonFirst(t *testing.T) {
	t.Parallel()

	// Between Skyfield's shadow entry at 14:27:28 and exit at 15:03:20.
	at := epoch.Date(2026, 4, 19, 14, 45, 0, 0, time.UTC)
	sat, site, ctx := issOverSaoPaulo(t, at)

	if dark, err := sat.inShadow(ctx); err != nil || !dark {
		t.Fatalf("inShadow = %v, %v; the case needs a satellite in shadow", dark, err)
	}

	c := LimitingMagnitudeConstraint{Sky: unaskedDepth{t}, Boolean: true, Required: unaskedMagnitude(t)}

	got, err := c.CheckCtx(sat, site, at, ctx)
	if err != nil {
		t.Fatalf("CheckCtx: %v", err)
	}

	if want := (Result{Reason: "target is below the horizon"}); got != want {
		t.Errorf("a satellite in shadow below the horizon gives %+v, want %+v", got, want)
	}
}

// TestLimitingMagnitudeOfASunlitSatellite is the other side of the shadow
// check: in sunlight a satellite is judged like any other target, by its
// magnitude if it has one and as unknown if not.
func TestLimitingMagnitudeOfASunlitSatellite(t *testing.T) {
	t.Parallel()

	lit := epoch.Date(2026, 4, 19, 17, 17, 0, 0, time.UTC)
	measured, site, ctx := issOverSaoPaulo(t, lit)

	c := LimitingMagnitudeConstraint{Sky: fixedDepth(30), Boolean: true}

	got, err := c.CheckCtx(measured, site, lit, ctx)
	if err != nil {
		t.Fatalf("CheckCtx: %v", err)
	}

	mag, err := measured.ApparentMagnitudeCtx(lit, ctx)
	if err != nil {
		t.Fatalf("ApparentMagnitudeCtx: %v", err)
	}

	if !got.Pass || got.Unknown || math.Abs(got.Value-(30-mag)) > 1e-9 {
		t.Errorf("a sunlit satellite of magnitude %.2f gives %+v under a 30 mag sky", mag, got)
	}

	// A caller's requirement replaces the magnitude the satellite computes.
	c.Required = func(Observable) (float64, bool) { return 31, true }

	got, err = c.CheckCtx(measured, site, lit, ctx)
	if err != nil {
		t.Fatalf("CheckCtx: %v", err)
	}

	if got.Pass || got.Unknown || math.Abs(got.Value+1) > 1e-9 {
		t.Errorf("a satellite required to reach magnitude 31 gives %+v under a 30 mag sky", got)
	}

	c.Required = nil
	c.Sky = unaskedDepth{t}

	got, err = c.CheckCtx(NewSatellite("ISS", measured.EphID(), measured.Provider()), site, lit, ctx)
	if err != nil {
		t.Fatalf("CheckCtx: %v", err)
	}

	if !got.Pass || !got.Unknown {
		t.Errorf("a sunlit satellite with no standard magnitude gives %+v, want an unknown pass", got)
	}
}

// TestLimitingMagnitudeLooksForTheShadowOnce: a satellite that computes its
// magnitude looks for the shadow itself, so the constraint asks its ephemeris
// for nothing more than the magnitude takes.
func TestLimitingMagnitudeLooksForTheShadowOnce(t *testing.T) {
	t.Parallel()

	lit := epoch.Date(2026, 4, 19, 17, 17, 0, 0, time.UTC)
	iss, _, ctx := issOverSaoPaulo(t, lit)

	count := &countingProvider{Provider: iss.Provider()}
	sat := NewSatellite("ISS", iss.EphID(), count, WithStdMag(-1.3, magnitude.ConventionMcCants))

	if _, err := sat.ApparentMagnitudeCtx(lit, ctx); err != nil {
		t.Fatalf("ApparentMagnitudeCtx: %v", err)
	}

	want := count.calls
	count.calls = 0

	if _, known, err := (LimitingMagnitudeConstraint{}).requiredFor(sat, ctx); err != nil || !known {
		t.Fatalf("requiredFor: known %v, %v", known, err)
	}

	if want == 0 || count.calls != want {
		t.Errorf("the constraint made %d lookups for a magnitude that takes %d", count.calls, want)
	}
}
