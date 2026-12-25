package gaia

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/catalog/resolve"
	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/remote"
)

// ebFixtures holds ESA's answers to EclipsingBinaries' own queries, as its
// archive writes them for "votable", in BINARY2: wasp4.vot for a 0.5° cone
// around WASP-4, and koi-NNNNN.vot for a 3″ cone around each Kepler binary
// TestEclipseTimesAgreeWithKepler names. Recorded 2026-12-16.
const ebFixtures = "testdata/eclipsing_binaries"

// ebServer points the default endpoint at a server answering every query
// with body and status, and returns the queries it was sent.
func ebServer(t *testing.T, status int, body []byte) *[]string {
	t.Helper()

	var queries []string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)

			return
		}

		queries = append(queries, r.PostFormValue("QUERY"))

		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)

	redirect(t, server.URL)

	return &queries
}

// ebFixture reads one of the recorded answers.
func ebFixture(t *testing.T, name string) []byte {
	t.Helper()

	b, err := os.ReadFile(filepath.Join(ebFixtures, name))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}

	return b
}

// eclipsingBinaries asks a provider of release r for the eclipsing binaries
// within radius of ra, dec, in degrees.
func eclipsingBinaries(t *testing.T, r Release, ra, dec float64, radius angle.Angle) ([]EclipsingBinary, error) {
	t.Helper()

	p, err := New("", WithRelease(r))
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	return p.EclipsingBinaries(context.Background(), resolve.ConeRequest{Center: coord.NewICRS(angle.Deg(ra), angle.Deg(dec)), Radius: radius})
}

// circleOf reads the cone a query asks for: its center and radius, in
// degrees.
func circleOf(t *testing.T, query string) (ra, dec, radius float64) {
	t.Helper()

	m := regexp.MustCompile(`CIRCLE\('ICRS', ([-0-9.]+), ([-0-9.]+), ([0-9.]+)\)`).FindStringSubmatch(query)
	if m == nil {
		t.Fatalf("no CIRCLE in the query:\n%s", query)
	}

	var v [3]float64

	for i := range v {
		var err error
		if v[i], err = strconv.ParseFloat(m[i+1], 64); err != nil {
			t.Fatalf("CIRCLE %q: %v", m[0], err)
		}
	}

	return v[0], v[1], v[2]
}

// gaiaTime is the time t, in days of TCB from JD 2455197.5, as Gaia's
// variability tables give a time.
func gaiaTime(t epoch.Time) float64 {
	jd1, jd2 := t.TCB().JDParts()

	return (jd1 - 2455197.5) + jd2
}

