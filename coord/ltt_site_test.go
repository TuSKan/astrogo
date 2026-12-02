package coord_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/atmosphere"
	"github.com/TuSKan/astrogo/constants"
	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/internal/metrology"
	"github.com/TuSKan/astrogo/unit"
	"github.com/TuSKan/astrogo/vector"
)

// lttReferencePath is the checked-in JPL Horizons reference for the
// barycentric light-travel delay, written by TestGenerateLTTReference under
// the network tag with -update-ltt. plan's tests read it too, for the whole
// delay that plan.BarycentricDelay computes.
const lttReferencePath = "testdata/ltt_horizons.json"

// lttReferenceSchemaVersion is the layout this reader understands.
const lttReferenceSchemaVersion = 1

// lttReference is the whole reference document: for each epoch, the solar
// system barycenter's position as Horizons gives it from the geocenter and
// from each site, geometric, in the ICRF, in kilometers.
type lttReference struct {
	SchemaVersion int    `json:"schema_version"`
	Fetched       string `json:"fetched"`
	Source        string `json:"source"`
	Ephemeris     string `json:"ephemeris"`
	EOPFile       string `json:"eop_file"`
	Query         string `json:"query"`

	EpochsUTC []string     `json:"epochs_utc"`
	Geocenter [][3]float64 `json:"ssb_from_geocenter_km"`

	Sites []lttReferenceSite `json:"sites"`
}

// lttReferenceSite is one site's vectors, one per epoch.
type lttReferenceSite struct {
	referenceSite

	SSB [][3]float64 `json:"ssb_from_site_km"`
}

func loadLTTReference(t *testing.T) lttReference {
	t.Helper()

	data, err := os.ReadFile(filepath.Clean(lttReferencePath))
	if err != nil {
		t.Fatalf("reading %s: %v\n  regenerate with: go test -tags network -run TestGenerateLTTReference ./coord/ -update-ltt",
			lttReferencePath, err)
	}

	var ref lttReference
	if err := json.Unmarshal(data, &ref); err != nil {
		t.Fatalf("decoding %s: %v", lttReferencePath, err)
	}

	if ref.SchemaVersion != lttReferenceSchemaVersion {
		t.Fatalf("%s is schema version %d, this reader understands %d",
			lttReferencePath, ref.SchemaVersion, lttReferenceSchemaVersion)
	}

	sites := make([]referenceSite, len(ref.Sites))
	for i, s := range ref.Sites {
		sites[i] = s.referenceSite
	}

	checkReferenceCases(t, lttReferencePath, ref.EpochsUTC, sites, func(i int) int { return len(ref.Sites[i].SSB) })

	if len(ref.Geocenter) != len(referenceEpochs) {
		t.Fatalf("%s holds %d geocenter vectors for %d epochs", lttReferencePath, len(ref.Geocenter), len(referenceEpochs))
	}

	return ref
}

// observerKm is the observer's barycentric position from Horizons' vector of
// the barycenter seen from it.
func observerKm(ssb [3]float64) vector.Vec3 { return vector.V3(-ssb[0], -ssb[1], -ssb[2]) }

// TestSiteLightTimeAgainstHorizons compares the site's part of the
// barycentric light-travel delay with JPL Horizons, 175 cases, as the suite
// coord.ltt.site: the observer's geocentric position, [coord.Context.ObsVec],
// projected on each direction over c, against Horizons' vector of the
// barycenter from the site less its vector from the geocenter. Geodesy, Earth
// rotation and frame, held to the Earth rotation the tests leave out.
//
// plan.BarycentricDelay adds the Earth's barycentric position from an
// ephemeris to this, and plan's tests hold the sum against the same reference.
func TestSiteLightTimeAgainstHorizons(t *testing.T) {
	t.Parallel()

	ref := loadLTTReference(t)

	t.Logf("reference: %s, fetched %s, %s, EOP %s", ref.Source, ref.Fetched, ref.Ephemeris, ref.EOPFile)

	horizons := metrology.Reference{
		Kind:    metrology.KindHorizons,
		Name:    "JPL Horizons",
		Version: "vectors of the solar system barycenter, " + ref.Ephemeris,
		Source:  ref.Source,
		Dataset: lttReferencePath + ", fetched " + ref.Fetched + ": " + ref.Query,
	}

	site := metrology.NewSuite("coord.ltt.site", horizons, lttSiteContract)

	cKm := constants.SI2019.SpeedOfLight.Value / 1e3
	auKm := constants.IAU.AstronomicalUnit.Value / 1e3

	// Refraction has no bearing on a light-travel time.
	atm := atmosphere.Refraction{Pressure: 0}

	for si, s := range referenceSites {
		geodetic, err := coord.NewGeodetic(angle.LatDeg(s.Lat), angle.LonDeg(s.Lon), unit.Meters(s.HeightM))
		if err != nil {
			t.Fatalf("%s: %v", s.Name, err)
		}

		for ei, e := range referenceEpochs {
			observed := epoch.FromGo(referenceUTC(t, e.UTC))

			ctx, err := coord.NewContext(observed, geodetic, atm)
			if err != nil {
				t.Fatal(err)
			}

			offset := ctx.ObsVec().MulScalar(auKm)
			want := observerKm(ref.Sites[si].SSB[ei]).Sub(observerKm(ref.Geocenter[ei]))

			for _, tg := range referenceTargets {
				toward := coord.NewICRS(angle.Deg(tg.RA), angle.Deg(tg.Dec)).ToUnitVector()

				site.Add(metrology.Sample{
					Error:   (offset.Dot(toward) - want.Dot(toward)) / cKm,
					Label:   tg.Name + " @ " + s.Name + ", " + e.UTC[:10],
					Context: e.UTC + " (" + e.Note + ")",
				})
			}
		}
	}

	site.Report(t)
}

// lttSiteContract bounds the site's part of the delay by the Earth rotation
// TestMain leaves out, pinning Earth orientation to zero while Horizons
// applies its EOP file: UTC keeps |DUT1| under 0.9 s, which turns an
// equatorial site through 0.42 km of its rotation, 1.40 µs of delay, and
// polar motion under 0.6 arcseconds adds under 0.1 µs.
var lttSiteContract = metrology.MustContract(1.5e-6, "s",
	"the site rotation an unloaded DUT1 (|DUT1| < 0.9 s) and polar motion leave out: 1.40 + 0.06 µs",
	"UTC's definition for the DUT1 bound; IERS for polar motion; coord/context.go")
