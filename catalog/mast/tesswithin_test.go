package mast

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/catalog/resolve"
	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/remote"
	"github.com/TuSKan/astrogo/unit"
)

// tessFilterValues are the filters every CAOM request for SPOC light curves sets.
var tessFilterValues = map[string]string{"obs_collection": "TESS", "provenance_name": "SPOC", "dataproduct_type": "timeseries"}

// sectorExposure is a light curve's sector and exposure in seconds.
type sectorExposure struct {
	sector  int
	seconds float64
}

// byStar groups light curves by star, in the order they come.
func byStar(curves []TESSLightCurve) (tics []int64, each map[int64][]sectorExposure) {
	each = map[int64][]sectorExposure{}

	for _, c := range curves {
		if _, seen := each[c.TIC]; !seen {
			tics = append(tics, c.TIC)
		}

		each[c.TIC] = append(each[c.TIC], sectorExposure{c.Sector, c.Exposure.Seconds()})
	}

	return tics, each
}

// TestTESSLightCurvesWithinHalfADegreeOfWASP4 reads MAST's answer, recorded
// on 2026-12-16, to the request for the SPOC time series within 0.5° of
// WASP-4: 39 rows of 7 stars, of which 35 are one sector's light curve and 4
// the data validation time series of WASP-4 and TIC 360147541.
func TestTESSLightCurvesWithinHalfADegreeOfWASP4(t *testing.T) {
	var asked string

	serveFixture(t, "tess-cone-wasp4.json", &asked)

	curves, err := TESSLightCurvesWithin(t.Context(), wasp4Position, angle.Deg(.5))
	if err != nil {
		t.Fatalf("TESSLightCurvesWithin: %v", err)
	}

	checkRequest(t, asked, "Mast.Caom.Filtered.Position", "353.562857592931, -42.06140263014, 0.5", tessFilterValues)

	tics, each := byStar(curves)

	want := map[int64][]sectorExposure{
		144276409: {{28, 20}, {28, 120}},
		360147535: {{28, 120}, {29, 120}},
		360147541: {{28, 120}, {29, 120}, {105, 120}, {106, 120}},
		360147564: {{28, 120}, {29, 120}},
		wasp4: {
			{2, 120}, {28, 20}, {28, 120}, {29, 20}, {29, 120}, {69, 120}, {96, 20}, {96, 120},
			{103, 20}, {103, 120}, {105, 20}, {105, 120}, {106, 20}, {106, 120},
		},
		2055697088: {{96, 20}, {96, 120}, {103, 120}, {105, 120}, {106, 120}},
		2055697978: {{69, 120}, {96, 20}, {96, 120}, {103, 120}, {105, 120}, {106, 120}},
	}

	if len(curves) != 35 || !slices.IsSorted(tics) || len(tics) != len(want) {
		t.Fatalf("%d light curves of the stars %v, want 35 of %d stars in TIC order", len(curves), tics, len(want))
	}

	for tic, w := range want {
		if !slices.Equal(each[tic], w) {
			t.Errorf("TIC %d: %v, want %v", tic, each[tic], w)
		}
	}

	for _, c := range curves {
		if sep := coord.Separation(wasp4Position, c.Position); !(sep.Degrees() <= .5) {
			t.Errorf("TIC %d is %v from WASP-4", c.TIC, sep)
		}

		if c.TIC == wasp4 && !c.Position.Equal(wasp4Position) {
			t.Errorf("WASP-4's sector %d light curve is at %v", c.Sector, c.Position)
		}
	}

	if c := curves[0]; c.Name != "s0028/0000/0001/4427/6409/tess2020212050318-s0028-0000000144276409-0190-a_fast-lc.fits" ||
		c.Exposure != unit.Seconds(20) {
		t.Errorf("the first light curve is %+v", c)
	}
}

// TestTESSLightCurvesWithinLeavesOutAStarBeyondTheRadius answers a 0.2°
// request with the 0.5° answer: TIC 360147541, 0.200187° from WASP-4 by
// Astropy's separation, is left out with the stars farther still, and the
// three nearer kept.
func TestTESSLightCurvesWithinLeavesOutAStarBeyondTheRadius(t *testing.T) {
	var asked string

	serveFixture(t, "tess-cone-wasp4.json", &asked)

	curves, err := TESSLightCurvesWithin(t.Context(), wasp4Position, angle.Deg(.2))
	if err != nil {
		t.Fatalf("TESSLightCurvesWithin: %v", err)
	}

	if tics, _ := byStar(curves); !slices.Equal(tics, []int64{144276409, 360147535, wasp4}) {
		t.Errorf("the stars within 0.2° are %v", tics)
	}

	if !strings.HasSuffix(asked, `"position":"353.562857592931, -42.06140263014, 0.2"}}`) {
		t.Errorf("asked %s", asked)
	}
}

