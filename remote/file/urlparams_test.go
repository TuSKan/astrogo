package file_test

import (
	"bytes"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/internal/testutil"
	"github.com/TuSKan/astrogo/remote/file"
)

// The portable bucket-URL wrappers, tested where they apply.
//
// These used to be gocloud's own, handled by blob.OpenBucket before any driver
// saw the URL, so they worked on every scheme at once and this package needed no
// code for either. They are now this package's: OpenFS applies ?prefix= through
// fs.Sub and ?key= through a single-object wrapper, after the backend is built
// and still before it reaches a caller, so the "every scheme at once" property
// is preserved by construction rather than inherited.
//
// remote's endpoint registry documents them as the supported way to point an
// endpoint at a nested mirror or one exact object, which is why they are tested
// at this layer: it is the one that would have to change if they stopped
// working.
//
// They used to be tested through SetURL and GetFile, which reached this
// behavior through the registry, the download policy and the download path. Every
// assertion was still on the path the server saw, so the subject was always
// key resolution inside an opened bucket: this package's.

// serveRecording stands up a server answering everything with body, recording
// the last path it was asked for.
func serveRecording(t *testing.T, body string) (baseURL string, lastPath *testutil.Recorded[string]) {
	t.Helper()

	// Recorded, not a plain string: a retried request can leave an earlier
	// attempt's handler writing after the test reads (#1012).
	var seen testutil.Recorded[string]

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Set(r.URL.Path)

		http.ServeContent(w, r, "object.dat", time.Unix(1_700_000_000, 0), strings.NewReader(body))
	}))

	t.Cleanup(srv.Close)

	return srv.URL, &seen
}

// TestKeyParamServesOneObjectUnderAnyName covers the wrapper an endpoint uses
// when its source publishes one file under a name astrogo would never ask for.
//
// "?key=" makes every key in the fsys resolve to that one object, which is
// what lets a caller keep asking for "finals2000A.all" while the server holds
// "/archive/2026-08/dump.dat".
func TestKeyParamServesOneObjectUnderAnyName(t *testing.T) {
	t.Parallel()

	body := strings.Repeat("EOP row\n", 100)

	base, servedPath := serveRecording(t, body)

	u, err := url.Parse(base + "/archive/2026-08")
	if err != nil {
		t.Fatal(err)
	}

	u.RawQuery = url.Values{"key": {"dump.dat"}}.Encode()

	fsys, err := file.OpenFS(u.String())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	got, err := fs.ReadFile(fsys, "a-name-the-server-never-heard-of")
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}

	if servedPath.Get() != "/archive/2026-08/dump.dat" {
		t.Errorf("server saw %q, want the single key the URL named", servedPath.Get())
	}

	if !bytes.Equal(got, []byte(body)) {
		t.Error("content differs from the single object")
	}
}

// TestKeyParamErrorNamesWhatWasAskedFor: when the one object cannot be opened,
// the caller sees the name it asked for, which it knows, and the key, which it
// may have set months ago. The refusal inside stays readable.
func TestKeyParamErrorNamesWhatWasAskedFor(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)

	fsys, err := file.OpenFS(srv.URL + "/?key=exact/object.dat")
	if err != nil {
		t.Fatalf("OpenFS: %v", err)
	}

	_, err = fsys.Open("finals2000A.all")
	if !errors.Is(err, file.ErrHTTPStatus) {
		t.Fatalf("Open of an object its server refuses: %v, want %v", err, file.ErrHTTPStatus)
	}

	if failed, ok := errors.AsType[*fs.PathError](err); !ok || failed.Path != "finals2000A.all" {
		t.Errorf("error %v, want an *fs.PathError for finals2000A.all", err)
	}

	if !strings.Contains(err.Error(), "exact/object.dat") {
		t.Errorf("error %v does not name the object asked of the server", err)
	}

	if reason, outage := testutil.UpstreamFailure(err); !outage {
		t.Errorf("UpstreamFailure(%v) = %q, %v, want an outage: the server's 503 is lost", err, reason, outage)
	}
}

// TestWithoutKeyParamANameResolvesUnderneath is the counterpart, and the reason
// Endpoint.URL's doc comment insists a KindFile URL is a directory prefix.
//
// Without "?key=", a URL naming one exact object has the caller's name resolved
// underneath it — so the request goes to .../dump.dat/finals2000A.all, which is
// nothing, and the failure is a clean 404 rather than a silent wrong read.
func TestWithoutKeyParamANameResolvesUnderneath(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/archive/dump.dat" {
			http.NotFound(w, r)

			return
		}

		http.ServeContent(w, r, "dump.dat", time.Unix(1_700_000_000, 0), strings.NewReader("x"))
	}))
	defer srv.Close()

	fsys, err := file.OpenFS(srv.URL + "/archive/dump.dat")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	if _, err := fs.ReadFile(fsys, "finals2000A.all"); err == nil {
		t.Fatal("expected a clean failure when the fsys URL names one exact object")
	}
}

// TestPrefixParamScopesTheBucket covers the other wrapper: an endpoint pointed
// at a mirror that nests the files deeper needs no astrogo change, only a
// longer URL.
func TestPrefixParamScopesTheBucket(t *testing.T) {
	t.Parallel()

	base, servedPath := serveRecording(t, "id,ra,dec\n")

	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}

	u.RawQuery = url.Values{"prefix": {"mirror/openngc/"}}.Encode()

	fsys, err := file.OpenFS(u.String())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	if _, err := fs.ReadFile(fsys, "NGC.csv"); err != nil {
		t.Fatalf("ReadAll: %v", err)
	}

	if servedPath.Get() != "/mirror/openngc/NGC.csv" {
		t.Errorf("server saw %q, want the prefixed path", servedPath.Get())
	}
}
