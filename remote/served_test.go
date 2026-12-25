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
	"testing/iotest"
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

// modified makes both of s's answers say that the file was last modified at.
func (s *servedSource) modified(at string) *servedSource {
	head, get := s.head, s.get

	s.head = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Last-Modified", at)
		head(w, r)
	}
	s.get = func(w http.ResponseWriter, first int) {
		w.Header().Set("Last-Modified", at)
		get(w, first)
	}

	return s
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

// served is a GET's answer: body from first on, no more than most bytes of it,
// with the ETag header etag. total is what it says of the file's size, "*" for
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
// and need not be of the same version, nor written the same way. All of it was
// last modified at one time.
func TestGetFileTakesTheVersionItsSourceServes(t *testing.T) {
	older, longer, newer := numbered(990), numbered(1010), version('2', 1000)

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
		{"of an ETag that the metadata does not have", described("", 1000), `"v2"`, 0},
		{"of a weak ETag that the metadata does not have", described("", 1000), `W/"v2"`, 0},
		{"of no ETag, nor has the metadata one", described("", 1000), "", 0},
		{"of another size", described(`"v2"`, len(older)), `"v2"`, 0},
		{"of a smaller size", described(`"v2"`, len(longer)), `"v2"`, 0},
		{"of another ETag and size", described(`"v1"`, len(older)), `"v2"`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cleanRemoteState(t)

			s := (&servedSource{head: tc.head, get: served(tc.etag, newer, len(newer), strconv.Itoa(len(newer)))}).
				modified("Tue, 11 Feb 2020 14:21:05 GMT")
			s.serveAs(t, OpenNGC)

			assertCached(t, OpenNGC, newer)
			assertCached(t, OpenNGC, newer)

			if got := len(s.asked) - 1; got != tc.again {
				t.Errorf("the next call made %d GETs, want %d", got, tc.again)
			}
		})
	}
}