// TestTESSLightCurvesWithinCrossesTheEquator reads MAST's answer, recorded
// on 2026-12-16, for the cone of 0.5° at right ascension 100°, declination
// 0°: seven stars, three south of the equator and four north.
func TestTESSLightCurvesWithinCrossesTheEquator(t *testing.T) {
	var asked string

	serveFixture(t, "tess-cone-equator.json", &asked)

	center := coord.NewICRS(angle.Deg(100), angle.Deg(0))

	curves, err := TESSLightCurvesWithin(t.Context(), center, angle.Deg(.5))
	if err != nil {
		t.Fatalf("TESSLightCurvesWithin: %v", err)
	}

	checkRequest(t, asked, "Mast.Caom.Filtered.Position", "100, 0, 0.5", tessFilterValues)

	tics, each := byStar(curves)

	want := map[int64][]sectorExposure{
		53246463: {{6, 120}}, 53247148: {{33, 120}}, 279902487: {{6, 120}}, 301380257: {{33, 120}},
		301380803: {{6, 120}}, 319729686: {{6, 120}}, 393121649: {{33, 120}},
	}

	if len(curves) != 7 || !slices.IsSorted(tics) || len(tics) != len(want) {
		t.Fatalf("light curves of the stars %v, want one each of %d stars in TIC order", tics, len(want))
	}

	south := 0

	for _, c := range curves {
		if !slices.Equal(each[c.TIC], want[c.TIC]) {
			t.Errorf("TIC %d: %v, want %v", c.TIC, each[c.TIC], want[c.TIC])
		}

		if c.Position.Dec() < 0 {
			south++
		}
	}

	if south != 3 {
		t.Errorf("%d stars south of the equator, want 3", south)
	}
}

// TestTESSLightCurvesWithinAsksAtJ2000 sends a center with proper motion as
// it stood at J2000, the TESS Input Catalog's epoch, and a right ascension
// outside 0–360° wrapped into it.
func TestTESSLightCurvesWithinAsksAtJ2000(t *testing.T) {
	var asked string

	serveFixture(t, "tess-none.json", &asked)

	// Barnard's star, which moves 10.4″ a year, at Gaia DR3's epoch.
	barnard := coord.NewICRSWithKinematics(angle.Deg(269.448502525438), angle.Deg(4.73942005111241),
		angle.Arcsec(-0.80234806), angle.Arcsec(10.36206229), angle.Arcsec(0.546975939), unit.KmPerSec(-110.47), epoch.FromJD(2457389, epoch.TDB))

	at2000, err := coord.PropagateEpoch(barnard, epoch.J2000())
	if err != nil {
		t.Fatal(err)
	}

	if _, err := TESSLightCurvesWithin(t.Context(), barnard, angle.Arcmin(1)); err != nil {
		t.Fatalf("TESSLightCurvesWithin: %v", err)
	}

	var ra, dec, radius float64
	if _, err := fmt.Sscanf(position(t, asked), "%g, %g, %g", &ra, &dec, &radius); err != nil {
		t.Fatalf("asked %s: %v", asked, err)
	}

	if sep := coord.Separation(coord.NewICRS(angle.Deg(ra), angle.Deg(dec)), at2000); sep.Arcsec() > 1e-6 {
		t.Errorf("asked at %g, %g, %v from Barnard's star at J2000", ra, dec, sep)
	}

	if sep := coord.Separation(coord.NewICRS(angle.Deg(ra), angle.Deg(dec)), barnard); sep.Arcsec() < 100 {
		t.Errorf("asked at %g, %g, only %v from Barnard's star at J2016", ra, dec, sep)
	}

	for _, c := range []struct {
		ra   float64
		want string
	}{{-10, "350, 0, 0"}, {370, "10, 0, 0"}, {360, "0, 0, 0"}} {
		if _, err := TESSLightCurvesWithin(t.Context(), coord.NewICRS(angle.Deg(c.ra), angle.Deg(0)), 0); err != nil {
			t.Fatalf("TESSLightCurvesWithin at %g: %v", c.ra, err)
		}

		if got := position(t, asked); got != c.want {
			t.Errorf("at right ascension %g asked for %q, want %q", c.ra, got, c.want)
		}
	}
}

// position is the position a CAOM request asks for.
func position(t *testing.T, asked string) string {
	t.Helper()

	_, after, ok := strings.Cut(asked, `"position":"`)
	p, _, closed := strings.Cut(after, `"`)

	if !ok || !closed {
		t.Fatalf("no position in %s", asked)
	}

	return p
}

