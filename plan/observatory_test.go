package plan

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/atmosphere"
	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/internal/testutil"
	"github.com/TuSKan/astrogo/remote"
	"github.com/TuSKan/astrogo/unit"

	"github.com/TuSKan/astrogo/epoch"
)

func TestNewSite(t *testing.T) {
	loc, _ := coord.NewGeodetic(angle.LatDeg(45), angle.LonDeg(10), 500)
	tz, _ := time.LoadLocation("Europe/Rome")
	horizon := angle.Deg(20)

	site, err := NewSite("My Observatory", loc.Lat(), loc.Lon(), loc.Height(), WithHorizon(horizon), WithTimeZone(tz))
	testutil.AssertNoError(t, err)

	testutil.AssertEqual(t, "Name", site.Name(), "My Observatory")
	testutil.AssertEqual(t, "Longitude", site.Longitude().Degrees(), 10.0)
	testutil.AssertEqual(t, "Latitude", site.Latitude().Degrees(), 45.0)
	testutil.AssertEqual(t, "Height", site.Height().Meters(), 500.0)
	testutil.AssertEqual(t, "Horizon", site.Horizon().Degrees(), 20.0)
	testutil.AssertEqual(t, "TimeZone", site.TimeZone().String(), "Europe/Rome")
}

// TestNewSiteKeepsItsLocation: a Site reports the latitude, longitude and
// height of the location it was built from.
func TestNewSiteKeepsItsLocation(t *testing.T) {
	site, err := NewSite("Quinta Calixto", angle.LatDeg(-22.528478), angle.LonDeg(-46.473002), unit.Meters(835.05))
	testutil.AssertNoError(t, err)

	testutil.AssertEqual(t, "Name", site.Name(), "Quinta Calixto")
	testutil.AssertEqual(t, "Latitude", site.Latitude().Degrees(), -22.528478)
	testutil.AssertEqual(t, "Longitude", site.Longitude().Degrees(), -46.473002)
	testutil.AssertEqual(t, "Height", site.Height().Meters(), 835.05)
}

// TestNewSiteFromAddress_Offline confirms remote.SetOffline's ErrOffline
// surfaces through NewSiteFromAddress rather than being swallowed — the
// same offline-mode gate every other remote.KindAPI caller respects.
func TestNewSiteFromAddress_Offline(t *testing.T) {
	t.Cleanup(remote.Capture(remote.Nominatim).Restore)
	remote.SetOffline(true)

	_, err := NewSiteFromAddress(context.Background(), "Quinta Calixto", "Extrema, MG, Brazil")
	if !errors.Is(err, remote.ErrOffline) {
		t.Errorf("NewSiteFromAddress while offline: got %v, want wrapping remote.ErrOffline", err)
	}
}

// jsonServer starts an httptest.Server that always responds with body as a
// JSON payload — the same offline-mock shape catalog/sbdb's own tests use
// (remote.SetURL pointed at a local server instead of the real endpoint).
func jsonServer(t *testing.T, body string) *httptest.Server {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		if _, err := fmt.Fprint(w, body); err != nil {
			t.Errorf("failed to write response: %v", err)
		}
	}))
	t.Cleanup(srv.Close)

	return srv
}

// TestNewSiteFromAddress_Success exercises the full geocode + elevation
// round trip against mocked Nominatim/Open-Elevation responses — the real
// live services are covered separately by the network-tagged
// TestNewSiteFromAddress_Live.
func TestNewSiteFromAddress_Success(t *testing.T) {
	geo := jsonServer(t, `[{"lat":"-22.528478","lon":"-46.473002"}]`)
	elev := jsonServer(t, `{"results":[{"elevation":835.05}]}`)

	t.Cleanup(remote.Capture(remote.Nominatim, remote.OpenElevation).Restore)

	if err := remote.SetURL(remote.Nominatim, geo.URL); err != nil {
		t.Fatal(err)
	}

	if err := remote.SetURL(remote.OpenElevation, elev.URL); err != nil {
		t.Fatal(err)
	}

	site, err := NewSiteFromAddress(context.Background(), "Quinta Calixto", "Extrema, MG, Brazil")
	if err != nil {
		t.Fatalf("NewSiteFromAddress: %v", err)
	}

	testutil.AssertEqual(t, "Name", site.Name(), "Quinta Calixto")
	testutil.AssertEqual(t, "Latitude", site.Latitude().Degrees(), -22.528478)
	testutil.AssertEqual(t, "Longitude", site.Longitude().Degrees(), -46.473002)
	testutil.AssertEqual(t, "Height", site.Height().Meters(), 835.05)
}