// TestGetFileNoticesAnUpdateWhoseMetadataHasNoETag, by the time that has, though
// the file itself comes with an ETag and is as long as the last one was.
func TestGetFileNoticesAnUpdateWhoseMetadataHasNoETag(t *testing.T) {
	cleanRemoteState(t)

	s := &servedSource{}
	s.serveAs(t, OpenNGC)

	for day := 1; day <= 2; day++ {
		body := version(byte('0'+day), 1000)
		s.head, s.get = described("", 1000), served(fmt.Sprintf(`"v%d"`, day), body, 1000, "1000")
		s.modified(fmt.Sprintf("Mon, %02d Jun 2026 00:00:00 GMT", day))

		assertCached(t, OpenNGC, body)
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
			t.Errorf("progress toward %d bytes, want 5000", totals)
		}
	})

	t.Run("cached, by metadata without an ETag", func(t *testing.T) {
		cleanRemoteState(t)

		dated := func(size int) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Last-Modified", "Tue, 11 Feb 2020 14:21:05 GMT")
				described("", size)(w, r)
			}
		}

		s := &servedSource{head: dated(990)}
		s.get = func(w http.ResponseWriter, first int) {
			s.head = dated(len(newer))

			w.Header().Set("Last-Modified", "Tue, 11 Feb 2020 14:21:05 GMT")
			served(`"v2"`, newer, len(newer), "5000")(w, first)
		}
		s.serveAs(t, OpenNGC)

		assertCached(t, OpenNGC, newer)
		assertCached(t, OpenNGC, newer)

		if len(s.asked) != 1 {
			t.Errorf("the file was asked for %d times, want once", len(s.asked))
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

// TestGetFileKnowsARejectedVersionByItsMetadata, however strong the ETag that
// the file itself came with.
func TestGetFileKnowsARejectedVersionByItsMetadata(t *testing.T) {
	kernel := numbered(1000)

	for _, head := range []string{`"v1"`, ""} {
		for _, etag := range []string{`"v1"`, `W/"v1"`, ""} {
			t.Run(fmt.Sprintf("%s, and %s in the metadata", etag, head), func(t *testing.T) {
				cleanRemoteState(t)

				s := (&servedSource{head: described(head, 1000), get: served(etag, kernel, 1000, "1000")}).
					modified("Tue, 11 Feb 2020 14:21:05 GMT")
				s.serveAs(t, NAIFSPK)

				refuse := WithValidate(func(io.Reader) error { return errRejectEverything })
				assertNotCached(t, errRejectEverything, nil, refuse)
				assertNotCached(t, ErrRejectedSource, nil, refuse)

				if len(s.asked) != 1 {
					t.Errorf("a rejected version was asked for %d times, want once", len(s.asked))
				}
			})
		}
	}
}

// TestGetFileKnowsARejectedVersionByItsAnswer, when the metadata says nothing of
// which one it is.
func TestGetFileKnowsARejectedVersionByItsAnswer(t *testing.T) {
	cleanRemoteState(t)

	s := &servedSource{head: described("", 1000), get: served(`"v1"`, numbered(1000), 1000, "1000")}
	s.serveAs(t, NAIFSPK)

	refuse := WithValidate(func(io.Reader) error { return errRejectEverything })
	assertNotCached(t, errRejectEverything, nil, refuse)
	assertNotCached(t, ErrRejectedSource, nil, refuse)
}

// TestGetFileOfAnEmptyFile is one that is cached, not a download that came to
// nothing.
func TestGetFileOfAnEmptyFile(t *testing.T) {
	for _, size := range []int{0, -1} {
		cleanRemoteState(t)

		s := &servedSource{head: described(`"v1"`, size), get: func(http.ResponseWriter, int) {}}
		s.serveAs(t, NAIFSPK)

		assertCached(t, NAIFSPK, nil)
	}
}

// TestGetFileFailsOverACutOffInItsFirstBytes: where a chunked answer breaks off,
// net/http gives the last bytes and the error in one Read. Without the error the
// rest is asked for in the same call, of a source that by then has another
// version and may say nothing to tell it by.
func TestGetFileFailsOverACutOffInItsFirstBytes(t *testing.T) {
	askOnce(t)

	older, newer := version('1', 100_000), version('2', 100_000)

	for _, cut := range []int{1, 20_000} {
		for etag, then := range map[string]struct {
			body []byte
			asks string // what the next call asks for
		}{
			"":     {newer, "bytes=0-"},
			`"v1"`: {older, fmt.Sprintf("bytes=%d-", cut)},
		} {
			t.Run(fmt.Sprintf("%d/%s", cut, etag), func(t *testing.T) {
				cleanRemoteState(t)

				s := &servedSource{head: described(etag, len(older))}
				s.get = func(w http.ResponseWriter, first int) {
					if len(s.asked) > 1 {
						served(etag, then.body, len(then.body), "100000")(w, first)

						return
					}

					conn, buf, err := http.NewResponseController(w).Hijack()
					if err != nil {
						t.Error(err)

						return
					}

					_, _ = fmt.Fprintf(buf, "HTTP/1.1 200 OK\r\nETag: %s\r\nTransfer-Encoding: chunked\r\n\r\n%x\r\n%s",
						etag, len(older), older[:cut])
					_ = buf.Flush()
					_ = conn.Close()
				}
				s.serveAs(t, NAIFSPK)

				assertNotCached(t, io.ErrUnexpectedEOF, ErrDownloadFailed)

				if want := []string{"bytes=0-"}; !slices.Equal(s.asked, want) {
					t.Errorf("the source was asked for %q, want %q", s.asked, want)
				}

				if etag == "" {
					fsys, prefix, err := CacheDir(t.Context(), NAIFSPK)
					if err != nil {
						t.Fatal(err)
					}

					assertPartialCleared(t, fsys, prefix+interruptedName)
				}

				assertCached(t, NAIFSPK, then.body)

				if want := []string{"bytes=0-", then.asks}; !slices.Equal(s.asked, want) {
					t.Errorf("the source was asked for %q, want %q", s.asked, want)
				}
			})
		}
	}
}

// TestGetFileGoesOnAfterAPartThatEndsEarly: one that says which bytes it holds,
// and has fewer, is a transfer that was cut off, whatever its end looks like.
func TestGetFileGoesOnAfterAPartThatEndsEarly(t *testing.T) {
	askOnce(t)

	cleanRemoteState(t)

	kernel := numbered(1000)

	s := &servedSource{head: described(`"v1"`, len(kernel))}
	s.get = func(w http.ResponseWriter, first int) {
		if len(s.asked) > 1 {
			served(`"v1"`, kernel, len(kernel), "1000")(w, first)

			return
		}

		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Content-Range", "bytes 0-999/1000")
		w.WriteHeader(http.StatusPartialContent)
		_ = http.NewResponseController(w).Flush() // so net/http cannot count it
		_, _ = w.Write(kernel[:400])
	}
	s.serveAs(t, NAIFSPK)

	assertNotCached(t, io.ErrUnexpectedEOF, ErrDownloadFailed)
	assertCached(t, NAIFSPK, kernel)

	if want := []string{"bytes=0-", "bytes=400-"}; !slices.Equal(s.asked, want) {
		t.Errorf("the source was asked for %q, want %q", s.asked, want)
	}
}

// TestBeginLosesNothing: a reader can give nothing before it gives something, and
// its last bytes together with its end.
func TestBeginLosesNothing(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		r     io.Reader
		want  string
		empty bool
	}{
		"bytes and an end":           {strings.NewReader("ab"), "ab", false},
		"bytes with an end":          {iotest.DataErrReader(strings.NewReader("ab")), "ab", false},
		"an end":                     {strings.NewReader(""), "", true},
		"nothing, bytes and an end":  {&slowReader{r: strings.NewReader("ab")}, "ab", false},
		"nothing, and then an end":   {&slowReader{r: strings.NewReader("")}, "", true},
		"nothing, bytes with an end": {&slowReader{r: iotest.DataErrReader(strings.NewReader("ab"))}, "ab", false},
	} {
		body, empty := begin(tc.r)
		if got, err := io.ReadAll(body); string(got) != tc.want || err != nil || empty != tc.empty {
			t.Errorf("%s: %q, %v, empty=%v; want %q, empty=%v", name, got, err, empty, tc.want, tc.empty)
		}
	}
}

