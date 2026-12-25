package examples_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/TuSKan/astrogo/internal/remotetest"
	"github.com/TuSKan/astrogo/internal/testutil"
	"github.com/TuSKan/astrogo/remote"
)

// networkExamples names, for each example the README's Network column says
// reaches the network, the endpoints it reaches. TestNetworkExamplesRun, under
// the network tag, runs every one nightly and skips one whose endpoints
// cannot be reached, as the network tests skip; TestNetworkExamplesAreListed
// holds this table to the README's in both directions (#1188).
var networkExamples = map[string][]remote.EndpointID{
	"05_resolve_name":          {remote.SIMBAD, remote.MAST, remote.OpenNGC, remote.IERSFinals2000A},
	"09_geometry_events":       {remote.NAIFSPK, remote.NAIFLSK, remote.IERSFinals2000A},
	"11_skyfield_verify":       {remote.NAIFSPK, remote.NAIFLSK, remote.IERSFinals2000A},
	"12_satellite_tracking":    {remote.CelesTrak, remote.IERSFinals2000A},
	"15_target_details":        {remote.SIMBAD, remote.CelesTrak, remote.OpenNGC, remote.NAIFSPK, remote.NAIFLSK, remote.IERSFinals2000A},
	"18_sky_brightness":        {remote.GaiaStarMap, remote.SFDDustMap, remote.IERSFinals2000A},
	"20_whats_visible_tonight": {remote.SIMBAD, remote.OpenNGC, remote.JPLSBDBQuery, remote.JPLHorizonsSPK, remote.NAIFSPK, remote.NAIFLSK, remote.IERSFinals2000A},
	"22_kepler_propagator":     {remote.JPLSBDB},
	"25_sky_brightness_compare": {
		remote.GaiaStarMap, remote.SFDDustMap, remote.CALSPEC, remote.IERSFinals2000A,
	},
	"26_exoplanet": {
		remote.KBONUSBKG, remote.KeplerTargetPixels, remote.KeplerPRF, remote.GaiaAIP, remote.ExoplanetArchive,
	},
}

// control builds a request to the service at base, the URL of ep as remote
// resolves it, or to ep's mirrors, that cannot be wrong.
type control func(ctx context.Context, base string, ep remote.Endpoint) func() error

// nightlyCached holds the file endpoints whose files the nightly run restores
// from its cache, so an outage at one of their sources fails no example: remote
// serves the cached copy, a Mutable one included when its source cannot answer.
//
// The workflow saves that cache again on the first night its job passes after an
// example has changed. Until then a new example's files are asked of their
// source every night. 26_exoplanet's three Kepler endpoints were in that state
// when their archive failed, and have controls instead.
var nightlyCached = map[remote.EndpointID]bool{
	remote.OpenNGC:         true,
	remote.IERSFinals2000A: true,
	remote.NAIFSPK:         true,
	remote.NAIFLSK:         true,
	remote.GaiaStarMap:     true,
	remote.SFDDustMap:      true,
	remote.CALSPEC:         true,
}