// TestNewSiteFromAddress_NoResult confirms ErrGeocodeNoResult surfaces
// whether the empty result comes from Nominatim (no match for the address)
// or from Open-Elevation (no elevation for otherwise-valid coordinates).
func TestNewSiteFromAddress_NoResult(t *testing.T) {
	cases := []struct {
		name           string
		geocodeBody    string
		elevationBody  string
		skipElevServer bool
	}{
		{"GeocodeEmpty", `[]`, "", true},
		{"ElevationEmpty", `[{"lat":"-22.528478","lon":"-46.473002"}]`, `{"results":[]}`, false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			geo := jsonServer(t, c.geocodeBody)

			t.Cleanup(remote.Capture(remote.Nominatim, remote.OpenElevation).Restore)

			if err := remote.SetURL(remote.Nominatim, geo.URL); err != nil {
				t.Fatal(err)
			}

			if !c.skipElevServer {
				elev := jsonServer(t, c.elevationBody)
				if err := remote.SetURL(remote.OpenElevation, elev.URL); err != nil {
					t.Fatal(err)
				}
			}

			_, err := NewSiteFromAddress(context.Background(), "Nowhere", "a place that doesn't exist")
			if !errors.Is(err, ErrGeocodeNoResult) {
				t.Errorf("got %v, want wrapping ErrGeocodeNoResult", err)
			}
		})
	}
}

// TestNewSiteFromAddress_BadCoordinates confirms a malformed lat/lon in
// Nominatim's response surfaces as an error rather than a silently-zeroed
// coordinate.
func TestNewSiteFromAddress_BadCoordinates(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"BadLatitude", `[{"lat":"not-a-number","lon":"-46.473002"}]`},
		{"BadLongitude", `[{"lat":"-22.528478","lon":"not-a-number"}]`},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			geo := jsonServer(t, c.body)

			t.Cleanup(remote.Capture(remote.Nominatim).Restore)

			if err := remote.SetURL(remote.Nominatim, geo.URL); err != nil {
				t.Fatal(err)
			}

			if _, err := NewSiteFromAddress(context.Background(), "Bad", "somewhere"); err == nil {
				t.Error("expected a parse error for a non-numeric coordinate")
			}
		})
	}
}

func TestDefaultTimeZone(t *testing.T) {
	loc, _ := coord.NewGeodetic(angle.LatDeg(0), angle.LonDeg(0), 0)
	site, _ := NewSite("UTC Site", loc.Lat(), loc.Lon(), loc.Height())

	testutil.AssertEqual(t, "Default TZ", site.TimeZone().String(), "UTC")
}

func TestInvalidHorizon(t *testing.T) {
	loc, _ := coord.NewGeodetic(angle.LatDeg(0), angle.LonDeg(0), 0)

	_, err := NewSite("Bad Horizon", loc.Lat(), loc.Lon(), loc.Height(), WithHorizon(angle.Deg(100)))
	if !errors.Is(err, ErrInvalidHorizon) {
		t.Errorf("Expected ErrInvalidHorizon, got %v", err)
	}

	_, err = NewSite("Bad Horizon Low", loc.Lat(), loc.Lon(), loc.Height(), WithHorizon(angle.Deg(-95)))
	if !errors.Is(err, ErrInvalidHorizon) {
		t.Errorf("Expected ErrInvalidHorizon, got %v", err)
	}
}