func TestEclipsingBinariesReadsESAsAnswer(t *testing.T) {
	queries := ebServer(t, http.StatusOK, ebFixture(t, "wasp4.vot"))

	got, err := eclipsingBinaries(t, DR3, 353.562915, -42.061779, angle.Deg(0.5))
	if err != nil {
		t.Fatalf("EclipsingBinaries: %v", err)
	}

	q := (*queries)[0]
	for _, want := range []string{
		"SELECT TOP 100 e.source_id AS source_id, g.ra AS ra, g.dec AS dec, g.phot_g_mean_mag AS phot_g_mean_mag, ",
		"FROM gaiadr3.vari_eclipsing_binary AS e JOIN gaiadr3.gaia_source AS g ON g.source_id = e.source_id ",
		") ORDER BY dist ASC",
		"e.derived_secondary_ecl_depth_error AS derived_secondary_ecl_depth_error",
	} {
		if !strings.Contains(q, want) {
			t.Errorf("query lacks %q:\n%s", want, q)
		}
	}

	if ra, dec, radius := circleOf(t, q); math.Abs(ra-353.562915) > 1e-12 || math.Abs(dec+42.061779) > 1e-12 || radius != 0.5 {
		t.Errorf("cone around %v, %v of %v°, want 353.562915, -42.061779 of 0.5°", ra, dec, radius)
	}

	if len(got) != 2 || got[0].Designation != "Gaia DR3 6535499147021417344" || got[1].Designation != "Gaia DR3 6535417336484311296" {
		t.Fatalf("binaries %+v, want the two ESA lists within 0.5° of WASP-4, nearest first", got)
	}

	// The nearer one's columns as ESA's CSV answer to the same query gives
	// them.
	const (
		frequency      = 2.593772742680483
		frequencyError = 1.8579718e-05
		reference      = 2148.76904305571
		primary        = 0.7371357
		secondary      = 0.24569954
	)

	b := got[0]
	period := 1 / frequency

	if b.Position.RA().Degrees() != 353.4739574776381 || b.Position.Dec().Degrees() != -42.051609851074204 || b.G != 16.301437 || b.Ranking != 0.485656 {
		t.Errorf("position %v, G %v, ranking %v; want ESA's 353.4739574776381, -42.051609851074204, 16.301437, 0.485656", b.Position, b.G, b.Ranking)
	}

	if !near(b.Period.Days(), period, 1e-15) || !near(b.PeriodSigma.Days(), frequencyError*period*period, 1e-12) {
		t.Errorf("period %v ± %v, want %v days ± %v", b.Period.Days(), b.PeriodSigma.Days(), period, frequencyError*period*period)
	}

	for _, c := range []struct {
		name              string
		e                 *Eclipse
		phase, sigma      float64
		depth, depthSigma float64
	}{
		{"primary", b.Primary, primary, 0.012746333, 0.16254494, 0.024160268},
		{"secondary", b.Secondary, secondary, 0.0069146412, 0.08390855, 0.007384139},
	} {
		if c.e == nil {
			t.Fatalf("%s eclipse missing", c.name)
		}

		// Gaia's time is TCB; the eclipse's is the same instant in TDB.
		if got, want := gaiaTime(c.e.Time), reference+c.phase*period; math.Abs(got-want) > 1e-9 || c.e.Time.Scale() != epoch.TDB {
			t.Errorf("%s at %.10f days of Gaia time in %v, want %.10f in TDB", c.name, got, c.e.Time.Scale(), want)
		}

		if !near(c.e.TimeSigma.Days(), c.sigma*period, 1e-12) || !near(c.e.Duration.Days(), 0.4*period, 1e-12) || c.e.DurationSigma != 0 ||
			c.e.Depth != c.depth || c.e.DepthSigma != c.depthSigma {
			t.Errorf("%s %+v, want σ %v of a period, duration 0.4 of it ± 0, depth %v ± %v mag", c.name, *c.e, c.sigma, c.depth, c.depthSigma)
		}
	}
}

