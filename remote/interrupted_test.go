package remote

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/TuSKan/astrogo/remote/file"
)

// A download that is cut off, and the one after it (#1385).

// interruptedName is the kernel every source here serves.
const interruptedName = "de440s.bsp"

// interruptedSource is an HTTP server of one file whose connection drops when a
// test says so. Its requests come one at a time, and each before GetFile
// returns, so it needs no lock.
type interruptedSource struct {
	t *testing.T

	body     []byte
	etag     string // the header, quotes and all
	modified string // the header, or "" for one of this year

	// noRanges makes it answer a range with the whole file.
	noRanges bool
	// drops is how many bytes the coming answers to a GET send before the
	// connection drops, one after the other. The ones after that are whole.
	drops []int
	// before, when set, is called at the start of each answer to a GET, and
	// answers itself when it returns true.
	before func(w http.ResponseWriter, first int) (answered bool)

	// asked is the Range of every GET.
	asked []string
}

func (s *interruptedSource) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodHead {
		s.describe(w)
		w.Header().Set("Content-Length", strconv.Itoa(len(s.body)))

		return
	}

	s.asked = append(s.asked, r.Header.Get("Range"))

	first, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(r.Header.Get("Range"), "bytes="), "-"))
	if err != nil {
		s.t.Errorf("a GET with the Range %q", r.Header.Get("Range"))
	}

	if s.before != nil && s.before(w, first) {
		return
	}

	s.describe(w)

	if s.noRanges {
		first = 0
	}

	rest := s.body[first:]
	w.Header().Set("Content-Length", strconv.Itoa(len(rest)))

	if s.noRanges {
		w.WriteHeader(http.StatusOK)
	} else {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", first, len(s.body)-1, len(s.body)))
		w.WriteHeader(http.StatusPartialContent)
	}

	if len(s.drops) > 0 {
		rest, s.drops = rest[:s.drops[0]], s.drops[1:]
	}

	// net/http's server closes the connection of a handler that sent less than
	// it said.
	_, _ = w.Write(rest)
}

// serve points NAIFSPK at s.
func (s *interruptedSource) serve() {
	s.t.Helper()

	srv := httptest.NewServer(s)
	s.t.Cleanup(srv.Close)

	if err := SetURL(NAIFSPK, srv.URL+"/"); err != nil {
		s.t.Fatal(err)
	}
}

func (s *interruptedSource) describe(w http.ResponseWriter) {
	w.Header().Set("Last-Modified", cmp.Or(s.modified, "Thu, 01 Jan 2026 00:00:00 GMT"))

	if s.etag != "" {
		w.Header().Set("ETag", s.etag)
	}
}

// changeTo makes s serve another version.
func (s *interruptedSource) changeTo(body []byte, etag string) { s.body, s.etag = body, etag }

// version is a kernel of size bytes, all of them b's.
func version(b byte, size int) []byte { return bytes.Repeat([]byte{b}, size) }

// numbered is a kernel of size bytes in which none stands for its neighbor's.
func numbered(size int) []byte {
	b := make([]byte, size)
	for i := range b {
		b[i] = byte(i % 251)
	}

	return b
}

