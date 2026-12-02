package plan_test

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hebl/gofa"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/constants"
	"github.com/TuSKan/astrogo/coord"
	eph "github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/internal/metrology"
	"github.com/TuSKan/astrogo/plan"
	"github.com/TuSKan/astrogo/unit"
	"github.com/TuSKan/astrogo/vector"
)

// delaySite is a mid-latitude site for the delay tests.
func delaySite(t *testing.T) *plan.Site {
	t.Helper()

	site, err := plan.NewSite("delay", angle.LatDeg(-30.17), angle.LonDeg(-70.81), unit.Meters(2207))
	if err != nil {
		t.Fatal(err)
	}

	return site
}

// TestArrivalAtObserverInvertsTheDelay: the arrival instant plus the delay
// there is the barycentric time asked for, to a nanosecond, for targets around
// the sky and through a year.
func TestArrivalAtObserverInvertsTheDelay(t *testing.T) {
	t.Parallel()

	site := delaySite(t)

	for day := 0.0; day < 365; day += 36.5 {
		bary := epoch.FromJD(2461000.5+day, epoch.TDB)

		for _, target := range []coord.ICRS{
			coord.NewICRS(angle.Deg(0), angle.Deg(0)),
			coord.NewICRS(angle.Deg(120), angle.Deg(-45)),
			coord.NewICRS(angle.Deg(270), angle.Deg(66.56)),
			coord.NewICRS(angle.Deg(359.99), angle.Deg(-89)),
		} {
			at, err := plan.ArrivalAtObserver(site, target, bary, nil)
			if err != nil {
				t.Fatal(err)
			}

			delay, err := plan.BarycentricDelay(site, target, at, nil)
			if err != nil {
				t.Fatal(err)
			}

			if miss := at.TDB().Add(delay).Sub(bary).Seconds(); math.Abs(miss) > 1e-9 {
				t.Errorf("day %.1f, %v: the arrival plus its delay misses the barycentric time by %.3g s",
					day, target, miss)
			}
		}
	}
}

// TestArrivalAtObserverMatchesSwarthmoreTransitFinder compares
// ArrivalAtObserver with an independent implementation: the Swarthmore
// Transit Finder (astro.swarthmore.edu/transits), queried on 2026-11-25 for
// WASP-4 b at its "European Southern Observatory: Paranal" site, with UTC
// output. For each of six transits it published first contact, midpoint and
// fourth contact as BJD_TDB, to 1e-4 day, and as UTC, to the minute; given
// its BJD_TDB, astrogo must land within the two roundings, 30 s plus 4.32 s,
// of its UTC.
//
// The September transits carry the largest Rømer delay WASP-4 sees, about
// +6.8 minutes, and the December ones under a minute: a correction left out
// or reversed misses the first set by most of seven minutes.
func TestArrivalAtObserverMatchesSwarthmoreTransitFinder(t *testing.T) {
	t.Parallel()

	site, err := plan.NewSite("Paranal", angle.LatDeg(-24.625), angle.LonDeg(-70.403333), unit.Meters(0))
	if err != nil {
		t.Fatal(err)
	}

	// WASP-4 as the Transit Finder lists it, 23:34:15.10 -42:03:42.41.
	wasp4 := coord.NewICRS(angle.Deg((23+34/60.0+15.10/3600)*15), angle.Deg(-(42 + 3/60.0 + 42.41/3600)))

	const tolerance = 30 + 0.5e-4*86400 // seconds: the UTC minute, and the BJD's last digit

	events := []struct {
		day string     // the UTC date of the transit
		bjd [3]float64 // BJD_TDB - 2450000 at first contact, midpoint, fourth contact
		utc [3]string  // the same, UTC, as hh:mm
	}{
		{"2026-09-02", [3]float64{11285.8661, 11285.9113, 11285.9566}, [3]string{"08:39", "09:44", "10:49"}},
		{"2026-09-05", [3]float64{11288.5426, 11288.5878, 11288.6330}, [3]string{"00:53", "01:59", "03:04"}},
		{"2026-09-06", [3]float64{11289.8808, 11289.9260, 11289.9712}, [3]string{"09:00", "10:06", "11:11"}},
		{"2026-11-27", [3]float64{11371.5129, 11371.5582, 11371.6034}, [3]string{"00:17", "01:23", "02:28"}},
		{"2026-12-01", [3]float64{11375.5276, 11375.5728, 11375.6181}, [3]string{"00:39", "01:44", "02:49"}},
		{"2026-12-05", [3]float64{11379.5423, 11379.5875, 11379.6327}, [3]string{"01:01", "02:06", "03:11"}},
	}

	worst := 0.0

	for _, ev := range events {
		for i, b := range ev.bjd {
			whole := math.Floor(b)
			bary := epoch.FromJDParts(2450000+whole, b-whole, epoch.TDB)

			published, err := time.Parse("2006-01-02 15:04", ev.day+" "+ev.utc[i])
			if err != nil {
				t.Fatal(err)
			}

			at, err := plan.ArrivalAtObserver(site, wasp4, bary, nil)
			if err != nil {
				t.Fatal(err)
			}

			off := at.Sub(epoch.FromGo(published)).Seconds()
			worst = max(worst, math.Abs(off))

			if math.Abs(off) > tolerance {
				t.Errorf("%s %s: BJD_TDB %.4f arrives at %+.1f s from the Transit Finder's %s UTC, beyond its %.1f s of rounding",
					ev.day, []string{"first contact", "midpoint", "fourth contact"}[i], 2450000+b, off, ev.utc[i], tolerance)
			}
		}
	}

	t.Logf("worst disagreement with the Transit Finder over 18 contacts: %.1f s, its rounding %.1f s", worst, tolerance)
}

