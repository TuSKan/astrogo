package mast

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/remote"
	"github.com/TuSKan/astrogo/unit"
)

// wasp4 is WASP-4's TESS Input Catalog number.
const wasp4 = 402026209

// wasp4Position is WASP-4's position in the TESS Input Catalog.
var wasp4Position = coord.NewICRS(angle.Deg(353.562857592931), angle.Deg(-42.06140263014))

// serveFixture answers every request with the testdata file name, and keeps
// the last request's "request" form value in asked.
func serveFixture(t *testing.T, name string, asked *string) {
	t.Helper()

	body, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*asked = r.PostFormValue("request")

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)

	redirect(t, srv.URL)
}

// TestTESSLightCurvesOfWASP4 reads MAST's answer for WASP-4, recorded on
// 2026-12-16: 17 SPOC time series, of which 14 are one sector's light curve
// at 2 minutes or 20 seconds and 3 the data validation time series of runs
// over several sectors.
func TestTESSLightCurvesOfWASP4(t *testing.T) {
	var asked string

	serveFixture(t, "tess-wasp4.json", &asked)

	curves, err := TESSLightCurves(t.Context(), wasp4)
	if err != nil {
		t.Fatalf("TESSLightCurves: %v", err)
	}

	type sectorExposure struct {
		sector  int
		seconds float64
	}

	want := []sectorExposure{
		{2, 120}, {28, 20}, {28, 120}, {29, 20}, {29, 120}, {69, 120}, {96, 20}, {96, 120},
		{103, 20}, {103, 120}, {105, 20}, {105, 120}, {106, 20}, {106, 120},
	}

	got := make([]sectorExposure, 0, len(curves))
	for _, c := range curves {
		got = append(got, sectorExposure{c.Sector, c.Exposure.Seconds()})

		if c.TIC != wasp4 {
			t.Errorf("sector %d: TIC %d, want %d", c.Sector, c.TIC, wasp4)
		}
	}

	if len(got) != len(want) {
		t.Fatalf("sectors and exposures %v, want %v", got, want)
	}

	for i := range want {
		if got[i] != want[i] {
			t.Errorf("light curve %d: %v, want %v", i, got[i], want[i])
		}
	}

	if c := curves[0]; c.Name != "s0002/0000/0004/0202/6209/tess2018234235059-s0002-0000000402026209-0121-s_lc.fits" {
		t.Errorf("sector 2's light curve is at %q", c.Name)
	}

	if c := curves[1]; c.Name != "s0028/0000/0004/0202/6209/tess2020212050318-s0028-0000000402026209-0190-a_fast-lc.fits" ||
		c.Exposure != unit.Seconds(20) {
		t.Errorf("sector 28's 20-second light curve is %+v", c)
	}

	// Every one is at WASP-4's TESS Input Catalog position.
	for _, c := range curves {
		if !c.Position.Equal(wasp4Position) {
			t.Errorf("sector %d's light curve is at %v, want %v", c.Sector, c.Position, wasp4Position)
		}
	}

	// The query asks the CAOM table for the star's SPOC time series.
	checkRequest(t, asked, "Mast.Caom.Filtered", "", map[string]string{
		"obs_collection": "TESS", "provenance_name": "SPOC", "dataproduct_type": "timeseries", "target_name": "402026209",
	})
}

// checkRequest checks that asked is a CAOM request of the service, for the
// light curves' columns, with the position, empty for none, and the filters.
func checkRequest(t *testing.T, asked, service, position string, wantFilters map[string]string) {
	t.Helper()

	var request struct {
		Service string `json:"service"`
		Params  struct {
			Columns  string `json:"columns"`
			Position string `json:"position"`
			Filters  []struct {
				Name   string   `json:"paramName"`
				Values []string `json:"values"`
			} `json:"filters"`
		} `json:"params"`
	}

	if err := json.Unmarshal([]byte(asked), &request); err != nil {
		t.Fatalf("request %q: %v", asked, err)
	}

	filters := map[string]string{}
	for _, f := range request.Params.Filters {
		filters[f.Name] = strings.Join(f.Values, ",")
	}

	if request.Service != service || len(filters) != len(wantFilters) {
		t.Errorf("asked %s with %v, want %s with %v", request.Service, filters, service, wantFilters)
	}

	for k, v := range wantFilters {
		if filters[k] != v {
			t.Errorf("filter %s = %q, want %q", k, filters[k], v)
		}
	}

	if c := request.Params.Columns; c != "target_name,sequence_number,t_exptime,dataURL,s_ra,s_dec" {
		t.Errorf("asked for the columns %q", c)
	}

	if request.Params.Position != position {
		t.Errorf("asked for the position %q, want %q", request.Params.Position, position)
	}
}

// TestTESSLightCurvesOfAStarWithNone reads MAST's answer for TIC 0, which
// has no row: no light curves, and no error.
func TestTESSLightCurvesOfAStarWithNone(t *testing.T) {
	var asked string

	serveFixture(t, "tess-none.json", &asked)

	curves, err := TESSLightCurves(t.Context(), 0)
	if err != nil || len(curves) != 0 {
		t.Errorf("TESSLightCurves = %v, %v; want none and no error", curves, err)
	}
}

// TestTESSLightCurvesReportsMASTsError reads the answer MAST gave on
// 2026-12-16 to a query for a column it does not have.
func TestTESSLightCurvesReportsMASTsError(t *testing.T) {
	var asked string

	serveFixture(t, "tess-error.json", &asked)

	_, err := TESSLightCurves(t.Context(), wasp4)
	if !errors.Is(err, ErrAPIError) || !strings.Contains(err.Error(), "Request failed.") {
		t.Errorf("TESSLightCurves = %v, want ErrAPIError with MAST's message", err)
	}
}