// TestGetFileGoesOnWithADownloadThatWasCutOff runs GetFile until it succeeds,
// and holds the source to what it was asked for.
func TestGetFileGoesOnWithADownloadThatWasCutOff(t *testing.T) {
	kernel := numbered(300_000)

	for _, tc := range []struct {
		name     string
		etag     string
		modified string
		drops    []int
		// between is called after the first GetFile, which was cut off.
		between func(s *interruptedSource)

		asked []string
	}{
		{
			name:  "cut off once",
			etag:  `"v1"`,
			drops: []int{200_000},
			asked: []string{"bytes=0-", "bytes=200000-"},
		},
		{
			name:  "cut off again and again",
			etag:  `"v1"`,
			drops: []int{100_000, 0, 50_000, 149_999},
			asked: []string{"bytes=0-", "bytes=100000-", "bytes=100000-", "bytes=150000-", "bytes=299999-"},
		},
		{
			name:    "from a source that does without ranges by then",
			etag:    `"v1"`,
			drops:   []int{200_000},
			between: func(s *interruptedSource) { s.noRanges = true },
			asked:   []string{"bytes=0-", "bytes=200000-"},
		},
		{
			name:    "and changed",
			etag:    `"v1"`,
			drops:   []int{200_000},
			between: func(s *interruptedSource) { s.changeTo(version('2', 250_000), `"v2"`) },
			asked:   []string{"bytes=0-", "bytes=0-"},
		},
		{
			name:  "and changes as it is asked for the rest",
			etag:  `"v1"`,
			drops: []int{200_000},
			between: func(s *interruptedSource) {
				s.before = func(http.ResponseWriter, int) bool {
					s.changeTo(version('2', 300_000), `"v2"`)

					return false
				}
			},
			asked: []string{"bytes=0-", "bytes=200000-", "bytes=0-"},
		},
		{
			name:  "from a source with the wrong range",
			etag:  `"v1"`,
			drops: []int{200_000},
			between: func(s *interruptedSource) {
				s.before = func(w http.ResponseWriter, first int) bool {
					if first == 0 {
						return false
					}

					w.Header().Set("Content-Range", "bytes 0-9/300000")
					w.WriteHeader(http.StatusPartialContent)
					_, _ = w.Write(kernel[:10])

					return true
				}
			},
			asked: []string{"bytes=0-", "bytes=200000-", "bytes=0-"},
		},
		{
			name:  "from a source with no such range",
			etag:  `"v1"`,
			drops: []int{200_000},
			between: func(s *interruptedSource) {
				s.before = func(w http.ResponseWriter, first int) bool {
					if first > 0 {
						w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
					}

					return first > 0
				}
			},
			asked: []string{"bytes=0-", "bytes=200000-", "bytes=0-"},
		},
		{
			name:  "with a weak ETag",
			etag:  `W/"v1"`,
			drops: []int{200_000},
			asked: []string{"bytes=0-", "bytes=0-"},
		},
		{
			name:  "with a Last-Modified alone",
			drops: []int{200_000},
			asked: []string{"bytes=0-", "bytes=0-"},
		},
		{
			name:     "with a Last-Modified of 1601, twice",
			modified: "Mon, 01 Jan 1601 00:00:00 GMT",
			drops:    []int{200_000},
			between:  func(s *interruptedSource) { s.changeTo(version('2', 300_000), "") },
			asked:    []string{"bytes=0-", "bytes=0-"},
		},
		{
			name:     "with a Last-Modified of 9999, twice",
			modified: "Fri, 31 Dec 9999 23:59:59 GMT",
			drops:    []int{200_000},
			between:  func(s *interruptedSource) { s.changeTo(version('2', 300_000), "") },
			asked:    []string{"bytes=0-", "bytes=0-"},
		},
		{
			name:    "with an ETag that promises nothing",
			etag:    "v1",
			drops:   []int{200_000},
			between: func(s *interruptedSource) { s.changeTo(version('2', 300_000), "v1") },
			asked:   []string{"bytes=0-", "bytes=0-"},
		},
	} {
		for _, cache := range []string{"file", "mem"} {
			t.Run(tc.name+"/"+cache, func(t *testing.T) {
				cleanRemoteState(t)

				if cache == "mem" {
					SetDataDir("mem://" + strings.NewReplacer("/", "-", "_", "-").Replace(strings.ToLower(t.Name())))
				}

				s := &interruptedSource{t: t, body: kernel, etag: tc.etag, modified: tc.modified, drops: tc.drops}
				s.serve()

				cacheFS, prefix, err := CacheDir(t.Context(), NAIFSPK)
				if err != nil {
					t.Fatal(err)
				}

				for i := range tc.drops {
					if _, _, err := GetFile(t.Context(), NAIFSPK, interruptedName); !errors.Is(err, ErrDownloadFailed) ||
						!errors.Is(err, io.ErrUnexpectedEOF) {
						t.Fatalf("GetFile %d, cut off: %v, want ErrDownloadFailed and io.ErrUnexpectedEOF", i+1, err)
					}

					if isCached(t, cacheFS, prefix+interruptedName) {
						t.Fatalf("GetFile %d, cut off, cached what it got", i+1)
					}
				}

				if tc.between != nil {
					tc.between(s)
				}

				fsys, key, err := GetFile(t.Context(), NAIFSPK, interruptedName)
				if err != nil {
					t.Fatalf("the last GetFile: %v", err)
				}

				if got := readCached(t, fsys, key); got != string(s.body) {
					t.Errorf("cached %d bytes that are not the source's %d", len(got), len(s.body))
				}

				if !slices.Equal(s.asked, tc.asked) {
					t.Errorf("the source was asked for %q, want %q", s.asked, tc.asked)
				}

				assertPartialCleared(t, fsys, key)
			})
		}
	}
}

