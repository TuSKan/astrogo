package remote

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/internal/testutil"
	"github.com/TuSKan/astrogo/logging"
	"github.com/TuSKan/astrogo/remote/file"
)

var errValidateTest = errors.New("not a valid LSK kernel")

func cleanRemoteState(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		SetDataDir("")
		Reset()
		forgetSilentHosts()
	})

	forgetSilentHosts()
	SetDataDir(testutil.FileURL(t, t.TempDir()))
}

// forgetSilentHosts clears what the default client remembers about hosts that
// gave no answer, which Reset leaves alone. The memory is keyed by host and
// port, and a test server that never answers is remembered for the cooldown,
// so a later test whose server the system gave the same port was refused
// without its server being asked.
func forgetSilentHosts() {
	c := Default()

	c.noAnswerMu.Lock()
	defer c.noAnswerMu.Unlock()

	clear(c.noAnswer)
}

// writeFakeSource is fakeSource (see resume_test.go) minus the return
// value — used by tests here that never need to inspect/mutate the
// source fsys directly after seeding it.
func writeFakeSource(t *testing.T, id EndpointID, name, content string) {
	t.Helper()

	fakeSource(t, id, name, content)
}

func TestGetFileImmutableExistenceOnly(t *testing.T) {
	cleanRemoteState(t)

	const payload = "kernel-v1"

	srcDir := t.TempDir()

	url := testutil.FileURL(t, srcDir)

	if err := SetURL(NAIFSPK, url); err != nil {
		t.Fatal(err)
	}

	srcFS, err := file.OpenFS(url)
	if err != nil {
		t.Fatalf("OpenFS: %v", err)
	}

	if err := WriteFile(context.Background(), srcFS, "planets/de440s.bsp", bytes.NewReader([]byte(payload))); err != nil {
		t.Fatalf("seed source: %v", err)
	}

	fsys, key, err := GetFile(context.Background(), NAIFSPK, "planets/de440s.bsp")
	if err != nil {
		t.Fatalf("GetFile: %v", err)
	}

	// Content correctness is asserted by the check below; the read itself
	// is not expected to fail here.
	data, _ := fs.ReadFile(fsys, key)
	if string(data) != payload {
		t.Fatalf("unexpected content %q", data)
	}

	// Prove the second call reuses the cache without re-reading the
	// source at all (the real behavior an immutable endpoint's
	// !ep.Mutable fast path guarantees — freshInCache returns true on
	// existence alone) by deleting the source out from under it: a
	// re-fetch attempt would now fail outright, so a second success here
	// is only possible via the cache.
	if err := RemoveFile(context.Background(), srcFS, "planets/de440s.bsp"); err != nil {
		t.Fatalf("delete source: %v", err)
	}

	if _, _, err := GetFile(context.Background(), NAIFSPK, "planets/de440s.bsp"); err != nil {
		t.Fatalf("GetFile (cached, source now gone): %v", err)
	}
}

func TestGetFileMutableHeadProbeReuse(t *testing.T) {
	cleanRemoteState(t)

	const payload = "ngc-catalog-v1"

	writeFakeSource(t, OpenNGC, "NGC.csv", payload)

	fsys, key, err := GetFile(context.Background(), OpenNGC, "NGC.csv")
	if err != nil {
		t.Fatalf("GetFile: %v", err)
	}

	// Content correctness is asserted by the check below; the read itself
	// is not expected to fail here.
	data, _ := fs.ReadFile(fsys, key)
	if string(data) != payload {
		t.Fatalf("unexpected content %q", data)
	}

	cachedAttrsBefore, err := fs.Stat(fsys, key)
	if err != nil {
		t.Fatalf("Attributes: %v", err)
	}

	// Second call: the source is untouched (same mtime/size, so the same
	// file.ETag validator), so the cache must be reused untouched —
	// proved by the cache object's own ModTime staying identical, which
	// only happens if fetchInto/writeResumable's promote step never ran
	// a second time.
	if _, _, err := GetFile(context.Background(), OpenNGC, "NGC.csv"); err != nil {
		t.Fatalf("GetFile (reuse): %v", err)
	}

	cachedAttrsAfter, err := fs.Stat(fsys, key)
	if err != nil {
		t.Fatalf("Attributes (after): %v", err)
	}

	if !cachedAttrsAfter.ModTime().Equal(cachedAttrsBefore.ModTime()) {
		t.Errorf("cache object was rewritten on an unchanged-source GetFile: ModTime %v -> %v", cachedAttrsBefore.ModTime(), cachedAttrsAfter.ModTime())
	}
}