// TestBarycentricDelayIsAProjection: the delay is the observer's barycentric
// position projected on the direction, so opposite directions give opposite
// delays, it never exceeds the observer's distance from the barycenter, about
// 1.02 au, in light time, and through a year a target in the ecliptic sees it
// swing nearly that far either way.
func TestBarycentricDelayIsAProjection(t *testing.T) {
	t.Parallel()

	site := delaySite(t)
	prov := eph.Default()

	const limit = 1.02 * 499.004784 // seconds of light time

	toward := coord.NewICRS(angle.Deg(0), angle.Deg(0))
	away := coord.NewICRS(angle.Deg(180), angle.Deg(0))

	lowest, highest := math.Inf(1), math.Inf(-1)

	for day := 0.0; day < 365.25; day++ {
		at := epoch.FromJD(2461000.5+day, epoch.UTC)

		d, err := plan.BarycentricDelay(site, toward, at, prov)
		if err != nil {
			t.Fatal(err)
		}

		opposite, err := plan.BarycentricDelay(site, away, at, prov)
		if err != nil {
			t.Fatal(err)
		}

		if math.Abs(d.Seconds()+opposite.Seconds()) > 1e-9 {
			t.Errorf("day %.0f: delays toward and away from one direction, %.6f and %.6f s, are not opposite",
				day, d.Seconds(), opposite.Seconds())
		}

		if math.Abs(d.Seconds()) > limit {
			t.Errorf("day %.0f: delay %.3f s exceeds the observer's distance from the barycenter, %.3f s",
				day, d.Seconds(), limit)
		}

		lowest, highest = min(lowest, d.Seconds()), max(highest, d.Seconds())
	}

	// The ecliptic's 23.4° tilt from the equator puts RA 0, Dec 0 on it, so
	// the full orbit sweeps past: nearly ±499 s, less the Earth's distance
	// below 1 au near perihelion.
	if highest < 480 || lowest > -480 {
		t.Errorf("an ecliptic target's delay ranged over [%.1f, %.1f] s through a year, want nearly ±499 s",
			lowest, highest)
	}
}

// errLocate is what failingProvider answers.
var errLocate = errors.New("no state here")

// failingProvider locates nothing, as a kernel asked outside its span does.
type failingProvider struct{}

func (failingProvider) Locate(eph.ID, epoch.Time) (eph.State, error) { return eph.State{}, errLocate }
func (failingProvider) Close() error                                 { return nil }

// TestBarycentricDelayRefuses: a nil site is ErrNilSite, and a provider that
// cannot place the Earth fails the call with its own error rather than giving
// a delay from somewhere else.
func TestBarycentricDelayRefuses(t *testing.T) {
	t.Parallel()

	target := coord.NewICRS(angle.Deg(30), angle.Deg(10))
	at := epoch.FromJD(2461000.5, epoch.UTC)

	if _, err := plan.BarycentricDelay(nil, target, at, nil); !errors.Is(err, plan.ErrNilSite) {
		t.Errorf("BarycentricDelay with no site: %v, want ErrNilSite", err)
	}

	if _, err := plan.ArrivalAtObserver(nil, target, at, nil); !errors.Is(err, plan.ErrNilSite) {
		t.Errorf("ArrivalAtObserver with no site: %v, want ErrNilSite", err)
	}

	site := delaySite(t)

	if _, err := plan.BarycentricDelay(site, target, at, failingProvider{}); !errors.Is(err, errLocate) {
		t.Errorf("BarycentricDelay with a provider that locates nothing: %v, want its error", err)
	}

	if _, err := plan.ArrivalAtObserver(site, target, at, failingProvider{}); !errors.Is(err, errLocate) {
		t.Errorf("ArrivalAtObserver with a provider that locates nothing: %v, want its error", err)
	}
}