// TestNewSiteRefusesAnImpossibleLocation: a latitude past the pole, or a
// height that is not a number, is coord.NewGeodetic's error, named for the
// site.
func TestNewSiteRefusesAnImpossibleLocation(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		lat    float64
		height unit.Length
		want   error
	}{
		{"past the pole", 91, unit.Meters(0), coord.ErrLatitudeRange},
		{"no height", 45, unit.Meters(math.NaN()), coord.ErrNotFinite},
	} {
		_, err := NewSite(tc.name, angle.LatDeg(tc.lat), angle.LonDeg(10), tc.height)
		if !errors.Is(err, tc.want) || !strings.Contains(fmt.Sprint(err), tc.name) {
			t.Errorf("%s: NewSite error %v, want %v naming the site", tc.name, err, tc.want)
		}
	}
}

func TestString(t *testing.T) {
	loc, _ := coord.NewGeodetic(angle.LatDeg(45), angle.LonDeg(10), 500)
	site, _ := NewSite("Test", loc.Lat(), loc.Lon(), loc.Height(), WithHorizon(angle.Deg(20)))

	s := site.String()
	if s == "" {
		t.Error("String() returned empty")
	}
}

func TestSiteEqual(t *testing.T) {
	loc, _ := coord.NewGeodetic(angle.LatDeg(45), angle.LonDeg(10), 500)
	a, _ := NewSite("Test", loc.Lat(), loc.Lon(), loc.Height(), WithHorizon(angle.Deg(20)))
	b, _ := NewSite("Test", loc.Lat(), loc.Lon(), loc.Height(), WithHorizon(angle.Deg(20)))
	c, _ := NewSite("Other", loc.Lat(), loc.Lon(), loc.Height(), WithHorizon(angle.Deg(20)))

	if !a.Equal(b) {
		t.Error("identical sites should be equal")
	}

	if a.Equal(c) {
		t.Error("sites with different names should not be equal")
	}
}

func TestWithHorizon(t *testing.T) {
	loc, _ := coord.NewGeodetic(angle.LatDeg(0), angle.LonDeg(0), 0)
	site, _ := NewSite("Test", loc.Lat(), loc.Lon(), loc.Height())

	s2, err := site.WithHorizon(angle.Deg(15))
	testutil.AssertNoError(t, err)
	testutil.AssertNear(t, "WithHorizon", s2.Horizon().Degrees(), 15.0, 1e-12)

	// Invalid horizon should fail
	_, err = site.WithHorizon(angle.Deg(100))
	testutil.AssertError(t, err)

	// The limits themselves are valid.
	for _, deg := range []float64{-90, 90} {
		_, err = site.WithHorizon(angle.Deg(deg))
		testutil.AssertNoError(t, err)
	}
}

// TestHorizonAt_FallsBackToScalar confirms HorizonAt returns the plain
// scalar Horizon() at every azimuth when no profile was set — the
// zero-value (nil HorizonProfile) case every existing Site already has.
func TestHorizonAt_FallsBackToScalar(t *testing.T) {
	loc, _ := coord.NewGeodetic(angle.LatDeg(0), angle.LonDeg(0), 0)
	site, _ := NewSite("Test", loc.Lat(), loc.Lon(), loc.Height(), WithHorizon(angle.Deg(12)))

	if site.HorizonProfile() != nil {
		t.Errorf("HorizonProfile() = %v, want nil (none set)", site.HorizonProfile())
	}

	for _, az := range []float64{0, 90, 180, 270, 359} {
		got := site.HorizonAt(angle.Deg(az)).Degrees()
		if math.Abs(got-12) > 1e-12 {
			t.Errorf("HorizonAt(%g°) = %v, want 12 (scalar fallback)", az, got)
		}
	}
}