func TestGetFileMutableHeadProbeChanged(t *testing.T) {
	cleanRemoteState(t)

	srcFS := fakeSource(t, OpenNGC, "NGC.csv", "ngc-catalog-v1")

	if _, _, err := GetFile(context.Background(), OpenNGC, "NGC.csv"); err != nil {
		t.Fatalf("GetFile: %v", err)
	}

	// The two versions differ in length, and that is load-bearing rather
	// than incidental.
	//
	// A local source's ETag is file.ETag's validator, built from its size and
	// modification time, and the Windows system clock is coarse enough that
	// two writes either side of a local file copy can land on one tick. Both
	// versions used to be fourteen bytes, so when that happened the source's
	// ETag was byte-for-byte identical before and after the edit and
	// unchanged correctly reported no change — this test failed about one run
	// in fifteen, asserting something a size-and-mtime validator cannot
	// express.
	//
	// A differing length makes the change visible whichever branch of
	// unchanged is taken, so what is under test is the refresh behavior
	// rather than the host's timer resolution. The same-length case is not
	// merely untested here but untestable through this backend; against the
	// real Mutable endpoints the ETag is server-supplied and content-based,
	// which is the case that matters.
	if err := WriteFile(context.Background(), srcFS, "NGC.csv", bytes.NewReader([]byte("ngc-catalog-version-2"))); err != nil {
		t.Fatalf("update source: %v", err)
	}

	fsys, key, err := GetFile(context.Background(), OpenNGC, "NGC.csv")
	if err != nil {
		t.Fatalf("GetFile (changed): %v", err)
	}

	// Content correctness is asserted by the check below; the read itself
	// is not expected to fail here.
	data, _ := fs.ReadFile(fsys, key)
	if string(data) != "ngc-catalog-version-2" {
		t.Errorf("cache not refreshed after upstream change: got %q", data)
	}
}

func TestGetFileWithValidateRejectsCorruptDownload(t *testing.T) {
	cleanRemoteState(t)

	writeFakeSource(t, NAIFLSK, "naif0012.tls", "bad-lsk-content")

	_, _, err := GetFile(context.Background(), NAIFLSK, "naif0012.tls",
		WithValidate(func(io.Reader) error { return errValidateTest }))
	if !errors.Is(err, errValidateTest) {
		t.Fatalf("expected validate error, got %v", err)
	}

	// The CacheDir/Exists errors here are not the thing under test; a
	// failed existence check is not "exists" either way.
	fsys, prefix, _ := CacheDir(context.Background(), NAIFLSK)
	if _, err := fs.Stat(fsys, prefix+"naif0012.tls"); err == nil {
		t.Error("a validate failure must not leave a cache file behind")
	}
}

func TestGetFileWithCacheNameDiffersFromPath(t *testing.T) {
	cleanRemoteState(t)

	// Real production shape of this option (see epoch/internal/iers's own
	// call): the fetched name and the on-disk cache name legitimately
	// differ. IERSFinals2000A's own real usage additionally passes name=""
	// (its URL alone names the whole HTTP resource) — untestable against a
	// local fake source, since a fsys always needs a real, non-empty key
	// unlike an HTTP URL that can BE the whole resource on its own; this
	// still exercises WithCacheName's actual differing-name behavior.
	writeFakeSource(t, OpenNGC, "raw-source-name.csv", "ngc-data")

	_, key, err := GetFile(context.Background(), OpenNGC, "raw-source-name.csv", WithCacheName("NGC.csv"))
	if err != nil {
		t.Fatalf("GetFile: %v", err)
	}

	if path.Base(key) != "NGC.csv" {
		t.Errorf("cache key = %q, want base %q", key, "NGC.csv")
	}
}

func TestGetFileWithProgressReportsBytesDirectSavePath(t *testing.T) {
	cleanRemoteState(t)

	const payload = "kernel-progress-payload"

	writeFakeSource(t, NAIFSPK, "planets/progress.bsp", payload)

	var mu sync.Mutex

	var last int64

	var calls int

	_, _, err := GetFile(context.Background(), NAIFSPK, "planets/progress.bsp",
		WithProgress(func(downloaded, _ int64) {
			mu.Lock()
			defer mu.Unlock()

			calls++
			last = downloaded
		}))
	if err != nil {
		t.Fatalf("GetFile: %v", err)
	}

	if calls == 0 {
		t.Fatal("WithProgress callback was never invoked")
	}

	if last != int64(len(payload)) {
		t.Errorf("final downloaded = %d, want %d", last, len(payload))
	}

	calls = 0

	if _, _, err := GetFile(context.Background(), NAIFSPK, "planets/progress.bsp",
		WithProgress(func(int64, int64) { calls++ })); err != nil {
		t.Fatalf("GetFile (cached): %v", err)
	}

	if calls != 0 {
		t.Errorf("WithProgress must not fire on a cache hit; got %d calls", calls)
	}
}