// TestTESSLightCurvesReportsACutBody: an answer whose body ends before the
// length its headers declare is the read's error.
func TestTESSLightCurvesReportsACutBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "1000")
		_, _ = w.Write([]byte(`{"status":"COMPLETE","data":[`))
	}))
	t.Cleanup(srv.Close)

	redirect(t, srv.URL)

	if _, err := TESSLightCurves(t.Context(), wasp4); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("TESSLightCurves = %v, want io.ErrUnexpectedEOF", err)
	}
}

// TestTESSLightCurvesOffline: the answer is never cached, so an offline
// client is refused.
func TestTESSLightCurvesOffline(t *testing.T) {
	scope := remote.Capture(remote.MAST)
	t.Cleanup(scope.Restore)

	was := remote.Offline()

	t.Cleanup(func() { remote.SetOffline(was) })

	remote.SetOffline(true)

	if _, err := TESSLightCurves(t.Context(), wasp4); !errors.Is(err, remote.ErrOffline) {
		t.Errorf("TESSLightCurves offline = %v, want remote.ErrOffline", err)
	}
}

// TestParseTESSLightCurvesRefusesAnInvalidAnswer: an answer that is not a
// whole list of the star's light curves is ErrAPIError.
func TestParseTESSLightCurvesRefusesAnInvalidAnswer(t *testing.T) {
	row := func(target string, sector int, exposure float64, uri string) string {
		return tessRowJSON(t, target, sector, exposure, uri, 353.562857592931, -42.06140263014)
	}

	sector2 := "mast:TESS/product/tess2018234235059-s0002-0000000402026209-0121-s_lc.fits"
	good := row("402026209", 2, 120, sector2)

	if curves, err := parseTESSLightCurves([]byte(answer("COMPLETE", 1, good)), wasp4); err != nil || len(curves) != 1 {
		t.Fatalf("a valid answer: %v, %v", curves, err)
	}

	cases := map[string]string{
		"not JSON":             `{"status":`,
		"unfinished":           answer("EXECUTING", 1, good),
		"cut short":            answer("COMPLETE", 10, good),
		"another star":         answer("COMPLETE", 1, row("402026210", 2, 120, sector2)),
		"another sector":       answer("COMPLETE", 1, row("402026209", 3, 120, sector2)),
		"no exposure":          answer("COMPLETE", 1, row("402026209", 2, 0, sector2)),
		"no sector":            answer("COMPLETE", 1, row("402026209", 0, 120, strings.Replace(sector2, "-s0002-", "-s0000-", 1))),
		"another archive":      answer("COMPLETE", 1, row("402026209", 2, 120, "mast:HST/product/x-s0002-0000000402026209-_lc.fits")),
		"no archive":           answer("COMPLETE", 1, row("402026209", 2, 120, strings.TrimPrefix(sector2, "mast:TESS/product/"))),
		"a directory":          answer("COMPLETE", 1, row("402026209", 2, 120, "mast:TESS/product/x/tess-s0002-0000000402026209-_lc.fits")),
		"a parent directory":   answer("COMPLETE", 1, row("402026209", 2, 120, "mast:TESS/product/../tess-s0002-0000000402026209-_lc.fits")),
		"a Windows separator":  answer("COMPLETE", 1, row("402026209", 2, 120, `mast:TESS/product/x\tess-s0002-0000000402026209-_lc.fits`)),
		"another star's curve": answer("COMPLETE", 1, row("402026209", 2, 120, "mast:TESS/product/tess2018234235059-s0002-0000000402026210-0121-s_lc.fits")),
		"no position":          answer("COMPLETE", 1, tessRowJSON(t, "402026209", 2, 120, sector2, nil, -42.06140263014)),
		"no declination":       answer("COMPLETE", 1, tessRowJSON(t, "402026209", 2, 120, sector2, 353.562857592931, nil)),
		"beyond the pole":      answer("COMPLETE", 1, tessRowJSON(t, "402026209", 2, 120, sector2, 353.562857592931, -92.5)),
	}

	for name, body := range cases {
		if curves, err := parseTESSLightCurves([]byte(body), wasp4); !errors.Is(err, ErrAPIError) {
			t.Errorf("%s: %v, %v; want ErrAPIError", name, curves, err)
		}
	}
}

// tessRowJSON is a CAOM answer's row, with a nil right ascension or
// declination left null.
func tessRowJSON(t *testing.T, target string, sector int, exposure float64, uri string, ra, dec any) string {
	t.Helper()

	r, err := json.Marshal(map[string]any{
		"target_name": target, "sequence_number": sector, "t_exptime": exposure, "dataURL": uri, "s_ra": ra, "s_dec": dec,
	})
	if err != nil {
		t.Fatal(err)
	}

	return string(r)
}

// answer is a CAOM answer of the status, which says it filtered the number
// of rows, holding the rows.
func answer(status string, filtered int, rows ...string) string {
	return `{"status":"` + status + `","msg":"","data":[` + strings.Join(rows, ",") +
		`],"paging":{"rowsFiltered":` + strconv.Itoa(filtered) + `}}`
}

func TestPlainFileName(t *testing.T) {
	for name, plain := range map[string]bool{
		"tess2018234235059-s0002-0000000402026209-0121-s_lc.fits": true,
		"a_fast-lc.fits": true,
		"":               false,
		".":              false,
		"..":             false,
		"a/b":            false,
		`a\b`:            false,
		"a b":            false,
		"a:b":            false,
	} {
		if got := plainFileName(name); got != plain {
			t.Errorf("plainFileName(%q) = %v, want %v", name, got, plain)
		}
	}
}