// TestHorizonAt_ProfileWinsOverScalar confirms a set profile takes
// precedence over the scalar Horizon() wherever HorizonAt is consulted.
func TestHorizonAt_ProfileWinsOverScalar(t *testing.T) {
	loc, _ := coord.NewGeodetic(angle.LatDeg(0), angle.LonDeg(0), 0)

	// A ridge blocking the eastern sky to 30°, clear (0°) everywhere else.
	profile := func(az angle.Angle) angle.Angle {
		if az.Degrees() >= 45 && az.Degrees() <= 135 {
			return angle.Deg(30)
		}

		return angle.Zero()
	}

	site, _ := NewSite("Test", loc.Lat(), loc.Lon(), loc.Height(), WithHorizon(angle.Deg(5)), WithHorizonProfile(profile))

	if got := site.HorizonAt(angle.Deg(90)).Degrees(); math.Abs(got-30) > 1e-12 {
		t.Errorf("HorizonAt(90°) = %v, want 30 (profile, not the 5° scalar)", got)
	}

	if got := site.HorizonAt(angle.Deg(270)).Degrees(); math.Abs(got-0) > 1e-12 {
		t.Errorf("HorizonAt(270°) = %v, want 0 (profile, not the 5° scalar)", got)
	}

	// The plain scalar accessor is untouched by the profile.
	if got := site.Horizon().Degrees(); math.Abs(got-5) > 1e-12 {
		t.Errorf("Horizon() = %v, want 5 (unchanged scalar)", got)
	}
}

// TestHorizonProfile_SurvivesCopyConstructors is a regression test for the
// class of bug where a new Site field is silently dropped by one of the
// two copy-with methods — both WithHorizon and WithTimeZone must carry the
// profile forward. TestSiteCopiesCarryEveryField checks every other field.
func TestHorizonProfile_SurvivesCopyConstructors(t *testing.T) {
	loc, _ := coord.NewGeodetic(angle.LatDeg(0), angle.LonDeg(0), 0)
	profile := func(angle.Angle) angle.Angle { return angle.Deg(7) }

	site, _ := NewSite("Test", loc.Lat(), loc.Lon(), loc.Height(), WithHorizonProfile(profile))
	if site.HorizonProfile() == nil {
		t.Fatal("HorizonProfile() = nil right after construction, want the set profile")
	}

	viaHorizon, err := site.WithHorizon(angle.Deg(3))
	testutil.AssertNoError(t, err)

	if viaHorizon.HorizonProfile() == nil {
		t.Error("WithHorizon dropped the horizon profile")
	} else if got := viaHorizon.HorizonAt(angle.Zero()).Degrees(); math.Abs(got-7) > 1e-12 {
		t.Errorf("WithHorizon-copied HorizonAt(0°) = %v, want 7 (from the surviving profile)", got)
	}

	tz, _ := time.LoadLocation("Europe/Rome")
	viaTimeZone := site.WithTimeZone(tz)

	if viaTimeZone.HorizonProfile() == nil {
		t.Error("WithTimeZone dropped the horizon profile")
	} else if got := viaTimeZone.HorizonAt(angle.Zero()).Degrees(); math.Abs(got-7) > 1e-12 {
		t.Errorf("WithTimeZone-copied HorizonAt(0°) = %v, want 7 (from the surviving profile)", got)
	}
}

