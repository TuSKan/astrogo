package remote

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/internal/testutil"
	"github.com/TuSKan/astrogo/remote/file"
)

// What GetFile makes of a source whose answers do not agree with one another, or
// leave out what it needs to know (#1385). Whatever they are, what is cached is
// one version of the file, all of it.

// servedSource is an HTTP server of one file, by a HEAD and a GET a test
// chooses. Its requests come one at a time, and each before GetFile returns, so
// it needs no lock.
type servedSource struct {
	head http.HandlerFunc
	// get answers a request for the bytes from first on.
	get func(w http.ResponseWriter, first int)

	asked []string // the Range of every GET that was after more than the size
}

func (s *servedSource) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodHead {
		s.head(w, r)

		return
	}

	rng := r.Header.Get("Range")
	if rng != "bytes=0-0" {
		s.asked = append(s.asked, rng)
	}

	from, _, _ := strings.Cut(strings.TrimPrefix(rng, "bytes="), "-")
	first, _ := strconv.Atoi(from)

	s.get(w, first)
}

// serveAs points id at s.
func (s *servedSource) serveAs(t *testing.T, id EndpointID) {
	t.Helper()

	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)

	if err := SetURL(id, srv.URL+"/"); err != nil {
		t.Fatal(err)
	}
}

// described is a HEAD's answer: a file of size bytes, or of no size when it is
// negative, with the ETag header etag.
func described(etag string, size int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		if etag != "" {
			w.Header().Set("ETag", etag)
		}

		if size >= 0 {
			w.Header().Set("Content-Length", strconv.Itoa(size))
		}
	}
}

// served is a GET's answer: body from first on, at most most bytes of it, with
// the ETag header etag. total is what it says of the file's size, "*" for
// nothing.
func served(etag string, body []byte, most int, total string) func(w http.ResponseWriter, first int) {
	return func(w http.ResponseWriter, first int) {
		if first >= len(body) {
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)

			return
		}

		if etag != "" {
			w.Header().Set("ETag", etag)
		}

		last := min(first+most, len(body)) - 1
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%s", first, last, total))
		w.WriteHeader(http.StatusPartialContent)

		_, _ = w.Write(body[first : last+1])
	}
}

// assertCached fails t unless GetFile gives want.
func assertCached(t *testing.T, id EndpointID, want []byte, opts ...ReadOption) {
	t.Helper()

	fsys, key, err := GetFile(t.Context(), id, interruptedName, opts...)
	if err != nil {
		t.Fatalf("GetFile: %v", err)
	}

	if got := readCached(t, fsys, key); got != string(want) {
		t.Errorf("cached %d bytes that are not the source's %d", len(got), len(want))
	}

	assertPartialCleared(t, fsys, key)
}

// TestGetFileTakesTheVersionItsSourceServes: the metadata comes before the file,
// and need not be of the same version, nor written the same way.
func TestGetFileTakesTheVersionItsSourceServes(t *testing.T) {
	older, newer := numbered(990), version('2', 1000)

	for _, tc := range []struct {
		name  string
		head  http.HandlerFunc
		etag  string // that of the GET
		again int    // how many GETs the next call makes, for a Mutable file
	}{
		{"of the ETag the metadata gave", described(`"v2"`, 1000), `"v2"`, 0},
		{"of another ETag, which stays so", described(`"v1"`, 1000), `"v2"`, 1},
		{"of a strong ETag, weak in the metadata", described(`W/"v2"`, 1000), `"v2"`, 0},
		{"of a weak ETag, strong in the metadata", described(`"v2"`, 1000), `W/"v2"`, 0},
		{"of no ETag", described(`"v2"`, 1000), "", 0},
		{"of another size", described(`"v2"`, len(older)), `"v2"`, 0},
		{"of another ETag and size", described(`"v1"`, len(older)), `"v2"`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cleanRemoteState(t)

			s := &servedSource{head: tc.head, get: served(tc.etag, newer, len(newer), strconv.Itoa(len(newer)))}
			s.serveAs(t, OpenNGC)

			assertCached(t, OpenNGC, newer)
			assertCached(t, OpenNGC, newer)

			if got := len(s.asked) - 1; got != tc.again {
				t.Errorf("the next call made %d GETs, want %d", got, tc.again)
			}
		})
	}
}