// slowReader is r, whose first Read gives nothing yet.
type slowReader struct {
	r     io.Reader
	begun bool
}

func (s *slowReader) Read(p []byte) (int, error) {
	if !s.begun {
		s.begun = true

		return 0, nil
	}

	return s.r.Read(p) //nolint:wrapcheck // a reader's own error is what is read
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

				err := notCached(t, file.ErrHTTPStatus, ErrDownloadFailed)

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

	// One strong ETag is one file, whenever each of them wrote it down.
	t.Run("from machines of other times", func(t *testing.T) {
		cleanRemoteState(t)

		s := &servedSource{head: described(`"v1"`, len(kernel))}
		s.get = func(w http.ResponseWriter, first int) {
			w.Header().Set("Last-Modified", fmt.Sprintf("Mon, 01 Jun 2026 00:00:%02d GMT", first/100_000))
			served(`"v1"`, kernel, 100_000, "250000")(w, first)
		}
		s.serveAs(t, NAIFSPK)

		assertCached(t, NAIFSPK, kernel)
	})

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
// versions, whatever its length. The next call copies the new one, which need not
// be the younger: a copy that keeps the time of a file kept elsewhere is not.
func TestGetFileOfALocalSourceWrittenToAsItIsCopied(t *testing.T) {
	older, newer := version('1', 300_000), version('2', 300_000)
	written := time.Date(2026, 1, 2, 3, 4, 5, 6_000_000, time.UTC)

	for _, tc := range []struct {
		resumed bool
		after   time.Duration // when the new one was written
	}{{false, time.Hour}, {false, -time.Hour}, {true, time.Hour}, {true, -time.Hour}} {
		t.Run(fmt.Sprintf("resumed=%v/%v", tc.resumed, tc.after), func(t *testing.T) {
			cleanRemoteState(t)

			dir := t.TempDir()
			path := filepath.Join(dir, interruptedName)
			write := func(body []byte, at time.Time) error {
				return errors.Join(os.WriteFile(path, body, 0o600), os.Chtimes(path, at, at))
			}

			if err := write(older, written); err != nil {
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

				if err := write(newer, written.Add(tc.after)); err != nil {
					t.Errorf("write the source: %v", err)
				}
			})

			if !tc.resumed {
				assertNotCached(t, errSourceChanged, ErrDownloadFailed, change)
				assertCached(t, NAIFSPK, newer)

				return
			}

			// A partial of the version that is there as the call begins. What fails
			// is that partial, so the same call copies the new version from its
			// start.
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}

			seedPartialOf(t, older[:100_000], file.ResumeTag(info))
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