// TestSiteCopiesCarryEveryField: WithHorizon and WithTimeZone change the field
// they name and no other. Each used to list the fields it carried, and dropped
// the height above the horizon, so choosing a time zone moved a summit's
// sunrise. The site here sets every field, and the test fails if one is zero,
// so a field added to Site has to be set here and is then checked.
func TestSiteCopiesCarryEveryField(t *testing.T) {
	t.Parallel()

	site, err := NewSite("Summit", angle.LatDeg(19.8263), angle.LonDeg(-155.47441), unit.Meters(4145),
		WithHorizon(angle.Deg(2)),
		WithHorizonProfile(func(angle.Angle) angle.Angle { return angle.Deg(7) }),
		WithHorizonRefraction(atmosphere.Refraction{Pressure: 1010, Temperature: 10}),
		WithHorizonHeight(unit.Meters(4145)),
		WithTimeZone(time.FixedZone("HST", -10*3600)),
		WithMPCCode("568"),
		WithSiteAliases("Keck", "Subaru"))
	if err != nil {
		t.Fatalf("NewSite: %v", err)
	}

	fields := reflect.ValueOf(*site)
	for i := range fields.NumField() {
		if fields.Field(i).IsZero() {
			t.Fatalf("the site leaves %s unset, so this test cannot see a copy drop it", fields.Type().Field(i).Name)
		}
	}

	before := *site

	viaHorizon, err := site.WithHorizon(angle.Deg(5))
	if err != nil {
		t.Fatalf("WithHorizon: %v", err)
	}

	utc := site.WithTimeZone(time.UTC)

	if site.horizon != before.horizon || site.timeZone != before.timeZone {
		t.Errorf("a copy changed the site it was made from: horizon %v, zone %v", site.horizon, site.timeZone)
	}

	if got := viaHorizon.horizon.Degrees(); got != 5 {
		t.Errorf("WithHorizon(5°) set a horizon of %v°", got)
	}

	if utc.timeZone != time.UTC {
		t.Errorf("WithTimeZone(UTC) set the zone %v", utc.timeZone)
	}

	for _, c := range []struct {
		method string
		got    *Site
		want   func(*Site) // makes the one change the method is for
	}{
		{"WithHorizon", viaHorizon, func(s *Site) { s.horizon = viaHorizon.horizon }},
		{"WithTimeZone", utc, func(s *Site) { s.timeZone = time.UTC }},
	} {
		got, want := *c.got, before
		c.want(&want)

		// Functions compare equal only when both are nil, so the profile is
		// compared by what it is, then left out of the rest.
		if reflect.ValueOf(got.horizonProfile).Pointer() != reflect.ValueOf(want.horizonProfile).Pointer() {
			t.Errorf("%s changed the horizon profile", c.method)
		}

		got.horizonProfile, want.horizonProfile = nil, nil

		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s changed more than its field:\n got %+v\nwant %+v", c.method, got, want)
		}

		if &got.aliases[0] == &site.aliases[0] {
			t.Errorf("%s shares its aliases with the site it copied", c.method)
		}

		if got.location == site.location {
			t.Errorf("%s shares its location with the site it copied", c.method)
		}
	}
}

// TestHorizonProfile_AzimuthWrap confirms a profile is consulted correctly
// right at the 0°/360° azimuth wrap boundary — a plausible off-by-wrap bug
// site for any future CSV/DEM-backed profile implementation to trip on.
func TestHorizonProfile_AzimuthWrap(t *testing.T) {
	loc, _ := coord.NewGeodetic(angle.LatDeg(0), angle.LonDeg(0), 0)

	// Blocked due north (a wrap-straddling band from 350° through 10°).
	profile := func(az angle.Angle) angle.Angle {
		d := az.Degrees()
		if d >= 350 || d <= 10 {
			return angle.Deg(25)
		}

		return angle.Zero()
	}

	site, _ := NewSite("Test", loc.Lat(), loc.Lon(), loc.Height(), WithHorizonProfile(profile))

	for _, az := range []float64{0, 5, 355, 359.9} {
		if got := site.HorizonAt(angle.Deg(az)).Degrees(); math.Abs(got-25) > 1e-9 {
			t.Errorf("HorizonAt(%g°) = %v, want 25 (inside the wrap-straddling band)", az, got)
		}
	}

	if got := site.HorizonAt(angle.Deg(180)).Degrees(); math.Abs(got-0) > 1e-12 {
		t.Errorf("HorizonAt(180°) = %v, want 0 (outside the band)", got)
	}
}

