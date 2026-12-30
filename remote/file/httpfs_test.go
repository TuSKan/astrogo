package file_test

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/TuSKan/astrogo/internal/testutil"
	"github.com/TuSKan/astrogo/remote/file"
)

// kernel is the object the HTTP tests serve: big enough that a range is worth
// taking, and patterned so a wrong offset is visible rather than plausible.
var kernel = func() []byte {
	b := make([]byte, 64*1024)
	for i := range b {
		b[i] = byte(i % 251) // a prime, so no alignment makes the pattern repeat
	}

	return b
}()

// objectServer serves one object with whatever range behavior a test asks for.
type objectServer struct {
	allowHEAD     bool
	sendLength    bool
	sendRangeSize bool

	mu    sync.Mutex
	heads int
	gets  int
}

func (s *objectServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	switch r.Method {
	case http.MethodHead:
		s.heads++
	case http.MethodGet:
		s.gets++
	}
	s.mu.Unlock()

	if !strings.HasSuffix(r.URL.Path, "/de440s.bsp") {
		http.NotFound(w, r)

		return
	}

	if r.Method == http.MethodHead {
		if !s.allowHEAD {
			w.WriteHeader(http.StatusMethodNotAllowed)

			return
		}

		if s.sendLength {
			w.Header().Set("Content-Length", strconv.Itoa(len(kernel)))
		}

		w.WriteHeader(http.StatusOK)

		return
	}

	rng := r.Header.Get("Range")
	if rng == "" {
		_, _ = w.Write(kernel)

		return
	}

	start, end := parseRange(rng, len(kernel))

	if s.sendRangeSize {
		w.Header().Set("Content-Range",
			fmt.Sprintf("bytes %d-%d/%d", start, end, len(kernel)))
	}

	w.Header().Set("Content-Length", strconv.Itoa(end-start+1))
	w.WriteHeader(http.StatusPartialContent)
	_, _ = w.Write(kernel[start : end+1])
}

func parseRange(v string, size int) (start, end int) {
	v = strings.TrimPrefix(v, "bytes=")
	parts := strings.SplitN(v, "-", 2)
	start, _ = strconv.Atoi(parts[0])
	end = size - 1

	if len(parts) == 2 && parts[1] != "" {
		end, _ = strconv.Atoi(parts[1])
	}

	if end >= size {
		end = size - 1
	}

	return start, end
}

func serve(t *testing.T, s *objectServer) fs.FS {
	t.Helper()

	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)

	fsys, err := file.OpenFS(srv.URL + "/pub/naif/")
	if err != nil {
		t.Fatalf("OpenFS: %v", err)
	}

	return fsys
}

// TestHTTPOutlivesTheDefaultConnections: closing net/http's default
// connections, as every httptest server that closes does, takes no answer from
// a request here. The trace closes them where net/http has put the connection
// back and not yet handed over the answer, as happened once in CI.
func TestHTTPOutlivesTheDefaultConnections(t *testing.T) {
	t.Parallel()

	fsys := serve(t, &objectServer{allowHEAD: true, sendLength: true})
	returned := make(chan struct{})

	var closed atomic.Bool

	ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{PutIdleConn: func(error) {
		closed.Store(true)
		http.DefaultClient.CloseIdleConnections()

		// A request that lost its answer returns now. One that did not waits
		// for this function.
		select {
		case <-returned:
		case <-time.After(100 * time.Millisecond):
		}
	}})

	_, err := fs.Stat(file.WithContext(ctx, fsys), "de440s.bsp")

	close(returned)

	if err != nil {
		t.Errorf("Stat = %v, want the answer the server gave", err)
	}

	if !closed.Load() {
		t.Error("the connection was never put back, so nothing was closed")
	}
}

