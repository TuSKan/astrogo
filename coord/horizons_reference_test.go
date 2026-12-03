package coord_test

import (
	"testing"
	"time"
)

// referenceSite is an observing site of the JPL Horizons references in
// testdata, which TestGenerateLTTReference and TestGenerateRVReference fetch
// under the network tag.
type referenceSite struct {
	Name    string  `json:"name"`
	Lon     float64 `json:"lon_deg"`
	Lat     float64 `json:"lat_deg"`
	HeightM float64 `json:"height_m"`
}

// referenceSites, referenceEpochs and referenceTargets are the cases both
// references cover, 5 × 5 × 7, chosen for what an observer's position and
// velocity depend on:
//
//   - Sites: two observatories and Greenwich, the equator and 78° north, which
//     bound the diurnal term (it scales as the cosine of latitude); Mauna Kea's
//     4145 m exercises the geocentric radius, and the longitudes are spread so
//     the diurnal phase differs.
//   - Epochs: perihelion and aphelion, where Earth's orbital speed is largest
//     and smallest, both equinoxes, and an ordinary date.
//   - Targets: the ecliptic both ways, which see the whole annual term, the
//     ecliptic pole, which sees almost none, a direction just below the RA wrap,
//     where a longitude discontinuity would hide a projection bug, the
//     celestial pole, and two stars.
var referenceSites = []referenceSite{
	{Name: "Greenwich", Lon: 0.0, Lat: 51.4772, HeightM: 45.0},
	{Name: "Paranal", Lon: -70.40417, Lat: -24.62722, HeightM: 2635.0},
	{Name: "Mauna Kea", Lon: -155.47441, Lat: 19.8263, HeightM: 4145.0},
	{Name: "Equator (synthetic, 0N 0E)", Lon: 0.0, Lat: 0.0, HeightM: 0.0},
	{Name: "Polar (synthetic, 78N)", Lon: 0.0, Lat: 78.0, HeightM: 0.0},
}

var referenceEpochs = []struct{ UTC, Note string }{
	{"2026-01-04T00:00:00", "near perihelion, Earth fastest"},
	{"2026-03-20T12:00:00", "March equinox"},
	{"2026-07-06T00:00:00", "near aphelion, Earth slowest"},
	{"2026-09-22T18:00:00", "September equinox"},
	{"2026-11-15T06:00:00", "an ordinary date, no special geometry"},
}

var referenceTargets = []struct {
	Name    string
	RA, Dec float64
}{
	{"ecliptic plane, RA 0", 0.0, 0.0},
	{"ecliptic plane, RA 180", 180.0, 0.0},
	{"just below the RA wrap", 359.99, 0.0},
	{"north ecliptic pole", 270.0, 66.5607},
	{"north celestial pole", 0.0, 89.9},
	{"Sirius", 101.287155, -16.716116},
	{"Vega", 279.234735, 38.783689},
}

// referenceUTC parses one of referenceEpochs' instants.
func referenceUTC(t *testing.T, iso string) time.Time {
	t.Helper()

	parsed, err := time.Parse(time.RFC3339, iso+"Z")
	if err != nil {
		t.Fatalf("parsing %q: %v", iso, err)
	}

	return parsed
}

// checkReferenceCases fails unless a reference document holds this package's
// epochs and sites, in their order: a vector read for the wrong epoch or site
// would still be a plausible vector.
func checkReferenceCases(t *testing.T, path string, epochs []string, sites []referenceSite, perSite func(i int) int) {
	t.Helper()

	if len(epochs) != len(referenceEpochs) || len(sites) != len(referenceSites) {
		t.Fatalf("%s holds %d epochs and %d sites; this package names %d and %d",
			path, len(epochs), len(sites), len(referenceEpochs), len(referenceSites))
	}

	for i, e := range referenceEpochs {
		if epochs[i] != e.UTC {
			t.Fatalf("%s: epoch %d is %s, this package's is %s", path, i, epochs[i], e.UTC)
		}
	}

	for i, s := range referenceSites {
		if sites[i] != s || perSite(i) != len(referenceEpochs) {
			t.Fatalf("%s: site %d is %+v with %d epochs, this package's is %+v", path, i, sites[i], perSite(i), s)
		}
	}
}