func TestLocalSiderealTime(t *testing.T) {
	// Greenwich (lon=0) at J2000.0 (2000-01-01 12:00:00 UTC = JD 2451545.0)
	// GAST at J2000.0 is approximately 18.697 hours = 280.46 degrees
	loc, _ := coord.NewGeodetic(angle.LatDeg(51.5), angle.LonDeg(0), 0) // Greenwich
	site, _ := NewSite("Greenwich", loc.Lat(), loc.Lon(), loc.Height())

	tm := epoch.FromJD(2451545.0, epoch.UTC)

	lst, err := site.LocalSiderealTime(tm)
	if err != nil {
		t.Fatalf("LocalSiderealTime failed: %v", err)
	}

	// Known GAST at J2000.0 ~280.46° ± 0.5°
	expectedDeg := 280.46
	testutil.AssertNear(t, "LST at Greenwich J2000", lst.Degrees(), expectedDeg, 0.5)
}

// TestKnownSitesTableIntegrity guards knownSites' fixed data table against
// copy-paste mistakes: no duplicate names/aliases/MPC codes and every
// coordinate in a physically valid range.
func TestKnownSitesTableIntegrity(t *testing.T) {
	seenName := make(map[string]string)
	seenCode := make(map[string]string)

	if len(knownSites) == 0 {
		t.Fatal("expected a non-empty starter list of known sites")
	}

	for _, s := range knownSites {
		if s.Name() == "" {
			t.Errorf("a knownSites entry has an empty Name")
		}

		norm := strings.ToLower(strings.ReplaceAll(s.Name(), " ", ""))
		if prev, ok := seenName[norm]; ok {
			t.Errorf("name %q collides with %q", s.Name(), prev)
		}

		seenName[norm] = s.Name()

		for _, alias := range s.Aliases() {
			an := strings.ToLower(strings.ReplaceAll(alias, " ", ""))
			if prev, ok := seenName[an]; ok {
				t.Errorf("%s: alias %q collides with %q", s.Name(), alias, prev)
			}

			seenName[an] = s.Name()
		}

		if code := s.MPCCode(); code != "" {
			if prev, ok := seenCode[code]; ok {
				t.Errorf("MPC code %q used by both %q and %q", code, prev, s.Name())
			}

			seenCode[code] = s.Name()
		}

		if lat := s.Latitude().Degrees(); lat < -90 || lat > 90 {
			t.Errorf("%s: Latitude=%v out of range [-90,90]", s.Name(), lat)
		}

		if lon := s.Longitude().Degrees(); lon < -180 || lon > 180 {
			t.Errorf("%s: Longitude=%v out of range [-180,180]", s.Name(), lon)
		}

		if h := s.Height().Meters(); h < 0 || h > 6000 {
			t.Errorf("%s: Height=%v m outside a plausible ground-observatory range", s.Name(), h)
		}
	}
}

// TestNewKnownSiteCaseAndAliasInsensitive verifies the documented matching
// behavior directly, against real entries rather than a synthetic fixture.
func TestNewKnownSiteCaseAndAliasInsensitive(t *testing.T) {
	cases := []string{"Mauna Kea", "mauna kea", "mauna_kea", "MAUNA_KEA", "Keck", "keck"}

	for _, name := range cases {
		s, err := NewKnownSite(name)
		if err != nil {
			t.Errorf("NewKnownSite(%q): %v", name, err)
			continue
		}

		if s.Name() != "Mauna Kea" {
			t.Errorf("NewKnownSite(%q).Name() = %q, want %q", name, s.Name(), "Mauna Kea")
		}
	}

	if _, err := NewKnownSite("Nonexistent Observatory"); !errors.Is(err, ErrUnknownSite) {
		t.Errorf("NewKnownSite(nonexistent) error = %v, want ErrUnknownSite", err)
	}
}

