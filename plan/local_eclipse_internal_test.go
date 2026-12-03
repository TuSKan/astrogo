package plan

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/atmosphere"
	"github.com/TuSKan/astrogo/coord"
	eph "github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/ephemeris/core"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/unit"
	"github.com/TuSKan/astrogo/vector"
)

// TestObscuration holds the covered fraction of the Sun's disc to the cases
// that need no lens, to the lens of two equal discs a radius apart,
// (2π/3 − √3/2)/π, and to continuity where the lens meets each other case.
func TestObscuration(t *testing.T) {
	t.Parallel()

	lens := (2*math.Pi/3 - math.Sqrt(3)/2) / math.Pi

	for _, c := range []struct {
		name           string
		sun, moon, sep float64
		want           float64
	}{
		{"apart", 1, 0.5, 2, 0},
		{"touching outside", 1, 0.5, 1.5, 0},
		{"just overlapping", 1, 0.5, 1.5 - 1e-9, 0},
		{"Moon inside, off center", 1, 0.5, 0.3, 0.25},
		{"Moon inside, touching", 1, 0.5, 0.5, 0.25},
		{"Moon just past touching inside", 1, 0.5, 0.5 + 1e-9, 0.25},
		{"Sun inside, off center", 1, 1.2, 0.1, 1},
		{"Sun inside, touching", 1, 1.2, 0.2, 1},
		{"Sun just past touching inside", 1, 1.2, 0.2 + 1e-9, 1},
		{"equal discs a radius apart", 1, 1, 1, lens},
		{"equal discs concentric", 1, 1, 0, 1},
	} {
		if got := obscuration(c.sun, c.moon, c.sep); math.Abs(got-c.want) > 1e-6 {
			t.Errorf("%s: %.9f, want %.9f", c.name, got, c.want)
		}
	}
}

// localTestSky is a localSky at site from t, over prov.
func localTestSky(t *testing.T, at epoch.Time, site *Site, prov eph.Provider) localSky {
	t.Helper()

	ctx, err := coord.NewContext(at, site.Location(), atmosphere.Refraction{})
	if err != nil {
		t.Fatal(err)
	}

	return localSky{ctx: ctx, prov: prov}
}

func mustLocalSite(t *testing.T, name string, lat, lon, height float64) *Site {
	t.Helper()

	site, err := NewSite(name, angle.LatDeg(lat), angle.LonDeg(lon), unit.Meters(height))
	if err != nil {
		t.Fatal(err)
	}

	return site
}

var errLocalTest = errors.New("local eclipse test: provider failed")

// failNear answers from Provider, but fails every Locate of body, or of any
// body when body is zero, within the given seconds of at.
type failNear struct {
	eph.Provider

	at     epoch.Time
	within float64
	body   eph.ID
}

func (p failNear) Locate(id eph.ID, t epoch.Time) (core.State, error) {
	if (p.body == 0 || id == p.body) && math.Abs(t.Sub(p.at).Seconds()) <= p.within {
		return core.State{}, errLocalTest
	}

	st, err := p.Provider.Locate(id, t)
	if err != nil {
		return core.State{}, fmt.Errorf("failNear: %w", err)
	}

	return st, nil
}

