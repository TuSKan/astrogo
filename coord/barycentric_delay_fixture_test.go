package coord_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hebl/gofa"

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
// the network tag with -update-ltt.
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

// TestBarycentricDelayAgainstHorizons compares the barycentric light-travel
// delay with JPL Horizons, 175 cases, in three parts.
//
//   - coord.ltt.site: the site's part of BarycentricDelay, the delay less
//     SOFA's barycentric Earth (epv00) on the target over c, against Horizons'
//     vector from the site less its vector from the geocenter. Geodesy, Earth
//     rotation, frame and how the delay adds the site, held to the Earth
//     rotation the tests leave out.
//   - coord.ltt.delay: BarycentricDelay, whole, against Horizons' observer
//     on the target over c. Its error is dominated by the barycenter of SOFA's
//     epv00, fitted to DE405, which lies some 120 km from DE441's.
//   - coord.ltt.arrival: ArrivalAtObserver of the barycentric time Horizons'
//     delay and SOFA's iauDtdb give, with the delay's own error taken out:
//     what remains is the inverse and the TDB time scale.
func TestBarycentricDelayAgainstHorizons(t *testing.T) {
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

	timescale := horizons
	timescale.Name = "JPL Horizons, and SOFA iauDtdb for TDB"
	timescale.SharedAncestor = "Fairhead & Bretagnon (1990), which astrogo's TDB series truncates"

	site := metrology.NewSuite("coord.ltt.site", horizons, lttSiteContract)
	delay := metrology.NewSuite("coord.ltt.delay", horizons, lttDelayContract)
	arrival := metrology.NewSuite("coord.ltt.arrival", timescale, lttArrivalContract)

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
			utc := referenceUTC(t, e.UTC)
			observed := epoch.FromGo(utc)
			tdb1, tdb2 := sofaTDB(t, utc)

			// SOFA's barycentric Earth, the part of the delay that is not the
			// site's, in kilometers.
			var pvh, pvb [2][3]float64

			gofa.Epv00(tdb1, tdb2, &pvh, &pvb)

			earth := vector.V3(pvb[0][0], pvb[0][1], pvb[0][2]).MulScalar(auKm)

			observer := observerKm(ref.Sites[si].SSB[ei])
			geocenter := observerKm(ref.Geocenter[ei])

			for _, tg := range referenceTargets {
				label := tg.Name + " @ " + s.Name + ", " + e.UTC[:10]
				context := e.UTC + " (" + e.Note + ")"

				target := coord.NewICRS(angle.Deg(tg.RA), angle.Deg(tg.Dec))
				toward := target.ToUnitVector()

				// A context each: ArrivalAtObserver moves the one it is given.
				ctx, err := coord.NewContext(observed, geodetic, atm)
				if err != nil {
					t.Fatal(err)
				}

				wantDelay := observer.Dot(toward) / cKm
				wantSite := observer.Sub(geocenter).Dot(toward) / cKm

				gotDelay := ctx.BarycentricDelay(target).Seconds()
				gotSite := gotDelay - earth.Dot(toward)/cKm

				site.Add(metrology.Sample{Error: gotSite - wantSite, Label: label, Context: context})
				delay.Add(metrology.Sample{Error: gotDelay - wantDelay, Label: label, Context: context})

				// The barycentric time is the observer's TDB, by SOFA, plus
				// Horizons' delay. Read back, astrogo's instant is off by
				// its own delay error with the sign reversed, which the
				// delay suite measures; added back, what remains is the
				// time scale and the inverse.
				bary := epoch.FromJDParts(tdb1, tdb2+wantDelay/86400, epoch.TDB)
				back := ctx.ArrivalAtObserver(target, bary).Sub(observed).Seconds()

				arrival.Add(metrology.Sample{Error: back + (gotDelay - wantDelay), Label: label, Context: context})
			}
		}
	}

	site.Report(t)
	delay.Report(t)
	arrival.Report(t)
}

// sofaTDB is the geocentric TDB of a UTC instant by SOFA's own chain, as a
// two-part Julian Date: iauDtf2d, iauUtctai and iauTaitt, then iauDtdb's full
// 787-term series, rather than astrogo's 37 of them.
func sofaTDB(t *testing.T, utc time.Time) (float64, float64) {
	t.Helper()

	var u1, u2, a1, a2, t1, t2 float64

	sec := float64(utc.Second()) + float64(utc.Nanosecond())/1e9

	if gofa.Dtf2d("UTC", utc.Year(), int(utc.Month()), utc.Day(), utc.Hour(), utc.Minute(), sec, &u1, &u2) != 0 ||
		gofa.Utctai(u1, u2, &a1, &a2) != 0 || gofa.Taitt(a1, a2, &t1, &t2) != 0 {
		t.Fatalf("SOFA's UTC to TT for %v failed", utc)
	}

	// u and v are zero: geocentric, as astrogo's TDB is. UT enters only the
	// topocentric terms, so the UTC day fraction iauDtf2d returns serves.
	dtdb := gofa.Dtdb(t1, t2, u2, 0, 0, 0)

	return t1, t2 + dtdb/86400
}

// lttSiteContract bounds the site's part of the delay by the Earth rotation
// TestMain leaves out, pinning Earth orientation to zero while Horizons
// applies its EOP file: UTC keeps |DUT1| under 0.9 s, which turns an
// equatorial site through 0.42 km of its rotation, 1.40 µs of delay, and
// polar motion under 0.6 arcseconds adds under 0.1 µs.
var lttSiteContract = metrology.MustContract(1.5e-6, "s",
	"the site rotation an unloaded DUT1 (|DUT1| < 0.9 s) and polar motion leave out: 1.40 + 0.06 µs",
	"UTC's definition for the DUT1 bound; IERS for polar motion; coord/barycentric_delay.go")

// lttDelayContract bounds the whole delay against DE441's barycenter. Earth's
// barycentric position is SOFA's epv00, fitted to DE405 to 13.4 km at most
// over 1900–2100, by SOFA's own comparison, and DE405's barycenter lies 116 to
// 118 km from DE441's over 2000–2026, measured against Horizons: 131.4 km,
// 438 µs of delay, with the site contract on top.
var lttDelayContract = metrology.MustContract(4.4e-4, "s",
	"epv00's barycentric Earth against DE441: the 116–118 km offset of DE405's barycenter "+
		"plus epv00's 13.4 km maximum error against DE405, 438 µs, and the site's 1.5 µs",
	"SOFA iauEpv00, note 4; Horizons' Sun about the barycenter against epv00's, 2000–2026; coord/barycentric_delay.go")

// lttArrivalContract bounds the arrival once the delay's own error is taken
// out, which leaves the time scale: astrogo's 37-term TDB−TT series, within
// 0.8 µs of iauDtdb over 1900–2100, and the delay's rate, under 1e-4, times
// the delay contract, 0.044 µs.
var lttArrivalContract = metrology.MustContract(8.5e-7, "s",
	"astrogo's TDB−TT series against iauDtdb, 0.8 µs, plus the delay rate times the delay contract, 0.044 µs",
	"epoch/tdb.go (TestTDBMinusTTAgainstDtdb); coord/barycentric_delay.go")