// TestGetFileOverANewVersionAsItIsAskedFor: one that comes between the HEAD and
// the GET is the one that is cached, on record under its own ETag, and the one
// that the policy, the progress and a rejection speak of.
func TestGetFileOverANewVersionAsItIsAskedFor(t *testing.T) {
	newer := version('2', 5000)

	// update serves version v1 to HEADs until its file is asked for.
	update := func() *servedSource {
		s := &servedSource{head: described(`"v1"`, 990)}
		s.get = func(w http.ResponseWriter, first int) {
			s.head = described(`"v2"`, len(newer))
			served(`"v2"`, newer, len(newer), "5000")(w, first)
		}

		return s
	}

	t.Run("cached", func(t *testing.T) {
		cleanRemoteState(t)

		s := update()
		s.serveAs(t, OpenNGC)

		var totals []int64

		assertCached(t, OpenNGC, newer, WithProgress(func(_, total int64) { totals = append(totals, total) }))
		assertCached(t, OpenNGC, newer)

		if len(s.asked) != 1 {
			t.Errorf("the file was asked for %d times, want once", len(s.asked))
		}

		if len(totals) == 0 || slices.Min(totals) != 5000 || slices.Max(totals) != 5000 {
			t.Errorf("progress towards %d bytes, want 5000", totals)
		}
	})

	t.Run("refused by the policy", func(t *testing.T) {
		cleanRemoteState(t)
		update().serveAs(t, NAIFSPK)

		SetPolicy(func(_ Endpoint, size int64) error {
			if size == int64(len(newer)) {
				return errRejectEverything
			}

			return nil
		})

		assertNotCached(t, ErrDownloadDenied, nil)
	})

	t.Run("rejected", func(t *testing.T) {
		cleanRemoteState(t)

		s := update()
		s.serveAs(t, NAIFSPK)

		refuse := WithValidate(func(io.Reader) error { return errRejectEverything })
		assertNotCached(t, errRejectEverything, nil, refuse)
		assertNotCached(t, ErrRejectedSource, nil, refuse)

		if len(s.asked) != 1 {
			t.Errorf("a rejected version was asked for %d times, want once", len(s.asked))
		}

		// Nor is it fetched when the metadata still speaks of the old one.
		s.head = described(`"v1"`, 990)
		assertNotCached(t, ErrRejectedSource, nil, refuse)
	})
}

// TestGetFileCachesNoAnswerThatIsNotTheFile: a success that does not hold it is
// none, least of all an empty file.
func TestGetFileCachesNoAnswerThatIsNotTheFile(t *testing.T) {
	for _, code := range []int{
		http.StatusCreated, http.StatusAccepted, http.StatusNonAuthoritativeInfo, http.StatusNoContent, http.StatusResetContent,
	} {
		for _, all := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d/to the HEAD too=%v", code, all), func(t *testing.T) {
				cleanRemoteState(t)

				s := &servedSource{
					head: described(`"v1"`, -1),
					get:  func(w http.ResponseWriter, _ int) { w.WriteHeader(code) },
				}
				if all {
					s.head = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }
				}

				s.serveAs(t, NAIFSPK)

				err := assertNotCached(t, file.ErrHTTPStatus, ErrDownloadFailed)

				var answer interface{ HTTPStatus() int }
				if !errors.As(err, &answer) || answer.HTTPStatus() != code {
					t.Errorf("GetFile = %v, want one with the status %d", err, code)
				}
			})
		}
	}
}