// TestGetFileCachesOnlyAFileOfTheLengthItsSourceGave: nothing shorter or longer
// is promoted, whether the source's answer or an old partial made it so.
func TestGetFileCachesOnlyAFileOfTheLengthItsSourceGave(t *testing.T) {
	kernel := numbered(1000)

	t.Run("a body that ends early", func(t *testing.T) {
		cleanRemoteState(t)

		s := &interruptedSource{t: t, body: kernel, etag: `"v1"`}
		s.before = func(w http.ResponseWriter, _ int) bool {
			w.WriteHeader(http.StatusOK)
			_ = http.NewResponseController(w).Flush() // and says nothing of its length
			_, _ = w.Write(kernel[:600])

			return true
		}
		s.serve()

		assertNotCached(t, io.ErrUnexpectedEOF, ErrDownloadFailed)
	})

	t.Run("a body that goes on", func(t *testing.T) {
		cleanRemoteState(t)

		s := &interruptedSource{t: t, body: kernel, etag: `"v1"`}
		s.before = func(w http.ResponseWriter, _ int) bool {
			w.WriteHeader(http.StatusOK)
			_ = http.NewResponseController(w).Flush()
			_, _ = w.Write(numbered(1200))

			return true
		}
		s.serve()

		assertNotCached(t, ErrDownloadFailed, nil)
	})

	for _, tc := range []struct {
		name    string
		partial []byte
		asked   []string
	}{
		{"a partial that is complete", kernel, nil},
		{"a partial that is too long", numbered(1200), []string{"bytes=0-"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cleanRemoteState(t)

			s := &interruptedSource{t: t, body: kernel, etag: `"v1"`}
			s.serve()
			seedInterrupted(t, tc.partial)

			fsys, key, err := GetFile(t.Context(), NAIFSPK, interruptedName)
			if err != nil {
				t.Fatalf("GetFile: %v", err)
			}

			if got := readCached(t, fsys, key); got != string(kernel) {
				t.Errorf("cached %d bytes that are not the source's 1000", len(got))
			}

			if !slices.Equal(s.asked, tc.asked) {
				t.Errorf("the source was asked for %q, want %q", s.asked, tc.asked)
			}
		})
	}

	// Of a backend that does not look after its own lengths, a disk's file that
	// is written to as it is read.
	for name, size := range map[string]int64{"longer than it said": 500, "shorter than it said": 2000} {
		t.Run("a file "+name, func(t *testing.T) {
			cleanRemoteState(t)
			registerMisjudgedSource()

			if err := SetURL(NAIFSPK, "misjudged://size/?is="+strconv.FormatInt(size, 10)); err != nil {
				t.Fatal(err)
			}

			assertNotCached(t, errWrongLength, ErrDownloadFailed)

			if left := misjudgedOpen.Load(); left != 0 {
				t.Errorf("%d sources are left open", left)
			}
		})
	}

	// One that cannot be read from where the partial ends has not said that the
	// partial is wrong.
	t.Run("a file that does not go there", func(t *testing.T) {
		cleanRemoteState(t)
		registerMisjudgedSource()

		if err := SetURL(NAIFSPK, "misjudged://size/?is=1000&seek=fails"); err != nil {
			t.Fatal(err)
		}

		seedInterrupted(t, kernel[:300])
		assertNotCached(t, errMisjudgedSeek, ErrDownloadFailed)

		fsys, prefix, err := CacheDir(t.Context(), NAIFSPK)
		if err != nil {
			t.Fatal(err)
		}

		if !isCached(t, fsys, file.PartialKey(prefix+interruptedName)) {
			t.Error("the partial is gone")
		}
	})

	// Nor can that source go on from an offset, so a partial of the same version
	// is no use.
	t.Run("a file that does not say", func(t *testing.T) {
		cleanRemoteState(t)
		registerMisjudgedSource()

		if err := SetURL(NAIFSPK, "misjudged://size/?is=0"); err != nil {
			t.Fatal(err)
		}

		seedInterrupted(t, kernel[:300])

		fsys, key, err := GetFile(t.Context(), NAIFSPK, interruptedName)
		if err != nil {
			t.Fatalf("GetFile: %v", err)
		}

		if got := readCached(t, fsys, key); got != string(kernel) {
			t.Errorf("cached %d bytes that are not the source's 1000", len(got))
		}
	})
}