func TestGetFileWithProgressReportsBytesValidatedPath(t *testing.T) {
	cleanRemoteState(t)

	const payload = "leap-second-progress-payload"

	writeFakeSource(t, NAIFLSK, "naif0012.tls", payload)

	var last int64

	_, _, err := GetFile(context.Background(), NAIFLSK, "naif0012.tls",
		WithValidate(func(io.Reader) error { return nil }),
		WithProgress(func(downloaded, _ int64) { last = downloaded }))
	if err != nil {
		t.Fatalf("GetFile: %v", err)
	}

	if last != int64(len(payload)) {
		t.Errorf("final downloaded = %d, want %d", last, len(payload))
	}
}

// TestGetFileLogsADownloadAndNothingElse: a download is logged at Warn, which
// the default logger shows; a refused download and a cache hit log nothing.
func TestGetFileLogsADownloadAndNothingElse(t *testing.T) {
	cleanRemoteState(t)

	writeFakeSource(t, NAIFSPK, "planets/de442.bsp", "kernel-bytes")

	var buf bytes.Buffer

	logging.Set(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { logging.Set(nil) })

	SetPolicy(func(Endpoint, int64) error { return errCustomPolicyForTest })

	if _, _, err := GetFile(context.Background(), NAIFSPK, "planets/de442.bsp"); !errors.Is(err, ErrDownloadDenied) {
		t.Fatalf("under a refusing policy: %v, want ErrDownloadDenied", err)
	}

	if strings.Contains(buf.String(), "downloading") {
		t.Errorf("a refused download was logged:\n%s", buf.String())
	}

	SetPolicy(nil)

	if _, _, err := GetFile(context.Background(), NAIFSPK, "planets/de442.bsp"); err != nil {
		t.Fatalf("GetFile: %v", err)
	}

	if !strings.Contains(buf.String(), "level=WARN msg=downloading") {
		t.Errorf("the download was not logged at Warn:\n%s", buf.String())
	}

	before := buf.Len()

	if _, _, err := GetFile(context.Background(), NAIFSPK, "planets/de442.bsp"); err != nil {
		t.Fatalf("GetFile from the cache: %v", err)
	}

	if strings.Contains(buf.String()[before:], "downloading") {
		t.Errorf("a cache hit was logged as a download:\n%s", buf.String()[before:])
	}
}

func TestGetFileRefusedByThePolicyWritesNothing(t *testing.T) {
	cleanRemoteState(t)

	writeFakeSource(t, NAIFSPK, "planets/de442.bsp", "kernel-bytes")
	SetPolicy(func(Endpoint, int64) error { return errCustomPolicyForTest })

	_, _, err := GetFile(context.Background(), NAIFSPK, "planets/de442.bsp")
	if !errors.Is(err, ErrDownloadDenied) {
		t.Fatalf("expected ErrDownloadDenied, got %v", err)
	}

	// The CacheDir/Exists errors here are not the thing under test; a
	// failed existence check is not "exists" either way.
	fsys, prefix, _ := CacheDir(context.Background(), NAIFSPK)
	if _, err := fs.Stat(fsys, prefix+"de442.bsp"); err == nil {
		t.Error("denied download must not create a cache file")
	}
}

func TestGetFileRespectsOfflineAndDisable(t *testing.T) {
	cleanRemoteState(t)

	Disable(NAIFSPK)

	if _, _, err := GetFile(context.Background(), NAIFSPK, "planets/de442.bsp"); !errors.Is(err, ErrEndpointDisabled) {
		t.Errorf("expected ErrEndpointDisabled, got %v", err)
	}

	Enable(NAIFSPK)
	SetOffline(true)

	if _, _, err := GetFile(context.Background(), NAIFSPK, "planets/de442.bsp"); !errors.Is(err, ErrOffline) {
		t.Errorf("expected ErrOffline, got %v", err)
	}
}