// TestHTTPReadsWholeAndRanged covers the two ways an object is read, and that
// they agree.
func TestHTTPReadsWholeAndRanged(t *testing.T) {
	t.Parallel()

	fsys := serve(t, &objectServer{allowHEAD: true, sendLength: true, sendRangeSize: true})

	f, err := fsys.Open("de440s.bsp")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}

	if info.Size() != int64(len(kernel)) {
		t.Errorf("Stat says %d bytes, the object is %d", info.Size(), len(kernel))
	}

	rf, ok := f.(file.File)
	if !ok {
		t.Fatal("an HTTP object does not implement file.File, so it cannot be seeked or read at")
	}

	// Sequential.
	whole, err := io.ReadAll(rf)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}

	if string(whole) != string(kernel) {
		t.Errorf("sequential read returned %d bytes, want %d", len(whole), len(kernel))
	}

	// Ranged, from the middle, which is the access pattern an SPK kernel has.
	buf := make([]byte, 4096)

	n, err := rf.ReadAt(buf, 30000)
	if err != nil {
		t.Fatalf("ReadAt: %v", err)
	}

	if n != len(buf) || string(buf) != string(kernel[30000:30000+len(buf)]) {
		t.Errorf("ReadAt(30000) returned %d bytes and the wrong ones", n)
	}

	// ReadAt must not have moved the cursor, which is its contract and is what
	// lets remote's chunked reader share one file across goroutines.
	if pos, serr := rf.Seek(0, io.SeekCurrent); serr != nil || pos != int64(len(kernel)) {
		t.Errorf("after ReadAt the cursor is at %d (err %v), want %d — ReadAt moved it",
			pos, serr, len(kernel))
	}
}

// TestHTTPProbesSizeWithoutHEAD is the case that put the fallback in the old
// driver, transcribed here because a server that refuses HEAD is common enough
// to have cost somebody a day already.
func TestHTTPProbesSizeWithoutHEAD(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		srv  *objectServer
	}{
		{
			name: "HEAD refused, size from Content-Range",
			srv:  &objectServer{allowHEAD: false, sendRangeSize: true},
		},
		{
			// HEAD answers but says nothing about length — what a chunked
			// response looks like. "Unknown" must not be read as "empty".
			name: "HEAD answers without a length",
			srv:  &objectServer{allowHEAD: true, sendLength: false, sendRangeSize: true},
		},
	} {
		fsys := serve(t, tc.srv)

		info, err := fs.Stat(fsys, "de440s.bsp")
		if err != nil {
			t.Errorf("%s: Stat: %v", tc.name, err)

			continue
		}

		if info.Size() != int64(len(kernel)) {
			t.Errorf("%s: size %d, want %d", tc.name, info.Size(), len(kernel))
		}
	}
}

// TestHTTPMissingObjectIsErrNotExist is the error every cache-miss path in the
// module branches on.
//
// It is fs.ErrNotExist rather than an astrogo error on purpose: the same
// errors.Is works against os, embed, zip and every backend here, so a caller
// learns one vocabulary instead of two.
// presignedServer redirects every request for the object to a "signed" URL
// that, like a pre-signed object-store URL, answers only the method it was
// signed for: GET. A HEAD that follows the redirect gets 403. With forbidden
// set, the GET is refused as well, as for an object that really is private.
type presignedServer struct {
	object    objectServer
	forbidden bool
}

func (s *presignedServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.URL.Path, "/signed/") {
		http.Redirect(w, r, "/signed"+r.URL.Path+"?X-Amz-Signature=abc", http.StatusSeeOther)

		return
	}

	if r.Method == http.MethodHead || s.forbidden {
		w.WriteHeader(http.StatusForbidden)

		return
	}

	s.object.ServeHTTP(w, r)
}

// TestHTTPStatsThroughAPresignedRedirect: Dataverse answers a request for the
// SFD dust map with a 303 to a pre-signed S3 URL, which refuses a HEAD with 403
// and serves a GET (#659). Stat, and so every download, has to size the object
// from the ranged GET as it does after a 405, and Open has to read it whole.
// A 403 on both methods is still fs.ErrPermission.
func TestHTTPStatsThroughAPresignedRedirect(t *testing.T) {
	t.Parallel()

	open := func(s *presignedServer) fs.FS {
		srv := httptest.NewServer(s)
		t.Cleanup(srv.Close)

		fsys, err := file.OpenFS(srv.URL + "/pub/naif/")
		if err != nil {
			t.Fatalf("OpenFS: %v", err)
		}

		return fsys
	}

	fsys := open(&presignedServer{object: objectServer{sendRangeSize: true}})

	info, err := fs.Stat(fsys, "de440s.bsp")
	if err != nil {
		t.Fatalf("Stat through a pre-signed redirect: %v", err)
	}

	if info.Size() != int64(len(kernel)) {
		t.Errorf("size %d, want %d", info.Size(), len(kernel))
	}

	got, err := fs.ReadFile(fsys, "de440s.bsp")
	if err != nil {
		t.Fatalf("ReadFile through a pre-signed redirect: %v", err)
	}

	if string(got) != string(kernel) {
		t.Errorf("read %d bytes through the redirect, not the %d-byte object", len(got), len(kernel))
	}

	private := open(&presignedServer{object: objectServer{sendRangeSize: true}, forbidden: true})

	if _, err := fs.Stat(private, "de440s.bsp"); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("Stat of an object refused to every method: error = %v, want fs.ErrPermission", err)
	}
}