// TestGetFileFromASourceThatSendsAPieceAtATime: it sent all it promised, so
// nothing was cut off, and the rest is asked for in the same call. Where one
// that does not say how long the file is stops, only its refusal of more tells.
func TestGetFileFromASourceThatSendsAPieceAtATime(t *testing.T) {
	kernel := numbered(250_000)

	for total, want := range map[string][]string{
		"250000": {"bytes=0-", "bytes=100000-", "bytes=200000-"},
		"*":      {"bytes=0-", "bytes=100000-", "bytes=200000-", "bytes=250000-"},
	} {
		t.Run(total, func(t *testing.T) {
			cleanRemoteState(t)

			s := &servedSource{head: described(`"v1"`, -1), get: served(`"v1"`, kernel, 100_000, total)}
			s.serveAs(t, NAIFSPK)

			assertCached(t, NAIFSPK, kernel)

			if !slices.Equal(s.asked, want) {
				t.Errorf("the source was asked for %q, want %q", s.asked, want)
			}
		})
	}

	t.Run("and changes in between", func(t *testing.T) {
		cleanRemoteState(t)

		s := &servedSource{head: described(`"v1"`, len(kernel))}
		s.get = func(w http.ResponseWriter, first int) {
			etag := `"v1"`
			if first > 0 {
				etag = `"v2"`
			}

			served(etag, kernel, 100_000, "250000")(w, first)
		}
		s.serveAs(t, NAIFSPK)

		assertNotCached(t, ErrDownloadFailed, nil)
		assertNothingKept(t)
	})
}

// TestGetFileProvesAPartialAgainstTheAnswer: the rest of a file is of the
// version the partial is of only when the answer that gives it says so, and the
// partial is the whole file only when the source says that it ends there.
func TestGetFileProvesAPartialAgainstTheAnswer(t *testing.T) {
	kernel := numbered(1000)

	for _, tc := range []struct {
		name    string
		partial int // its length
		head    http.HandlerFunc
		get     func(w http.ResponseWriter, first int)
		asked   []string
	}{
		{
			"a rest of no ETag", 400,
			described(`"v1"`, 1000), served("", kernel, 1000, "1000"), []string{"bytes=400-", "bytes=0-"},
		},
		{
			"a rest of a weak ETag", 400,
			described(`"v1"`, 1000), served(`W/"v1"`, kernel, 1000, "1000"), []string{"bytes=400-", "bytes=0-"},
		},
		{
			"a rest of another version", 400,
			described(`"v1"`, 1000), served(`"v2"`, kernel, 1000, "1000"), []string{"bytes=400-", "bytes=0-"},
		},
		{
			"a file of no size, as long as the partial", 1000,
			described(`"v1"`, -1), served(`"v1"`, kernel, 1000, "*"), []string{"bytes=1000-", "bytes=0-", "bytes=1000-"},
		},
		{
			"a file of no size, shorter than the partial", 1200,
			described(`"v1"`, -1), served(`"v1"`, kernel, 1000, "*"), []string{"bytes=1200-", "bytes=0-", "bytes=1000-"},
		},
		{
			"a whole file of no size, shorter than the partial", 1200,
			described(`"v1"`, -1), func(w http.ResponseWriter, _ int) {
				w.Header().Set("ETag", `"v1"`)
				_ = http.NewResponseController(w).Flush() // and says nothing of its length
				_, _ = w.Write(kernel)
			}, []string{"bytes=1200-", "bytes=0-"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cleanRemoteState(t)

			s := &servedSource{head: tc.head, get: tc.get}
			s.serveAs(t, NAIFSPK)
			seedInterrupted(t, version('x', tc.partial))

			assertCached(t, NAIFSPK, kernel)

			if !slices.Equal(s.asked, tc.asked) {
				t.Errorf("the source was asked for %q, want %q", s.asked, tc.asked)
			}
		})
	}
}