// TestKnownSiteElevationSpotChecks cross-checks a couple of well-known,
// independently-verifiable elevations, guarding against a transposed digit
// slipping through the range check above unnoticed.
func TestKnownSiteElevationSpotChecks(t *testing.T) {
	want := map[string]float64{
		"Mauna Kea": 4145,
		"Paranal":   2635,
	}

	for name, wantM := range want {
		s, err := NewKnownSite(name)
		if err != nil {
			t.Fatalf("NewKnownSite(%q): %v", name, err)
		}

		if math.Abs(s.Height().Meters()-wantM) > 1 {
			t.Errorf("%s: Height() = %v m, want %v", name, s.Height().Meters(), wantM)
		}
	}
}

// TestNewKnownSiteUnknownName verifies the ErrUnknownSite sentinel path.
func TestNewKnownSiteUnknownName(t *testing.T) {
	if _, err := NewKnownSite("Nowhere Observatory"); !errors.Is(err, ErrUnknownSite) {
		t.Errorf("NewKnownSite(unknown name) error = %v, want ErrUnknownSite", err)
	}
}

// TestNewKnownSite_WithHorizonVariant confirms a caller wanting a variant
// of a known site (e.g. a custom horizon for their own dome) can chain the
// returned *Site's own WithHorizon rather than needing NewKnownSite itself
// to accept options.
func TestNewKnownSite_WithHorizonVariant(t *testing.T) {
	base, err := NewKnownSite("Greenwich")
	if err != nil {
		t.Fatalf("NewKnownSite: %v", err)
	}

	site, err := base.WithHorizon(angle.Deg(15))
	if err != nil {
		t.Fatalf("WithHorizon: %v", err)
	}

	if site.Name() != "Greenwich" {
		t.Errorf("Name() = %q, want %q", site.Name(), "Greenwich")
	}

	if site.Latitude().Degrees() < 51 || site.Latitude().Degrees() > 52 {
		t.Errorf("Latitude() = %v, want ~51.48°", site.Latitude().Degrees())
	}

	if site.MPCCode() != "000" {
		t.Errorf("MPCCode() = %q, want %q", site.MPCCode(), "000")
	}

	if math.Abs(site.Horizon().Degrees()-15) > 1e-9 {
		t.Errorf("Horizon() = %v, want 15", site.Horizon().Degrees())
	}
}

// TestKnownSite_MPCCodeAndAliasesPopulated confirms a *Site built from the
// registry actually carries MPCCode/Aliases.
func TestKnownSite_MPCCodeAndAliasesPopulated(t *testing.T) {
	s, err := NewKnownSite("Mauna Kea")
	if err != nil {
		t.Fatalf("NewKnownSite: %v", err)
	}

	if s.MPCCode() != "568" {
		t.Errorf("MPCCode() = %q, want %q", s.MPCCode(), "568")
	}

	found := false

	for _, a := range s.Aliases() {
		if a == "Keck" {
			found = true
		}
	}

	if !found {
		t.Errorf("Aliases() = %v, want it to include %q", s.Aliases(), "Keck")
	}
}

// TestNewKnownSiteReturnsSharedInstanceWithoutOpts confirms the no-opts
// fast path returns the registry's own *Site rather than an unnecessary
// rebuilt copy.
func TestNewKnownSiteReturnsSharedInstanceWithoutOpts(t *testing.T) {
	s1, err := NewKnownSite("Greenwich")
	if err != nil {
		t.Fatalf("NewKnownSite: %v", err)
	}

	s2, err := NewKnownSite("greenwich")
	if err != nil {
		t.Fatalf("NewKnownSite: %v", err)
	}

	if s1 != s2 {
		t.Errorf("NewKnownSite with no opts should return the shared registry *Site, got distinct pointers")
	}
}

// TestKnownSitesLoadNoTimeZoneAtInit pins where a known site's time zone is
// loaded: on the first NewKnownSite, which can return the error, and not
// while the package initializes. The table used to load all ten there, and a
// host without a zone database (Windows without Go installed, a minimal
// container) panicked every program importing plan before main ran.
func TestKnownSitesLoadNoTimeZoneAtInit(t *testing.T) {
	t.Parallel()

	for key, k := range knownSites {
		if k.timeZone != nil {
			t.Errorf("%s: the table holds a loaded time zone, %v; NewKnownSite loads it", key, k.timeZone)
		}
	}
}