func TestHTTPMissingObjectIsErrNotExist(t *testing.T) {
	t.Parallel()

	fsys := serve(t, &objectServer{allowHEAD: true, sendLength: true, sendRangeSize: true})

	if _, err := fs.Stat(fsys, "nothing-here.bsp"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Stat of a missing object returned %v, want fs.ErrNotExist", err)
	}

	if _, err := fsys.Open("nothing-here.bsp"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Open of a missing object returned %v, want fs.ErrNotExist", err)
	}
}

// TestHTTPRefusesANameThatIsNoPath: a name io/fs has no place for is refused
// without a request, as fs.ErrInvalid, by an error that names the call and the
// name up to its query.
func TestHTTPRefusesANameThatIsNoPath(t *testing.T) {
	t.Parallel()

	srv := &objectServer{allowHEAD: true, sendLength: true, sendRangeSize: true}
	fsys := serve(t, srv)

	calls := map[string]func(string) error{
		"open": func(name string) error {
			_, err := fsys.Open(name)

			return err //nolint:wrapcheck // the error under test
		},
		"stat": func(name string) error {
			_, err := fs.Stat(fsys, name)

			return err //nolint:wrapcheck // the error under test
		},
	}

	for name, shown := range map[string]string{
		"":                  "",
		".":                 ".",
		"/de440s.bsp":       "/de440s.bsp",
		"../de440s.bsp":     "../de440s.bsp",
		"%zz":               "%zz", // not a URL's path
		"ftp:de440s.bsp":    "ftp:de440s.bsp",
		"%zz?token=5ec2e7a": "%zz",
	} {
		for op, call := range calls {
			err := call(name)

			var pathErr *fs.PathError
			if !errors.Is(err, fs.ErrInvalid) || !errors.As(err, &pathErr) {
				t.Errorf("%s %q = %v, want an *fs.PathError matching fs.ErrInvalid", op, name, err)

				continue
			}

			if pathErr.Op != op || pathErr.Path != shown {
				t.Errorf("%s %q: the error says %s %q, want %s %q", op, name, pathErr.Op, pathErr.Path, op, shown)
			}
		}
	}

	srv.mu.Lock()
	defer srv.mu.Unlock()

	if srv.heads+srv.gets != 0 {
		t.Errorf("%d requests were sent for names that are no path", srv.heads+srv.gets)
	}
}

// TestExistsTellsAbsentFromRefused: a file that is not there is an answer, and
// a server that is down is an error, which names the object once and keeps the
// status.
func TestExistsTellsAbsentFromRefused(t *testing.T) {
	t.Parallel()

	exists := func(code int) (bool, error) {
		srv := httptest.NewServer(refusingServer{code: code})
		t.Cleanup(srv.Close)

		fsys, err := file.OpenFS(srv.URL + "/pub/naif/")
		if err != nil {
			t.Fatalf("OpenFS: %v", err)
		}

		return file.Exists(t.Context(), fsys, "de440s.bsp")
	}

	if found, err := exists(http.StatusNotFound); found || err != nil {
		t.Errorf("Exists for a 404 = %v, %v, want false and no error", found, err)
	}

	found, err := exists(http.StatusServiceUnavailable)

	var status interface{ HTTPStatus() int }
	if found || !errors.As(err, &status) || status.HTTPStatus() != http.StatusServiceUnavailable {
		t.Fatalf("Exists for a 503 = %v, %v, want an error with its status", found, err)
	}

	if n := strings.Count(err.Error(), "stat de440s.bsp"); n != 1 {
		t.Errorf("%q names the object %d times, want once", err, n)
	}
}