// TestGetFileOfAFileThatIsRefusedLeavesNothing: CacheContents would list the
// lone ETag of a download that never began as one that was interrupted.
func TestGetFileOfAFileThatIsRefusedLeavesNothing(t *testing.T) {
	cleanRemoteState(t)

	s := &servedSource{
		head: described(`"v1"`, 1000),
		get:  func(w http.ResponseWriter, _ int) { w.WriteHeader(http.StatusServiceUnavailable) },
	}
	s.serveAs(t, NAIFSPK)

	assertNotCached(t, file.ErrHTTPStatus, ErrDownloadFailed)
	assertNothingKept(t)
}

// assertNothingKept fails t if the cache holds anything, a download that was
// interrupted included.
func assertNothingKept(t *testing.T) {
	t.Helper()

	if kept, err := CacheContents(t.Context()); err != nil || len(kept) != 0 {
		t.Errorf("CacheContents = %+v, %v, want nothing", kept, err)
	}
}

// TestGetFileHealsFromTheSourceAlone: what lies beside a damaged copy, a partial
// a crash left there as complete, was in the same place, and is not what a copy
// that has to be right is made of.
func TestGetFileHealsFromTheSourceAlone(t *testing.T) {
	cleanRemoteState(t)

	kernel := numbered(1000)

	s := &interruptedSource{t: t, body: kernel, etag: `"v1"`}
	s.serve()
	seedInterrupted(t, version('x', 1000))

	fsys, prefix, err := CacheDir(t.Context(), NAIFSPK)
	if err != nil {
		t.Fatal(err)
	}

	if err := WriteFile(t.Context(), fsys, prefix+interruptedName, strings.NewReader("damaged")); err != nil {
		t.Fatal(err)
	}

	reads := 0

	assertCached(t, NAIFSPK, kernel, WithRead(func(fsys FS, key string) error {
		reads++

		if got, err := fs.ReadFile(fsys, key); err != nil || !bytes.Equal(got, kernel) {
			return errRejectEverything
		}

		return nil
	}))

	if want := []string{"bytes=0-"}; reads != 2 || !slices.Equal(s.asked, want) {
		t.Errorf("the copy was read %d times and the source asked for %q, want 2 and %q", reads, s.asked, want)
	}
}

// TestGetFileHealsOnce: when the fresh copy is refused as well, there is nothing
// fresher, also when it is another process that fetched it.
func TestGetFileHealsOnce(t *testing.T) {
	cleanRemoteState(t)

	s := &interruptedSource{t: t, body: numbered(1000), etag: `"v1"`}
	s.serve()

	fsys, prefix, err := CacheDir(t.Context(), NAIFSPK)
	if err != nil {
		t.Fatal(err)
	}

	// The policy is asked where a copy is missing, and fills it in.
	fill := func() error {
		return WriteFile(t.Context(), fsys, prefix+interruptedName, strings.NewReader("damaged"))
	}

	if err := fill(); err != nil {
		t.Fatal(err)
	}

	SetPolicy(func(Endpoint, int64) error { return fill() })

	reads := 0

	_, _, err = GetFile(t.Context(), NAIFSPK, interruptedName, WithRead(func(FS, string) error {
		if reads++; reads > 5 {
			return nil
		}

		return errRejectEverything
	}))
	if !errors.Is(err, errRejectEverything) || reads != 2 {
		t.Errorf("GetFile = %v after %d reads, want the refusal of the second", err, reads)
	}
}

