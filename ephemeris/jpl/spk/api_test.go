package spk

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/internal/testutil"
	"github.com/TuSKan/astrogo/remote"
)

// testDAFHeader builds a minimal but structurally valid DAF/SPK file
// record: FWD/BWD zero (no summary records), FREE=1 (trivial min-size
// check), little-endian marker.
func testDAFHeader() []byte {
	buf := make([]byte, RecordSize)
	order := binary.LittleEndian

	copy(buf[0:8], "NAIF/DAF")
	order.PutUint32(buf[8:12], 2)  // ND
	order.PutUint32(buf[12:16], 6) // NI
	order.PutUint32(buf[76:80], 0) // FWD
	order.PutUint32(buf[80:84], 0) // BWD
	order.PutUint32(buf[84:88], 1) // FREE
	copy(buf[88:96], "LTL-IEEE")

	return buf
}

func TestApiHorizonsRequest(t *testing.T) {
	// Restore only the specific override this test makes instead of
	// resetting the whole registry, which would also undo whatever else a
	// test running afterward depends on (e.g. reader_test.go's
	// TestSPKReader).
	origEndpoint, _ := remote.Lookup(remote.JPLHorizonsSPK)

	t.Cleanup(func() { _ = remote.SetURL(remote.JPLHorizonsSPK, origEndpoint.URL) })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("COMMAND"); got != "'499'" {
			t.Errorf("COMMAND = %q, want '499'", got)
		}

		// Whole days of TDB, which is how Horizons reads the times.
		if got, want := r.URL.Query().Get("START_TIME")+r.URL.Query().Get("STOP_TIME"), "'JD2451545''JD2451546'"; got != want {
			t.Errorf("START_TIME and STOP_TIME = %s, want %s", got, want)
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"result":"Target body name: Mars"}`))
	}))
	defer srv.Close()

	if err := remote.SetURL(remote.JPLHorizonsSPK, srv.URL); err != nil {
		t.Fatal(err)
	}

	resp, err := apiHorizonsRequest(context.Background(), "499", daySpan{2451545, 2451546})
	if err != nil {
		t.Fatalf("apiHorizonsRequest: %v", err)
	}

	if resp.Result != "Target body name: Mars" {
		t.Errorf("Result = %q, want %q", resp.Result, "Target body name: Mars")
	}
}

func TestMapHorizonsStatus(t *testing.T) {
	cases := []struct {
		status int
		want   error
	}{
		{http.StatusBadRequest, ErrHorizonsBadRequest},
		{http.StatusMethodNotAllowed, ErrHorizonsMethodNA},
		{http.StatusInternalServerError, ErrHorizonsServerError},
		{http.StatusServiceUnavailable, ErrHorizonsUnavailable},
		{http.StatusForbidden, ErrHorizonsUnexpected},
		{http.StatusTooManyRequests, ErrHorizonsUnexpected},
		{http.StatusBadGateway, ErrHorizonsUnexpected},
	}

	for _, tt := range cases {
		httpErr := &remote.HTTPError{StatusCode: tt.status}
		if got := mapHorizonsStatus(httpErr); !errors.Is(got, tt.want) {
			t.Errorf("mapHorizonsStatus(%d) = %v, want %v", tt.status, got, tt.want)
		}
	}

	// The status has to survive the mapping, not just the sentinel.
	//
	// internal/testutil.SkipOnUpstreamFailure decides "this is the remote end
	// failing, skip rather than fail CI" by looking for an error carrying
	// HTTPStatus() int. When these sentinels replaced the HTTP error instead
	// of wrapping it, a Horizons 503 could not be recognized as downtime and
	// failed tests written to tolerate it (#244). A status with no sentinel of
	// its own went on losing it after that: a 429 or a 502 is downtime too.
	for _, tt := range cases {
		status := tt.status
		mapped := mapHorizonsStatus(&remote.HTTPError{StatusCode: status})

		var carrier interface{ HTTPStatus() int }
		if !errors.As(mapped, &carrier) {
			t.Errorf("mapHorizonsStatus(%d) = %v, which carries no HTTP status; "+
				"upstream downtime becomes indistinguishable from a bad request", status, mapped)

			continue
		}

		if got := carrier.HTTPStatus(); got != status {
			t.Errorf("mapHorizonsStatus(%d) carries status %d", status, got)
		}
	}

	if got := mapHorizonsStatus(remote.ErrOffline); got == nil {
		t.Error("mapHorizonsStatus(non-HTTPError) = nil, want a wrapped error")
	}
}

// TestAHorizonsOutageKeepsItsMark sends each status through the client, whose
// error holds more than the HTTP error: [remote.ErrRetriable] on a status it
// retried, and the host. Wrapping the HTTP error alone lost both (#1391), which
// TestMapHorizonsStatus cannot see, since it builds that error itself.
func TestAHorizonsOutageKeepsItsMark(t *testing.T) {
	t.Cleanup(remote.Capture().Restore)

	for _, c := range []struct {
		status    int
		want      error
		retriable bool
	}{
		{http.StatusBadRequest, ErrHorizonsBadRequest, false},
		{http.StatusMethodNotAllowed, ErrHorizonsMethodNA, false},
		{http.StatusInternalServerError, ErrHorizonsServerError, true},
		{http.StatusServiceUnavailable, ErrHorizonsUnavailable, true},
		{http.StatusTooManyRequests, ErrHorizonsUnexpected, true},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "no", c.status)
		}))
		t.Cleanup(srv.Close)

		if err := remote.SetURL(remote.JPLHorizonsSPK, srv.URL); err != nil {
			t.Fatal(err)
		}

		_, err := apiHorizonsRequest(t.Context(), "433;", daySpan{from: 2460000, to: 2460010})
		if !errors.Is(err, c.want) || errors.Is(err, remote.ErrRetriable) != c.retriable {
			t.Errorf("a %d: %v; want %v, retriable %v", c.status, err, c.want, c.retriable)
		}

		if err != nil && !strings.Contains(err.Error(), srv.URL) {
			t.Errorf("a %d: %q does not name the host", c.status, err)
		}
	}
}

func TestCacheAPIReusesExistingFile(t *testing.T) {
	fsys := tempBucket(t)

	start := epoch.FromJD(2451545.0, epoch.UTC)
	end := epoch.FromJD(2451546.0, epoch.UTC)

	storeKernel(t, fsys, "433.bsp", testKernel(2451544, 2451547))

	readers, err := CacheAPI(context.Background(), fsys, "", "433", start, end)
	if err != nil {
		t.Fatalf("CacheAPI: %v", err)
	}

	if len(readers) != 1 {
		t.Fatalf("expected 1 reader from the already-cached file, got %d", len(readers))
	}

	if err := readers[0].Close(); err != nil {
		t.Errorf("close: %v", err)
	}
}

func TestCacheAPIGeneratesFromHorizons(t *testing.T) {
	// See TestApiHorizonsRequest: restore only the URL override, never
	// call remote.Reset().
	origEndpoint, _ := remote.Lookup(remote.JPLHorizonsSPK)

	t.Cleanup(func() { _ = remote.SetURL(remote.JPLHorizonsSPK, origEndpoint.URL) })

	fsys := tempBucket(t)

	spkB64 := base64.StdEncoding.EncodeToString(testDAFHeader())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"spk_file_id":"20000433","spk":"` + spkB64 + `"}`))
	}))
	defer srv.Close()

	if err := remote.SetURL(remote.JPLHorizonsSPK, srv.URL); err != nil {
		t.Fatal(err)
	}

	start := epoch.FromJD(2451545.0, epoch.UTC)
	end := epoch.FromJD(2451546.0, epoch.UTC)

	readers, err := CacheAPI(context.Background(), fsys, "", "433", start, end)
	if err != nil {
		t.Fatalf("CacheAPI: %v", err)
	}

	if len(readers) != 1 {
		t.Fatalf("expected 1 generated reader, got %d", len(readers))
	}

	if err := readers[0].Close(); err != nil {
		t.Errorf("close: %v", err)
	}

	// Under the name it was asked for by, or it is never found again.
	if _, err := fs.Stat(fsys, "433_2451544_2451547.bsp"); err != nil {
		t.Error("expected the generated SPK object to be stored in the bucket")
	}
}

