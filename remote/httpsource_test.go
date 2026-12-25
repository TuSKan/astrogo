package remote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/internal/testutil"
	"github.com/TuSKan/astrogo/remote/file"
)

var errRejectEverything = errors.New("rejected by test validator")

// serveBytes stands up a static HTTP file server whose URL can be handed
// to SetURL directly. http:// is a default remote/file scheme, so this
// needs no opt-in import — and this is what the real IERS, NAIF, OpenNGC
// and GFZ endpoints look like.
func serveBytes(t *testing.T, name string, body []byte) string {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.TrimPrefix(r.URL.Path, "/") != name {
			http.NotFound(w, r)

			return
		}

		http.ServeContent(w, r, name, time.Unix(1_700_000_000, 0), bytes.NewReader(body))
	}))
	t.Cleanup(srv.Close)

	return srv.URL + "/"
}

// Every https:// KindFile endpoint in the registry depends on this path
// working end to end: bucket-open by scheme, HEAD for size and ETag,
// ranged GET for the body, then promotion into the cache.
func TestGetFileFromHTTPSource(t *testing.T) {
	cleanRemoteState(t)

	body := []byte(strings.Repeat("naif0012.tls contents; ", 200))

	if err := SetURL(NAIFLSK, serveBytes(t, "naif0012.tls", body)); err != nil {
		t.Fatal(err)
	}

	fsys, key, err := GetFile(context.Background(), NAIFLSK, "naif0012.tls")
	if err != nil {
		t.Fatalf("GetFile: %v", err)
	}

	got, err := fs.ReadFile(fsys, key)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}

	if !bytes.Equal(got, body) {
		t.Errorf("cached %d bytes, want %d", len(got), len(body))
	}
}

func TestGetFileFromHTTPSourceRefusedByThePolicy(t *testing.T) {
	cleanRemoteState(t)
	SetPolicy(func(Endpoint, int64) error { return errCustomPolicyForTest })

	if err := SetURL(NAIFLSK, serveBytes(t, "naif0012.tls", []byte("x"))); err != nil {
		t.Fatal(err)
	}

	if _, _, err := GetFile(context.Background(), NAIFLSK, "naif0012.tls"); !errors.Is(err, ErrDownloadDenied) {
		t.Fatalf("GetFile under a refusing policy = %v, want ErrDownloadDenied", err)
	}
}

// A missing object on a reachable source is (false, nil) — distinct from
// "could not tell", and reached without moving a body or asking the download policy.
func TestExistsAgainstHTTPSource(t *testing.T) {
	cleanRemoteState(t)

	if err := SetURL(NAIFLSK, serveBytes(t, "naif0012.tls", []byte("x"))); err != nil {
		t.Fatal(err)
	}

	got, err := Exists(context.Background(), NAIFLSK, "naif0012.tls")
	if err != nil || !got {
		t.Errorf("Exists(present) = (%v, %v), want (true, nil)", got, err)
	}

	got, err = Exists(context.Background(), NAIFLSK, "naif0099.tls")
	if err != nil || got {
		t.Errorf("Exists(absent) = (%v, %v), want (false, nil)", got, err)
	}
}

