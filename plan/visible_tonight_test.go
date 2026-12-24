package plan_test

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/catalog/resolve"
	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/plan"
	"github.com/TuSKan/astrogo/unit"
)

// mockBrightSource is a resolve.BrightObjectSearcher test double that
// honors req.MaxVMag itself (like a real provider would), so tests can
// verify VisibleTonight actually forwards magLimit rather than just
// trusting whatever a source happens to return.
type mockBrightSource struct {
	targets []resolve.Target
	// name, when set, is the source's provider name, which ranks its records
	// in the merge of two sources' records: "simbad", "openngc".
	name string
}

func (m *mockBrightSource) Name() string { return m.name }

func (m *mockBrightSource) Capabilities() []resolve.Capability {
	return []resolve.Capability{resolve.CapMagnitudeBrowse}
}

func (m *mockBrightSource) SearchBright(_ context.Context, req resolve.BrightRequest) resolve.SeqIterator[resolve.Target] {
	var matches []resolve.Target

	for _, t := range m.targets {
		if t.HasVMag && t.VMag < req.MaxVMag {
			matches = append(matches, t)
		}
	}

	return resolve.SliceSeq(matches)
}

func quintaCalixtoSite(t *testing.T) *plan.Site {
	t.Helper()

	site, err := plan.NewSite("Quinta Calixto", angle.LatDeg(-22.528478), angle.LonDeg(-46.473002), unit.Meters(835.05))
	if err != nil {
		t.Fatalf("NewSite: %v", err)
	}

	return site
}

// sirius is a real, well-known bright star confirmed (via manual
// verification against this exact site/date) to clear the horizon
// overnight from Quinta Calixto — a genuine reference value, not a
// fixture tuned to pass.
var sirius = resolve.Target{
	ID: "* alf CMa", Name: "Sirius", Kind: resolve.KindStar,
	Coord:    coord.NewICRS(angle.Deg(101.28715), angle.Deg(-16.71611)),
	HasCoord: true, VMag: -1.46, HasVMag: true, Catalog: "SIMBAD",
}

// polaris sits within a few degrees of the north celestial pole — never
// above the horizon from a southern-hemisphere site like Quinta Calixto
// (lat -22.53°), a well-known, real fact, not a contrived fixture.
var polaris = resolve.Target{
	ID: "* alf UMi", Name: "Polaris", Kind: resolve.KindStar,
	Coord:    coord.NewICRS(angle.Deg(37.95456), angle.Deg(89.26410)),
	HasCoord: true, VMag: 1.98, HasVMag: true, Catalog: "SIMBAD",
}

// vega transits well within the astronomical-dusk-to-dawn window on
// testNight from Quinta Calixto (confirmed via live testing — unlike
// sirius, whose real transit for this same night/site falls just after
// dawn), giving TestVisibleTonight_PeakConsistentWithTransit a fixture
// that actually exercises the Peak-vs-Transit cross-check instead of
// always skipping it.
var vega = resolve.Target{
	ID: "* alf Lyr", Name: "Vega", Kind: resolve.KindStar,
	Coord:    coord.NewICRS(angle.Deg(279.234735), angle.Deg(38.783689)),
	HasCoord: true, VMag: 0.03, HasVMag: true, Catalog: "SIMBAD",
}

var testNight = epoch.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)

// findByName returns the result named name, if present. ephemeris.Default()
// supports all 8 major planets via SOFA's Plan94 (not just Sun/Moon), so at
// any reasonably loose magLimit the Moon and several planets legitimately
// appear alongside whatever star fixtures a test supplies — assertions
// here check presence/absence of a specific named result rather than a
// brittle total count.
func findByName(results []plan.VisibleObject, name string) (plan.VisibleObject, bool) {
	for _, r := range results {
		if r.Target.Name == name {
			return r, true
		}
	}

	return plan.VisibleObject{}, false
}

// best returns vo's best window, failing the test if it has none: every result
// of a search has one.
func best(t *testing.T, vo plan.VisibleObject) plan.VisibleWindow {
	t.Helper()

	w, ok := vo.BestWindow()
	if !ok {
		t.Fatalf("%s has no window", vo.Target.Name)
	}

	return w
}

