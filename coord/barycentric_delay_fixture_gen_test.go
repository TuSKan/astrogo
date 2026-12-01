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

// updateLTT gates every write to the checked-in reference, as -update-corpus
// does for the Horizons corpus: without it TestGenerateLTTReference fetches,
// compares with testdata/ltt_horizons.json and reports, and writes nothing.
var updateLTT = flag.Bool("update-ltt", false,
	"rewrite coord/testdata/ltt_horizons.json from JPL Horizons (otherwise only report what would change)")

// lttQuery is what every request asks Horizons, beside its center and its
// list of times.
const lttQuery = "EPHEM_TYPE=VECTORS of COMMAND=0, the solar system barycenter, from CENTER=500@399, " +
	"the geocenter, or coord@399 at the site's geodetic SITE_COORD; REF_SYSTEM=ICRF, REF_PLANE=FRAME, " +
	"VEC_CORR=NONE (geometric), OUT_UNITS=KM-S, TIME_TYPE=UT"

var (
	horizonsSource = regexp.MustCompile(`Target body name: Solar System Barycenter \(0\)\s+\{source: ([^}]+)\}`)
	horizonsEOP    = regexp.MustCompile(`EOP file\s*:\s*(\S+)`)
)

// TestGenerateLTTReference fetches the barycentric light-travel reference
// from JPL Horizons: the barycenter seen from the geocenter and from each of
// lttSites at each of lttEpochs. With -update-ltt it rewrites
// testdata/ltt_horizons.json; without, it reports how far Horizons' answer has
// moved from the checked-in one, as an EOP update moves the sites by meters.
func TestGenerateLTTReference(t *testing.T) {
	jds := make([]string, 0, len(lttEpochs))

	for _, e := range lttEpochs {
		utc := lttUTC(t, e.UTC)

		// A Julian Date in UTC, as TIME_TYPE=UT reads one. The epochs fall on
		// quarter days, which decimal writes exactly.
		jds = append(jds, "'"+strconv.FormatFloat(2440587.5+float64(utc.Unix())/86400, 'f', -1, 64)+"'")
	}

	ref := lttReference{
		SchemaVersion: lttReferenceSchemaVersion,
		Fetched:       time.Now().UTC().Format(time.RFC3339),
		Query:         lttQuery,
	}

	if ep, ok := remote.Lookup(remote.JPLHorizons); ok {
		ref.Source = ep.URL
	}

	for _, e := range lttEpochs {
		ref.EpochsUTC = append(ref.EpochsUTC, e.UTC)
	}

	ref.Geocenter, ref.Ephemeris, ref.EOPFile = fetchBarycenterVectors(t, "500@399", "", jds)

	for _, s := range lttSites {
		coordinates := fmt.Sprintf("%s,%s,%s", strconv.FormatFloat(s.Lon, 'f', -1, 64),
			strconv.FormatFloat(s.Lat, 'f', -1, 64), strconv.FormatFloat(s.HeightM/1000, 'f', -1, 64))

		vectors, ephemeris, _ := fetchBarycenterVectors(t, "coord@399", coordinates, jds)
		if ephemeris != ref.Ephemeris {
			t.Fatalf("%s: Horizons answered from %s, the geocenter from %s", s.Name, ephemeris, ref.Ephemeris)
		}

		site := s
		site.SSB = vectors
		ref.Sites = append(ref.Sites, site)
	}

	reportLTTChange(t, ref)

	if !*updateLTT {
		t.Logf("%s not written; pass -update-ltt to rewrite it", lttReferencePath)

		return
	}

	out, err := json.MarshalIndent(ref, "", "  ")
	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Clean(lttReferencePath), append(out, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Logf("wrote %s: %d sites × %d epochs, %s, EOP %s", lttReferencePath, len(ref.Sites), len(ref.EpochsUTC),
		ref.Ephemeris, ref.EOPFile)
}

// fetchBarycenterVectors asks Horizons for the barycenter's position from
// center, at a site's coordinates when it is coord@399, at each of jds, and
// returns the positions with the ephemeris and EOP file Horizons names.
func fetchBarycenterVectors(t *testing.T, center, coordinates string, jds []string) ([][3]float64, string, string) {
	t.Helper()

	q := url.Values{}
	q.Set("format", "text")
	q.Set("COMMAND", "'0'")
	q.Set("CENTER", "'"+center+"'")

	if coordinates != "" {
		q.Set("COORD_TYPE", "'GEODETIC'")
		q.Set("SITE_COORD", "'"+coordinates+"'")
	}

	q.Set("EPHEM_TYPE", "'VECTORS'")
	q.Set("REF_SYSTEM", "'ICRF'")
	q.Set("REF_PLANE", "'FRAME'")
	q.Set("VEC_TABLE", "'1'")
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
		t.Fatalf("Horizons, center %s: %v", center, err)
	}

	defer func() { _ = body.Close() }()

	raw, err := io.ReadAll(body)
	if err != nil {
		testutil.SkipOnUpstreamFailure(t, err)
		t.Fatalf("Horizons, center %s: %v", center, err)
	}

	text := string(raw)

	var ephemeris, eop string

	if m := horizonsSource.FindStringSubmatch(text); m != nil {
		ephemeris = m[1]
	}

	if m := horizonsEOP.FindStringSubmatch(text); m != nil {
		eop = m[1]
	}

	vectors := parseBarycenterRows(t, center, text, jds)

	if ephemeris == "" || eop == "" {
		t.Fatalf("Horizons, center %s: no ephemeris or EOP file named in its header", center)
	}

	return vectors, ephemeris, eop
}