// refusingServer answers every request with code, and one that says when to ask
// again with a Retry-After header of 120 seconds. With servesHEAD set it
// answers a HEAD as if the object were there, so an Open succeeds and the
// first read is refused, as STScI's archive refused the Kepler target pixel
// files of a nightly run.
type refusingServer struct {
	code       int
	servesHEAD bool
}

func (s refusingServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.servesHEAD && r.Method == http.MethodHead {
		w.Header().Set("Content-Length", strconv.Itoa(len(kernel)))

		return
	}

	if retryAfter := retryAfterOf(s.code); retryAfter != "" {
		w.Header().Set("Retry-After", retryAfter)
	}

	w.WriteHeader(s.code)
}

// retryAfterOf is the Retry-After header of a refusingServer's answer, empty for
// none.
func retryAfterOf(code int) string {
	if code == http.StatusTooManyRequests || code == http.StatusServiceUnavailable {
		return "120"
	}

	return ""
}

// openThen is a request that opens de440s.bsp and returns what read makes of
// it.
func openThen(read func(fs.File) error) func(fs.FS) error {
	return func(fsys fs.FS) error {
		f, err := fsys.Open("de440s.bsp")
		if err != nil {
			return err //nolint:wrapcheck // the error under test
		}

		defer func() { _ = f.Close() }()

		return read(f)
	}
}

var errNoReadAt = errors.New("the open file has no ReadAt")

// readAt reads a few bytes of an open file at off, for openThen.
func readAt(off int64) func(fs.File) error {
	return func(f fs.File) error {
		r, ok := f.(io.ReaderAt)
		if !ok {
			return errNoReadAt
		}

		_, err := r.ReadAt(make([]byte, 16), off)

		return err //nolint:wrapcheck // the error under test
	}
}

var errNoSeek = errors.New("the open file has no Seek")

// seek moves an open file's cursor, for openThen.
func seek(offset int64, whence int) func(fs.File) error {
	return func(f fs.File) error {
		s, ok := f.(io.Seeker)
		if !ok {
			return errNoSeek
		}

		_, err := s.Seek(offset, whence)

		return err //nolint:wrapcheck // the error under test
	}
}