// TestCacheAPIEscalatesToDESForOutOfRangeIDs is a regression test for a
// real bug found via live testing: CacheAPI used to send only a bare
// designation/SPK-ID as COMMAND (e.g. "20000004"), which the real Horizons
// API rejects outright for any ID past the numbered-asteroid record range
// (~895910) — which every real SBDB asteroid SPK-ID (2000000+its number)
// and every comet SPK-ID always is. Horizons documents the fix itself in
// its own error message: wrap it as "DES=<id>;". Confirmed live that this
// silently made every asteroid/comet Stage-2 ephemeris fetch in
// plan.VisibleTonight fail with ErrNoSegment, with no visible error
// (candidateFromTarget treats a construction failure as "skip this
// candidate"), permanently excluding the entire category from every
// result regardless of real brightness.
//
// A real 8-digit SPK-ID is unambiguously out of the numbered-asteroid
// range, so commandCandidates skips the bare attempt entirely and goes
// straight to DES= — see TestCommandCandidates for that decision in
// isolation; this test's mock server would fail loudly (via the "default"
// unmatched-command branch) if CacheAPI ever sent the bare form anyway.
func TestCacheAPIEscalatesToDESForOutOfRangeIDs(t *testing.T) {
	origEndpoint, _ := remote.Lookup(remote.JPLHorizonsSPK)

	t.Cleanup(func() { _ = remote.SetURL(remote.JPLHorizonsSPK, origEndpoint.URL) })

	fsys := tempBucket(t)
	spkB64 := base64.StdEncoding.EncodeToString(testDAFHeader())

	// Guarded: a retried request can overlap the one it retries, and the late
	// handler would append while the test reads (#1012).
	var (
		mu       sync.Mutex
		recorded []string
	)

	record := func(cmd string) {
		mu.Lock()
		defer mu.Unlock()

		recorded = append(recorded, cmd)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cmd := r.URL.Query().Get("COMMAND")
		record(cmd)

		w.Header().Set("Content-Type", "application/json")

		if cmd == "'DES=20000004;'" {
			_, _ = w.Write([]byte(`{"spk_file_id":"generated20000004","spk":"` + spkB64 + `"}`))
			return
		}

		// Any other command (e.g. a bare "20000004" this test doesn't
		// expect CacheAPI to send anymore) gets the real out-of-bounds
		// response shape, so a regression back to trying it would still
		// surface as a request-count mismatch below, not a false pass.
		_, _ = w.Write([]byte(`{"error":"DXREAD: requested IOBJ= 20000004 is out of bounds"}`))
	}))
	defer srv.Close()

	if err := remote.SetURL(remote.JPLHorizonsSPK, srv.URL); err != nil {
		t.Fatal(err)
	}

	start := epoch.FromJD(2451545.0, epoch.UTC)
	end := epoch.FromJD(2451546.0, epoch.UTC)

	readers, err := CacheAPI(context.Background(), fsys, "", "20000004", start, end)
	if err != nil {
		t.Fatalf("CacheAPI: %v", err)
	}

	defer func() {
		for _, r := range readers {
			_ = r.Close()
		}
	}()

	if len(readers) != 1 {
		t.Fatalf("expected 1 reader from the DES=-escalated request, got %d", len(readers))
	}

	mu.Lock()
	commands := slices.Clone(recorded)
	mu.Unlock()

	if len(commands) != 1 {
		t.Fatalf("expected exactly 1 request (DES= directly, bare form skipped), got %d: %v", len(commands), commands)
	}

	if commands[0] != "'DES=20000004;'" {
		t.Errorf("COMMAND = %q, want %q", commands[0], "'DES=20000004;'")
	}
}