// TestAFileRefusalKeepsItsStatus: an outage at a file's source is still one at
// the end of GetFile and Exists, through every error wrapped around it, and
// the text names the file and what answered. STScI's 503s and a 403 from the
// status page Harvard Dataverse redirects to while it is down both reached a
// caller without a status, the second as "stat 2902710: permission denied".
//
// Every one is a download that failed, whichever request was refused. GetFile
// says which endpoint it asked, and the name twice: as the file, and in the
// URL.
func TestAFileRefusalKeepsItsStatus(t *testing.T) {
	const name = "0108/kplr010874614_lpd-targ.fits.gz"

	refuse := func(code int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }
	}

	statusPage := httptest.NewServer(refuse(http.StatusForbidden))
	t.Cleanup(statusPage.Close)

	var sized atomic.Bool // the source that stops answering has answered once

	for _, tc := range []struct {
		name   string
		source http.HandlerFunc
		code   int
		is     error
		ends   string // how the text of both errors ends

		opens bool // the object is there, and only its body is refused
	}{
		{
			name:   "a 503",
			source: refuse(http.StatusServiceUnavailable),
			code:   http.StatusServiceUnavailable,
			is:     file.ErrHTTPStatus,
			ends:   name + ": 503 Service Unavailable",
		},
		{
			name: "a 503 to the body",
			source: func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodHead {
					w.Header().Set("Content-Length", "100")

					return
				}

				w.WriteHeader(http.StatusServiceUnavailable)
			},
			code:  http.StatusServiceUnavailable,
			is:    file.ErrHTTPStatus,
			ends:  name + ": 503 Service Unavailable",
			opens: true,
		},
		{
			name: "a 503 after the size",
			source: func(w http.ResponseWriter, _ *http.Request) {
				if sized.CompareAndSwap(false, true) {
					w.Header().Set("Content-Length", "100")

					return
				}

				w.WriteHeader(http.StatusServiceUnavailable)
			},
			code: http.StatusServiceUnavailable,
			is:   file.ErrHTTPStatus,
			ends: name + ": 503 Service Unavailable",
		},
		{
			name: "a redirect to a host that refuses",
			source: func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, statusPage.URL+"/status", http.StatusMovedPermanently)
			},
			code: http.StatusForbidden,
			is:   fs.ErrPermission,
			ends: name + ": 403 Forbidden, answered by " + strings.TrimPrefix(statusPage.URL, "http://"),
		},
		{
			name:   "a 404",
			source: refuse(http.StatusNotFound),
			code:   http.StatusNotFound,
			is:     fs.ErrNotExist,
			ends:   name + ": 404 Not Found",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cleanRemoteState(t)

			srv := httptest.NewServer(tc.source)
			t.Cleanup(srv.Close)

			if err := SetURL(KeplerTargetPixels, srv.URL+"/tpf/"); err != nil {
				t.Fatal(err)
			}

			check := func(op string, err error) {
				t.Helper()

				if !errors.Is(err, tc.is) {
					t.Errorf("%s: %v, want it to match %v", op, err, tc.is)
				}

				var status interface{ HTTPStatus() int }
				if !errors.As(err, &status) || status.HTTPStatus() != tc.code {
					t.Errorf("%s: %v does not carry the status %d", op, err, tc.code)
				}

				if _, outage := testutil.UpstreamFailure(err); outage != (tc.code != http.StatusNotFound) {
					t.Errorf("%s: UpstreamFailure(%v) = %v", op, err, outage)
				}

				if err != nil && !strings.HasSuffix(err.Error(), tc.ends) {
					t.Errorf("%s: %q, want it to end in %q", op, err, tc.ends)
				}
			}

			_, _, err := GetFile(context.Background(), KeplerTargetPixels, name)
			check("GetFile", err)

			if err != nil {
				if !errors.Is(err, ErrDownloadFailed) {
					t.Errorf("GetFile: %v, want ErrDownloadFailed", err)
				}

				if !strings.Contains(err.Error(), string(KeplerTargetPixels)) {
					t.Errorf("GetFile: %q does not name the endpoint, %s", err, KeplerTargetPixels)
				}

				if n := strings.Count(err.Error(), name); n != 2 {
					t.Errorf("GetFile: %q says the name %d times, want 2", err, n)
				}
			}

			got, err := Exists(context.Background(), KeplerTargetPixels, name)

			switch {
			case tc.opens:
				if err != nil || !got {
					t.Errorf("Exists = (%v, %v), want (true, nil)", got, err)
				}
			case tc.code == http.StatusNotFound:
				if err != nil || got {
					t.Errorf("Exists = (%v, %v), want (false, nil)", got, err)
				}
			default:
				check("Exists", err)

				if got {
					t.Errorf("Exists = true with the error %v", err)
				}
			}
		})
	}
}

