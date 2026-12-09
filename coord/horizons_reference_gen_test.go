//go:build network

package coord_test

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/internal/testutil"
	"github.com/TuSKan/astrogo/remote"
)

// updateLTT and updateRV gate every write to the checked-in references, as
// -update-corpus does for the Horizons corpus: without them the generators
// fetch, compare with the checked-in file and report, and write nothing.
var (
	updateLTT = flag.Bool("update-ltt", false,
		"rewrite coord/testdata/ltt_horizons.json from JPL Horizons (otherwise only report what would change)")
	updateRV = flag.Bool("update-rv", false,
		"rewrite coord/testdata/rv_horizons.json from JPL Horizons (otherwise only report what would change)")
)

// horizonsVectorQuery is what every request asks Horizons, beside its target,
// center, table and list of times.
const horizonsVectorQuery = "EPHEM_TYPE=VECTORS from CENTER=500@399, the geocenter, or coord@399 at the " +
	"site's geodetic SITE_COORD; REF_SYSTEM=ICRF, REF_PLANE=FRAME, VEC_CORR=NONE (geometric), " +
	"OUT_UNITS=KM-S, TIME_TYPE=UT"

var (
	horizonsSource    = regexp.MustCompile(`Target body name: [^{]*\{source: ([^}]+)\}`)
	horizonsEOP       = regexp.MustCompile(`EOP file\s*:\s*(\S+)`)
	horizonsCylindric = regexp.MustCompile(`Center cylindric:\s*([-0-9.]+),\s*([-0-9.]+),\s*([-0-9.]+)`)
)

// horizonsVectors is one request's answer: a row per time asked for, three
// position components or three and three velocity ones, with what its header
// says about where they came from.
type horizonsVectors struct {
	rows      [][]float64
	ephemeris string
	eop       string

	// geocentricKm is the center's distance from the geocenter, from its
	// cylindrical coordinates, for a coord@399 center.
	geocentricKm float64
}

// referenceJDs are referenceEpochs as Julian Dates in UTC, quoted for TLIST,
// as TIME_TYPE=UT reads them. The epochs fall on quarter days, which decimal
// writes exactly.
func referenceJDs(t *testing.T) []string {
	t.Helper()

	jds := make([]string, 0, len(referenceEpochs))

	for _, e := range referenceEpochs {
		utc := referenceUTC(t, e.UTC)
		jds = append(jds, "'"+strconv.FormatFloat(2440587.5+float64(utc.Unix())/86400, 'f', -1, 64)+"'")
	}

	return jds
}

// siteCoordinates is a site as SITE_COORD takes it: east longitude and
// latitude in degrees, height in kilometers.
func siteCoordinates(s referenceSite) string {
	return fmt.Sprintf("%s,%s,%s", strconv.FormatFloat(s.Lon, 'f', -1, 64),
		strconv.FormatFloat(s.Lat, 'f', -1, 64), strconv.FormatFloat(s.HeightM/1000, 'f', -1, 64))
}

// TestGenerateLTTReference fetches the barycentric light-travel reference
// from JPL Horizons: the barycenter seen from the geocenter and from each of
// referenceSites at each of referenceEpochs. With -update-ltt it rewrites
// testdata/ltt_horizons.json; without, it reports how far Horizons' answer has
// moved from the checked-in one, as an EOP update moves the sites by meters.
func TestGenerateLTTReference(t *testing.T) {
	jds := referenceJDs(t)

	ref := lttReference{
		SchemaVersion: lttReferenceSchemaVersion,
		Fetched:       time.Now().UTC().Format(time.RFC3339),
		Source:        horizonsAPI(),
		Query:         "COMMAND=0, the solar system barycenter, VEC_TABLE=1; " + horizonsVectorQuery,
	}

	for _, e := range referenceEpochs {
		ref.EpochsUTC = append(ref.EpochsUTC, e.UTC)
	}

	geo := fetchHorizonsVectors(t, "0", "500@399", "", "1", jds)
	ref.Ephemeris, ref.EOPFile = geo.ephemeris, geo.eop

	for _, row := range geo.rows {
		ref.Geocenter = append(ref.Geocenter, [3]float64{row[0], row[1], row[2]})
	}

	for _, s := range referenceSites {
		got := fetchHorizonsVectors(t, "0", "coord@399", siteCoordinates(s), "1", jds)
		if got.ephemeris != ref.Ephemeris {
			t.Fatalf("%s: Horizons answered from %s, the geocenter from %s", s.Name, got.ephemeris, ref.Ephemeris)
		}

		site := lttReferenceSite{referenceSite: s}

		for _, row := range got.rows {
			site.SSB = append(site.SSB, [3]float64{row[0], row[1], row[2]})
		}

		ref.Sites = append(ref.Sites, site)
	}

	if old, ok := readReference[lttReference](t, lttReferencePath); ok && len(old.Sites) == len(ref.Sites) {
		var worst float64

		for i := range ref.Geocenter {
			worst = max(worst, distance(ref.Geocenter[i], old.Geocenter[i]))

			for s := range ref.Sites {
				worst = max(worst, distance(ref.Sites[s].SSB[i], old.Sites[s].SSB[i]))
			}
		}

		t.Logf("Horizons' answer is at most %.3f m from the checked-in one (%s, EOP %s, fetched %s)",
			worst*1000, old.Ephemeris, old.EOPFile, old.Fetched)
	}

	writeReference(t, lttReferencePath, ref, *updateLTT, "-update-ltt")
}