// TestHTTPRefusalKeepsItsStatus: a refusal matches the error a caller of any
// backend matches, and still carries its status, by which
// testutil.UpstreamFailure tells an outage from a request astrogo got wrong, and
// when the server says to ask again.
// Only the first was true, so every file outage was reported as astrogo's own
// failure. It is not a *url.Error, which is how remote tells a host that gave
// no answer from one that did.
func TestHTTPRefusalKeepsItsStatus(t *testing.T) {
	t.Parallel()

	sentinels := []error{fs.ErrNotExist, fs.ErrPermission, file.ErrHTTPStatus}

	// The answers to a HEAD that may be about the method, after which the
	// refusal that counts is the GET's.
	asksAgain := []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusMethodNotAllowed}

	requests := []struct {
		name       string
		servesHEAD bool
		do         func(fs.FS) error
	}{
		{"Stat", false, func(fsys fs.FS) error {
			_, err := fs.Stat(fsys, "de440s.bsp")

			return err //nolint:wrapcheck // the error under test
		}},
		{"Open", false, openThen(func(fs.File) error { return nil })},
		{"file.Open", false, func(fsys fs.FS) error {
			f, err := file.Open(t.Context(), fsys, "de440s.bsp")
			if err == nil {
				_ = f.Close()
			}

			return err //nolint:wrapcheck // the error under test
		}},
		{"Read after a good Open", true, openThen(func(f fs.File) error {
			_, err := f.Read(make([]byte, 16))

			return err //nolint:wrapcheck // the error under test
		})},
		{"ReadAt after a good Open", true, openThen(readAt(32))},
	}

	for _, tc := range []struct {
		code   int
		is     error
		outage bool
	}{
		{http.StatusBadRequest, file.ErrHTTPStatus, false},
		{http.StatusUnauthorized, fs.ErrPermission, false},
		{http.StatusForbidden, fs.ErrPermission, true},
		{http.StatusNotFound, fs.ErrNotExist, false},
		{http.StatusMethodNotAllowed, file.ErrHTTPStatus, false}, // to both methods
		{http.StatusGone, fs.ErrNotExist, false},
		{http.StatusTooManyRequests, file.ErrHTTPStatus, true},
		{http.StatusInternalServerError, file.ErrHTTPStatus, true},
		{http.StatusServiceUnavailable, file.ErrHTTPStatus, true},
	} {
		for _, request := range requests {
			t.Run(fmt.Sprintf("%d to %s", tc.code, request.name), func(t *testing.T) {
				t.Parallel()

				srv := httptest.NewServer(refusingServer{code: tc.code, servesHEAD: request.servesHEAD})
				t.Cleanup(srv.Close)

				fsys, err := file.OpenFS(srv.URL + "/pub/naif/")
				if err != nil {
					t.Fatalf("OpenFS: %v", err)
				}

				err = request.do(fsys)

				for _, sentinel := range sentinels {
					if got, want := errors.Is(err, sentinel), errors.Is(tc.is, sentinel); got != want {
						t.Errorf("errors.Is(%v, %v) = %v, want %v", err, sentinel, got, want)
					}
				}

				var status interface{ HTTPStatus() int }
				if !errors.As(err, &status) {
					t.Fatalf("%v carries no HTTP status", err)
				}

				if status.HTTPStatus() != tc.code {
					t.Errorf("status %d, want %d", status.HTTPStatus(), tc.code)
				}

				var wait interface{ RetryAfter() string }
				if !errors.As(err, &wait) || wait.RetryAfter() != retryAfterOf(tc.code) {
					t.Errorf("%v does not carry the Retry-After header %q", err, retryAfterOf(tc.code))
				}

				if _, outage := testutil.UpstreamFailure(err); outage != tc.outage {
					t.Errorf("UpstreamFailure(%v) = %v, want %v", err, outage, tc.outage)
				}

				if silent, ok := errors.AsType[*url.Error](err); ok {
					t.Errorf("an answered request is reported as unanswered: %v", silent)
				}

				method := http.MethodHead
				if request.servesHEAD || slices.Contains(asksAgain, tc.code) {
					method = http.MethodGet
				}

				want := fmt.Sprintf(": %s %s/pub/naif/de440s.bsp: %d %s", method, srv.URL, tc.code, http.StatusText(tc.code))
				if !strings.HasSuffix(err.Error(), want) {
					t.Errorf("error %q, want it to end in %q: the request and the status line, and no other host", err, want)
				}
			})
		}
	}
}

// TestHTTPReportsTheRefusalThatDecides: when a HEAD and the GET after it are
// refused differently, the error is the one that says something about the
// object. That is the GET's when the HEAD was refused for being a HEAD, and the
// HEAD's when it says the object is not there, which needs no GET. A HEAD that
// was answered without a size is a good answer whatever the GET says.
func TestHTTPReportsTheRefusalThatDecides(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		head, get int
		want      string // the end of the error, or nothing for none
	}{
		{http.StatusMethodNotAllowed, http.StatusServiceUnavailable, "GET %s: 503 Service Unavailable"},
		{http.StatusForbidden, http.StatusNotFound, "GET %s: 404 Not Found"},
		{http.StatusUnauthorized, http.StatusServiceUnavailable, "GET %s: 503 Service Unavailable"},
		{http.StatusNotFound, http.StatusServiceUnavailable, "HEAD %s: 404 Not Found"},
		{http.StatusOK, http.StatusServiceUnavailable, ""},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodHead {
				w.WriteHeader(tc.head)

				return
			}

			w.WriteHeader(tc.get)
		}))
		t.Cleanup(srv.Close)

		fsys, err := file.OpenFS(srv.URL)
		if err != nil {
			t.Fatalf("OpenFS: %v", err)
		}

		_, err = fs.Stat(fsys, "de440s.bsp")

		if tc.want == "" {
			if err != nil {
				t.Errorf("HEAD %d without a size, GET %d: %v, want no error", tc.head, tc.get, err)
			}

			continue
		}

		want := fmt.Sprintf(tc.want, srv.URL+"/de440s.bsp")
		if err == nil || !strings.HasSuffix(err.Error(), want) {
			t.Errorf("HEAD %d, GET %d: error %v, want it to end in %q", tc.head, tc.get, err, want)
		}
	}
}