// TestGetFileErrorNamesTheFileCachedUnderAnotherName: an error from storing a
// download names the key it is cached under, and with [WithCacheName] that is
// not the file the caller asked for. Only a check's own refusal is not a failed
// download: the file arrived, and it is the check that says no.
func TestGetFileErrorNamesTheFileCachedUnderAnotherName(t *testing.T) {
	const (
		name   = "finals2000A.all"
		cached = "finals2000A.data"
	)

	for _, tc := range []struct {
		name     string
		cutOff   bool // the source sends less than it said
		opts     []ReadOption
		breaking func(fc *faultCache, key string)
		is       error
		failed   bool // is ErrDownloadFailed
	}{
		{
			name: "refused by the validator",
			opts: []ReadOption{WithValidate(func(io.Reader) error { return errRejectEverything })},
			is:   errRejectEverything,
		},
		{
			name:   "cut off",
			cutOff: true,
			is:     io.ErrUnexpectedEOF,
			failed: true,
		},
		{
			name:     "no room for the download",
			breaking: func(fc *faultCache, key string) { fc.createErr[file.PartialKey(key)] = errCacheFault },
			is:       errCacheFault,
			failed:   true,
		},
		{
			name:     "no room for its version",
			breaking: func(fc *faultCache, key string) { fc.createErr[key+file.SourceETagSuffix] = errCacheFault },
			is:       errCacheFault,
			failed:   true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Once it has sent the file the source answers nothing more, or
			// GetFile would find the copy it could not finish storing current.
			var sent atomic.Bool

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if sent.Load() {
					w.WriteHeader(http.StatusServiceUnavailable)

					return
				}

				w.Header().Set("ETag", `"v1"`)
				w.Header().Set("Content-Length", "100")

				if r.Method != http.MethodGet {
					return
				}

				sent.Store(true)

				if tc.cutOff {
					_, _ = w.Write(make([]byte, 10))
					_ = http.NewResponseController(w).Flush()

					panic(http.ErrAbortHandler)
				}

				_, _ = w.Write(make([]byte, 100))
			}))
			t.Cleanup(srv.Close)

			c, fc, _ := newFaultCache(t.Context(), t)
			c.SetAPIOptions(WithRetries(0))

			if err := c.SetURL(IERSFinals2000A, srv.URL+"/"); err != nil {
				t.Fatal(err)
			}

			_, prefix, err := c.CacheDir(t.Context(), IERSFinals2000A)
			if err != nil {
				t.Fatal(err)
			}

			if tc.breaking != nil {
				tc.breaking(fc, prefix+cached)
			}

			_, _, err = c.GetFile(t.Context(), IERSFinals2000A, name, append(tc.opts, WithCacheName(cached))...)
			if !errors.Is(err, tc.is) {
				t.Fatalf("GetFile: %v, want %v", err, tc.is)
			}

			if got := errors.Is(err, ErrDownloadFailed); got != tc.failed {
				t.Errorf("GetFile: errors.Is(%v, ErrDownloadFailed) = %v, want %v", err, got, tc.failed)
			}

			if !strings.Contains(err.Error(), name) {
				t.Errorf("GetFile: %q does not name the file asked for, %s", err, name)
			}
		})
	}
}

// TestErrorsShowNoEndpointCredential: an endpoint pointed at a private mirror
// may carry a password or a key in its URL, and a refusal names the endpoint
// and its address without either. The first URL is refused by the policy before
// anything is asked, and the others open no filesystem.
func TestErrorsShowNoEndpointCredential(t *testing.T) {
	for _, tc := range []struct {
		url   string
		shown string // what an error shows of it
	}{
		{"https://astronomer:hunter2@mirror.example/pub/?key=5ec2e7", "https://mirror.example/pub/"},
		{"nosuch://astronomer:hunter2@mirror.example/pub/?token=5ec2e7", "nosuch://mirror.example/pub/"},
		{"https://astronomer:hunter2/@mirror.example/pub/?token=5ec2e7", string(NAIFLSK)},
	} {
		c := NewClient()
		c.SetDataDir(testutil.FileURL(t, t.TempDir()))

		if err := c.SetURL(NAIFLSK, tc.url); err != nil {
			t.Fatal(err)
		}

		check := func(op string, err error) {
			t.Helper()

			if err == nil {
				t.Errorf("%s from %s: no error", op, tc.url)

				return
			}

			if !strings.Contains(err.Error(), tc.shown) {
				t.Errorf("%s: %q does not show %q", op, err, tc.shown)
			}

			for _, secret := range []string{"astronomer", "hunter2", "5ec2e7"} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("%s: %q shows %q", op, err, secret)
				}
			}
		}

		if !strings.HasPrefix(tc.shown, "https:") {
			_, _, err := c.GetFile(t.Context(), NAIFLSK, "naif0012.tls")
			check("GetFile", err)

			_, err = c.Exists(t.Context(), NAIFLSK, "naif0012.tls")
			check("Exists", err)

			continue
		}

		c.SetPolicy(func(Endpoint, int64) error { return errRefusedHere })

		_, _, err := c.GetFile(t.Context(), NAIFLSK, "naif0012.tls")
		check("GetFile", err)

		if !errors.Is(err, ErrDownloadDenied) {
			t.Errorf("GetFile: %v, want ErrDownloadDenied", err)
		}
	}
}