// TestEclipseTimesAgreeWithKepler sets each Kepler eclipsing binary's
// primary eclipse, as the Kepler pipeline's fit predicts it, beside the one
// Gaia DR3's model gives: the two agree within three standard deviations,
// so Gaia's time scale, its zero and the sense of its phase are read right.
// Each is a KOI the Kepler pipeline marked a false positive for a stellar
// eclipse, with its period, midpoint (BJD − 2454833, TDB) and their upper
// errors from the NASA Exoplanet Archive's cumulative table, 2026-12-16.
func TestEclipseTimesAgreeWithKepler(t *testing.T) {
	for _, k := range []struct {
		name, fixture       string
		ra, dec             float64
		period, periodSigma float64
		mid, midSigma       float64
	}{
		{"K04980.01", "koi-04980.vot", 290.13269, 38.51368, 2.976012511, 1.43e-07, 132.9704424, 4.02e-05},
		{"K05774.01", "koi-05774.vot", 283.8663, 47.228271, 1.21374744, 2.2e-08, 131.7423095, 1.51e-05},
		{"K06460.01", "koi-06460.vot", 295.83401, 39.952259, 2.470283788, 5.22e-07, 133.251861, 0.000176},
		{"K07481.01", "koi-07481.vot", 290.39725, 50.06509, 2.274628199, 1.43e-07, 132.0170362, 5.21e-05},
	} {
		queries := ebServer(t, http.StatusOK, ebFixture(t, k.fixture))

		got, err := eclipsingBinaries(t, DR3, k.ra, k.dec, angle.Arcsec(3))
		if err != nil || len(got) != 1 || got[0].Primary == nil {
			t.Fatalf("%s: %+v, %v; want one binary with a primary eclipse", k.name, got, err)
		}

		if ra, dec, radius := circleOf(t, (*queries)[0]); math.Abs(ra-k.ra) > 1e-12 || math.Abs(dec-k.dec) > 1e-12 || radius != angle.Arcsec(3).Degrees() {
			t.Errorf("%s: cone around %v, %v of %v°, want %v, %v of 3″", k.name, ra, dec, radius, k.ra, k.dec)
		}

		b := got[0]
		if d, s := b.Period.Days()-k.period, math.Hypot(b.PeriodSigma.Days(), k.periodSigma); math.Abs(d) > 3*s {
			t.Errorf("%s: Gaia's period %.7f days is %.2g from Kepler's %.7f, more than 3σ (%.2g)", k.name, b.Period.Days(), d, k.period, s)
		}

		mid := b.Primary.Time.JD() - 2454833
		cycles := math.Round((mid - k.mid) / k.period)
		d := mid - (k.mid + cycles*k.period)
		s := math.Sqrt(b.Primary.TimeSigma.Days()*b.Primary.TimeSigma.Days() + k.midSigma*k.midSigma + cycles*cycles*k.periodSigma*k.periodSigma)

		if math.Abs(d) > 3*s {
			t.Errorf("%s: Gaia's primary eclipse is %.1f minutes from Kepler's prediction %v cycles on, more than 3σ (%.1f minutes)",
				k.name, d*1440, cycles, s*1440)
		}
	}
}

func TestEclipsingBinariesAsksTheProvidersRelease(t *testing.T) {
	queries := ebServer(t, http.StatusOK, []byte("source_id,ra,dec,frequency\n42,10,20,0.5\n"))

	got, err := eclipsingBinaries(t, DR4, 10, 20, angle.Arcsec(1))
	if err != nil || len(got) != 1 {
		t.Fatalf("EclipsingBinaries: %+v, %v; want one binary", got, err)
	}

	if q := (*queries)[0]; !strings.Contains(q, "FROM gaiadr4.vari_eclipsing_binary AS e JOIN gaiadr4.gaia_source AS g ") {
		t.Errorf("a DR4 provider's query does not read DR4's tables:\n%s", q)
	}

	// A row without the columns it can do without has them as NaN, and no
	// eclipse.
	b := got[0]
	if b.Designation != "Gaia DR4 42" || b.Period.Days() != 2 || !math.IsNaN(b.G) || !math.IsNaN(b.PeriodSigma.Days()) ||
		!math.IsNaN(b.Ranking) || b.Primary != nil || b.Secondary != nil {
		t.Errorf("binary %+v, want Gaia DR4 42 with a 2-day period and nothing else", b)
	}
}

func TestEclipsingBinariesLeavesOutUnusableRows(t *testing.T) {
	ebServer(t, http.StatusOK, []byte("source_id,ra,dec,frequency,reference_time,derived_primary_ecl_phase,derived_secondary_ecl_phase\n"+
		"1,10,20,0.5,100,0.25,\n"+
		"x,10,20,0.5,100,0.25,0.75\n"+
		"3,10,95,0.5,100,0.25,0.75\n"+
		"4,10,20,0,100,0.25,0.75\n"+
		"5,10,20,NaN,100,0.25,0.75\n"+
		"6,10,20,0.5,,0.25,0.75\n"+
		"7,10,20,0.5,100,NaN,0.75\n"))

	got, err := eclipsingBinaries(t, DR3, 10, 20, angle.Arcsec(1))
	if err != nil {
		t.Fatalf("EclipsingBinaries: %v", err)
	}

	names := make([]string, 0, len(got))
	for _, b := range got {
		names = append(names, b.Designation)
	}

	if strings.Join(names, ", ") != "Gaia DR3 1, Gaia DR3 6, Gaia DR3 7" {
		t.Fatalf("binaries %v, want 1, 6 and 7: no source, an impossible position, no frequency and a NaN one left out", names)
	}

	// Phases count in periods of 2 days from day 100.
	switch {
	case got[0].Primary == nil || gaiaTime(got[0].Primary.Time) != 100.5 || got[0].Secondary != nil:
		t.Errorf("binary 1: %+v, want a primary at day 100.5 and no secondary", got[0])
	case got[1].Primary != nil || got[1].Secondary != nil:
		t.Errorf("binary 6: %+v, want no eclipse without a reference time", got[1])
	case got[2].Primary != nil || got[2].Secondary == nil || gaiaTime(got[2].Secondary.Time) != 101.5:
		t.Errorf("binary 7: %+v, want no primary and a secondary at day 101.5", got[2])
	}
}