// seedInterrupted leaves partial in the cache as a download of version v1 would.
func seedInterrupted(t *testing.T, partial []byte) {
	t.Helper()

	fsys, prefix, err := CacheDir(t.Context(), NAIFSPK)
	if err != nil {
		t.Fatal(err)
	}

	pKey := file.PartialKey(prefix + interruptedName)

	for key, content := range map[string][]byte{pKey: partial, pKey + file.SourceETagSuffix: []byte("v1")} {
		if err := WriteFile(t.Context(), fsys, key, bytes.NewReader(content)); err != nil {
			t.Fatalf("seed %s: %v", key, err)
		}
	}
}

// assertNotCached fails t unless GetFile fails with want, and with and unless
// that is nil, and caches nothing. It returns GetFile's error.
func assertNotCached(t *testing.T, want, and error, opts ...ReadOption) error {
	t.Helper()

	_, _, got := GetFile(t.Context(), NAIFSPK, interruptedName, opts...)
	if !errors.Is(got, want) || and != nil && !errors.Is(got, and) {
		t.Errorf("GetFile = %v, want %v and %v", got, want, and)
	}

	fsys, prefix, err := CacheDir(t.Context(), NAIFSPK)
	if err != nil {
		t.Fatal(err)
	}

	if isCached(t, fsys, prefix+interruptedName) {
		t.Error("a file that is not the source's was cached")
	}

	return got
}

// registerMisjudgedSource registers the misjudged scheme, whose files hold 1000
// bytes and report the size their URL gives, once per test binary: registering
// a scheme twice panics. With seek=fails they have a Seek, which does.
var registerMisjudgedSource = sync.OnceFunc(func() {
	file.Register("misjudged", func(u *url.URL) (fs.FS, error) {
		size, err := strconv.ParseInt(u.Query().Get("is"), 10, 64)

		return misjudgedFS{size, u.Query().Has("seek")}, err //nolint:wrapcheck // a test double
	})
})

// misjudgedOpen is how many of these files are open.
var misjudgedOpen atomic.Int64

// errMisjudgedSeek is what their Seek returns.
var errMisjudgedSeek = errors.New("no such place")

type misjudgedFS struct {
	size  int64
	seeks bool
}

func (m misjudgedFS) WithContext(context.Context) fs.FS { return m }

func (m misjudgedFS) Open(name string) (fs.File, error) {
	inner, err := file.OpenFS("mem://misjudged")
	if err != nil {
		return nil, err //nolint:wrapcheck // a test double
	}

	if err := file.WriteFile(context.Background(), inner, name, bytes.NewReader(numbered(1000))); err != nil {
		return nil, err //nolint:wrapcheck // a test double
	}

	f, err := inner.Open(name)
	if err != nil {
		return nil, err //nolint:wrapcheck // a test double
	}

	misjudgedOpen.Add(1)

	if m.seeks {
		return misjudgedSeeker{misjudgedFile{f, m.size}}, nil
	}

	return misjudgedFile{f, m.size}, nil
}

type misjudgedSeeker struct{ misjudgedFile }

func (misjudgedSeeker) Seek(int64, int) (int64, error) { return 0, errMisjudgedSeek }

type misjudgedFile struct {
	fs.File

	size int64
}

func (m misjudgedFile) Close() error {
	misjudgedOpen.Add(-1)

	return m.File.Close() //nolint:wrapcheck // a test double
}

func (m misjudgedFile) Stat() (fs.FileInfo, error) {
	info, err := m.File.Stat()

	return misjudgedInfo{info, m.size}, err //nolint:wrapcheck // a test double
}