// TestTESSLightCurvesWithinRefusesACone: a radius or center that is no
// number, or a center that cannot be moved to J2000, is refused before
// anything is sent.
func TestTESSLightCurvesWithinRefusesACone(t *testing.T) {
	asked := false

	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked = true }))
	t.Cleanup(srv.Close)

	redirect(t, srv.URL)

	nan := math.NaN()

	// SOFA's Pmsafe cannot move a star with a parallax of 1e300″.
	unmovable := coord.NewICRSWithKinematics(angle.Deg(150), angle.Deg(20),
		angle.Arcsec(.1), angle.Arcsec(.1), angle.Arcsec(1e300), 0, epoch.FromJD(2457389, epoch.TDB))

	cases := []struct {
		name   string
		center coord.ICRS
		radius angle.Angle
		want   error
	}{
		{"a NaN radius", wasp4Position, angle.Deg(nan), resolve.ErrInvalidRadius},
		{"an infinite radius", wasp4Position, angle.Deg(math.Inf(1)), resolve.ErrInvalidRadius},
		{"a negative radius", wasp4Position, angle.Deg(-1), resolve.ErrInvalidRadius},
		{"a NaN right ascension", coord.NewICRS(angle.Deg(nan), angle.Deg(0)), angle.Deg(1), coord.ErrNotFinite},
		{"an infinite right ascension", coord.NewICRS(angle.Deg(math.Inf(-1)), angle.Deg(0)), angle.Deg(1), coord.ErrNotFinite},
		{"a NaN declination", coord.NewICRS(angle.Deg(0), angle.Deg(nan)), angle.Deg(1), coord.ErrNotFinite},
		{"a declination beyond the pole", coord.NewICRS(angle.Deg(0), angle.Deg(95)), angle.Deg(1), coord.ErrLatitudeRange},
		{"a center that cannot be moved to J2000", unmovable, angle.Deg(1), coord.ErrPropagationFailed},
	}

	for _, c := range cases {
		if curves, err := TESSLightCurvesWithin(t.Context(), c.center, c.radius); !errors.Is(err, c.want) || curves != nil {
			t.Errorf("%s: %v, %v; want %v", c.name, curves, err, c.want)
		}
	}

	if asked {
		t.Error("a refused cone was sent to MAST")
	}
}

// TestTESSLightCurvesWithinOffline: the answer is never cached, so an
// offline client is refused.
func TestTESSLightCurvesWithinOffline(t *testing.T) {
	scope := remote.Capture(remote.MAST)
	t.Cleanup(scope.Restore)

	was := remote.Offline()

	t.Cleanup(func() { remote.SetOffline(was) })

	remote.SetOffline(true)

	if _, err := TESSLightCurvesWithin(t.Context(), wasp4Position, angle.Deg(.1)); !errors.Is(err, remote.ErrOffline) {
		t.Errorf("TESSLightCurvesWithin offline = %v, want remote.ErrOffline", err)
	}
}

// TestParseTESSConeRefusesAnInvalidAnswer: an answer that is not a whole
// list of light curves, each of the star it names, at a position, is
// ErrAPIError.
func TestParseTESSConeRefusesAnInvalidAnswer(t *testing.T) {
	sector2 := "mast:TESS/product/tess2018234235059-s0002-0000000402026209-0121-s_lc.fits"
	dv := "mast:TESS/product/tess2018206190142-s0001-s0036-0000000402026209-00471_dvt.fits"

	row := func(target, uri string, ra, dec any) string {
		return tessRowJSON(t, target, 2, 120, uri, ra, dec)
	}

	parse := func(body string) ([]TESSLightCurve, error) {
		return parseTESSCone([]byte(body), wasp4Position, angle.Deg(1))
	}

	good := row("402026209", sector2, 353.562857592931, -42.06140263014)

	if curves, err := parse(answer("COMPLETE", 2, good, row("402026209", dv, 353.562857592931, -42.06140263014))); err != nil || len(curves) != 1 {
		t.Fatalf("a valid answer: %v, %v", curves, err)
	}

	cases := map[string]string{
		"not JSON":               `{"status":`,
		"an error":               `{"status":"ERROR","msg":"Request failed."}`,
		"unfinished":             answer("EXECUTING", 1, good),
		"cut short":              answer("COMPLETE", 10, good),
		"no TIC":                 answer("COMPLETE", 1, row("WASP-4", sector2, 353.562857592931, -42.06140263014)),
		"TIC 0":                  answer("COMPLETE", 1, row("0", strings.Replace(sector2, "402026209", "000000000", 1), 0., 0.)),
		"a negative TIC":         answer("COMPLETE", 1, row("-402026209", sector2, 353.562857592931, -42.06140263014)),
		"a TIC with a sign":      answer("COMPLETE", 1, row("+402026209", sector2, 353.562857592931, -42.06140263014)),
		"a TIC with a zero":      answer("COMPLETE", 1, row("0402026209", sector2, 353.562857592931, -42.06140263014)),
		"a TIC beyond int64":     answer("COMPLETE", 1, row("99999999999999999999", sector2, 353.562857592931, -42.06140263014)),
		"no TIC, a DV series":    answer("COMPLETE", 1, row("", dv, 353.562857592931, -42.06140263014)),
		"another star's curve":   answer("COMPLETE", 1, row("402026210", sector2, 353.562857592931, -42.06140263014)),
		"no position":            answer("COMPLETE", 1, row("402026209", sector2, nil, nil)),
		"a position not a place": answer("COMPLETE", 1, row("402026209", sector2, 353.562857592931, 120.)),
	}

	for name, body := range cases {
		if curves, err := parse(body); !errors.Is(err, ErrAPIError) {
			t.Errorf("%s: %v, %v; want ErrAPIError", name, curves, err)
		}
	}
}