// controls holds a control for each API service an example reaches, and for
// each file endpoint that is not in nightlyCached. TestNetworkExamplesRun asks
// the services of an example that failed: one that fails its control too is
// degraded, and the failure is not evidence against the example.
// TestEveryAPIServiceHasAControl holds networkExamples to it.
var controls = map[remote.EndpointID]control{
	remote.SIMBAD: func(ctx context.Context, base string, ep remote.Endpoint) func() error {
		return testutil.TAPControl(ctx, base, "basic", "main_id", remotetest.MirrorURLs(ep)...)
	},
	remote.GaiaAIP: func(ctx context.Context, base string, ep remote.Endpoint) func() error {
		return testutil.TAPControl(ctx, base, "gaiadr3.gaia_source", "source_id", remotetest.MirrorURLs(ep, "gaiadr3")...)
	},
	remote.ExoplanetArchive: func(ctx context.Context, base string, ep remote.Endpoint) func() error {
		return testutil.TAPControl(ctx, base, "cumulative", "kepid", remotetest.MirrorURLs(ep)...)
	},
	remote.MAST: getControl(url.Values{
		"request": {`{"service":"Mast.Name.Lookup","params":{"input":"M31","format":"json"}}`},
	}, `"canonicalName"`),
	remote.CelesTrak:      getControl(url.Values{"CATNR": {"25544"}, "FORMAT": {"JSON"}}, `"OBJECT_NAME":"ISS (ZARYA)"`),
	remote.JPLSBDB:        getControl(url.Values{"sstr": {"1"}}, "Ceres"),
	remote.JPLSBDBQuery:   getControl(url.Values{"fields": {"full_name"}, "limit": {"1"}}, "Ceres"),
	remote.JPLHorizonsSPK: getControl(url.Values{"format": {"text"}, "COMMAND": {"'499'"}, "MAKE_EPHEM": {"'NO'"}}, "Mars"),

	remote.KBONUSBKG:          fileControl("0108/010874614/hlsp_kbonus-bkg_kepler_kepler_kic-010874614_kepler_v1.0_lc.fits"),
	remote.KeplerTargetPixels: fileControl("0108/010874614/kplr010874614-2009166043257_lpd-targ.fits.gz"),
	remote.KeplerPRF:          fileControl("kplr23.2_2011265_prf.fits"),
}

// getControl is a control asking the service for query and passing an answer
// that holds want, through testutil.HTTPControl, for a service with no mirrors.
func getControl(query url.Values, want string) control {
	return func(ctx context.Context, base string, _ remote.Endpoint) func() error {
		return testutil.HTTPControl(ctx, base+"?"+query.Encode(), want)
	}
}

// fileControl is a control asking a file endpoint for name, a file it serves,
// through testutil.FileControl.
func fileControl(name string) control {
	return func(ctx context.Context, base string, _ remote.Endpoint) func() error {
		return testutil.FileControl(ctx, base+name)
	}
}

// TestEveryAPIServiceHasAControl holds controls to networkExamples: every API
// service an example reaches has a control, so its outage skips the example
// rather than failing the nightly run, and every control is for a service an
// example reaches. CelesTrak answered 503 on 2026-11-25 and failed two
// examples, since only SIMBAD had one.
//
// A file endpoint has one too, unless nightlyCached lists it, as one whose
// files the nightly run has already. Every file endpoint used to be left out on
// that ground, which was not true of 26_exoplanet's: STScI's archive answered
// 503 to two of its files on 2026-12-21 and 22, and failed the run. A control
// asks once, after the example has failed, so it recognizes a source that is
// down and not one that fails a request in thirty. What keeps such a source
// from failing the run is the cache, by which it is not asked.
func TestEveryAPIServiceHasAControl(t *testing.T) {
	t.Parallel()

	reached := map[remote.EndpointID]bool{}

	for name, ids := range networkExamples {
		for _, id := range ids {
			reached[id] = true

			ep, ok := remote.Lookup(id)
			if !ok {
				t.Errorf("%s reaches %q, which is not registered", name, id)

				continue
			}

			_, controlled := controls[id]

			switch {
			case ep.Kind == remote.KindAPI && !controlled:
				t.Errorf("%s reaches the API service %q, which has no control", name, id)
			case ep.Kind == remote.KindFile && !controlled && !nightlyCached[id]:
				t.Errorf("%s reads files of %q, which has no control and is not in nightlyCached", name, id)
			}
		}
	}

	for id := range controls {
		if !reached[id] {
			t.Errorf("controls holds %q, which no example reaches", id)
		}
	}

	for id := range nightlyCached {
		if !reached[id] {
			t.Errorf("nightlyCached holds %q, which no example reaches", id)
		}

		if _, ok := controls[id]; ok {
			t.Errorf("%q is in nightlyCached and has a control, and needs one of them", id)
		}
	}
}