// Validation runs against the staged object before promotion, so a
// rejected download leaves nothing at the cache key for a later call to
// reuse — the failure mode that made a corrupt Horizons kernel permanent.
func TestValidateFailureLeavesNothingCached(t *testing.T) {
	cleanRemoteState(t)

	if err := SetURL(NAIFLSK, serveBytes(t, "naif0012.tls", []byte("corrupt"))); err != nil {
		t.Fatal(err)
	}

	_, _, err := GetFile(context.Background(), NAIFLSK, "naif0012.tls",
		WithValidate(func(io.Reader) error { return errRejectEverything }))
	if !errors.Is(err, errRejectEverything) {
		t.Fatalf("GetFile = %v, want the validator's own error", err)
	}

	fsys, prefix, err := CacheDir(context.Background(), NAIFLSK)
	if err != nil {
		t.Fatal(err)
	}

	for _, key := range []string{prefix + "naif0012.tls", file.PartialKey(prefix + "naif0012.tls")} {
		if _, err := fs.Stat(fsys, key); err == nil {
			t.Errorf("%s survived a failed validation", key)
		}
	}
}

// The validator sees the whole object as a stream, never a buffer, and
// what it approved is exactly what lands at the cache key.
func TestValidateSeesFullStagedContent(t *testing.T) {
	cleanRemoteState(t)

	body := []byte(strings.Repeat("finals2000A row\n", 5000))

	if err := SetURL(IERSFinals2000A, serveBytes(t, "finals2000A.all", body)); err != nil {
		t.Fatal(err)
	}

	var seen int64

	fsys, key, err := GetFile(context.Background(), IERSFinals2000A, "finals2000A.all",
		WithCacheName("finals2000A.data"),
		WithValidate(func(r io.Reader) error {
			n, err := io.Copy(io.Discard, r)
			seen = n

			if err != nil {
				return fmt.Errorf("drain staged object: %w", err)
			}

			return nil
		}))
	if err != nil {
		t.Fatalf("GetFile: %v", err)
	}

	if seen != int64(len(body)) {
		t.Errorf("validator saw %d bytes, want %d", seen, len(body))
	}

	if !strings.HasSuffix(key, "finals2000A.data") {
		t.Errorf("cache key = %q, want the WithCacheName override", key)
	}

	got, err := fs.ReadFile(fsys, key)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}

	if !bytes.Equal(got, body) {
		t.Error("cached content differs from what the validator approved")
	}
}

// A Mutable endpoint reuses its cache only while the source ETag it
// recorded still matches, so a second call transfers nothing and a
// changed upstream is picked up.
func TestMutableSourceRevalidatesByETag(t *testing.T) {
	cleanRemoteState(t)

	// Atomic: a retried request can overlap the attempt it retries (#1012).
	var hits atomic.Int32

	body := []byte("v1 rows")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			hits.Add(1)
		}

		http.ServeContent(w, r, "NGC.csv", time.Unix(1_700_000_000, 0), bytes.NewReader(body))
	}))
	t.Cleanup(srv.Close)

	if err := SetURL(OpenNGC, srv.URL+"/"); err != nil {
		t.Fatal(err)
	}

	for range 3 {
		if _, _, err := GetFile(context.Background(), OpenNGC, "NGC.csv"); err != nil {
			t.Fatalf("GetFile: %v", err)
		}
	}

	if n := hits.Load(); n != 1 {
		t.Errorf("source body fetched %d times, want 1 — the ETag check must skip the transfer", n)
	}
}

func TestDataDirCanBeAnyBucketURL(t *testing.T) {
	t.Cleanup(func() {
		SetDataDir("")
		Reset()
	})

	// Nothing about the cache assumes local disk: pointing the data
	// directory at a different fsys URL is the whole configuration step.
	url := testutil.FileURL(t, t.TempDir())
	SetDataDir(url)

	if got := DataDirURL(); got != url {
		t.Fatalf("DataDirURL() = %q, want %q", got, url)
	}

	if _, err := DataDir(context.Background()); err != nil {
		t.Fatalf("DataDir: %v", err)
	}
}