func TestVisibleTonight_FiltersAndReturnsVisibleStar(t *testing.T) {
	t.Parallel()

	faint := resolve.Target{
		ID: "faint", Name: "Faint Star", Kind: resolve.KindStar,
		Coord: sirius.Coord, HasCoord: true, VMag: 6.0, HasVMag: true, Catalog: "SIMBAD",
	}

	sources := []resolve.BrightObjectSearcher{&mockBrightSource{targets: []resolve.Target{sirius, faint}}}

	results, err := plan.VisibleTonight(context.Background(), quintaCalixtoSite(t), testNight, sources, ephemeris.Default(), 2)
	if err != nil {
		t.Fatalf("VisibleTonight: %v", err)
	}

	found, ok := findByName(results, "Sirius")
	if !ok {
		t.Fatalf("expected Sirius (VMag -1.46 < magLimit 2) in results, got %+v", results)
	}

	got := best(t, found)

	if _, ok := findByName(results, "Faint Star"); ok {
		t.Error("expected Faint Star (VMag 6.0, fainter than magLimit=2) to be excluded")
	}

	if got.Constellation != "Canis Major" || got.ConstellationAbbr != "CMa" {
		t.Errorf("Constellation = %q (%q), want Canis Major (CMa)", got.Constellation, got.ConstellationAbbr)
	}

	if !got.End.After(got.Start) {
		t.Errorf("window [%v, %v] is empty", got.Start, got.End)
	}

	if got.PeakAltitude.Degrees() <= 0 {
		t.Errorf("expected a positive PeakAltitude, got %v", got.PeakAltitude.Degrees())
	}

	if got.PeakTime.IsZero() {
		t.Error("expected a non-zero PeakTime")
	}

	if got.Direction == "" {
		t.Error("expected a non-empty compass Direction")
	}
}

// TestVisibleTonight_PeakConsistentWithTransit is a regression test for
// the search's Peak computation: an earlier version approximated
// the "best observed" instant as either the true TransitTime or, when that
// fell outside tonight's window, the crude midpoint of the horizon-
// clearing window. Peak is now always a real TransitEstimate optimum. When
// the true transit DOES fall within tonight's window, Peak and Transit are
// independently computed maxima of the same altitude curve and must
// therefore describe (very nearly) the same instant.
func TestVisibleTonight_PeakConsistentWithTransit(t *testing.T) {
	t.Parallel()

	sources := []resolve.BrightObjectSearcher{&mockBrightSource{targets: []resolve.Target{vega}}}

	results, err := plan.VisibleTonight(context.Background(), quintaCalixtoSite(t), testNight, sources, ephemeris.Default(), 2)
	if err != nil {
		t.Fatalf("VisibleTonight: %v", err)
	}

	found, ok := findByName(results, "Vega")
	if !ok {
		t.Fatalf("expected Vega in results, got %+v", results)
	}

	got := best(t, found)

	if got.PeakTime.IsZero() {
		t.Fatal("expected a non-zero PeakTime")
	}

	if got.TransitTime.IsZero() {
		t.Skip("true transit fell outside tonight's window for this fixture/date — nothing to cross-check")
	}

	diff := got.PeakTime.Sub(got.TransitTime)
	if diff < 0 {
		diff = -diff
	}

	if diff > unit.Minutes(1) {
		t.Errorf("PeakTime (%v) and TransitTime (%v) differ by %v, want <1 min when both are populated",
			got.PeakTime, got.TransitTime, diff)
	}
}