// TestContactAtNeedsOneCrossing: a bracket over which the function keeps its
// sign holds no contact, and an error anywhere in the search is returned.
func TestContactAtNeedsOneCrossing(t *testing.T) {
	t.Parallel()

	start := epoch.Date(2024, time.April, 8, 18, 0, 0, 0, time.UTC)
	bracket := Window{Start: start, End: start.Add(unit.Hours(1))}
	mid := start.Add(unit.Minutes(30))
	site := mustLocalSite(t, "Dallas", 32.78, -96.8, 150)
	sky := localTestSky(t, start, site, eph.Default())

	failAt := func(bad func(epoch.Time) bool) Evaluator {
		return func(at epoch.Time) (float64, error) {
			if bad(at) {
				return 0, errLocalTest
			}

			return at.Sub(mid).Seconds(), nil
		}
	}

	linear := failAt(func(epoch.Time) bool { return false })

	if _, err := contactAt(sky, func(epoch.Time) (float64, error) { return 1, nil }, bracket, false); !errors.Is(err, errNoContact) {
		t.Errorf("no crossing: err %v, want errNoContact", err)
	}

	for name, f := range map[string]Evaluator{
		"at the start": failAt(func(at epoch.Time) bool { return at.Equal(bracket.Start) }),
		"at the end":   failAt(func(at epoch.Time) bool { return at.Equal(bracket.End) }),
		"inside":       failAt(func(at epoch.Time) bool { return at.After(bracket.Start) && at.Before(bracket.End) }),
	} {
		if _, err := contactAt(sky, f, bracket, false); !errors.Is(err, errLocalTest) {
			t.Errorf("failing %s: err %v, want errLocalTest", name, err)
		}
	}

	failing := localTestSky(t, start, site, failNear{Provider: eph.Default(), at: mid, within: 3600})
	if _, err := contactAt(failing, linear, bracket, false); !errors.Is(err, errLocalTest) ||
		!strings.Contains(err.Error(), "the Sun: ") {
		t.Errorf("provider failing at the contact: err %v, want errLocalTest through the Sun", err)
	}

	got, err := contactAt(sky, linear, bracket, false)
	if err != nil {
		t.Fatal(err)
	}

	if d := got.Time.Sub(mid).Seconds(); math.Abs(d) > 0.001 {
		t.Errorf("contact %.4f s from the crossing, want within the solver's 0.001 s", d)
	}
}

// TestClosestApproachScansThenRefines: an error on the scan is returned as
// it is, and one in the refinement after it as the maximum's.
func TestClosestApproachScansThenRefines(t *testing.T) {
	t.Parallel()

	greatest := epoch.Date(2024, time.April, 8, 18, 17, 0, 0, time.UTC)
	closest := greatest.Add(unit.Minutes(25))
	scan := 2*localEclipseReach*60/localEclipseStep + 1

	failAfter := func(n int) Evaluator {
		calls := 0

		return func(at epoch.Time) (float64, error) {
			calls++
			if calls > n {
				return 0, errLocalTest
			}

			return math.Abs(at.Sub(closest).Seconds()), nil
		}
	}

	if _, err := closestApproach(failAfter(0), greatest); !errors.Is(err, errLocalTest) || strings.Contains(err.Error(), "maximum") {
		t.Errorf("failing on the scan: err %v, want errLocalTest, not the maximum's", err)
	}

	if _, err := closestApproach(failAfter(scan), greatest); !errors.Is(err, errLocalTest) || !strings.HasPrefix(err.Error(), "maximum: ") {
		t.Errorf("failing after the scan's %d calls: err %v, want errLocalTest as the maximum's", scan, err)
	}

	got, err := closestApproach(failAfter(math.MaxInt), greatest)
	if err != nil {
		t.Fatal(err)
	}

	if d := got.Sub(closest).Seconds(); math.Abs(d) > 0.001 {
		t.Errorf("closest approach %.4f s from the minimum, want within the solver's 0.001 s", d)
	}
}

// TestOnGridIgnoresTheLastDigits: instants a few microseconds apart land on
// the same grid point, at or before them by less than a step, in their own
// scale and display location.
func TestOnGridIgnoresTheLastDigits(t *testing.T) {
	t.Parallel()

	step := unit.Minutes(localEclipseStep)
	loc := time.FixedZone("UTC-5", -5*3600)
	at := epoch.Date(2024, time.April, 8, 14, 17, 23, 0, time.UTC).In(loc)

	a, b := onGrid(at, step), onGrid(at.Add(unit.Seconds(5e-6)), step)

	if !a.Equal(b) {
		t.Errorf("onGrid moved by %.3g s for an instant 5 µs later", b.Sub(a).Seconds())
	}

	if d := at.Sub(a).Seconds(); d < 0 || d >= step.Seconds() {
		t.Errorf("onGrid %.3f s before the instant, want [0, %v)", d, step.Seconds())
	}

	if a.Scale() != at.Scale() || a.Location() != loc {
		t.Errorf("onGrid in %v at %v, want %v at %v", a.Scale(), a.Location(), at.Scale(), loc)
	}
}