// ebVOTable is a one-binary answer with the given status after its table,
// where the archives write it.
func ebVOTable(status string) []byte {
	return []byte(`<?xml version="1.0"?>
<VOTABLE version="1.4"><RESOURCE type="results">
<INFO name="QUERY_STATUS" value="OK"/>
<TABLE><FIELD name="source_id" datatype="long"/><FIELD name="ra" datatype="double"/><FIELD name="dec" datatype="double"/><FIELD name="frequency" datatype="double"/>
<DATA><TABLEDATA>
<TR><TD>1</TD><TD>10.1</TD><TD>40.1</TD><TD>0.5</TD></TR>
</TABLEDATA></DATA></TABLE>
<INFO name="QUERY_STATUS" value="` + status + `"/>
</RESOURCE></VOTABLE>`)
}

func TestEclipsingBinariesReportsACutAnswer(t *testing.T) {
	ebServer(t, http.StatusOK, ebVOTable("OVERFLOW"))

	got, err := eclipsingBinaries(t, DR3, 10, 40, angle.Deg(1))
	if !errors.Is(err, resolve.ErrTruncated) || len(got) != 1 {
		t.Errorf("a cut answer: %d binaries, %v; want its one binary and ErrTruncated", len(got), err)
	}

	ebServer(t, http.StatusOK, ebVOTable("OK"))

	if got, err := eclipsingBinaries(t, DR3, 10, 40, angle.Deg(1)); err != nil || len(got) != 1 {
		t.Errorf("a whole answer: %d binaries, %v; want its one binary", len(got), err)
	}
}

func TestEclipsingBinariesReportsWhatWentWrong(t *testing.T) {
	queries := ebServer(t, http.StatusOK, ebVOTable("OK"))

	for _, r := range []angle.Angle{angle.Rad(math.NaN()), angle.Arcsec(-1)} {
		if _, err := eclipsingBinaries(t, DR3, 10, 40, r); !errors.Is(err, resolve.ErrInvalidRadius) {
			t.Errorf("radius %g deg: %v, want ErrInvalidRadius", r.Degrees(), err)
		}
	}

	if len(*queries) != 0 {
		t.Errorf("%d queries sent for invalid radii, want none", len(*queries))
	}

	ebServer(t, http.StatusOK, []byte(`<!DOCTYPE html><html><body>The archive is undergoing maintenance</body></html>`))

	if _, err := eclipsingBinaries(t, DR3, 10, 40, angle.Deg(1)); !errors.Is(err, remote.ErrNotServingData) {
		t.Errorf("a web page: %v, want remote.ErrNotServingData", err)
	}

	ebServer(t, http.StatusOK, nil)

	if _, err := eclipsingBinaries(t, DR3, 10, 40, angle.Deg(1)); !errors.Is(err, errNoSourceID) {
		t.Errorf("an empty body: %v, want errNoSourceID", err)
	}

	ebServer(t, http.StatusBadRequest, []byte("Unknown table"))

	if got, err := eclipsingBinaries(t, DR3, 10, 40, angle.Deg(1)); err == nil {
		t.Errorf("an archive's refusal: %+v, want its error", got)
	}
}