// TestVisibleTonight_MidnightNightOrdersDawnAfterDusk is a regression test
// for a real bug found via live testing: an earlier version searched the
// same [night, night+24h) window for both dusk and dawn independently.
// When night was local midnight, the first dawn found in that window was
// that same morning's — before dusk, not after it — silently producing an
// inverted [start, end) that made every real candidate (confirmed live:
// ~150 of them, including Sirius) evaluate as never visible, with no
// error surfaced. testNight (noon UTC) never exercised this path, since
// noon always falls between a morning's dawn and that evening's dusk.
// Local midnight is inside a night, and VisibleTonight now plans that one,
// the night NightOf returns: dusk the evening before, dawn that morning.
func TestVisibleTonight_MidnightNightOrdersDawnAfterDusk(t *testing.T) {
	t.Parallel()

	// Local midnight at Quinta Calixto (UTC-3) on 2026-08-01 is 2026-08-01T03:00:00Z.
	midnightNight := epoch.Date(2026, time.August, 1, 3, 0, 0, 0, time.UTC)

	sources := []resolve.BrightObjectSearcher{&mockBrightSource{targets: []resolve.Target{sirius}}}

	results, err := plan.VisibleTonight(context.Background(), quintaCalixtoSite(t), midnightNight, sources, ephemeris.Default(), 2)
	if err != nil {
		t.Fatalf("VisibleTonight: %v", err)
	}

	if _, ok := findByName(results, "Sirius"); !ok {
		t.Fatalf("expected Sirius visible when night is local midnight, got %+v", results)
	}
}

// TestVisibleTonight_PeakBelowTheAstronomicalHorizon is #551. Quinta Calixto
// sits at 835 m, so its windows are found against a horizon dipped to
// −0.848°, and a star at Dec +68.37° culminates there at about −0.9°
// geometric — inside a window, but below 0° apparent. Airmass is undefined
// below 0°, and its refusal used to fail the whole call ("result is
// incomplete") along with the six objects that were fine.
func TestVisibleTonight_PeakBelowTheAstronomicalHorizon(t *testing.T) {
	t.Parallel()

	grazer := resolve.Target{
		ID: "grazer", Name: "Grazer", Kind: resolve.KindStar,
		Coord:    coord.NewICRS(angle.Deg(311), angle.Deg(68.37)),
		HasCoord: true, VMag: -1.0, HasVMag: true, Catalog: "test",
	}

	// A dipped horizon is the case under test, so the site looks down on its
	// horizon from its own height: a height alone dips nothing (#1185).
	base := quintaCalixtoSite(t)

	loc := base.Location()

	site, err := plan.NewSite(base.Name(), loc.Lat(), loc.Lon(), loc.Height(), plan.WithHorizonHeight(base.Height()))
	if err != nil {
		t.Fatalf("NewSite: %v", err)
	}

	night := epoch.Date(2026, time.August, 1, 3, 0, 0, 0, time.UTC)
	sources := []resolve.BrightObjectSearcher{&mockBrightSource{targets: []resolve.Target{grazer}}}

	results, err := plan.VisibleTonight(context.Background(), site, night, sources, ephemeris.Default(), 8)
	if err != nil {
		t.Fatalf("VisibleTonight: %v", err)
	}

	found, ok := findByName(results, "Grazer")
	if !ok {
		t.Fatalf("Grazer clears the site's dipped horizon and is bright enough at the horizon's airmass, but was not listed")
	}

	got := best(t, found)

	if alt := got.PeakAltitude.Degrees(); alt >= 0 || alt < -site.HorizonDip().Degrees() {
		t.Fatalf("peak altitude %.3f°, want it between the dipped horizon (%.3f°) and 0°, which is the case under test",
			alt, -site.HorizonDip().Degrees())
	}

	horizon, err := defaultNight(t, site.Height()).ExtinctionToward(547.8, angle.Zero())
	if err != nil {
		t.Fatal(err)
	}

	if want := grazer.VMag + horizon; math.Abs(got.ApparentMag-want) > 1e-9 {
		t.Errorf("ApparentMag %.4f, want %.4f: the catalog magnitude extinguished at the horizon", got.ApparentMag, want)
	}
}