// TestHTTPRefusalAfterARedirectWithinTheHost: the error names a second host
// only when there is one. An archive that sends a request on to another path of
// its own has answered itself.
func TestHTTPRefusalAfterARedirectWithinTheHost(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/pub/de440s.bsp" {
			http.Redirect(w, r, "/moved/de440s.bsp", http.StatusFound)

			return
		}

		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(srv.Close)

	fsys, err := file.OpenFS(srv.URL + "/pub/")
	if err != nil {
		t.Fatalf("OpenFS: %v", err)
	}

	want := "GET " + srv.URL + "/pub/de440s.bsp: 403 Forbidden"

	if _, err := fs.Stat(fsys, "de440s.bsp"); err == nil || !strings.HasSuffix(err.Error(), want) {
		t.Errorf("error %v, want it to end in %q", err, want)
	}
}

// TestHTTPErrorsAfterARedirect: a request can end at another host than the one
// asked, as every request to Harvard Dataverse did while it was down, sent to
// a status page that refuses astrogo with a 403. The error names that host. It
// shows neither URL's credentials: the user info of the endpoint's, nor the
// query of the one redirected to, which signs a download from an object store.
// That holds for a redirect net/http cannot follow, whose own error quotes the
// Location whole.
func TestHTTPErrorsAfterARedirect(t *testing.T) {
	t.Parallel()

	drop := func() { panic(http.ErrAbortHandler) } // closes the connection

	forbid := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }

	hold := func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("Content-Length", "100") }

	readName := func(name string) func(fs.FS) error {
		return func(fsys fs.FS) error {
			_, err := fs.ReadFile(fsys, name)

			return err //nolint:wrapcheck // the error under test
		}
	}

	read := readName("de440s.bsp")

	for _, tc := range []struct {
		name       string
		to         string // replaces "/bucket/" in the Location
		second     http.HandlerFunc
		do         func(fs.FS) error
		namesHost  bool // the second server's
		unanswered bool
	}{
		{
			name:      "refused",
			second:    forbid,
			do:        read,
			namesHost: true,
		},
		{
			name:      "refused, for a name with a query",
			second:    forbid,
			do:        readName("de440s.bsp?key=5ec2e7"),
			namesHost: true,
		},
		{name: "to a bad escape", to: "/%zz/", second: hold, do: read, unanswered: true},
		{name: "to a bad port", to: "port/", second: hold, do: read, unanswered: true},
		{name: "to a control character", to: "/\x7f/", second: hold, do: read, unanswered: true},
		{
			name:       "not answered",
			second:     func(http.ResponseWriter, *http.Request) { drop() },
			do:         read,
			namesHost:  true,
			unanswered: true,
		},
		{
			name: "cut off",
			second: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Length", "100")

				if r.Method == http.MethodGet {
					_, _ = w.Write(kernel[:10])

					_ = http.NewResponseController(w).Flush()

					drop()
				}
			},
			do: read,
		},
		{
			name: "garbled",
			second: func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodHead {
					hold(w, r)

					return
				}

				conn, buffered, err := http.NewResponseController(w).Hijack()
				if err != nil {
					t.Errorf("Hijack: %v", err)

					return
				}

				defer func() { _ = conn.Close() }()

				_, _ = buffered.WriteString("HTTP/1.1 206 Partial Content\r\nContent-Range: bytes 32-47/100\r\n" +
					"Transfer-Encoding: chunked\r\n\r\nnot a length\r\n")
				_ = buffered.Flush()
			},
			do: openThen(readAt(32)),
		},
		{name: "asked for an offset before the start", second: hold, do: openThen(readAt(-1))},
		{name: "moved before the start", second: hold, do: openThen(seek(-1, io.SeekStart))},
		{name: "moved from nowhere", second: hold, do: openThen(seek(0, -1))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			second := httptest.NewServer(tc.second)
			t.Cleanup(second.Close)

			withUser := func(u string) string { return strings.Replace(u, "://", "://astronomer:hunter2@", 1) }

			first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Location", withUser(second.URL)+cmp.Or(tc.to, "/bucket/")+
					"de440s.bsp?X-Amz-Signature=5ec2e7#fragment")
				w.WriteHeader(http.StatusSeeOther)
			}))
			t.Cleanup(first.Close)

			fsys, err := file.OpenFS(withUser(first.URL) + "/pub/naif/")
			if err != nil {
				t.Fatalf("OpenFS: %v", err)
			}

			err = tc.do(fsys)
			if err == nil {
				t.Fatal("no error")
			}

			if asked := first.URL + "/pub/naif/de440s.bsp"; !strings.Contains(err.Error(), asked) {
				t.Errorf("error %q does not name the URL asked, %s", err, asked)
			}

			if host := strings.TrimPrefix(second.URL, "http://"); strings.Contains(err.Error(), host) != tc.namesHost {
				t.Errorf("error %q names the host redirected to, %s: %v, want %v", err, host, !tc.namesHost, tc.namesHost)
			}

			for _, secret := range []string{"astronomer", "hunter2", "X-Amz-Signature", "5ec2e7", "fragment"} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error %q shows %q", err, secret)
				}
			}

			if _, ok := errors.AsType[*url.Error](err); ok != tc.unanswered {
				t.Errorf("errors.As(%v, *url.Error) = %v, want %v", err, ok, tc.unanswered)
			}
		})
	}
}