// TestFileControlsTellAnOutageFromAnAnswer runs the control of every file
// endpoint against a server of its own: it asks for one file of the endpoint's,
// passes when the source has it or says it has not, and fails when the source
// is down. A control for an API, which wants a 200 and a word in it, would skip
// an example whose file has moved.
func TestFileControlsTellAnOutageFromAnAnswer(t *testing.T) {
	t.Parallel()

	tested := 0

	for id, control := range controls {
		ep, ok := remote.Lookup(id)
		if !ok || ep.Kind != remote.KindFile {
			continue
		}

		tested++

		base, err := url.Parse(ep.URL)
		if err != nil {
			t.Fatal(err)
		}

		for status, passes := range map[int]bool{
			http.StatusPartialContent:     true,
			http.StatusNotFound:           true,
			http.StatusServiceUnavailable: false,
		} {
			var asked testutil.Recorded[string]

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				asked.Set(r.URL.Path)
				w.WriteHeader(status)
			}))
			t.Cleanup(srv.Close)

			err := control(t.Context(), srv.URL+base.Path, ep)()
			if (err == nil) != passes {
				t.Errorf("%s: the control returned %v for a source answering %d, want passes=%v", id, err, status, passes)
			}

			name, under := strings.CutPrefix(asked.Get(), base.Path)
			if !under || name == "" || strings.HasSuffix(name, "/") {
				t.Errorf("%s: the control asked for %q, want a file under %s", id, asked.Get(), base.Path)
			}
		}
	}

	if tested == 0 {
		t.Error("controls holds no file endpoint, so this tests nothing")
	}
}

// exampleRow matches a row of the README's examples table, capturing the
// example's name and its Network column:
//
//	| [`05_resolve_name`](examples/05_resolve_name/) | ... | SIMBAD and MAST, live; OpenNGC, once |
var exampleRow = regexp.MustCompile("(?m)^\\| \\[`([0-9]{2}_[a-z0-9_]+)`\\]\\(examples/[^)]+\\) \\|.*\\| ([^|]+?) \\|\\s*$")

// readmeNetworkExamples returns the examples the README says reach the
// network: every row whose Network column is not "none".
func readmeNetworkExamples(t *testing.T) []string {
	t.Helper()

	readme, err := os.ReadFile(filepath.Join("..", "README.md"))
	if err != nil {
		t.Fatalf("read README: %v", err)
	}

	var names []string

	for _, m := range exampleRow.FindAllStringSubmatch(string(readme), -1) {
		if strings.TrimSpace(m[2]) != "none" {
			names = append(names, m[1])
		}
	}

	// As for offlineExamples: almost nothing means the pattern stopped
	// matching the table, not that the examples went offline.
	if len(names) < 5 {
		t.Fatalf("found %d network examples in the README; the table no longer matches exampleRow", len(names))
	}

	return names
}

// TestNetworkExamplesAreListed holds networkExamples to the README: every
// example the README says reaches the network has its endpoints listed, so
// the nightly run covers it, and every listed example is one the README says
// reaches the network, with a directory that exists.
func TestNetworkExamplesAreListed(t *testing.T) {
	t.Parallel()

	readme := readmeNetworkExamples(t)

	for _, name := range readme {
		if _, ok := networkExamples[name]; !ok {
			t.Errorf("the README says %s reaches the network, but networkExamples does not list it", name)
		}
	}

	for name, ids := range networkExamples {
		if !slices.Contains(readme, name) {
			t.Errorf("networkExamples lists %s, which the README does not say reaches the network", name)
		}

		// The directory holds at least one program, or this fails.
		examplePrograms(t, name)

		for _, id := range ids {
			if _, ok := remote.Lookup(id); !ok {
				t.Errorf("%s lists endpoint %q, which remote does not register", name, id)
			}
		}
	}
}

// examplePrograms returns the main packages of the example in dir, as go run
// takes them: the directory itself, or each subdirectory holding a program,
// as 15_target_details holds one per kind of target.
func examplePrograms(t *testing.T, dir string) []string {
	t.Helper()

	var pkgs []string

	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if !d.IsDir() && d.Name() == "main.go" {
			pkgs = append(pkgs, "./"+filepath.ToSlash(filepath.Dir(path)))
		}

		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", dir, err)
	}

	if len(pkgs) == 0 {
		t.Fatalf("%s holds no program", dir)
	}

	return pkgs
}