// TestSunUpDuring: the Sun counts as up when it stands above the threshold
// at a contact or at the maximum, or, when at none of them, at its highest
// between the contacts, found by search.
func TestSunUpDuring(t *testing.T) {
	t.Parallel()

	site := mustLocalSite(t, "Gulf of Guinea", 0, 0, 0)
	threshold := site.SunRiseSetThreshold()
	below := angle.Deg(-10)

	around := func(center epoch.Time, alt angle.Angle) LocalSolarEclipse {
		return LocalSolarEclipse{
			C1:      EclipseContact{Time: center.Add(unit.Hours(-1)), Altitude: alt},
			Maximum: EclipseContact{Time: center, Altitude: alt},
			C4:      EclipseContact{Time: center.Add(unit.Hours(1)), Altitude: alt},
		}
	}

	noon := epoch.Date(2026, time.March, 20, 12, 7, 0, 0, time.UTC)
	midnight := noon.Add(unit.Hours(12))
	failing := failNear{Provider: eph.Default(), at: noon, within: 1e6}

	for _, c := range []struct {
		name string
		e    LocalSolarEclipse
		prov eph.Provider
		want bool
	}{
		{"up at a contact, no search", around(noon, angle.Deg(10)), failing, true},
		{"up only between the contacts", around(noon, below), eph.Default(), true},
		{"down throughout", around(midnight, below), eph.Default(), false},
	} {
		got, err := sunUpDuring(localTestSky(t, c.e.Maximum.Time, site, c.prov), c.e, threshold)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)

			continue
		}

		if got != c.want {
			t.Errorf("%s: up %v, want %v", c.name, got, c.want)
		}
	}

	_, err := sunUpDuring(localTestSky(t, noon, site, failing), around(noon, below), threshold)
	if !errors.Is(err, errLocalTest) || !strings.HasPrefix(err.Error(), "the Sun's highest: ") {
		t.Errorf("provider failing in the search: err %v, want errLocalTest as the Sun's highest", err)
	}
}

// juneEclipse2021 is the annular eclipse of 2021-06-10 as SolarEclipses
// finds it, which rose eclipsed over the Great Lakes.
func juneEclipse2021(t *testing.T) EclipseEvent {
	t.Helper()

	global, err := SolarEclipses(Window{
		Start: epoch.Date(2021, time.June, 9, 0, 0, 0, 0, time.UTC),
		End:   epoch.Date(2021, time.June, 11, 0, 0, 0, 0, time.UTC),
	}, eph.Default())
	if err != nil {
		t.Fatal(err)
	}

	if len(global) != 1 {
		t.Fatalf("SolarEclipses on 2021-06-10: %d, want 1", len(global))
	}

	return global[0]
}

// TestLocalSolarEclipseLeavesOutOneBelowTheHorizon: at 44° N 104° W the
// discs of 2021-06-10 overlap, to a magnitude of 0.96, while the Sun is still
// below the horizon, and the eclipse is over before it rises.
func TestLocalSolarEclipseLeavesOutOneBelowTheHorizon(t *testing.T) {
	t.Parallel()

	site := mustLocalSite(t, "South Dakota", 44, -104, 0)

	local, up, err := localSolarEclipse(juneEclipse2021(t), site, eph.Default())
	if err != nil {
		t.Fatal(err)
	}

	if up {
		t.Errorf("up, want the Sun below %v throughout", site.SunRiseSetThreshold())
	}

	if local.Magnitude < 0.9 {
		t.Errorf("magnitude %.3f, want the discs overlapping, above 0.9", local.Magnitude)
	}

	for name, c := range map[string]EclipseContact{"first contact": local.C1, "maximum": local.Maximum, "last contact": local.C4} {
		if c.Altitude >= site.SunRiseSetThreshold() {
			t.Errorf("%s: the Sun at %.2f°, want below %.2f°", name, c.Altitude.Degrees(), site.SunRiseSetThreshold().Degrees())
		}
	}

	day := Window{Start: epoch.Date(2021, time.June, 10, 0, 0, 0, 0, time.UTC), End: epoch.Date(2021, time.June, 11, 0, 0, 0, 0, time.UTC)}

	got, err := LocalSolarEclipses(site, day, nil)
	if err != nil {
		t.Fatal(err)
	}

	if len(got) != 0 {
		t.Errorf("LocalSolarEclipses: %d eclipses, want none", len(got))
	}
}