// TestGetFileRunsEveryCheckOnAnUpdate before it replaces the copy that is
// cached: the validator, and then the caller's reader.
func TestGetFileRunsEveryCheckOnAnUpdate(t *testing.T) {
	cleanRemoteState(t)

	s := &servedSource{head: described(`"v1"`, 1000), get: served(`"v1"`, numbered(1000), 1000, "1000")}
	s.serveAs(t, OpenNGC)

	fsys, key, err := GetFile(t.Context(), OpenNGC, interruptedName)
	if err != nil {
		t.Fatal(err)
	}

	s.head, s.get = described(`"v2"`, 900), served(`"v2"`, version('2', 900), 900, "900")

	validated := 0

	_, _, err = GetFile(t.Context(), OpenNGC, interruptedName,
		WithValidate(func(io.Reader) error {
			validated++

			return nil
		}),
		WithRead(func(FS, string) error { return errRejectEverything }))
	if !errors.Is(err, errRejectEverything) || validated != 1 {
		t.Errorf("GetFile of an update its reader refuses = %v, validated %d times", err, validated)
	}

	if got := readCached(t, fsys, key); got != string(numbered(1000)) {
		t.Errorf("the copy cached before is %d bytes of something else", len(got))
	}
}

// TestGetFileOfALocalSourceWrittenToAsItIsCopied: the copy would be of two
// versions, whatever its length. The next call copies the new one.
func TestGetFileOfALocalSourceWrittenToAsItIsCopied(t *testing.T) {
	older, newer := version('1', 300_000), version('2', 300_000)

	for _, resumed := range []bool{false, true} {
		t.Run(fmt.Sprintf("resumed=%v", resumed), func(t *testing.T) {
			cleanRemoteState(t)

			dir := t.TempDir()
			path := filepath.Join(dir, interruptedName)

			// Of a time the write below cannot give it again.
			written := time.Date(2026, 1, 2, 3, 4, 5, 6_000_000, time.UTC)

			if err := os.WriteFile(path, older, 0o600); err != nil {
				t.Fatal(err)
			}

			if err := os.Chtimes(path, written, written); err != nil {
				t.Fatal(err)
			}

			if err := SetURL(NAIFSPK, testutil.FileURL(t, dir)); err != nil {
				t.Fatal(err)
			}

			changes := 1
			change := WithProgress(func(int64, int64) {
				if changes--; changes != 0 {
					return
				}

				if err := os.WriteFile(path, newer, 0o600); err != nil {
					t.Errorf("write the source: %v", err)
				}
			})

			if !resumed {
				assertNotCached(t, errSourceChanged, ErrDownloadFailed, change)
				assertCached(t, NAIFSPK, newer)

				return
			}

			// A partial of the version that is there as the call begins. What fails
			// is that partial, so the same call copies the new version from its
			// start.
			fsys, prefix, err := CacheDir(t.Context(), NAIFSPK)
			if err != nil {
				t.Fatal(err)
			}

			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}

			pKey := file.PartialKey(prefix + interruptedName)
			for key, content := range map[string][]byte{pKey: older[:100_000], pKey + file.SourceETagSuffix: []byte(file.ETag(info))} {
				if err := WriteFile(t.Context(), fsys, key, bytes.NewReader(content)); err != nil {
					t.Fatal(err)
				}
			}

			assertCached(t, NAIFSPK, newer, change)
		})
	}
}

// TestGetFileKeepsAPartialItCannotJudge: one whose ETag cannot be read now may
// be read by the next call, and a download from the start would write over it.
func TestGetFileKeepsAPartialItCannotJudge(t *testing.T) {
	c, fc, _ := newFaultCache(t.Context(), t)

	s := &servedSource{head: described(`"v1"`, 1000), get: served(`"v1"`, numbered(1000), 1000, "1000")}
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
	if err := WriteFile(t.Context(), fc, pKey, bytes.NewReader(numbered(400))); err != nil {
		t.Fatal(err)
	}

	fc.openErr[pKey+file.SourceETagSuffix] = errCacheFault

	if _, _, err := c.GetFile(t.Context(), NAIFSPK, interruptedName); !errors.Is(err, ErrDownloadFailed) || !errors.Is(err, errCacheFault) {
		t.Errorf("GetFile = %v, want ErrDownloadFailed and errCacheFault", err)
	}

	if len(s.asked) != 0 || !isCached(t, fc, pKey) {
		t.Errorf("the source was asked for %q, and the partial is there: %v", s.asked, isCached(t, fc, pKey))
	}
}