// TestHTTPSequentialReadIsOneRequest pins the reason Read keeps a body open.
//
// A request per Read would be a request per buffer-full — for a 3 GB kernel at
// 32 KiB a read, about a hundred thousand of them. This asserts the design
// rather than the speed: one GET for a whole-object read.
func TestHTTPSequentialReadIsOneRequest(t *testing.T) {
	t.Parallel()

	srv := &objectServer{allowHEAD: true, sendLength: true, sendRangeSize: true}
	fsys := serve(t, srv)

	f, err := fsys.Open("de440s.bsp")
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = f.Close() }()

	if _, err := io.ReadAll(f); err != nil {
		t.Fatal(err)
	}

	srv.mu.Lock()
	gets := srv.gets
	srv.mu.Unlock()

	if gets != 1 {
		t.Errorf("reading the object took %d GETs, want 1 — Read is not holding its body "+
			"open across calls", gets)
	}
}

// TestHTTPIsReadOnly records a deliberate absence.
//
// HTTP has PUT and DELETE. None of astrogo's sources accept them, and a backend
// that implemented CreateFS would be claiming a capability no endpoint in the
// registry has. The assertion is that the interfaces are NOT satisfied, so
// adding them later is a decision rather than an accident.
func TestHTTPIsReadOnly(t *testing.T) {
	t.Parallel()

	fsys := serve(t, &objectServer{allowHEAD: true, sendLength: true, sendRangeSize: true})

	if _, ok := fsys.(file.CreateFS); ok {
		t.Error("the HTTP backend implements CreateFS; no astrogo source accepts a write")
	}

	if _, ok := fsys.(file.RemoveFS); ok {
		t.Error("the HTTP backend implements RemoveFS")
	}

	if _, ok := fsys.(file.ContextFS); !ok {
		t.Error("the HTTP backend does not implement ContextFS, so a download over it " +
			"could not be canceled")
	}
}

// TestHTTPHonorsItsContext is the property ContextFS exists for.
func TestHTTPHonorsItsContext(t *testing.T) {
	t.Parallel()

	fsys := serve(t, &objectServer{allowHEAD: true, sendLength: true, sendRangeSize: true})

	bound, err := file.RequireContext(t.Context(), fsys)
	if err != nil {
		t.Fatalf("RequireContext: %v", err)
	}

	if _, err := fs.Stat(bound, "de440s.bsp"); err != nil {
		t.Fatalf("a bound filesystem cannot read: %v", err)
	}

	// And a canceled context stops it.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	canceled, err := file.RequireContext(ctx, fsys)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := fs.Stat(canceled, "de440s.bsp"); err == nil {
		t.Error("a canceled context still fetched; ContextFS is not reaching the request")
	}
}