// TestLocalSolarEclipsesWrapsEachStage fails the provider near each instant
// LocalSolarEclipses evaluates at in turn, and requires the failure back,
// wrapped by the stage that met it.
func TestLocalSolarEclipsesWrapsEachStage(t *testing.T) {
	t.Parallel()

	site := mustLocalSite(t, "Dallas", 32.78, -96.8, 150)
	day := Window{Start: epoch.Date(2024, time.April, 8, 0, 0, 0, 0, time.UTC), End: epoch.Date(2024, time.April, 9, 0, 0, 0, 0, time.UTC)}

	all, err := LocalSolarEclipses(site, day, nil)
	if err != nil {
		t.Fatal(err)
	}

	if len(all) != 1 || all[0].C2 == nil || all[0].C3 == nil {
		t.Fatalf("Dallas on 2024-04-08: %+v, want one total eclipse", all)
	}

	e := all[0]
	scan := onGrid(e.Eclipse.Time.Add(unit.Hours(-localEclipseReach)), unit.Minutes(localEclipseStep))
	eclipse := "plan: local solar eclipses: the eclipse of "

	for _, c := range []struct {
		name string
		prov failNear
		want []string
	}{
		{"everywhere", failNear{at: e.Maximum.Time, within: 1e7}, []string{"plan: local solar eclipses: "}},
		{"on the scan", failNear{at: scan, within: 2}, []string{eclipse, ": the Sun: "}},
		{"at the maximum", failNear{at: e.Maximum.Time, within: 2}, []string{eclipse, ": maximum: "}},
		{"at the first contact", failNear{at: e.C1.Time, within: 2}, []string{eclipse, ": first contact: ", ": the Sun: "}},
		{"at the first contact, the Moon", failNear{at: e.C1.Time, within: 2, body: eph.Moon}, []string{eclipse, ": first contact: ", ": the Moon: "}},
		{"at the last contact", failNear{at: e.C4.Time, within: 2}, []string{eclipse, ": last contact: "}},
		{"at the second contact", failNear{at: e.C2.Time, within: 2, body: eph.Moon}, []string{eclipse, ": second contact: "}},
		{"at the third contact", failNear{at: e.C3.Time, within: 2, body: eph.Moon}, []string{eclipse, ": third contact: "}},
	} {
		prov := c.prov
		prov.Provider = eph.Default()

		_, err := LocalSolarEclipses(site, day, prov)
		if !errors.Is(err, errLocalTest) {
			t.Errorf("failing %s: err %v, want errLocalTest", c.name, err)

			continue
		}

		for _, w := range c.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("failing %s: %q, want it wrapped by %q", c.name, err, w)
			}
		}
	}
}

// canonDiscs are the Sun's radius and the Moon's two, in radians, sized from
// d's distances by the values NASA's Five Millennium Canon publishes: the Sun
// 959.63″ at one astronomical unit (149,597,870.7 km), and the Moon 0.2725076
// and 0.2722810 of WGS 84's 6378.137 km equatorial radius. They are typed
// here rather than read from the package, so a changed constant fails.
func canonDiscs(d localDiscs) (sun, outer, inner float64) {
	moonKm := d.moon.Norm() * 149597870.7

	return math.Asin(math.Sin(959.63/206264.80624709636) / d.sun.Norm()),
		math.Asin(0.2725076 * 6378.137 / moonKm),
		math.Asin(0.2722810 * 6378.137 / moonKm)
}