// seedCache writes content at id's cache key for name, as an air-gapped
// deployment copies a file in by hand: no recorded source ETag beside it.
func seedCache(t *testing.T, id EndpointID, name, content string) {
	t.Helper()

	fsys, prefix, err := CacheDir(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}

	if err := WriteFile(context.Background(), fsys, prefix+name, strings.NewReader(content)); err != nil {
		t.Fatal(err)
	}
}

// TestGetFileServesThePreSeededCacheOffline is the README's air-gapped
// recipe at the layer it rests on: pre-seed the cache, go offline, and every
// object already there is served. Until #633 offline mode refused them all
// before the cache was looked at.
func TestGetFileServesThePreSeededCacheOffline(t *testing.T) {
	for _, c := range []struct {
		name string
		id   EndpointID
		file string
	}{
		{"immutable", NAIFSPK, "planets/de442.bsp"},
		// A Mutable object cannot be revalidated without its source; offline
		// is the caller saying there is none to ask.
		{"mutable", IERSFinals2000A, "finals2000A.all"},
	} {
		t.Run(c.name, func(t *testing.T) {
			cleanRemoteState(t)

			if ep, _ := Lookup(c.id); ep.Mutable != (c.name == "mutable") {
				t.Fatalf("%s is not %s", c.id, c.name)
			}

			seedCache(t, c.id, c.file, "pre-seeded "+c.name)
			SetOffline(true)

			fsys, key, err := GetFile(context.Background(), c.id, c.file)
			if err != nil {
				t.Fatalf("GetFile offline with %s cached: %v", c.file, err)
			}

			got, err := fs.ReadFile(fsys, key)
			if err != nil {
				t.Fatal(err)
			}

			if string(got) != "pre-seeded "+c.name {
				t.Errorf("served %q, want the pre-seeded object", got)
			}
		})
	}
}

// TestGetFileOfflineStillRefusesAMissOrADisabledEndpoint: offline mode lets
// the cache through, not the network, and not an endpoint the caller
// disabled.
func TestGetFileOfflineStillRefusesAMissOrADisabledEndpoint(t *testing.T) {
	cleanRemoteState(t)

	seedCache(t, NAIFSPK, "planets/de442.bsp", "pre-seeded")
	SetOffline(true)

	if _, _, err := GetFile(context.Background(), NAIFSPK, "planets/de440.bsp"); !errors.Is(err, ErrOffline) {
		t.Errorf("an uncached object offline: %v, want ErrOffline", err)
	}

	Disable(NAIFSPK)

	if _, _, err := GetFile(context.Background(), NAIFSPK, "planets/de442.bsp"); err == nil {
		t.Error("a disabled endpoint served its cached object")
	}
}

func TestGetFileWithDownloadTimeoutOverridesEndpointDefault(t *testing.T) {
	cleanRemoteState(t)

	writeFakeSource(t, NAIFSPK, "planets/slow.bsp", "too-slow")

	// A local file read is effectively instantaneous, so there is no way to
	// simulate real transport latency the way an artificially slow httptest
	// handler used to. An already-past deadline exercises the same
	// timeout-propagation path without depending on wall-clock delay.
	//
	// Past rather than merely tiny: this used to pass 1ns, which is a race
	// and not a guarantee. context.WithTimeout starts a timer, so with a
	// positive duration the context is only done once that timer has fired,
	// and a local Attributes call can win — the test failed about one run in
	// fifteen. A non-positive duration is different in kind, not degree:
	// context.WithDeadline cancels immediately when the deadline has already
	// passed, so the context bound to the source's Stat and Open inside
	// fetchInto is done before either call is made.
	//
	// Note this reaches fetchInto at all only because a negative duration
	// survives the cmp.Or in GetFile, which treats zero — and only zero — as
	// "unset, use the endpoint default".
	_, _, err := GetFile(context.Background(), NAIFSPK, "planets/slow.bsp", WithDownloadTimeout(-1))
	if err == nil {
		t.Fatal("expected the request to time out")
	}
}