// TestMemFSSatisfiesTestFS holds the in-memory backend to the same bar.
func TestMemFSSatisfiesTestFS(t *testing.T) {
	t.Parallel()

	fsys, err := file.OpenFS("mem://conformance")
	if err != nil {
		t.Fatal(err)
	}

	cfs, ok := fsys.(file.CreateFS)
	if !ok {
		t.Fatal("mem:// does not implement CreateFS, which is the reason it exists rather " +
			"than fstest.MapFS")
	}

	names := []string{"kernels/de440s.bsp", "kernels/naif0012.tls", "eop/finals.data", "top.txt"}

	for _, name := range names {
		w, cerr := cfs.Create(name)
		if cerr != nil {
			t.Fatalf("Create %s: %v", name, cerr)
		}

		if _, werr := fmt.Fprintf(w, "contents of %s", name); werr != nil {
			t.Fatal(werr)
		}

		if cerr := w.Close(); cerr != nil {
			t.Fatal(cerr)
		}
	}

	if err := fstest.TestFS(fsys, names...); err != nil {
		t.Errorf("fstest.TestFS: %v", err)
	}
}

// TestMemFSHostsAreSeparateStores covers the addressing, which is how one test
// gives two components the same cache and another gives them different ones.
func TestMemFSHostsAreSeparateStores(t *testing.T) {
	t.Parallel()

	a, err := file.OpenFS("mem://shared-a")
	if err != nil {
		t.Fatal(err)
	}

	b, err := file.OpenFS("mem://shared-b")
	if err != nil {
		t.Fatal(err)
	}

	w, err := a.(file.CreateFS).Create("only-in-a.txt") //nolint:forcetypeassert // asserted above
	if err != nil {
		t.Fatal(err)
	}

	if _, err := io.WriteString(w, "x"); err != nil {
		t.Fatal(err)
	}

	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	if _, err := fs.Stat(a, "only-in-a.txt"); err != nil {
		t.Errorf("the object is missing from its own host: %v", err)
	}

	if _, err := fs.Stat(b, "only-in-a.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a different mem:// host can see it (%v); the hosts are one store", err)
	}
}

// TestHTTPObjectMetadata pins what an HTTP object reports about itself.
//
// Each of these is a decision rather than an accident. Mode is 0444 and IsDir
// is always false because this filesystem serves objects and an HTTP server's
// directory listing is HTML, which io/fs cannot describe. Name is the base of
// the requested name, not the URL's last segment, so a ?key= wrapper serving
// one object under many names reports the name the caller asked for. ModTime
// comes from Last-Modified and is the zero time when the server does not say,
// which fs.FileInfo permits and which is honest.
func TestHTTPObjectMetadata(t *testing.T) {
	t.Parallel()

	const lastModified = "Wed, 21 Oct 2026 07:28:00 GMT"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Last-Modified", lastModified)
		w.Header().Set("Content-Length", "1234")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	fsys, err := file.OpenFS(srv.URL + "/pub/naif/")
	if err != nil {
		t.Fatal(err)
	}

	info, err := fs.Stat(fsys, "kernels/de440s.bsp")
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}

	if got := info.Name(); got != "de440s.bsp" {
		t.Errorf("Name() = %q, want the base of the requested name", got)
	}

	if got := info.Size(); got != 1234 {
		t.Errorf("Size() = %d, want 1234", got)
	}

	if got := info.Mode(); got != 0o444 {
		t.Errorf("Mode() = %v, want 0444 — an HTTP object is read-only", got)
	}

	if info.IsDir() {
		t.Error("IsDir() = true; this backend serves objects, never directories")
	}

	want, perr := http.ParseTime(lastModified)
	if perr != nil {
		t.Fatal(perr)
	}

	if !info.ModTime().Equal(want) {
		t.Errorf("ModTime() = %v, want the Last-Modified %v", info.ModTime(), want)
	}
}

// TestHTTPObjectWithoutALastModifiedReportsTheZeroTime covers the other branch,
// which matters because a zero ModTime is what makes [file.ETag] report "cannot
// tell" rather than synthesizing a validator that would match itself for ever.
func TestHTTPObjectWithoutALastModifiedReportsTheZeroTime(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "7")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	fsys, err := file.OpenFS(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}

	info, err := fs.Stat(fsys, "obj.dat")
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}

	if !info.ModTime().IsZero() {
		t.Errorf("ModTime() = %v for a server that sent no Last-Modified, want the zero time",
			info.ModTime())
	}

	if got := file.ETag(info); got != "" {
		t.Errorf("ETag = %q with neither an ETag header nor a modification time, want \"\"", got)
	}
}