// lttReferencePath is coord's checked-in JPL Horizons reference for the
// light-travel delay, which coord's TestGenerateLTTReference writes under the
// network tag. coord holds the site's part of the delay to it; these tests
// hold the whole delay, the site's part plus the Earth's from an ephemeris.
const lttReferencePath = "../coord/testdata/ltt_horizons.json"

// lttReference is the part of that document these tests read: for each epoch,
// the solar system barycenter's position as Horizons gives it from the
// geocenter and from each site, geometric, in the ICRF, in kilometers.
type lttReference struct {
	SchemaVersion int    `json:"schema_version"`
	Fetched       string `json:"fetched"`
	Source        string `json:"source"`
	Ephemeris     string `json:"ephemeris"`
	EOPFile       string `json:"eop_file"`
	Query         string `json:"query"`

	EpochsUTC []string     `json:"epochs_utc"`
	Geocenter [][3]float64 `json:"ssb_from_geocenter_km"`

	Sites []struct {
		Name    string       `json:"name"`
		Lon     float64      `json:"lon_deg"`
		Lat     float64      `json:"lat_deg"`
		HeightM float64      `json:"height_m"`
		SSB     [][3]float64 `json:"ssb_from_site_km"`
	} `json:"sites"`
}

// lttTargets are the directions the delay is projected on: the ecliptic both
// ways, which see the whole annual term, the ecliptic pole, which sees almost
// none, a direction just below the RA wrap, the celestial pole, and two stars.
var lttTargets = []struct {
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

func loadLTTReference(t *testing.T) lttReference {
	t.Helper()

	data, err := os.ReadFile(filepath.Clean(lttReferencePath))
	if err != nil {
		t.Fatalf("reading %s: %v", lttReferencePath, err)
	}

	var ref lttReference
	if err := json.Unmarshal(data, &ref); err != nil {
		t.Fatalf("decoding %s: %v", lttReferencePath, err)
	}

	if ref.SchemaVersion != 1 || len(ref.Geocenter) != len(ref.EpochsUTC) || len(ref.Sites) == 0 {
		t.Fatalf("%s: schema version %d, %d geocenter vectors for %d epochs, %d sites",
			lttReferencePath, ref.SchemaVersion, len(ref.Geocenter), len(ref.EpochsUTC), len(ref.Sites))
	}

	for _, s := range ref.Sites {
		if len(s.SSB) != len(ref.EpochsUTC) {
			t.Fatalf("%s: %s holds %d vectors for %d epochs", lttReferencePath, s.Name, len(s.SSB), len(ref.EpochsUTC))
		}
	}

	return ref
}

// lttCase is one case of the reference: a site, an epoch and a direction, and
// the delay Horizons gives there.
type lttCase struct {
	site     *plan.Site
	observed time.Time
	target   coord.ICRS
	want     float64 // seconds
	label    string
}

// lttCases expands the reference into its 175 cases.
func lttCases(t *testing.T, ref lttReference) []lttCase {
	t.Helper()

	cKm := constants.SI2019.SpeedOfLight.Value / 1e3

	out := make([]lttCase, 0, len(ref.Sites)*len(ref.EpochsUTC)*len(lttTargets))

	for _, s := range ref.Sites {
		site, err := plan.NewSite(s.Name, angle.LatDeg(s.Lat), angle.LonDeg(s.Lon), unit.Meters(s.HeightM))
		if err != nil {
			t.Fatalf("%s: %v", s.Name, err)
		}

		for ei, iso := range ref.EpochsUTC {
			observed, err := time.Parse(time.RFC3339, iso+"Z")
			if err != nil {
				t.Fatalf("%s: epoch %q: %v", lttReferencePath, iso, err)
			}

			// The observer's barycentric position, from Horizons' vector of the
			// barycenter seen from it.
			observer := vector.V3(-s.SSB[ei][0], -s.SSB[ei][1], -s.SSB[ei][2])

			for _, tg := range lttTargets {
				target := coord.NewICRS(angle.Deg(tg.RA), angle.Deg(tg.Dec))

				out = append(out, lttCase{
					site:     site,
					observed: observed,
					target:   target,
					want:     observer.Dot(target.ToUnitVector()) / cKm,
					label:    tg.Name + " @ " + s.Name + ", " + iso[:10],
				})
			}
		}
	}

	return out
}

// horizonsReference is the metrology reference these suites compare with.
func horizonsReference(ref lttReference) metrology.Reference {
	return metrology.Reference{
		Kind:    metrology.KindHorizons,
		Name:    "JPL Horizons",
		Version: "vectors of the solar system barycenter, " + ref.Ephemeris,
		Source:  ref.Source,
		Dataset: "coord/testdata/ltt_horizons.json, fetched " + ref.Fetched + ": " + ref.Query,
	}
}

// TestBarycentricDelayAgainstHorizons compares the delay over the default
// ephemeris with JPL Horizons, 175 cases, in two parts.
//
//   - plan.ltt.delay: BarycentricDelay, whole, against Horizons' observer on
//     the target over c. Its error is dominated by the barycenter of SOFA's
//     epv00, the Earth eph.Default gives, fitted to DE405, which lies some
//     120 km from DE441's.
//   - plan.ltt.arrival: ArrivalAtObserver of the barycentric time Horizons'
//     delay and SOFA's iauDtdb give, with the delay's own error taken out:
//     what remains is the inverse and the TDB time scale.
//
// The site's part of the delay is coord's, held to the same reference there.
func TestBarycentricDelayAgainstHorizons(t *testing.T) {
	t.Parallel()

	ref := loadLTTReference(t)
	horizons := horizonsReference(ref)

	timescale := horizons
	timescale.Name = "JPL Horizons, and SOFA iauDtdb for TDB"
	timescale.SharedAncestor = "Fairhead & Bretagnon (1990), which astrogo's TDB series truncates"

	delay := metrology.NewSuite("plan.ltt.delay", horizons, lttDelayContract)
	arrival := metrology.NewSuite("plan.ltt.arrival", timescale, lttArrivalContract)

	prov := eph.Default()

	for _, c := range lttCases(t, ref) {
		observed := epoch.FromGo(c.observed)

		got, err := plan.BarycentricDelay(c.site, c.target, observed, prov)
		if err != nil {
			t.Fatal(err)
		}

		delayErr := got.Seconds() - c.want
		delay.Add(metrology.Sample{Error: delayErr, Label: c.label})

		// The barycentric time is the observer's TDB, by SOFA, plus Horizons'
		// delay. Read back, astrogo's instant is off by its own delay error
		// with the sign reversed, which the delay suite measures; added back,
		// what remains is the time scale and the inverse.
		tdb1, tdb2 := sofaTDB(t, c.observed)
		bary := epoch.FromJDParts(tdb1, tdb2+c.want/86400, epoch.TDB)

		at, err := plan.ArrivalAtObserver(c.site, c.target, bary, prov)
		if err != nil {
			t.Fatal(err)
		}

		arrival.Add(metrology.Sample{Error: at.Sub(observed).Seconds() + delayErr, Label: c.label})
	}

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

// lttDelayContract bounds the whole delay over the default ephemeris against
// DE441's barycenter. The Earth's barycentric position is SOFA's epv00,
// fitted to DE405 to 13.4 km at most over 1900–2100, by SOFA's own
// comparison, and DE405's barycenter lies 116 to 118 km from DE441's over
// 2000–2026, measured against Horizons: 131.4 km, 438 µs of delay, with the
// site contract on top.
var lttDelayContract = metrology.MustContract(4.4e-4, "s",
	"epv00's barycentric Earth against DE441: the 116–118 km offset of DE405's barycenter "+
		"plus epv00's 13.4 km maximum error against DE405, 438 µs, and the site's 1.5 µs",
	"SOFA iauEpv00, note 4; Horizons' Sun about the barycenter against epv00's, 2000–2026; plan/barycentric_delay.go")

// lttArrivalContract bounds the arrival once the delay's own error is taken
// out, which leaves the time scale: astrogo's 37-term TDB−TT series, within
// 0.8 µs of iauDtdb over 1900–2100, and the delay's rate, under 1e-4, times
// the delay contract, 0.044 µs.
var lttArrivalContract = metrology.MustContract(8.5e-7, "s",
	"astrogo's TDB−TT series against iauDtdb, 0.8 µs, plus the delay rate times the delay contract, 0.044 µs",
	"epoch/tdb.go (TestTDBMinusTTAgainstDtdb); plan/barycentric_delay.go")