func TestVisibleTonight_ExcludesObjectNeverAboveHorizon(t *testing.T) {
	t.Parallel()

	sources := []resolve.BrightObjectSearcher{&mockBrightSource{targets: []resolve.Target{polaris}}}

	results, err := plan.VisibleTonight(context.Background(), quintaCalixtoSite(t), testNight, sources, ephemeris.Default(), 5)
	if err != nil {
		t.Fatalf("VisibleTonight: %v", err)
	}

	if _, ok := findByName(results, "Polaris"); ok {
		t.Fatalf("expected Polaris (never visible from Quinta Calixto) to be excluded, got %+v", results)
	}
}

func TestVisibleTonight_MoonAppearsWhenBright(t *testing.T) {
	// No star sources at all — this isolates the Moon/planet path.
	results, err := plan.VisibleTonight(context.Background(), quintaCalixtoSite(t), testNight, nil, ephemeris.Default(), -5)
	if err != nil {
		t.Fatalf("VisibleTonight: %v", err)
	}

	found := false

	for _, r := range results {
		if r.Target.Kind == resolve.KindMoon {
			found = true

			if m := best(t, r).ApparentMag; m > -5 {
				t.Errorf("Moon ApparentMag = %v, want < -5", m)
			}
		}
	}

	if !found {
		t.Error("expected the Moon (always far brighter than mag -5 when up) in the results")
	}
}

// TestVisibleTonight_NilPlanetProviderDoesNotPanic is a regression test
// for a real latent nil-pointer-panic risk: VisibleTonight's unexported
// moonNote helper reads the Moon from planetProvider directly
// (bypassing plan.NewMoon, which would have defaulted a nil provider
// itself) — calling a method on a nil interface value panics, not just
// errors. A magLimit loose enough to guarantee the Moon is a candidate
// (same bound TestVisibleTonight_MoonAppearsWhenBright uses) exercises
// moonNote's illumination/separation path, which is where the direct
// eph.Position call lives.
func TestVisibleTonight_NilPlanetProviderDoesNotPanic(t *testing.T) {
	results, err := plan.VisibleTonight(context.Background(), quintaCalixtoSite(t), testNight, nil, nil, -5)
	if err != nil {
		t.Fatalf("VisibleTonight(nil planetProvider): %v", err)
	}

	found := false

	for _, r := range results {
		if r.Target.Kind == resolve.KindMoon {
			found = true
		}
	}

	if !found {
		t.Error("expected the Moon in the results with a nil planetProvider, same as with ephemeris.Default()")
	}
}

func TestVisibleTonight_SortedByApparentMag(t *testing.T) {
	sources := []resolve.BrightObjectSearcher{&mockBrightSource{targets: []resolve.Target{sirius}}}

	results, err := plan.VisibleTonight(context.Background(), quintaCalixtoSite(t), testNight, sources, ephemeris.Default(), -1)
	if err != nil {
		t.Fatalf("VisibleTonight: %v", err)
	}

	for i := 1; i < len(results); i++ {
		if a, b := best(t, results[i-1]).ApparentMag, best(t, results[i]).ApparentMag; a > b {
			t.Errorf("results not sorted ascending by ApparentMag at index %d: %v > %v", i, a, b)
		}
	}
}

// TestVisibleTonight_ExtinctionCanPushBorderlineStarOverMagLimit is a
// regression test for a real bug found via live testing: the search
// used to check magLimit against the raw, pre-extinction magnitude, so a
// star cataloged just barely within magLimit could still appear in
// results even though its real, extinction-adjusted brightness (the
// ApparentMag actually reported) was fainter than magLimit — live testing
// at magLimit=2 surfaced results as faint as mag +8.5 this way.
// Extinction (catMag + k*airmass, with k the default air's at V, about 0.15
// mag per airmass at this 835 m site) always adds at least the zenith
// minimum, since airmass is never below 1 — so a star cataloged within 0.1
// of magLimit must always be excluded once extinction is applied, a fact
// this test exploits to stay robust without hardcoding a specific
// real-world altitude/airmass value.
func TestVisibleTonight_ExtinctionCanPushBorderlineStarOverMagLimit(t *testing.T) {
	t.Parallel()

	const magLimit = 2.0

	borderline := resolve.Target{
		ID: "borderline", Name: "Borderline Star", Kind: resolve.KindStar,
		Coord: sirius.Coord, HasCoord: true, VMag: magLimit - 0.1, HasVMag: true, Catalog: "SIMBAD",
	}

	sources := []resolve.BrightObjectSearcher{&mockBrightSource{targets: []resolve.Target{borderline}}}

	results, err := plan.VisibleTonight(context.Background(), quintaCalixtoSite(t), testNight, sources, ephemeris.Default(), magLimit)
	if err != nil {
		t.Fatalf("VisibleTonight: %v", err)
	}

	if _, ok := findByName(results, "Borderline Star"); ok {
		t.Fatalf("expected a star cataloged within extinction's minimum margin of magLimit to be excluded once extinction is applied, got %+v", results)
	}
}