type misjudgedInfo struct {
	fs.FileInfo

	size int64
}

// Sys gives the ETag of the version that seedInterrupted leaves a partial of.
func (m misjudgedInfo) Sys() any { return http.Header{"Etag": {`"v1"`}} }

func (m misjudgedInfo) Size() int64 { return m.size }

// TestGetFileBlamesAPartialBeforeTheSource: when a check refuses a copy of which
// a part was here already, the part may be what is wrong. The file is fetched
// whole in the same call, and the source's version refused only if that copy is
// refused as well.
func TestGetFileBlamesAPartialBeforeTheSource(t *testing.T) {
	kernel := numbered(1000)

	refuseUnless := func(want []byte) func(io.Reader) error {
		return func(r io.Reader) error {
			got, err := io.ReadAll(r)
			if err != nil {
				return err //nolint:wrapcheck // a test's validator
			}

			if !bytes.Equal(got, want) {
				return errRejectEverything
			}

			return nil
		}
	}

	options := map[string]func(want []byte) ReadOption{
		"WithValidate": func(want []byte) ReadOption { return WithValidate(refuseUnless(want)) },
		"WithRead": func(want []byte) ReadOption {
			return WithRead(func(fsys FS, key string) error {
				b, err := fs.ReadFile(fsys, key)
				if err != nil {
					return err //nolint:wrapcheck // a test's reader
				}

				return refuseUnless(want)(bytes.NewReader(b))
			})
		},
	}

	for name, option := range options {
		t.Run(name, func(t *testing.T) {
			cleanRemoteState(t)

			s := &interruptedSource{t: t, body: kernel, etag: `"v1"`}
			s.serve()
			seedInterrupted(t, version('x', 400))

			fsys, key, err := GetFile(t.Context(), NAIFSPK, interruptedName, option(kernel))
			if err != nil {
				t.Fatalf("GetFile over a damaged partial: %v", err)
			}

			if got := readCached(t, fsys, key); got != string(kernel) {
				t.Errorf("cached %d bytes that are not the source's 1000", len(got))
			}

			if want := []string{"bytes=400-", "bytes=0-"}; !slices.Equal(s.asked, want) {
				t.Errorf("the source was asked for %q, want %q", s.asked, want)
			}
		})

		t.Run(name+", for what the source serves", func(t *testing.T) {
			cleanRemoteState(t)

			s := &interruptedSource{t: t, body: kernel, etag: `"v1"`}
			s.serve()
			seedInterrupted(t, kernel[:400])

			want := []string{"bytes=400-", "bytes=0-"}

			if _, _, err := GetFile(t.Context(), NAIFSPK, interruptedName, option(nil)); !errors.Is(err, errRejectEverything) {
				t.Fatalf("GetFile = %v, want the check's own refusal", err)
			}

			if _, _, err := GetFile(t.Context(), NAIFSPK, interruptedName, option(nil)); !errors.Is(err, ErrRejectedSource) {
				t.Errorf("the next GetFile = %v, want ErrRejectedSource", err)
			}

			if !slices.Equal(s.asked, want) {
				t.Errorf("the source was asked for %q, want %q", s.asked, want)
			}
		})
	}
}

// TestGetFileDoesNotRejectASourceForAPartialThatStays: a damaged partial that
// cannot be removed either still says nothing of the source.
func TestGetFileDoesNotRejectASourceForAPartialThatStays(t *testing.T) {
	c, fc, _ := newFaultCache(t.Context(), t)

	s := &interruptedSource{t: t, body: numbered(1000), etag: `"v1"`}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)

	if err := c.SetURL(NAIFSPK, srv.URL+"/"); err != nil {
		t.Fatal(err)
	}

	_, prefix, err := c.CacheDir(t.Context(), NAIFSPK)
	if err != nil {
		t.Fatal(err)
	}

	pKey := file.PartialKey(prefix + interruptedName)
	fc.removeErr[pKey] = errCacheFault

	for key, content := range map[string]string{pKey: "damaged", pKey + file.SourceETagSuffix: "v1"} {
		if err := WriteFile(t.Context(), fc, key, strings.NewReader(content)); err != nil {
			t.Fatalf("seed %s: %v", key, err)
		}
	}

	refuse := WithValidate(func(io.Reader) error { return errRejectEverything })

	for call := range 2 {
		if _, _, err := c.GetFile(t.Context(), NAIFSPK, interruptedName, refuse); !errors.Is(err, errRejectEverything) ||
			errors.Is(err, ErrRejectedSource) {
			t.Errorf("GetFile %d = %v, want the validator's refusal and not ErrRejectedSource", call+1, err)
		}
	}
}