func TestGetFileReturnsUsableBucketForAllReadModes(t *testing.T) {
	cleanRemoteState(t)

	const payload = "random-access-content"

	writeFakeSource(t, NAIFSPK, "planets/de440s.bsp", payload)

	fsys, key, err := GetFile(context.Background(), NAIFSPK, "planets/de440s.bsp")
	if err != nil {
		t.Fatalf("GetFile: %v", err)
	}

	if all, err := fs.ReadFile(fsys, key); err != nil || string(all) != payload {
		t.Errorf("ReadAll = %q, %v; want %q, nil", all, err, payload)
	}

	r, err := fsys.Open(key)
	if err != nil {
		t.Fatalf("NewReader: %v", err)
	}

	// Content correctness is asserted by the check below.
	seqData, _ := io.ReadAll(r)
	_ = r.Close()

	if string(seqData) != payload {
		t.Errorf("NewReader content = %q, want %q", seqData, payload)
	}

	// The ranged read is now ReadAt on the open file rather than a separate
	// range-reader handle, which is the whole shape change: one File that can
	// be read sequentially and randomly, instead of two ways to open an object.
	rr, err := Open(context.Background(), fsys, key)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer rr.Close() //nolint:errcheck // test

	buf := make([]byte, len(payload))
	if _, err := rr.ReadAt(buf, 0); err != nil {
		t.Fatalf("ReadAt: %v", err)
	}

	if string(buf) != payload {
		t.Errorf("ReadAt content = %q, want %q", buf, payload)
	}
}

// TestUnreachableSourceStillReportsThePolicyFirst pins a deliberate ordering that
// reads like a bug until you know why.
//
// When the source cannot even be opened, a caller whose policy refuses the
// download is told about the refusal rather than about the source. That is not
// hiding the real error: the policy is the blocker they can actually act on,
// and reporting the source failure instead would make the message depend on
// whether the service happened to be up.
//
// A caller whose policy allows it sees the real error, which is the other half
// and the reason this is an ordering rather than a suppression.
func TestUnreachableSourceStillReportsThePolicyFirst(t *testing.T) {
	scope := Capture(NAIFSPK)
	t.Cleanup(scope.Restore)

	// A scheme no driver registers: opening the source fails before any
	// request is made.
	if err := SetURL(NAIFSPK, "no-such-scheme://example.invalid/kernels/"); err != nil {
		t.Fatalf("SetURL: %v", err)
	}

	SetPolicy(func(Endpoint, int64) error { return errCustomPolicyForTest })

	_, _, err := GetFile(context.Background(), NAIFSPK, "de440s.bsp")
	if !errors.Is(err, ErrDownloadDenied) {
		t.Errorf("GetFile under a refusing policy against an unopenable source = %v, want ErrDownloadDenied.\n"+
			"  The policy is the actionable blocker, and which error a caller sees must not "+
			"depend on whether the service was reachable.", err)
	}

	SetPolicy(nil)

	_, _, err = GetFile(context.Background(), NAIFSPK, "de440s.bsp")
	if errors.Is(err, ErrDownloadDenied) {
		t.Errorf("GetFile with downloads allowed = %v, want the source's own error", err)
	}

	if err == nil {
		t.Fatal("expected an error opening an unregistered scheme")
	}
}

// TestAFetchThatLostTheRaceStillReturnsTheObject is the CI failure this branch
// hit on Windows, reduced to one process.
//
// The lock is exclusive within a process and only mostly exclusive across them,
// so two processes can both reach the download for one key; the loser's staging
// rename fails while the winner writes a complete file. Reporting that as a
// fetch failure fails a caller who has, in fact, got exactly what they asked
// for.
//
// The ordering is what makes this a real test of the recovery rather than of
// the ordinary cache hit: the cache is empty when GetFile starts, the winner's
// object appears while the download is in flight, and only then does the
// download fail. Seeding the cache up front instead would be answered by the
// cache check before the fetch and would exercise nothing.
func TestAFetchThatLostTheRaceStillReturnsTheObject(t *testing.T) {
	const (
		name    = "planets/de440s.bsp"
		payload = "a complete kernel written by the winner"
	)

	scope := Capture(NAIFSPK)
	t.Cleanup(scope.Restore)

	SetDataDir(testutil.FileURL(t, t.TempDir()))

	cacheFS, prefix, err := CacheDir(context.Background(), NAIFSPK)
	if err != nil {
		t.Fatalf("CacheDir: %v", err)
	}

	// The source answers metadata, then — on the body request — plays the
	// winner finishing its download before this one dies on the staging
	// rename.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))

		if r.Method == http.MethodHead {
			return
		}

		if err := WriteFile(r.Context(), cacheFS, prefix+name, strings.NewReader(payload)); err != nil {
			t.Errorf("seed the winner's object: %v", err)
		}

		http.Error(w, "the other process is mid-rename", http.StatusInternalServerError)
	}))
	defer srv.Close()

	if err := SetURL(NAIFSPK, srv.URL); err != nil {
		t.Fatalf("SetURL: %v", err)
	}

	fsys, key, err := GetFile(context.Background(), NAIFSPK, name)
	if err != nil {
		t.Fatalf("GetFile after losing the race = %v, want the object the winner wrote", err)
	}

	got, err := fs.ReadFile(fsys, key)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}

	if string(got) != payload {
		t.Errorf("content = %q, want the winner's %q", got, payload)
	}
}