// parseBarycenterRows reads the rows between $$SOE and $$EOE, one per time
// asked for and in its order: JDUT, the calendar date, X, Y, Z.
func parseBarycenterRows(t *testing.T, center, text string, jds []string) [][3]float64 {
	t.Helper()

	var (
		rows [][3]float64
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
		if len(cols) < 5 {
			t.Fatalf("Horizons, center %s: row %q has %d columns", center, line, len(cols))
		}

		var row [3]float64

		for k := range row {
			v, err := strconv.ParseFloat(strings.TrimSpace(cols[2+k]), 64)
			if err != nil {
				t.Fatalf("Horizons, center %s: row %q: %v", center, line, err)
			}

			row[k] = v
		}

		jd, err := strconv.ParseFloat(strings.TrimSpace(cols[0]), 64)
		want, _ := strconv.ParseFloat(strings.Trim(jds[min(len(rows), len(jds)-1)], "'"), 64)

		if err != nil || math.Abs(jd-want) > 1e-9 {
			t.Fatalf("Horizons, center %s: row %d is at JD %q, asked for %v", center, len(rows), cols[0], want)
		}

		rows = append(rows, row)
	}

	if len(rows) != len(jds) {
		t.Fatalf("Horizons, center %s: %d rows for %d times\n%s", center, len(rows), len(jds), text[:min(len(text), 2000)])
	}

	return rows
}

// reportLTTChange logs how far ref has moved from the checked-in reference.
func reportLTTChange(t *testing.T, ref lttReference) {
	t.Helper()

	data, err := os.ReadFile(filepath.Clean(lttReferencePath))
	if err != nil {
		t.Logf("no checked-in %s to compare with: %v", lttReferencePath, err)

		return
	}

	var old lttReference
	if err := json.Unmarshal(data, &old); err != nil || len(old.Sites) != len(ref.Sites) || len(old.Geocenter) != len(ref.Geocenter) {
		t.Logf("the checked-in %s does not match this layout (%v)", lttReferencePath, err)

		return
	}

	moved := func(a, b [3]float64) float64 {
		return math.Sqrt((a[0]-b[0])*(a[0]-b[0])+(a[1]-b[1])*(a[1]-b[1])+(a[2]-b[2])*(a[2]-b[2])) * 1000
	}

	var worst float64

	for i := range ref.Geocenter {
		worst = max(worst, moved(ref.Geocenter[i], old.Geocenter[i]))

		for s := range ref.Sites {
			worst = max(worst, moved(ref.Sites[s].SSB[i], old.Sites[s].SSB[i]))
		}
	}

	t.Logf("Horizons' answer is at most %.3f m from the checked-in one (%s, EOP %s, fetched %s)",
		worst, old.Ephemeris, old.EOPFile, old.Fetched)
}