// TestGetFileKeepsWhatACanceledCallerGot: the next call goes on from there.
func TestGetFileKeepsWhatACanceledCallerGot(t *testing.T) {
	cleanRemoteState(t)

	kernel := numbered(300_000)
	s := &interruptedSource{t: t, body: kernel, etag: `"v1"`}
	s.serve()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var got int64

	_, _, err := GetFile(ctx, NAIFSPK, interruptedName, WithProgress(func(done, _ int64) {
		if got = done; got >= 100_000 {
			cancel()
		}
	}))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("GetFile of a canceled caller: %v, want context.Canceled", err)
	}

	var counts []int64

	fsys, key, err := GetFile(t.Context(), NAIFSPK, interruptedName, WithProgress(func(done, total int64) {
		counts = append(counts, done)

		if total != 300_000 {
			t.Errorf("progress towards %d bytes, want the file's 300000", total)
		}
	}))
	if err != nil {
		t.Fatalf("the next GetFile: %v", err)
	}

	if cached := readCached(t, fsys, key); cached != string(kernel) {
		t.Errorf("cached %d bytes that are not the source's 300000", len(cached))
	}

	if len(counts) == 0 || counts[0] <= got || counts[len(counts)-1] != 300_000 {
		t.Errorf("progress after the first %d bytes: %d, want it to go on from there to 300000", got, counts)
	}

	if want := []string{"bytes=0-", fmt.Sprintf("bytes=%d-", got)}; !slices.Equal(s.asked, want) && got < 300_000 {
		t.Errorf("the source was asked for %q, want %q", s.asked, want)
	}
}

// TestGetFileProbesItsSourceOnce: the version whose bytes are fetched is the one
// that was asked about, since both come of one open file.
func TestGetFileProbesItsSourceOnce(t *testing.T) {
	cleanRemoteState(t)

	s := &interruptedSource{t: t, body: numbered(1000), etag: `"v1"`}

	heads := 0

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			heads++
		}

		s.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)

	if err := SetURL(NAIFSPK, srv.URL+"/"); err != nil {
		t.Fatal(err)
	}

	if _, _, err := GetFile(t.Context(), NAIFSPK, interruptedName); err != nil {
		t.Fatalf("GetFile: %v", err)
	}

	if heads != 1 || len(s.asked) != 1 {
		t.Errorf("a download took %d HEADs and %d GETs, want one of each", heads, len(s.asked))
	}
}

// TestARedirectLoopIsAnAnswer: a file whose redirects go round in a circle does
// not make its host one that gave no answer, or every other file of the host
// would be refused unasked for five minutes.
func TestARedirectLoopIsAnAnswer(t *testing.T) {
	cleanRemoteState(t)

	kernel := numbered(1000)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "loop.bsp") {
			http.Redirect(w, r, r.URL.Path, http.StatusFound)

			return
		}

		w.Header().Set("Content-Length", strconv.Itoa(len(kernel)))
		_, _ = w.Write(kernel)
	}))
	t.Cleanup(srv.Close)

	if err := SetURL(NAIFSPK, srv.URL+"/"); err != nil {
		t.Fatal(err)
	}

	var answer interface{ HTTPStatus() int }

	_, _, err := GetFile(t.Context(), NAIFSPK, "loop.bsp")
	if !errors.As(err, &answer) || answer.HTTPStatus() != http.StatusFound || errors.Is(err, ErrUnreachable) {
		t.Errorf("GetFile of a redirect loop: %v, want one with the status 302", err)
	}

	fsys, key, err := GetFile(t.Context(), NAIFSPK, interruptedName)
	if err != nil {
		t.Fatalf("GetFile of another file of the host: %v", err)
	}

	if got := readCached(t, fsys, key); got != string(kernel) {
		t.Errorf("cached %d bytes that are not the source's 1000", len(got))
	}
}