// TestGenerateRVReference fetches the radial-velocity reference from JPL
// Horizons: the barycenter's velocity and the Sun's position and velocity
// seen from each of referenceSites at each of referenceEpochs, and each site's
// distance from the geocenter. With -update-rv it rewrites
// testdata/rv_horizons.json; without, it reports how far the answer has moved.
func TestGenerateRVReference(t *testing.T) {
	jds := referenceJDs(t)

	ref := rvReference{
		SchemaVersion: rvReferenceSchemaVersion,
		Fetched:       time.Now().UTC().Format(time.RFC3339),
		Source:        horizonsAPI(),
		Query:         "COMMAND=0, the solar system barycenter, and COMMAND=10, the Sun, VEC_TABLE=2; " + horizonsVectorQuery,
	}

	for _, e := range referenceEpochs {
		ref.EpochsUTC = append(ref.EpochsUTC, e.UTC)
	}

	for _, s := range referenceSites {
		ssb := fetchHorizonsVectors(t, "0", "coord@399", siteCoordinates(s), "2", jds)
		sun := fetchHorizonsVectors(t, "10", "coord@399", siteCoordinates(s), "2", jds)

		if ref.Ephemeris == "" {
			ref.Ephemeris, ref.EOPFile = ssb.ephemeris, ssb.eop
		}

		if ssb.ephemeris != ref.Ephemeris || sun.ephemeris != ref.Ephemeris {
			t.Fatalf("%s: Horizons answered from %s and %s, the first site from %s",
				s.Name, ssb.ephemeris, sun.ephemeris, ref.Ephemeris)
		}

		site := rvReferenceSite{referenceSite: s, GeocentricKm: ssb.geocentricKm}

		for k := range ssb.rows {
			site.SSBVelocity = append(site.SSBVelocity, [3]float64{ssb.rows[k][3], ssb.rows[k][4], ssb.rows[k][5]})
			site.SunPosition = append(site.SunPosition, [3]float64{sun.rows[k][0], sun.rows[k][1], sun.rows[k][2]})
			site.SunVelocity = append(site.SunVelocity, [3]float64{sun.rows[k][3], sun.rows[k][4], sun.rows[k][5]})
		}

		ref.Sites = append(ref.Sites, site)
	}

	if old, ok := readReference[rvReference](t, rvReferencePath); ok && len(old.Sites) == len(ref.Sites) {
		var worst float64

		for s := range ref.Sites {
			for i := range ref.EpochsUTC {
				worst = max(worst, distance(ref.Sites[s].SSBVelocity[i], old.Sites[s].SSBVelocity[i]),
					distance(ref.Sites[s].SunVelocity[i], old.Sites[s].SunVelocity[i]))
			}
		}

		t.Logf("Horizons' velocities are at most %.3f mm/s from the checked-in ones (%s, EOP %s, fetched %s)",
			worst*1e6, old.Ephemeris, old.EOPFile, old.Fetched)
	}

	writeReference(t, rvReferencePath, ref, *updateRV, "-update-rv")
}

// horizonsAPI is the Horizons endpoint's registered URL.
func horizonsAPI() string {
	ep, _ := remote.Lookup(remote.JPLHorizons)

	return ep.URL
}

// distance is the length of a − b.
func distance(a, b [3]float64) float64 {
	return math.Sqrt((a[0]-b[0])*(a[0]-b[0]) + (a[1]-b[1])*(a[1]-b[1]) + (a[2]-b[2])*(a[2]-b[2]))
}

// readReference decodes the checked-in reference at path, if there is one.
func readReference[T any](t *testing.T, path string) (T, bool) {
	t.Helper()

	var doc T

	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		t.Logf("no checked-in %s to compare with: %v", path, err)

		return doc, false
	}

	if err := json.Unmarshal(data, &doc); err != nil {
		t.Logf("the checked-in %s does not decode: %v", path, err)

		return doc, false
	}

	return doc, true
}