// TestVisibleTonight_WithMinAltitude demonstrates the option actually
// changes behavior, not just accepted and ignored: a tight minimum
// altitude excludes Sirius's low-altitude portion of its arc, while the
// default (the visible horizon, −dip, near 0°) includes it. magLimit=2
// (rather than something closer to Sirius's own -1.46) leaves headroom for
// atmospheric extinction, which the search checks against the
// final extinction-adjusted magnitude, not the raw catalog one — a magLimit
// too close to Sirius's raw brightness would make this test's "loose"
// case flaky depending on exactly how much airmass the evaluation instant
// happens to have.
func TestVisibleTonight_WithMinAltitude(t *testing.T) {
	t.Parallel()

	sources := func() []resolve.BrightObjectSearcher {
		return []resolve.BrightObjectSearcher{&mockBrightSource{targets: []resolve.Target{sirius}}}
	}

	site := quintaCalixtoSite(t)

	loose, err := plan.VisibleTonight(context.Background(), site, testNight, sources(), ephemeris.Default(), 2)
	if err != nil {
		t.Fatalf("VisibleTonight (default threshold): %v", err)
	}

	if _, ok := findByName(loose, "Sirius"); !ok {
		t.Fatalf("expected Sirius visible at the default (near-0°) threshold, got %+v", loose)
	}

	tight, err := plan.VisibleTonight(context.Background(), site, testNight, sources(), ephemeris.Default(), 2,
		plan.WithMinAltitude(angle.Deg(80)))
	if err != nil {
		t.Fatalf("VisibleTonight (80° threshold): %v", err)
	}

	if _, ok := findByName(tight, "Sirius"); ok {
		t.Fatalf("expected an 80°-minimum-altitude threshold to exclude Sirius (never that high from Quinta Calixto), got %+v", tight)
	}

	// A minimum that is no number is the caller's mistake, found before a
	// source is asked, and not a night with every candidate missing from it.
	src := &recordingBrightSource{}

	got, err := plan.VisibleTonight(context.Background(), site, testNight, []resolve.BrightObjectSearcher{src}, ephemeris.Default(), 2,
		plan.WithMinAltitude(angle.Deg(math.NaN())))
	if !errors.Is(err, plan.ErrInvalidThreshold) || errors.Is(err, plan.ErrIncomplete) || got != nil {
		t.Errorf("VisibleTonight (NaN threshold): %+v, %v; want ErrInvalidThreshold and no result", got, err)
	}

	if !src.req.At.IsZero() {
		t.Error("VisibleTonight asked a source before it refused the NaN threshold")
	}
}

func TestVisibleTonight_EmptySourcesAndNoPlanetsStillSucceeds(t *testing.T) {
	// A very tight magLimit with no star sources and a planetProvider that
	// can't support any planet (ephemeris.Default() is Sun/Moon-only, and
	// mag -30 excludes even the Moon) should return an empty, error-free
	// result — not a panic or a spurious error.
	results, err := plan.VisibleTonight(context.Background(), quintaCalixtoSite(t), testNight, nil, ephemeris.Default(), -30)
	if err != nil {
		t.Fatalf("VisibleTonight: %v", err)
	}

	if len(results) != 0 {
		t.Errorf("expected 0 results at an impossibly bright magLimit, got %d: %+v", len(results), results)
	}
}