// TestNewKnownSiteCarriesItsTimeZone: the zone loaded on first use is the one
// the table names.
func TestNewKnownSiteCarriesItsTimeZone(t *testing.T) {
	t.Parallel()

	for name, want := range map[string]string{
		"Greenwich": "Europe/London",
		"Mauna Kea": "Pacific/Honolulu",
		"Paranal":   "America/Santiago",
	} {
		s, err := NewKnownSite(name)
		if err != nil {
			t.Fatalf("NewKnownSite(%q): %v", name, err)
		}

		if got := s.TimeZone().String(); got != want {
			t.Errorf("NewKnownSite(%q).TimeZone() = %s, want %s", name, got, want)
		}
	}
}

// TestAKnownSiteWhoseZoneDoesNotLoadIsAnError: a zone the host cannot load is
// an error naming the site and the zone, on every call, and leaves the
// table's entry as it was.
func TestAKnownSiteWhoseZoneDoesNotLoadIsAnError(t *testing.T) {
	t.Parallel()

	k := known(Site{name: "Nowhere"}, "Nowhere/Not_A_Zone")

	for call := range 2 {
		s, err := k.site()
		if err == nil {
			t.Fatalf("call %d: site() = %v, nil; want the zone's load error", call, s)
		}

		if msg := err.Error(); !strings.Contains(msg, `"Nowhere"`) || !strings.Contains(msg, "Nowhere/Not_A_Zone") {
			t.Errorf("call %d: error %q does not name both the site and the zone", call, msg)
		}
	}

	if k.timeZone != nil {
		t.Errorf("a failed load set the entry's time zone to %v", k.timeZone)
	}
}

// TestSiteHorizonDipIsTheApparentDip pins Site.HorizonDip to its doc (#566):
// 1.76′·√h for h above the visible horizon, the dip with terrestrial
// refraction, which is smaller than the geometric dip. The doc called it
// geometric and quoted the geometric 0.90° at 786 m for a function returning
// 0.82°. The site is entered at sea level, since the dip follows the height
// above the horizon (WithHorizonHeight), not above the ellipsoid (#1185).
func TestSiteHorizonDipIsTheApparentDip(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		height              float64 // meters
		apparent, geometric float64 // degrees
	}{
		{786, 0.822, 0.899},
		{8849, 2.759, 3.016},
	} {
		site, err := NewSite("dip", angle.LatDeg(0), angle.LonDeg(0), unit.Meters(0), WithHorizonHeight(unit.Meters(c.height)))
		if err != nil {
			t.Fatalf("NewSite: %v", err)
		}

		if dip := site.HorizonDip().Degrees(); math.Abs(dip-c.apparent) > 5e-4 {
			t.Errorf("HorizonDip at %.0f m = %.4f°, want the apparent dip %.3f°", c.height, dip, c.apparent)
		}

		// The geometric dip, with no refraction, for the doc's comparison.
		r := earthEquatorialRadiusKm * 1000
		if geometric := math.Acos(r/(r+c.height)) * 180 / math.Pi; math.Abs(geometric-c.geometric) > 5e-4 {
			t.Errorf("geometric dip at %.0f m = %.4f°, want %.3f°", c.height, geometric, c.geometric)
		}

		// The almanac horizon a star rises on: 34′ of refraction plus the
		// dip (#568).
		if got, want := site.RiseSetThreshold().Degrees(), -0.5667-site.HorizonDip().Degrees(); math.Abs(got-want) > 1e-12 {
			t.Errorf("RiseSetThreshold at %.0f m = %.4f°, want 34′ plus the dip, %.4f°", c.height, got, want)
		}
	}
}