// TestCacheAPIAsksForANameWithAnApostropheWhole: Horizons ends a quoted value
// at the first single apostrophe, and would generate the kernel of whatever the
// rest names (#1394).
func TestCacheAPIAsksForANameWithAnApostropheWhole(t *testing.T) {
	origEndpoint, _ := remote.Lookup(remote.JPLHorizonsSPK)

	t.Cleanup(func() { _ = remote.SetURL(remote.JPLHorizonsSPK, origEndpoint.URL) })

	spkB64 := base64.StdEncoding.EncodeToString(testDAFHeader())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got, want := r.URL.Query().Get("COMMAND"), "'O''Higgins'"; got != want {
			t.Errorf("COMMAND = %s, want %s", got, want)
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"spk_file_id":"generated","spk":"` + spkB64 + `"}`))
	}))
	defer srv.Close()

	if err := remote.SetURL(remote.JPLHorizonsSPK, srv.URL); err != nil {
		t.Fatal(err)
	}

	start := epoch.FromJD(2451545.0, epoch.UTC)
	end := epoch.FromJD(2451546.0, epoch.UTC)

	readers, err := CacheAPI(context.Background(), tempBucket(t), "", "O'Higgins", start, end)
	if err != nil {
		t.Fatalf("CacheAPI: %v", err)
	}

	if len(readers) != 1 {
		t.Errorf("CacheAPI returned %d readers, want 1", len(readers))
	}

	for _, r := range readers {
		_ = r.Close()
	}
}

// TestCacheAPIRetriesWithCAPForComets is a regression test confirming
// CacheAPI's fallback for comets: neither the bare form nor a plain
// "DES=<id>;" match (unlike asteroids) returns a direct SPK for a real
// comet SPK-ID — confirmed live against 1P/Halley (SPK-ID 1000036), which
// returns an epoch-disambiguation table instead. CacheAPI must retry with
// "DES=<id>;CAP" ("closest apparition") before giving up. 1000036 is
// unambiguously out of the numbered-asteroid range, so (like
// TestCacheAPIEscalatesToDESForOutOfRangeIDs) the bare attempt is skipped
// and this starts directly at "DES=<id>;".
func TestCacheAPIRetriesWithCAPForComets(t *testing.T) {
	origEndpoint, _ := remote.Lookup(remote.JPLHorizonsSPK)

	t.Cleanup(func() { _ = remote.SetURL(remote.JPLHorizonsSPK, origEndpoint.URL) })

	fsys := tempBucket(t)
	spkB64 := base64.StdEncoding.EncodeToString(testDAFHeader())

	// Guarded: a retried request can overlap the one it retries, and the late
	// handler would append while the test reads (#1012).
	var (
		mu       sync.Mutex
		recorded []string
	)

	record := func(cmd string) {
		mu.Lock()
		defer mu.Unlock()

		recorded = append(recorded, cmd)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cmd := r.URL.Query().Get("COMMAND")
		record(cmd)

		w.Header().Set("Content-Type", "application/json")

		if strings.HasSuffix(cmd, "CAP'") {
			_, _ = w.Write([]byte(`{"spk_file_id":"generated1000036","spk":"` + spkB64 + `"}`))
			return
		}

		_, _ = w.Write([]byte(`{"result":"Comet AND asteroid index search:\n\n    DES = 1000036;\n\n Matching small-bodies: \n"}`))
	}))
	defer srv.Close()

	if err := remote.SetURL(remote.JPLHorizonsSPK, srv.URL); err != nil {
		t.Fatal(err)
	}

	start := epoch.FromJD(2451545.0, epoch.UTC)
	end := epoch.FromJD(2451546.0, epoch.UTC)

	readers, err := CacheAPI(context.Background(), fsys, "", "1000036", start, end)
	if err != nil {
		t.Fatalf("CacheAPI: %v", err)
	}

	defer func() {
		for _, r := range readers {
			_ = r.Close()
		}
	}()

	if len(readers) != 1 {
		t.Fatalf("expected 1 reader from the CAP-retried request, got %d", len(readers))
	}

	mu.Lock()
	commands := slices.Clone(recorded)
	mu.Unlock()

	if len(commands) != 2 {
		t.Fatalf("expected 2 requests (plain DES=, then DES=...;CAP retry — bare form skipped), got %d: %v", len(commands), commands)
	}

	if commands[0] != "'DES=1000036;'" {
		t.Errorf("first COMMAND = %q, want %q", commands[0], "'DES=1000036;'")
	}

	if commands[1] != "'DES=1000036;CAP'" {
		t.Errorf("second COMMAND = %q, want %q", commands[1], "'DES=1000036;CAP'")
	}
}

// TestCommandCandidates locks in the request-skipping decision in
// isolation from CacheAPI's HTTP plumbing.
func TestCommandCandidates(t *testing.T) {
	tests := []struct {
		name   string
		kernel string
		want   []string
	}{
		{"a number is that asteroid and nothing else", "433", []string{"433;"}},
		{"a number a planet has too", "1", []string{"1;"}},
		{"a number as Horizons writes it", "433;", []string{"433;"}},
		{"real asteroid SPK-ID skips the doomed bare attempt", "20000004", []string{"DES=20000004;", "DES=20000004;CAP"}},
		{"real comet SPK-ID skips the doomed bare attempt", "1000036", []string{"DES=1000036;", "DES=1000036;CAP"}},
		{"non-numeric designation tries bare form first", "2003 UB313", []string{"2003 UB313", "DES=2003 UB313;", "DES=2003 UB313;CAP"}},
		{"a number Horizons has no asteroid for yet", "895911", []string{"895911;"}},
		{"the highest number there can be", "999999", []string{"999999;"}},
		{"one past it is a designation", "1000000", []string{"DES=1000000;", "DES=1000000;CAP"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := commandCandidates(tt.kernel)
			if len(got) != len(tt.want) {
				t.Fatalf("commandCandidates(%q) = %v, want %v", tt.kernel, got, tt.want)
			}

			for i := range got {
				if got[i] != tt.want[i] {
					t.Errorf("commandCandidates(%q)[%d] = %q, want %q", tt.kernel, i, got[i], tt.want[i])
				}
			}
		})
	}
}

// tempBucket is a throwaway local fsys standing in for remote's cache.
func tempBucket(t *testing.T) remote.FS {
	t.Helper()

	b, err := remote.OpenFS(context.Background(), testutil.FileURL(t, t.TempDir()))
	if err != nil {
		t.Fatalf("open bucket: %v", err)
	}

	return b
}

// TestOpenKernelReportsAMissingObject covers the failure a caller actually
// hits: a cache key that is not there.
//
// It matters that this is an error and not a zero Reader, because the next
// thing that happens to a Reader is a segment lookup, and a segment table read
// from nothing is empty rather than wrong — which would surface much later as
// "this body has no ephemeris" instead of "that kernel is missing".
func TestOpenKernelReportsAMissingObject(t *testing.T) {
	fsys, err := remote.OpenFS(t.Context(), testutil.FileURL(t, t.TempDir()))
	if err != nil {
		t.Fatalf("OpenBucket: %v", err)
	}

	if _, err := openKernel(t.Context(), fsys, "planets/absent.bsp"); err == nil {
		t.Fatal("opening a key that was never written succeeded")
	}
}