// TestLocalContactPointsLieOnBothLimbs walks each contact's position angle
// out from the Sun's center by the Sun's radius, and requires that point of
// the Sun's limb to lie on the Moon's limb too, at the radius each contact is
// sized by: a total eclipse's second and third contacts opposite the Moon's
// center, an annular one's toward it. At the maximum the position angle
// points at the Moon's center, and the magnitude is the share of the Sun's
// diameter the Moon's disc covers along that line.
func TestLocalContactPointsLieOnBothLimbs(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name        string
		lat, lon, h float64
		year        int
		month       time.Month
		day         int
		kind        EclipseKind
	}{
		{"Dallas", 32.78, -96.8, 150, 2024, time.April, 8, EclipseTotal},
		{"Albuquerque", 35.08, -106.65, 1520, 2023, time.October, 14, EclipseAnnular},
		{"New York", 40.71, -74.01, 10, 2024, time.April, 8, EclipsePartial},
	} {
		site := mustLocalSite(t, c.name, c.lat, c.lon, c.h)
		start := epoch.Date(c.year, c.month, c.day, 0, 0, 0, 0, time.UTC)

		got, err := LocalSolarEclipses(site, Window{Start: start, End: start.Add(unit.Days(1))}, nil)
		if err != nil {
			t.Fatal(err)
		}

		if len(got) != 1 || got[0].Kind != c.kind {
			t.Fatalf("%s: %+v, want one %v eclipse", c.name, got, c.kind)
		}

		e := got[0]

		contacts := map[string]struct {
			c     *EclipseContact
			inner bool
		}{"first": {&e.C1, false}, "last": {&e.C4, false}, "second": {e.C2, true}, "third": {e.C3, true}}

		for name, k := range contacts {
			if k.c == nil {
				if c.kind != EclipsePartial {
					t.Errorf("%s: no %s contact", c.name, name)
				}

				continue
			}

			d, err := localTestSky(t, k.c.Time, site, eph.Default()).at(k.c.Time)
			if err != nil {
				t.Fatal(err)
			}

			sunRadius, moonRadius, inner := canonDiscs(d)
			if k.inner {
				moonRadius = inner
			}

			if off := angleBetweenVectors(limbPoint(d, k.c.Time, k.c.PositionAngle, sunRadius), d.moon) - moonRadius; math.Abs(off) > 1e-8 {
				t.Errorf("%s %s contact: the Sun's limb at %.2f° is %.3g″ off the Moon's", c.name, name,
					k.c.PositionAngle.Degrees(), off*180/math.Pi*3600)
			}
		}

		d, err := localTestSky(t, e.Maximum.Time, site, eph.Default()).at(e.Maximum.Time)
		if err != nil {
			t.Fatal(err)
		}

		sep := angleBetweenVectors(d.sun, d.moon)

		toward := limbPoint(d, e.Maximum.Time, e.Maximum.PositionAngle, sep)
		if off := angleBetweenVectors(toward, d.moon); off > 1e-3*sep {
			t.Errorf("%s maximum: %.3g″ along %.2f° from the Sun misses the Moon's center by %.3g″", c.name,
				sep*180/math.Pi*3600, e.Maximum.PositionAngle.Degrees(), off*180/math.Pi*3600)
		}

		// A fresh Context against the one LocalSolarEclipses moves with
		// SetTime: 1e-8 of the Sun's diameter is 0.02 mas.
		sunRadius, outer, _ := canonDiscs(d)
		if want := (sunRadius + outer - sep) / (2 * sunRadius); math.Abs(e.Magnitude-want) > 1e-8 {
			t.Errorf("%s maximum: magnitude %.12f, want %.12f", c.name, e.Magnitude, want)
		}
	}
}

// limbPoint is the direction r radians from the Sun's center in d toward
// position angle pa, measured from the true pole of t's date through east.
func limbPoint(d localDiscs, t epoch.Time, pa angle.Angle, r float64) vector.Vec3 {
	s := d.sun.Unit()
	east := truePole(t).Cross(s).Unit()
	north := s.Cross(east)
	dir := north.MulScalar(math.Cos(pa.Radians())).Add(east.MulScalar(math.Sin(pa.Radians())))

	return s.MulScalar(math.Cos(r)).Add(dir.MulScalar(math.Sin(r)))
}

// failLater answers from Provider until it fails: from request number from
// of one body at the instant at, when from is positive, or from Locate call
// number after+1, when after is.
type failLater struct {
	eph.Provider

	at    epoch.Time
	from  int
	after int
	calls *int
	atAt  map[eph.ID]int
}