// writeReference writes doc to path when update is set, and says how to
// otherwise.
func writeReference(t *testing.T, path string, doc any, update bool, flagName string) {
	t.Helper()

	if !update {
		t.Logf("%s not written; pass %s to rewrite it", path, flagName)

		return
	}

	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Clean(path), append(out, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Logf("wrote %s", path)
}

// fetchHorizonsVectors asks Horizons for command's vectors from center, at a
// site's coordinates when it is coord@399, in VEC_TABLE table (1 for
// position, 2 for position and velocity), at each of jds.
func fetchHorizonsVectors(t *testing.T, command, center, coordinates, table string, jds []string) horizonsVectors {
	t.Helper()

	q := url.Values{}
	q.Set("format", "text")
	q.Set("COMMAND", "'"+command+"'")
	q.Set("CENTER", "'"+center+"'")

	if coordinates != "" {
		q.Set("COORD_TYPE", "'GEODETIC'")
		q.Set("SITE_COORD", "'"+coordinates+"'")
	}

	q.Set("EPHEM_TYPE", "'VECTORS'")
	q.Set("REF_SYSTEM", "'ICRF'")
	q.Set("REF_PLANE", "'FRAME'")
	q.Set("VEC_TABLE", "'"+table+"'")
	q.Set("VEC_CORR", "'NONE'")
	q.Set("OUT_UNITS", "'KM-S'")
	q.Set("TIME_TYPE", "'UT'")
	q.Set("TLIST", strings.Join(jds, ","))
	q.Set("CSV_FORMAT", "'YES'")
	q.Set("OBJ_DATA", "'NO'")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	body, err := remote.Default().Get(ctx, remote.JPLHorizons, "", q)
	if err != nil {
		testutil.SkipOnUpstreamFailure(t, err)
		t.Fatalf("Horizons, %s from %s: %v", command, center, err)
	}

	defer func() { _ = body.Close() }()

	raw, err := io.ReadAll(body)
	if err != nil {
		testutil.SkipOnUpstreamFailure(t, err)
		t.Fatalf("Horizons, %s from %s: %v", command, center, err)
	}

	text := string(raw)

	var got horizonsVectors

	if m := horizonsSource.FindStringSubmatch(text); m != nil {
		got.ephemeris = m[1]
	}

	if m := horizonsEOP.FindStringSubmatch(text); m != nil {
		got.eop = m[1]
	}

	if got.ephemeris == "" || got.eop == "" {
		t.Fatalf("Horizons, %s from %s: no ephemeris or EOP file named in its header\n%s",
			command, center, text[:min(len(text), 2000)])
	}

	if m := horizonsCylindric.FindStringSubmatch(text); m != nil {
		dxy, err1 := strconv.ParseFloat(m[2], 64)
		dz, err2 := strconv.ParseFloat(m[3], 64)

		if err1 != nil || err2 != nil {
			t.Fatalf("Horizons, %s from %s: center cylindric %q", command, center, m[0])
		}

		got.geocentricKm = math.Hypot(dxy, dz)
	}

	width := map[string]int{"1": 3, "2": 6}[table]
	got.rows = parseHorizonsRows(t, command+" from "+center, text, jds, width)

	return got
}

// parseHorizonsRows reads the rows between $$SOE and $$EOE, one per time
// asked for and in its order: JDUT, the calendar date, then width values.
func parseHorizonsRows(t *testing.T, what, text string, jds []string, width int) [][]float64 {
	t.Helper()

	var (
		rows [][]float64
		in   bool
	)

	sc := bufio.NewScanner(strings.NewReader(text))

	for sc.Scan() {
		line := sc.Text()

		switch {
		case strings.HasPrefix(line, "$$SOE"):
			in = true

			continue
		case strings.HasPrefix(line, "$$EOE"):
			in = false
		}

		if !in {
			continue
		}

		cols := strings.Split(line, ",")
		if len(cols) < 2+width {
			t.Fatalf("Horizons, %s: row %q has %d columns, want %d", what, line, len(cols), 2+width)
		}

		row := make([]float64, width)

		for k := range row {
			v, err := strconv.ParseFloat(strings.TrimSpace(cols[2+k]), 64)
			if err != nil {
				t.Fatalf("Horizons, %s: row %q: %v", what, line, err)
			}

			row[k] = v
		}

		jd, err := strconv.ParseFloat(strings.TrimSpace(cols[0]), 64)
		want, _ := strconv.ParseFloat(strings.Trim(jds[min(len(rows), len(jds)-1)], "'"), 64)

		if err != nil || math.Abs(jd-want) > 1e-9 {
			t.Fatalf("Horizons, %s: row %d is at JD %q, asked for %v", what, len(rows), cols[0], want)
		}

		rows = append(rows, row)
	}

	if err := sc.Err(); err != nil {
		t.Fatalf("Horizons, %s: read response: %v", what, err)
	}

	if len(rows) != len(jds) {
		t.Fatalf("Horizons, %s: %d rows for %d times\n%s", what, len(rows), len(jds), text[:min(len(text), 2000)])
	}

	return rows
}