// The other half: a fetch that fails for any other reason still fails, so the
// recovery above cannot turn a broken download into a silent success.
func TestAFailedFetchWithNothingCachedStillFails(t *testing.T) {
	scope := Capture(NAIFSPK)
	t.Cleanup(scope.Restore)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "no", http.StatusInternalServerError)
	}))
	defer srv.Close()

	if err := SetURL(NAIFSPK, srv.URL); err != nil {
		t.Fatalf("SetURL: %v", err)
	}

	SetDataDir(testutil.FileURL(t, t.TempDir()))

	if _, _, err := GetFile(context.Background(), NAIFSPK, "planets/absent.bsp"); err == nil {
		t.Fatal("a failed download with nothing in the cache reported success")
	}
}

// TestGetFileUnderARefusingPolicyDoesNotWaitForAForeignLock: a cache miss that may
// not download has nothing to wait for, so another process's lock on the
// entry must not hold it up. The policy used to be asked after the lock, and
// a lock left by a crashed process held every caller until it went stale half
// an hour later — the lazy EOP load among them, with its mutex held and every
// Earth-orientation lookup in the process queued behind it (#424). With the
// old order this waits out its context and fails with a deadline rather than
// ErrDownloadDenied.
func TestGetFileUnderARefusingPolicyDoesNotWaitForAForeignLock(t *testing.T) {
	cleanRemoteState(t)

	writeFakeSource(t, NAIFSPK, "planets/de442.bsp", "kernel-bytes")
	SetPolicy(func(Endpoint, int64) error { return errCustomPolicyForTest })

	cacheFS, prefix, err := CacheDir(context.Background(), NAIFSPK)
	if err != nil {
		t.Fatal(err)
	}

	// Another process's lock, fresh, so it is not taken for stale.
	if err := WriteFile(context.Background(), cacheFS, prefix+"planets/de442.bsp.lock", strings.NewReader("")); err != nil {
		t.Fatalf("plant lock: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if _, _, err := GetFile(ctx, NAIFSPK, "planets/de442.bsp"); !errors.Is(err, ErrDownloadDenied) {
		t.Fatalf("GetFile with a foreign lock under a refusing policy: %v, want ErrDownloadDenied at once", err)
	}
}

// TestGetFileStealsALockOlderThanTwiceItsTimeout: every holder of a cache
// entry's lock downloads under the same timeout, so a lock older than twice it
// was left by a crashed process. GetFile used to honor any lock for 30 minutes
// whatever the download, and the lazy EOP load waited that out
// for a 3.8 MB bulletin with a 30 s timeout, holding its mutex (#445). Here a
// minute-old lock on an entry fetched with a 10 s timeout is stolen at once.
func TestGetFileStealsALockOlderThanTwiceItsTimeout(t *testing.T) {
	t.Cleanup(func() {
		SetDataDir("")
		Reset()
	})

	dir := t.TempDir()
	SetDataDir(testutil.FileURL(t, dir))

	writeFakeSource(t, NAIFSPK, "planets/de442.bsp", "kernel-bytes")

	cacheFS, prefix, err := CacheDir(context.Background(), NAIFSPK)
	if err != nil {
		t.Fatal(err)
	}

	lockKey := prefix + "planets/de442.bsp.lock"
	if err := WriteFile(context.Background(), cacheFS, lockKey, strings.NewReader("")); err != nil {
		t.Fatalf("plant lock: %v", err)
	}

	crashed := time.Now().Add(-time.Minute)
	if err := os.Chtimes(filepath.Join(dir, filepath.FromSlash(lockKey)), crashed, crashed); err != nil {
		t.Fatalf("backdate lock: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if _, _, err := GetFile(ctx, NAIFSPK, "planets/de442.bsp", WithDownloadTimeout(10*time.Second)); err != nil {
		t.Fatalf("GetFile with a crashed holder's lock: %v, want the lock stolen and the file fetched", err)
	}
}