func (p failLater) Locate(id eph.ID, t epoch.Time) (core.State, error) {
	*p.calls++

	if t.Equal(p.at) {
		p.atAt[id]++
		if p.from > 0 && p.atAt[id] >= p.from {
			return core.State{}, errLocalTest
		}
	}

	if p.after > 0 && *p.calls > p.after {
		return core.State{}, errLocalTest
	}

	st, err := p.Provider.Locate(id, t)
	if err != nil {
		return core.State{}, fmt.Errorf("failLater: %w", err)
	}

	return st, nil
}

func newFailLater(at epoch.Time, from, after int) failLater {
	return failLater{Provider: eph.Default(), at: at, from: from, after: after, calls: new(int), atAt: map[eph.ID]int{}}
}

// TestLocalSolarEclipseReturnsLateErrors fails the provider where only the
// last stages ask it: describing the maximum once the search has found it,
// which asks for the bodies at an instant the search and the contacts' brackets
// ask for too, so each of those requests is failed in turn; and searching for
// the Sun's highest when it is up at no contact, the last call of all.
func TestLocalSolarEclipseReturnsLateErrors(t *testing.T) {
	t.Parallel()

	dallas := mustLocalSite(t, "Dallas", 32.78, -96.8, 150)
	day := Window{Start: epoch.Date(2024, time.April, 8, 0, 0, 0, 0, time.UTC), End: epoch.Date(2024, time.April, 9, 0, 0, 0, 0, time.UTC)}

	all, err := LocalSolarEclipses(dallas, day, nil)
	if err != nil || len(all) != 1 {
		t.Fatalf("Dallas on 2024-04-08: %d eclipses, %v", len(all), err)
	}

	maxTime := all[0].Maximum.Time

	counting := newFailLater(maxTime, 0, 0)
	if _, _, err := localSolarEclipse(all[0].Eclipse, dallas, counting); err != nil {
		t.Fatal(err)
	}

	described := false

	for from := 1; from <= counting.atAt[eph.Earth]; from++ {
		_, _, err := localSolarEclipse(all[0].Eclipse, dallas, failLater{
			Provider: eph.Default(), at: maxTime, from: from, calls: new(int), atAt: map[eph.ID]int{},
		})
		if !errors.Is(err, errLocalTest) {
			t.Fatalf("failing request %d at the maximum: err %v, want errLocalTest", from, err)
		}

		if !strings.Contains(err.Error(), "maximum") && !strings.Contains(err.Error(), "contact") {
			described = true
		}
	}

	if !described {
		t.Errorf("no failure of the %d requests at the maximum came from describing it", counting.atAt[eph.Earth])
	}

	dakota := mustLocalSite(t, "South Dakota", 44, -104, 0)
	june := juneEclipse2021(t)

	counting = newFailLater(epoch.Time{}, 0, 0)
	if _, _, err := localSolarEclipse(june, dakota, counting); err != nil {
		t.Fatal(err)
	}

	_, _, err = localSolarEclipse(june, dakota, newFailLater(epoch.Time{}, 0, *counting.calls-1))
	if !errors.Is(err, errLocalTest) || !strings.HasPrefix(err.Error(), "the Sun's highest: ") {
		t.Errorf("failing the last of %d calls: err %v, want errLocalTest as the Sun's highest", *counting.calls, err)
	}
}

// TestLocalSolarEclipseRefusesANonFiniteEclipse: the site's context is built
// at the eclipse's instant, and a non-finite one is refused there.
func TestLocalSolarEclipseRefusesANonFiniteEclipse(t *testing.T) {
	t.Parallel()

	site := mustLocalSite(t, "Dallas", 32.78, -96.8, 150)
	e := EclipseEvent{Time: epoch.FromJD(math.NaN(), epoch.UTC)}

	_, _, err := localSolarEclipse(e, site, eph.Default())
	if !errors.Is(err, coord.ErrNotFinite) || !strings.HasPrefix(err.Error(), "the site's context: ") {
		t.Errorf("eclipse at JD NaN: err %v, want coord.ErrNotFinite as the site's context", err)
	}
}
