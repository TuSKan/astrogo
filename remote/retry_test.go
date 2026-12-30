package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/TuSKan/astrogo/internal/testutil"
	"github.com/TuSKan/astrogo/logging"
	"github.com/TuSKan/astrogo/remote/api"
	"github.com/TuSKan/astrogo/remote/file"
)

// A file whose source fails, and is asked again in the same call (#1388).

// retriedFile is the content every source here serves in the end.
var retriedFile = numbered(1000)

// answer is what a scriptedSource does with one request.
type answer func(w http.ResponseWriter, r *http.Request)

// scriptedSource is an HTTP server of retriedFile that gives the first requests
// the answers of a script, a HEAD as well as a GET, and serves the rest.
type scriptedSource struct {
	mu     sync.Mutex
	script []answer
	asked  []string // each request's method, with its range if it has one
}

func (s *scriptedSource) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()

	s.asked = append(s.asked, strings.TrimSpace(r.Method+" "+r.Header.Get("Range")))

	do := answer(serveRetried)
	if len(s.script) > 0 {
		do, s.script = s.script[0], s.script[1:]
	}

	s.mu.Unlock()
	do(w, r)
}

// requests is what s was asked so far.
func (s *scriptedSource) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return slices.Clone(s.asked)
}

// serveRetried is retriedFile, or the range of it that r asks for.
func serveRetried(w http.ResponseWriter, r *http.Request) { cutAt(len(retriedFile))(w, r) }

// cutAt is retriedFile, or the range of it that a request asks for, by a server
// whose connection drops before byte n of the file.
func cutAt(n int) answer {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"v1"`)

		first, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(r.Header.Get("Range"), "bytes="), "-"))
		if err != nil {
			w.Header().Set("Content-Length", strconv.Itoa(len(retriedFile)))

			return // the HEAD
		}

		w.Header().Set("Content-Length", strconv.Itoa(len(retriedFile)-first))
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", first, len(retriedFile)-1, len(retriedFile)))
		w.WriteHeader(http.StatusPartialContent)

		_, _ = w.Write(retriedFile[first:n])
	}
}

// status is an answer of code, with headers given as name, value, name, value.
func status(code int, headers ...string) answer {
	return func(w http.ResponseWriter, _ *http.Request) {
		for h := range slices.Chunk(headers, 2) {
			w.Header().Set(h[0], h[1])
		}

		w.WriteHeader(code)
	}
}

// hangUp is a connection closed with no answer.
func hangUp(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }

// stall is a source that says nothing for as long as it is waited for.
func stall(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }

// stallAt is cutAt, by a server that says nothing more instead.
func stallAt(n int) answer {
	return func(w http.ResponseWriter, r *http.Request) {
		cutAt(n)(w, r)

		_ = http.NewResponseController(w).Flush()

		stall(w, r)
	}
}

// closing is do on a connection that ends with it. On one that it had used,
// net/http asks again itself when it gets no answer.
func closing(do answer) answer {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Connection", "close")
		do(w, r)
	}
}

// enough is time for what a script has before its source stalls, on a busy machine
// too.
const enough = 3 * time.Second

// patience has c wait d for NAIFSPK, in all.
func patience(t *testing.T, c *Client, d time.Duration) {
	t.Helper()

	ep, _ := c.Lookup(NAIFSPK)
	ep.DownloadTimeout = d
	c.SetEndpoint(ep)
}

// assertNotSilent fails t if c takes the host of NAIFSPK for one that gives no
// answer.
func assertNotSilent(t *testing.T, c *Client) {
	t.Helper()

	ep, _ := c.Lookup(NAIFSPK)
	if err := c.answering(hostOf(ep.URL)); err != nil {
		t.Errorf("a host that answered is remembered as silent: %v", err)
	}
}

// scripted returns a client of its own, whose endpoint NAIFSPK is a source that
// answers as script says and then serves the file.
func scripted(t *testing.T, script ...answer) (*Client, *scriptedSource) {
	t.Helper()

	s := &scriptedSource{script: script}

	srv := httptest.NewUnstartedServer(s)
	srv.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, slog.LevelError)
	srv.Start()
	t.Cleanup(srv.Close)

	c := NewClient()
	c.SetDataDir(testutil.FileURL(t, t.TempDir()))

	if err := c.SetURL(NAIFSPK, srv.URL+"/"); err != nil {
		t.Fatal(err)
	}

	// A process has one lock to a cache key, whichever client's cache it is of, and
	// tests that run beside each other would wait for it in turn.
	ep, _ := c.Lookup(NAIFSPK)
	ep.Subsystem = fmt.Sprintf("scripted%d", scriptedClients.Add(1))
	c.SetEndpoint(ep)

	return c, s
}

// scriptedClients counts the clients that scripted has made.
var scriptedClients atomic.Int64

// assertRetried fails t unless c gives the file.
func assertRetried(t *testing.T, c *Client, opts ...ReadOption) {
	t.Helper()

	fsys, key, err := c.GetFile(t.Context(), NAIFSPK, interruptedName, opts...)
	if err != nil {
		t.Fatalf("GetFile: %v", err)
	}

	if got := readCached(t, fsys, key); got != string(retriedFile) {
		t.Errorf("cached %d bytes that are not the source's %d", len(got), len(retriedFile))
	}
}

// assertAsked fails t unless s was asked for want, one request after another.
func assertAsked(t *testing.T, s *scriptedSource, want ...string) {
	t.Helper()

	if got := s.requests(); !slices.Equal(got, want) {
		t.Errorf("the source was asked for %q, want %q", got, want)
	}
}

// TestGetFileAsksAFailingSourceAgain: a source is asked again after the answers
// that an API is, which say that it is busy or out of order, and not after one
// that says no. Its last error is the call's.
func TestGetFileAsksAFailingSourceAgain(t *testing.T) {
	t.Parallel()

	later := status(http.StatusServiceUnavailable, "Retry-After", "0")
	four := []answer{later, later, later, later}

	for name, tc := range map[string]struct {
		script []answer
		opts   []APIOption
		asked  int   // before it was given up, or 0 when the file comes
		is     error // beside ErrDownloadFailed
		tried  bool  // is ErrRetriable
	}{
		"busy, then not":               {script: []answer{status(http.StatusServiceUnavailable)}},
		"busy three times":             {script: four[:3]},
		"busy four times":              {script: four, asked: 4, is: file.ErrHTTPStatus, tried: true},
		"too many requests":            {script: []answer{status(http.StatusTooManyRequests, "Retry-After", "0")}},
		"a server error":               {script: []answer{status(http.StatusInternalServerError)}},
		"no answer after another":      {script: []answer{closing(status(http.StatusServiceUnavailable)), hangUp}},
		"no answer after the HEAD's":   {script: []answer{closing(serveRetried), hangUp}},
		"no answer after a HEAD's 403": {script: []answer{closing(status(http.StatusForbidden)), hangUp}},
		"not there":                    {script: []answer{status(http.StatusNotFound)}, asked: 1, is: fs.ErrNotExist},
		// The second time as a GET of one byte, since some servers refuse a HEAD alone.
		"refused": {
			script: []answer{status(http.StatusForbidden), status(http.StatusForbidden)},
			asked:  2, is: fs.ErrPermission,
		},
		"not implemented": {script: []answer{status(http.StatusNotImplemented)}, asked: 1, is: file.ErrHTTPStatus},
		"busy for too long": {
			script: []answer{status(http.StatusServiceUnavailable, "Retry-After", "86400")},
			asked:  1, is: file.ErrHTTPStatus, tried: true,
		},
		"without retries": {
			script: four, opts: []APIOption{WithRetries(0)}, asked: 1, is: file.ErrHTTPStatus, tried: true,
		},
		"under a policy that says no": {
			script: four, opts: []APIOption{WithRetryPolicy(func(Attempt) bool { return false })},
			asked: 1, is: file.ErrHTTPStatus,
		},
		"under a policy that says yes": {
			script: []answer{status(http.StatusNotFound)},
			opts:   []APIOption{WithRetryPolicy(func(a Attempt) bool { return a.StatusCode == http.StatusNotFound })},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, s := scripted(t, tc.script...)
			c.SetAPIOptions(tc.opts...)

			if tc.asked == 0 {
				assertRetried(t, c)
				assertNotSilent(t, c)

				return
			}

			_, _, err := c.GetFile(t.Context(), NAIFSPK, interruptedName)
			if !errors.Is(err, ErrDownloadFailed) || !errors.Is(err, tc.is) || errors.Is(err, ErrRetriable) != tc.tried {
				t.Errorf("GetFile: %v; want %v, and ErrRetriable to be %t", err, tc.is, tc.tried)
			}

			if got := s.requests(); len(got) != tc.asked {
				t.Errorf("the source was asked %d times, want %d: %q", len(got), tc.asked, got)
			}
		})
	}
}

// TestGetFileGoesOnWithinOneCall: a download that is cut off, twice, is one
// download to the caller. Each attempt asks only for what is missing, the
// download policy is asked about each size once, and the log says once that it
// began.
//
// It is not parallel, since it replaces the process-wide logger.
func TestGetFileGoesOnWithinOneCall(t *testing.T) {
	said := listen(t, nil)

	c, s := scripted(t, serveRetried, cutAt(400), serveRetried, cutAt(700))

	var sizes []int64

	c.SetPolicy(func(_ Endpoint, size int64) error {
		sizes = append(sizes, size)

		return nil
	})

	var last int64

	assertRetried(t, c, WithProgress(func(downloaded, _ int64) {
		if downloaded < last {
			t.Errorf("progress went back from %d to %d", last, downloaded)
		}

		last = downloaded
	}))

	assertAsked(t, s, "HEAD", "GET bytes=0-", "HEAD", "GET bytes=400-", "HEAD", "GET bytes=700-")

	ep, _ := c.Lookup(NAIFSPK)
	if want := []int64{ep.ApproxSize, int64(len(retriedFile))}; !slices.Equal(sizes, want) {
		t.Errorf("the policy was asked about %d, want %d", sizes, want)
	}

	if last != int64(len(retriedFile)) {
		t.Errorf("progress ended at %d, want %d", last, len(retriedFile))
	}

	want := []string{
		"WARN downloading: 1000 bytes", "WARN asking the source again: attempt 2", "WARN asking the source again: attempt 3",
	}
	if got := said(); !slices.Equal(got, want) {
		t.Errorf("the log says %q, want %q", got, want)
	}
}

// TestThePolicyIsAskedOnceAboutOneSize: a source that reports the size the
// endpoint registers is allowed already.
func TestThePolicyIsAskedOnceAboutOneSize(t *testing.T) {
	t.Parallel()

	c, _ := scripted(t)

	ep, _ := c.Lookup(NAIFSPK)
	ep.ApproxSize = int64(len(retriedFile))
	c.SetEndpoint(ep)

	asked := 0

	c.SetPolicy(func(Endpoint, int64) error {
		asked++

		return nil
	})

	assertRetried(t, c)

	if asked != 1 {
		t.Errorf("the policy was asked %d times about one size, want once", asked)
	}
}

// TestThePolicyIsAskedAboutALargerFile: a source that has a larger file by the
// next attempt is held to the policy again.
func TestThePolicyIsAskedAboutALargerFile(t *testing.T) {
	t.Parallel()

	const most = 100_000

	c, s := scripted(t, serveRetried, cutAt(400), status(http.StatusOK, "ETag", `"v2"`, "Content-Length", "900000"))

	c.SetPolicy(func(_ Endpoint, size int64) error {
		if size > most && size != SizeVaries {
			return errRejectEverything
		}

		return nil
	})

	ep, _ := c.Lookup(NAIFSPK)
	ep.ApproxSize = most
	c.SetEndpoint(ep)

	if _, _, err := c.GetFile(t.Context(), NAIFSPK, interruptedName); !errors.Is(err, ErrDownloadDenied) {
		t.Errorf("GetFile: %v, want ErrDownloadDenied", err)
	}

	assertAsked(t, s, "HEAD", "GET bytes=0-", "HEAD")
}

// TestARetryPolicySeesHowAnAttemptEnded: a policy is told which attempt it was,
// and the status that ended it, or that it was cut off and none did.
func TestARetryPolicySeesHowAnAttemptEnded(t *testing.T) {
	t.Parallel()

	var seen []Attempt

	c, _ := scripted(t, status(http.StatusServiceUnavailable, "Retry-After", "0"), serveRetried, cutAt(400))
	c.SetAPIOptions(WithRetryPolicy(func(a Attempt) bool {
		seen = append(seen, a)

		return DefaultRetryPolicy(a)
	}))

	assertRetried(t, c)

	if len(seen) != 2 {
		t.Fatalf("the policy saw %+v, want two attempts", seen)
	}

	if want := (Attempt{Number: 1, StatusCode: http.StatusServiceUnavailable}); seen[0] != want {
		t.Errorf("the policy saw %+v first, want %+v", seen[0], want)
	}

	if seen[1].Number != 2 || seen[1].StatusCode != 0 || !errors.Is(seen[1].Err, io.ErrUnexpectedEOF) {
		t.Errorf("the policy saw %+v next, want attempt 2 with io.ErrUnexpectedEOF and no status", seen[1])
	}
}

// TestGetFileHealsOverACutOff: a copy fetched in place of a damaged one starts
// over, whatever partial is there, until it has one of its own to go on from. An
// answer that is cut off before its first byte leaves none.
func TestGetFileHealsOverACutOff(t *testing.T) {
	t.Parallel()

	c, s := scripted(t, serveRetried, status(http.StatusServiceUnavailable), serveRetried, cutAt(0), serveRetried, cutAt(400))

	fsys, prefix, err := c.CacheDir(t.Context(), NAIFSPK)
	if err != nil {
		t.Fatal(err)
	}

	ep, _ := c.Lookup(NAIFSPK)
	key := prefix + interruptedName
	partial := file.PartialKey(key)

	for key, content := range map[string]string{
		key:                             damagedOld,
		partial:                         string(retriedFile[:100]),
		partial + file.SourceETagSuffix: partialTag(ep, interruptedName, sourcesOf(ep, interruptedName)[0], `"v1"`),
	} {
		if err := WriteFile(t.Context(), fsys, key, strings.NewReader(content)); err != nil {
			t.Fatal(err)
		}
	}

	assertRetried(t, c, WithRead(func(fsys FS, key string) error {
		if got, err := fs.ReadFile(fsys, key); err != nil || len(got) != len(retriedFile) {
			return errRejectEverything
		}

		return nil
	}))

	assertAsked(t, s, "HEAD", "GET bytes=0-", "HEAD", "GET bytes=0-", "HEAD", "GET bytes=0-", "HEAD", "GET bytes=400-")
}

// TestGetFileAsksAgainOnlyForItsSource: what is wrong here is not the source's,
// though the errors are ones a source could give, so it is asked once.
func TestGetFileAsksAgainOnlyForItsSource(t *testing.T) {
	t.Parallel()

	t.Run("a check that finds the copy short", func(t *testing.T) {
		t.Parallel()

		c, s := scripted(t)

		_, _, err := c.GetFile(t.Context(), NAIFSPK, interruptedName,
			WithValidate(func(io.Reader) error { return io.ErrUnexpectedEOF }))
		if !errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, ErrRetriable) {
			t.Errorf("GetFile: %v, want the check's own error", err)
		}

		assertAsked(t, s, "HEAD", "GET bytes=0-")
	})

	// What a check, or the policy, gets when it asks a host of its own.
	other := &url.Error{Op: "Head", URL: "http://sums.invalid/", Err: io.EOF}

	for name, tc := range map[string]struct {
		policy func(Endpoint, int64) error
		opts   []ReadOption
		asked  []string
	}{
		"a check whose own host is silent": {
			opts:  []ReadOption{WithValidate(func(io.Reader) error { return other })},
			asked: []string{"HEAD", "GET bytes=0-"},
		},
		"a policy whose own host is silent": {
			policy: func(_ Endpoint, size int64) error {
				if size == int64(len(retriedFile)) {
					return other
				}

				return nil
			},
			asked: []string{"HEAD"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, s := scripted(t)
			c.SetPolicy(tc.policy)

			_, _, err := c.GetFile(t.Context(), NAIFSPK, interruptedName, tc.opts...)
			if !errors.Is(err, other) || errors.Is(err, ErrRetriable) || errors.Is(err, ErrUnreachable) {
				t.Errorf("GetFile: %v, want the other host's error alone", err)
			}

			assertNotSilent(t, c)
			assertAsked(t, s, tc.asked...)
		})
	}

	later := status(http.StatusServiceUnavailable, "Retry-After", "0")

	// The same of a file that a check or the policy asks this package for. Its error
	// has been through a retry of its own, and is still not this source's.
	for source, tc := range map[string]struct {
		script []answer
		is     error
	}{
		"fails":     {[]answer{later, later, later, later}, ErrRetriable},
		"is silent": {[]answer{hangUp}, ErrUnreachable},
	} {
		for asker, asks := range map[string]struct {
			use    func(c *Client, fetch func() error) []ReadOption
			update bool // an earlier version is cached
			asked  []string
		}{
			"a check": {
				use: func(_ *Client, fetch func() error) []ReadOption {
					return []ReadOption{WithValidate(func(io.Reader) error { return fetch() })}
				},
				asked: []string{"HEAD", "GET bytes=0-"},
			},
			"the reader of an update": {
				use: func(_ *Client, fetch func() error) []ReadOption {
					return []ReadOption{WithRead(func(FS, string) error { return fetch() })}
				},
				update: true,
				asked:  []string{"HEAD", "HEAD", "HEAD", "GET bytes=0-"},
			},
			"the policy": {
				use: func(c *Client, fetch func() error) []ReadOption {
					c.SetPolicy(func(_ Endpoint, size int64) error {
						if size == int64(len(retriedFile)) {
							return fetch()
						}

						return nil
					})

					return nil
				},
				asked: []string{"HEAD"},
			},
		} {
			t.Run(asker+" whose own source "+source, func(t *testing.T) {
				t.Parallel()

				other, sums := scripted(t, tc.script...)

				c, s := scripted(t)
				if asks.update {
					c, s = mutableCopy(t)
				}

				_, _, err := c.GetFile(t.Context(), NAIFSPK, interruptedName, asks.use(c, func() error {
					_, _, err := other.GetFile(t.Context(), NAIFSPK, "sums.txt")

					return err
				})...)
				if !errors.Is(err, tc.is) || errors.Is(err, ErrRejectedSource) {
					t.Errorf("GetFile: %v, want the other file's own error, %v", err, tc.is)
				}

				assertNotSilent(t, c)
				assertAsked(t, s, asks.asked...)

				if n := len(sums.requests()); n != len(tc.script) {
					t.Errorf("the other source was asked %d times, want %d: %s ran more than once", n, len(tc.script), asker)
				}
			})
		}
	}

	for name, faults := range map[string]func(fc *faultCache) map[string]error{
		"a cache that is full":       func(fc *faultCache) map[string]error { return fc.createErr },
		"a cache that loses the end": func(fc *faultCache) map[string]error { return fc.openErr },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, fc, s := faultScripted(t)

			_, prefix, err := c.CacheDir(t.Context(), NAIFSPK)
			if err != nil {
				t.Fatal(err)
			}

			faults(fc)[file.PartialKey(prefix+interruptedName)] = fmt.Errorf("%w: %w", errCacheFault, io.ErrUnexpectedEOF)

			if _, _, err := c.GetFile(t.Context(), NAIFSPK, interruptedName); !errors.Is(err, errCacheFault) || errors.Is(err, ErrRetriable) {
				t.Errorf("GetFile: %v, want the cache's own error", err)
			}

			assertAsked(t, s, "HEAD", "GET bytes=0-")
		})
	}

	t.Run("an endpoint disabled meanwhile", func(t *testing.T) {
		t.Parallel()

		var c *Client

		c, s := scripted(t, func(w http.ResponseWriter, _ *http.Request) {
			c.Disable(NAIFSPK)
			w.WriteHeader(http.StatusServiceUnavailable)
		})

		_, _, err := c.GetFile(t.Context(), NAIFSPK, interruptedName)
		if !errors.Is(err, file.ErrHTTPStatus) || !errors.Is(err, ErrRetriable) {
			t.Errorf("GetFile: %v, want the source's 503 and ErrRetriable", err)
		}

		assertAsked(t, s, "HEAD")
	})
}

// TestAFinalAnswerIsNotRetriable, whatever the host said before it: asking later
// changes nothing.
func TestAFinalAnswerIsNotRetriable(t *testing.T) {
	t.Parallel()

	busy := status(http.StatusServiceUnavailable, "Retry-After", "0")

	for name, tc := range map[string]struct {
		script []answer
		opts   []ReadOption
		is     error
	}{
		"not there": {script: []answer{busy, status(http.StatusNotFound)}, is: fs.ErrNotExist},
		"forbidden": {script: []answer{busy, status(http.StatusForbidden), status(http.StatusForbidden)}, is: fs.ErrPermission},
		"a file that the caller refuses": {
			script: []answer{busy}, is: errRejectEverything,
			opts: []ReadOption{WithValidate(func(io.Reader) error { return errRejectEverything })},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, _ := scripted(t, tc.script...)

			if _, _, err := c.GetFile(t.Context(), NAIFSPK, interruptedName, tc.opts...); !errors.Is(err, tc.is) || errors.Is(err, ErrRetriable) {
				t.Errorf("GetFile: %v, want %v and not ErrRetriable", err, tc.is)
			}
		})
	}
}

// TestAFinalAnswerIsNotTheCallersEnd, though the caller ended the call as it came:
// that is not why it failed.
func TestAFinalAnswerIsNotTheCallersEnd(t *testing.T) {
	t.Parallel()

	for _, from := range [][]source{{firstSource}, {firstSource, secondSource}} {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		c, left := NewClient(), len(from)

		err := c.ask(ctx, ctx, NAIFSPK, from, c.hearing(ctx), func(context.Context, question) error {
			if left--; left == 0 {
				cancel()
			}

			return &sourceError{error: fs.ErrPermission, final: true}
		})
		if !errors.Is(err, fs.ErrPermission) || errors.Is(err, context.Canceled) {
			t.Errorf("ask of %d hosts = %v, want fs.ErrPermission and not context.Canceled", len(from), err)
		}
	}
}

// TestACallEndedForAReasonOfTheCallersOwn is a canceled one all the same, though all
// that a source has to say of it is that reason.
func TestACallEndedForAReasonOfTheCallersOwn(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)

	c := NewClient()

	err := c.ask(ctx, ctx, NAIFSPK, []source{firstSource}, c.hearing(ctx), func(context.Context, question) error {
		cancel(errRejectEverything)

		return &sourceError{error: context.Cause(ctx)}
	})
	if !errors.Is(err, context.Canceled) || !errors.Is(err, errRejectEverything) {
		t.Errorf("ask = %v, want context.Canceled and the caller's reason", err)
	}
}

// countedSource counts how often it is asked for a file.
type countedSource struct {
	fs.FS

	opened *atomic.Int32
}

func (s countedSource) WithContext(context.Context) fs.FS { return s }

func (s countedSource) Open(name string) (fs.File, error) {
	s.opened.Add(1)

	return s.FS.Open(name) //nolint:wrapcheck // a test double passing the inner filesystem's answer through
}

// TestGetFileAsksASourceThatIsNoHostOnce: a filesystem's own error, a file that is
// not there or cannot be read, is not one that the next attempt would not meet.
func TestGetFileAsksASourceThatIsNoHostOnce(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		file string
		is   error
	}{
		"a file that is not there":     {"another.bsp", fs.ErrNotExist},
		"a file that loses its length": {"kernel.bsp", errStatFault},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var opened atomic.Int32

			c := clientOf(t, countedSource{faultSource{FS: sourceWithKernel(t), failAt: 1}, &opened})

			_, _, err := c.GetFile(t.Context(), NAIFSPK, tc.file)
			if !errors.Is(err, tc.is) || errors.Is(err, ErrRetriable) || errors.Is(err, ErrUnreachable) {
				t.Errorf("GetFile: %v, want %v alone", err, tc.is)
			}

			if n := opened.Load(); n != 1 {
				t.Errorf("the source was asked %d times, want once", n)
			}
		})
	}
}

// TestGetFileAsksASilentSourceOnce: a source that gives no answer is not asked
// again, by this call or by the next, and the error says so from the first call
// on. One that has answered in the call is only failing.
func TestGetFileAsksASilentSourceOnce(t *testing.T) {
	t.Parallel()

	for name, silence := range silences {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, s := scripted(t, silence)
			patience(t, c, enough)

			for _, call := range []string{"first", "second"} {
				_, _, err := c.GetFile(t.Context(), NAIFSPK, interruptedName)
				if !errors.Is(err, ErrUnreachable) || !errors.Is(err, ErrDownloadFailed) || errors.Is(err, ErrRetriable) {
					t.Errorf("the %s GetFile: %v, want ErrUnreachable and not ErrRetriable", call, err)
				}

				assertAsked(t, s, "HEAD")
			}
		})
	}
}

// TestTheCallersEndIsNotTheHostsSilence: a request that the caller ended says nothing
// of the host, which is asked again by the next call.
func TestTheCallersEndIsNotTheHostsSilence(t *testing.T) {
	t.Parallel()

	getFile := func(ctx context.Context, c *Client) error {
		_, _, err := c.GetFile(ctx, NAIFSPK, interruptedName)

		return err
	}

	for name, tc := range map[string]struct {
		client func(t *testing.T, script ...answer) (*Client, *scriptedSource)
		ask    func(ctx context.Context, c *Client) error
	}{
		"GetFile":                             {scripted, getFile},
		"GetFile with a copy to fall back on": {mutableCopy, getFile},
		"Exists": {scripted, func(ctx context.Context, c *Client) error {
			_, err := c.Exists(ctx, NAIFSPK, interruptedName)

			return err
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			c, s := tc.client(t, func(w http.ResponseWriter, r *http.Request) { cancel(); stall(w, r) })

			err := tc.ask(ctx, c)
			if !errors.Is(err, context.Canceled) || errors.Is(err, ErrUnreachable) || errors.Is(err, ErrRetriable) {
				t.Errorf("%v, want context.Canceled alone", err)
			}

			assertNotSilent(t, c)
			assertAsked(t, s, "HEAD")
		})
	}
}

// TestCallsInAQueueHearOfASilentSource: of several calls for one file, the first has
// the lock while it waits for a source that says nothing, and the others do not wait
// for it again in turn.
func TestCallsInAQueueHearOfASilentSource(t *testing.T) {
	t.Parallel()

	c, s := scripted(t, stall, stall, stall)
	patience(t, c, enough)

	var calls sync.WaitGroup

	for range 3 {
		calls.Go(func() {
			_, _, err := c.GetFile(t.Context(), NAIFSPK, interruptedName)
			if !errors.Is(err, ErrUnreachable) || !errors.Is(err, ErrDownloadFailed) {
				t.Errorf("GetFile: %v, want ErrUnreachable and ErrDownloadFailed", err)
			}
		})
	}

	calls.Wait()
	assertAsked(t, s, "HEAD")
}

// silences are the ways to give no answer: a host that refuses the connection or
// drops it, and one behind a firewall that lets nothing through.
var silences = map[string]answer{"a host that hangs up": hangUp, "a host that says nothing": stall}

// TestTheSourceOfAnOutdatedCopyIsAskedAgain: a source that has answered whether a
// Mutable copy is current is only failing when it gives no answer after that. And
// of a caller without the copy to fall back on, that question is one that a failing
// source is asked again.
func TestTheSourceOfAnOutdatedCopyIsAskedAgain(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		script []answer
		opts   []ReadOption
		asked  []string // before the question under the lock, and the download
	}{
		"no answer to the download's HEAD": {
			script: []answer{serveRetried, closing(serveRetried), hangUp},
			asked:  []string{"HEAD", "HEAD"},
		},
		"busy, with no copy to fall back on": {
			script: []answer{status(http.StatusServiceUnavailable, "Retry-After", "0")},
			opts:   []ReadOption{WithoutCacheFallback()},
			asked:  []string{"HEAD", "HEAD"},
		},
		"no answer after a HEAD's 405, with no copy to fall back on": {
			script: []answer{closing(status(http.StatusMethodNotAllowed)), hangUp},
			opts:   []ReadOption{WithoutCacheFallback()},
			asked:  []string{"HEAD", "GET bytes=0-0", "HEAD"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, s := mutableCopy(t, tc.script...)

			assertRetried(t, c, tc.opts...)
			assertNotSilent(t, c)
			assertAsked(t, s, append(tc.asked, "HEAD", "HEAD", "GET bytes=0-")...)
		})
	}
}

// TestACopyToFallBackOnIsWorthOneQuestion: the source fails when it is asked whether
// a Mutable copy is current, and the caller gets the copy at once.
func TestACopyToFallBackOnIsWorthOneQuestion(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		script   []answer
		recorded string // the version of the copy, as file.ETag gives it
		asked    []string
	}{
		"busy": {script: []answer{status(http.StatusServiceUnavailable)}, asked: []string{"HEAD"}},
		"no answer after a HEAD's 405": {
			script: []answer{closing(status(http.StatusMethodNotAllowed)), hangUp}, asked: []string{"HEAD", "GET bytes=0-0"},
		},
		// Its size is asked for with a GET of one byte.
		"no size": {script: []answer{status(http.StatusOK), stall}, asked: []string{"HEAD", "GET bytes=0-0"}},
		"no size, which its version is made of": {
			script: []answer{status(http.StatusOK, "Last-Modified", scriptedTime), stall}, recorded: scriptedVersion(len(earlierVersion)),
			asked: []string{"HEAD", "GET bytes=0-0"},
		},
		"no size, of the version that is here": {
			script: []answer{status(http.StatusOK, "ETag", `"v1"`), stall}, recorded: "v1",
			asked: []string{"HEAD", "GET bytes=0-0"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, s := mutableCopy(t, tc.script...)
			patience(t, c, enough)

			cacheFS, prefix, err := c.CacheDir(t.Context(), NAIFSPK)
			if err != nil {
				t.Fatal(err)
			}

			if err := file.WriteETag(t.Context(), cacheFS, prefix+interruptedName, tc.recorded); err != nil {
				t.Fatal(err)
			}

			fsys, key, err := c.GetFile(t.Context(), NAIFSPK, interruptedName)
			if err != nil {
				t.Fatalf("GetFile: %v", err)
			}

			if got := readCached(t, fsys, key); got != earlierVersion {
				t.Errorf("GetFile gave %d bytes, want the copy that was here", len(got))
			}

			assertNotSilent(t, c)
			assertAsked(t, s, tc.asked...)
		})
	}
}

const scriptedTime = "Mon, 02 Jan 2023 03:04:05 GMT"

// scriptedVersion is what is on record of a file of size bytes whose source gives
// scriptedTime and no ETag.
func scriptedVersion(size int) string {
	at, err := http.ParseTime(scriptedTime)
	if err != nil {
		panic(err)
	}

	return fmt.Sprintf("W/%d-%d", size, at.UnixNano())
}

// The version on record settles whether a copy is current, also when the source
// uses up the time there is without giving a size.
func TestACopysVersionIsEnoughWithoutItsSize(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		recorded string
		head     answer
		want     string
		asked    []string
	}{
		"the same ETag": {"v1", status(http.StatusOK, "ETag", `"v1"`), earlierVersion, []string{"HEAD", "GET bytes=0-0"}},
		"another ETag": {
			"v0", status(http.StatusOK, "ETag", `"v1"`), string(retriedFile),
			[]string{"HEAD", "GET bytes=0-0", "HEAD", "HEAD", "GET bytes=0-"},
		},
		"the same time, of a source that never gives a size": {
			scriptedVersion(0), status(http.StatusOK, "Last-Modified", scriptedTime), earlierVersion, []string{"HEAD", "GET bytes=0-0"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, s := mutableCopy(t, tc.head, stall)
			patience(t, c, enough)

			cacheFS, prefix, err := c.CacheDir(t.Context(), NAIFSPK)
			if err != nil {
				t.Fatal(err)
			}

			if err := file.WriteETag(t.Context(), cacheFS, prefix+interruptedName, tc.recorded); err != nil {
				t.Fatal(err)
			}

			fsys, key, err := c.GetFile(t.Context(), NAIFSPK, interruptedName, WithoutCacheFallback())
			if err != nil {
				t.Fatalf("GetFile: %v", err)
			}

			if got := readCached(t, fsys, key); got != tc.want {
				t.Errorf("GetFile gave %d bytes, want %d", len(got), len(tc.want))
			}

			assertAsked(t, s, tc.asked...)
		})
	}
}

// A caller that waited for the lock while another stored the file has a copy to
// fall back on, as one that comes a moment later has.
func TestACopyStoredDuringTheWaitIsServed(t *testing.T) {
	t.Parallel()

	busy := status(http.StatusServiceUnavailable)

	for name, tc := range map[string]struct {
		then   answer // to whether the copy is current
		opts   []ReadOption
		leaves bool // the caller, while it is asked
		asked  []string
	}{
		"no answer":                  {hangUp, nil, false, []string{"HEAD", "GET bytes=0-", "HEAD"}},
		"busy":                       {busy, nil, false, []string{"HEAD", "GET bytes=0-", "HEAD"}},
		"busy, WithoutCacheFallback": {busy, []ReadOption{WithoutCacheFallback()}, false, []string{"HEAD", "GET bytes=0-", "HEAD", "HEAD", "GET bytes=0-"}},
		"a caller that leaves":       {stall, nil, true, []string{"HEAD", "GET bytes=0-", "HEAD"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			var (
				c    *Client
				fsys FS
				key  string
				err  error
			)

			waited := make(chan struct{})

			c, s := scripted(t, closing(serveRetried), func(w http.ResponseWriter, r *http.Request) {
				go func() {
					defer close(waited)

					fsys, key, err = c.GetFile(ctx, NAIFSPK, interruptedName, tc.opts...)
				}()

				time.Sleep(300 * time.Millisecond) // until it waits for the lock
				closing(serveRetried)(w, r)
			}, func(w http.ResponseWriter, r *http.Request) {
				if tc.leaves {
					cancel()
				}

				tc.then(w, r)
			})

			ep, _ := c.Lookup(NAIFSPK)
			ep.Mutable = true
			c.SetEndpoint(ep)

			assertRetried(t, c)
			<-waited

			switch {
			case tc.leaves:
				if !errors.Is(err, context.Canceled) {
					t.Errorf("GetFile: %v, want context.Canceled", err)
				}
			case err != nil:
				t.Errorf("GetFile: %v, want the copy stored meanwhile", err)
			case readCached(t, fsys, key) != string(retriedFile):
				t.Error("GetFile gave another file")
			}

			assertAsked(t, s, tc.asked...)
		})
	}
}

// Nor is a copy fallen back on once its source has called it outdated.
func TestAnOutdatedCopyIsNotFallenBackOn(t *testing.T) {
	t.Parallel()

	c, s := mutableCopy(t, serveRetried, status(http.StatusServiceUnavailable))

	assertRetried(t, c)
	assertAsked(t, s, "HEAD", "HEAD", "HEAD", "GET bytes=0-")
}

// TestAFailedDownloadIsTheLastQuestion: a source that said that the Mutable copy here
// is outdated, and then failed for good, is not asked about it once more, which
// could take as long again.
func TestAFailedDownloadIsTheLastQuestion(t *testing.T) {
	t.Parallel()

	later := status(http.StatusServiceUnavailable, "Retry-After", "0")
	never := WithRetryPolicy(func(Attempt) bool { return false })

	for name, tc := range map[string]struct {
		script []answer
		opts   []APIOption
		is     error
		asked  []string
	}{
		"busy to the end": {
			script: []answer{serveRetried, serveRetried, later, later, later, later},
			is:     ErrRetriable,
			asked:  []string{"HEAD", "HEAD", "HEAD", "HEAD", "HEAD", "HEAD"},
		},
		"busy, under a policy that says no": {
			script: []answer{serveRetried, serveRetried, later, stall},
			opts:   []APIOption{never},
			is:     file.ErrHTTPStatus,
			asked:  []string{"HEAD", "HEAD", "HEAD"},
		},
		"out of time": {
			script: []answer{serveRetried, serveRetried, serveRetried, stallAt(400)},
			is:     context.DeadlineExceeded,
			asked:  []string{"HEAD", "HEAD", "HEAD", "GET bytes=0-"},
		},
		"out of time, under a policy that says no": {
			script: []answer{serveRetried, serveRetried, serveRetried, stallAt(400)},
			opts:   []APIOption{never},
			is:     context.DeadlineExceeded,
			asked:  []string{"HEAD", "HEAD", "HEAD", "GET bytes=0-"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, s := mutableCopy(t, tc.script...)
			c.SetAPIOptions(tc.opts...)

			if errors.Is(tc.is, context.DeadlineExceeded) {
				patience(t, c, enough)
			}

			if _, _, err := c.GetFile(t.Context(), NAIFSPK, interruptedName); !errors.Is(err, tc.is) {
				t.Errorf("GetFile: %v, want %v", err, tc.is)
			}

			assertAsked(t, s, tc.asked...)
		})
	}

	t.Run("disabled meanwhile", func(t *testing.T) {
		t.Parallel()

		var c *Client

		c, s := mutableCopy(t, serveRetried, serveRetried, func(w http.ResponseWriter, _ *http.Request) {
			c.Disable(NAIFSPK)
			w.WriteHeader(http.StatusServiceUnavailable)
		})

		if _, _, err := c.GetFile(t.Context(), NAIFSPK, interruptedName); !errors.Is(err, ErrRetriable) {
			t.Errorf("GetFile: %v, want ErrRetriable", err)
		}

		assertAsked(t, s, "HEAD", "HEAD", "HEAD")
	})

	// Another process put the copy here while this call waited for the source.
	t.Run("silent", func(t *testing.T) {
		t.Parallel()

		var c *Client

		c, s := scripted(t, func(w http.ResponseWriter, r *http.Request) {
			cacheEarlierVersion(r.Context(), t, c)
			hangUp(w, r)
		})
		ep, _ := c.Lookup(NAIFSPK)
		ep.Mutable = true
		c.SetEndpoint(ep)

		if _, _, err := c.GetFile(t.Context(), NAIFSPK, interruptedName); !errors.Is(err, ErrUnreachable) {
			t.Errorf("GetFile: %v, want ErrUnreachable", err)
		}

		assertAsked(t, s, "HEAD")
	})
}

// TestACopyWithNoRoomForItsVersionIsCurrent: the cache takes a Mutable file and not
// the version to go beside it. The source is asked about the copy once more, and the
// call has what it came for.
func TestACopyWithNoRoomForItsVersionIsCurrent(t *testing.T) {
	t.Parallel()

	c, fc, s := faultScripted(t)

	ep, _ := c.Lookup(NAIFSPK)
	ep.Mutable = true
	c.SetEndpoint(ep)

	_, prefix, err := c.CacheDir(t.Context(), NAIFSPK)
	if err != nil {
		t.Fatal(err)
	}

	fc.createErr[prefix+interruptedName+file.SourceETagSuffix] = errCacheFault

	assertRetried(t, c)
	assertAsked(t, s, "HEAD", "GET bytes=0-", "HEAD")
}

// faultScripted is [scripted], with a cache that can be told to fail.
func faultScripted(t *testing.T, script ...answer) (*Client, *faultCache, *scriptedSource) {
	t.Helper()

	source, s := scripted(t, script...)
	ep, _ := source.Lookup(NAIFSPK)

	c, fc, _ := newFaultCache(t.Context(), t)
	c.SetEndpoint(ep)

	return c, fc, s
}

// TestACopyFetchedAgainIsOfTheSameCall: a source that gave the end of a file whose
// start was damaged here, and then no answer when it is asked for all of it, has
// answered the call.
func TestACopyFetchedAgainIsOfTheSameCall(t *testing.T) {
	t.Parallel()

	c, s := scripted(t, serveRetried, closing(serveRetried), hangUp)

	fsys, prefix, err := c.CacheDir(t.Context(), NAIFSPK)
	if err != nil {
		t.Fatal(err)
	}

	ep, _ := c.Lookup(NAIFSPK)
	partial := file.PartialKey(prefix + interruptedName)

	for key, content := range map[string]string{
		partial:                         strings.Repeat("x", 100),
		partial + file.SourceETagSuffix: partialTag(ep, interruptedName, sourcesOf(ep, interruptedName)[0], `"v1"`),
	} {
		if err := WriteFile(t.Context(), fsys, key, strings.NewReader(content)); err != nil {
			t.Fatal(err)
		}
	}

	assertRetried(t, c, WithRead(func(fsys FS, key string) error {
		if got, err := fs.ReadFile(fsys, key); err != nil || !slices.Equal(got, retriedFile) {
			return errRejectEverything
		}

		return nil
	}))
	assertNotSilent(t, c)
	assertAsked(t, s, "HEAD", "GET bytes=100-", "HEAD", "HEAD", "GET bytes=0-")
}

// TestAnAnswerClearsWhatAnotherCallHeard: the host gave another call no answer
// while it was giving this one its own.
func TestAnAnswerClearsWhatAnotherCallHeard(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		before []answer
		then   answer
		is     error // of GetFile
	}{
		"of a HEAD":         {nil, serveRetried, nil},
		"of a GET":          {[]answer{serveRetried}, serveRetried, nil},
		"of a GET's status": {[]answer{serveRetried}, status(http.StatusForbidden), ErrDownloadFailed},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var c *Client

			c, _ = scripted(t, append(tc.before, func(w http.ResponseWriter, r *http.Request) {
				ep, _ := c.Lookup(NAIFSPK)
				_ = c.heard(r.Context(), hostOf(ep.URL), &url.Error{Op: "Head", URL: ep.URL, Err: io.EOF})

				tc.then(w, r)
			})...)

			if _, _, err := c.GetFile(t.Context(), NAIFSPK, interruptedName); !errors.Is(err, tc.is) {
				t.Errorf("GetFile: %v, want %v", err, tc.is)
			}

			assertNotSilent(t, c)
		})
	}
}

// But the end of a transfer that broke off is not: the host can have been silent
// since its last byte.
func TestATransferThatBreaksOffClearsNothing(t *testing.T) {
	t.Parallel()

	var c *Client

	c, _ = scripted(t, serveRetried, func(w http.ResponseWriter, r *http.Request) {
		ep, _ := c.Lookup(NAIFSPK)
		_ = c.heard(r.Context(), hostOf(ep.URL), &url.Error{Op: "Head", URL: ep.URL, Err: io.EOF})

		cutAt(len(retriedFile)/2)(w, r)
	})
	c.SetAPIOptions(WithRetries(0))

	if _, _, err := c.GetFile(t.Context(), NAIFSPK, interruptedName); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("GetFile: %v, want io.ErrUnexpectedEOF", err)
	}

	ep, _ := c.Lookup(NAIFSPK)
	if c.answering(hostOf(ep.URL)) == nil {
		t.Error("the silence that another call met is forgotten")
	}
}

// oneSource is where a file is asked for when it has one host.
var oneSource = []source{{base: "https://source.invalid/", name: "file"}}

// TestWhatEndsTheWait: a call that ends in the wait before the next attempt returns at
// once, and an endpoint that is cut off then is not asked again. The error is the
// source's last answer, beside what ended the wait.
func TestWhatEndsTheWait(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		during func(c *Client, cancel func())
		asked  bool // while the source is asked, not during the wait
		is     error
		early  bool // before the wait is over
	}{
		"the caller":                     {func(_ *Client, cancel func()) { cancel() }, false, context.Canceled, true},
		"a disabled endpoint":            {func(c *Client, _ func()) { c.Disable(NAIFSPK) }, false, ErrRetriable, false},
		"a client gone offline":          {func(c *Client, _ func()) { c.SetOffline(true) }, false, ErrRetriable, false},
		"an endpoint disabled before it": {func(c *Client, _ func()) { c.Disable(NAIFSPK) }, true, ErrRetriable, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()

				c := NewClient()
				began := time.Now()

				if !tc.asked {
					time.AfterFunc(time.Second, func() { tc.during(c, cancel) })
				}

				attempts := 0

				err := c.ask(ctx, ctx, NAIFSPK, oneSource, c.hearing(ctx), func(context.Context, question) error {
					attempts++

					if tc.asked {
						tc.during(c, cancel)
					}

					return &sourceError{error: busyForError("7")}
				})
				if !errors.Is(err, tc.is) || !errors.Is(err, busyForError("7")) || attempts != 1 {
					t.Errorf("ask = %v after %d attempts, want %v and the 503 after 1", err, attempts, tc.is)
				}

				if took := time.Since(began); (took < 7*time.Second) != tc.early {
					t.Errorf("ask returned after %v of a wait of 7 s; before its end: %t is wanted", took, tc.early)
				}
			})
		})
	}
}

// TestAskAsksNoSourceThatIsCutOff: another goroutine can cut an endpoint off
// after a call has looked at it and before the call asks its source.
func TestAskAsksNoSourceThatIsCutOff(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		cut  func(c *Client)
		want error
	}{
		"a disabled endpoint":   {func(c *Client) { c.Disable(NAIFSPK) }, ErrEndpointDisabled},
		"a client gone offline": {func(c *Client) { c.SetOffline(true) }, ErrOffline},
	} {
		c := NewClient()
		tc.cut(c)

		attempts := 0

		err := c.ask(t.Context(), t.Context(), NAIFSPK, oneSource, c.hearing(t.Context()), func(context.Context, question) error {
			attempts++

			return nil
		})
		if !errors.Is(err, tc.want) || attempts != 0 {
			t.Errorf("%s: ask = %v after %d attempts, want %v after none", name, err, attempts, tc.want)
		}
	}
}

// mutableCopy is [scripted], of a Mutable file whose copy in the cache is of an
// earlier version.
func mutableCopy(t *testing.T, script ...answer) (*Client, *scriptedSource) {
	t.Helper()

	c, s := scripted(t, script...)

	ep, _ := c.Lookup(NAIFSPK)
	ep.Mutable = true
	c.SetEndpoint(ep)

	cacheEarlierVersion(t.Context(), t, c)

	return c, s
}

// earlierVersion is what mutableCopy has in the cache.
const earlierVersion = "an earlier version"

// cacheEarlierVersion has c's cache hold earlierVersion as the source's file.
func cacheEarlierVersion(ctx context.Context, t *testing.T, c *Client) {
	t.Helper()

	fsys, prefix, err := c.CacheDir(ctx, NAIFSPK)
	if err != nil {
		t.Fatal(err)
	}

	if err := WriteFile(ctx, fsys, prefix+interruptedName, strings.NewReader(earlierVersion)); err != nil {
		t.Fatal(err)
	}
}

// TestASilentSourceOfACachedCopyIsUnreachable: a source that cannot be asked
// whether a Mutable copy is current is named as one that gave no answer to a
// caller that does not want the copy.
func TestASilentSourceOfACachedCopyIsUnreachable(t *testing.T) {
	t.Parallel()

	c, s := mutableCopy(t, hangUp)

	_, _, err := c.GetFile(t.Context(), NAIFSPK, interruptedName, WithoutCacheFallback())
	if !errors.Is(err, ErrUnreachable) || !errors.Is(err, ErrDownloadFailed) {
		t.Errorf("GetFile: %v, want ErrUnreachable and ErrDownloadFailed", err)
	}

	assertAsked(t, s, "HEAD")
}

// TestACallEndsWhileItWaitsToAskAgain: the caller's own end is the error, beside
// what the source said, of a download and of the question whether a copy is current
// alike.
//
// It is not parallel, since it replaces the process-wide logger.
func TestACallEndsWhileItWaitsToAskAgain(t *testing.T) {
	for name, tc := range map[string]struct {
		source func(t *testing.T, script ...answer) (*Client, *scriptedSource)
		opts   []ReadOption
	}{
		"for a file":                  {source: scripted},
		"whether its copy is current": {mutableCopy, []ReadOption{WithoutCacheFallback()}},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			listen(t, cancel) // on the line that says that it waits

			c, s := tc.source(t, status(http.StatusServiceUnavailable, "Retry-After", "20"))

			_, _, err := c.GetFile(ctx, NAIFSPK, interruptedName, tc.opts...)
			if !errors.Is(err, context.Canceled) || !errors.Is(err, file.ErrHTTPStatus) || !errors.Is(err, ErrDownloadFailed) {
				t.Errorf("GetFile: %v, want context.Canceled, the 503 and ErrDownloadFailed", err)
			}

			assertAsked(t, s, "HEAD")
		})
	}
}

// TestASourceIsAskedAgainWhenItSaid: the wait before the next attempt is the
// source's Retry-After, and it is over before the source is asked.
func TestASourceIsAskedAgainWhenItSaid(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		var six, eight atomic.Bool

		attempts := 0

		c := NewClient()

		err := c.ask(t.Context(), t.Context(), NAIFSPK, oneSource, c.hearing(t.Context()), func(context.Context, question) error {
			if attempts++; attempts == 2 {
				return nil
			}

			time.AfterFunc(6*time.Second, func() { six.Store(true) })
			time.AfterFunc(8*time.Second, func() { eight.Store(true) })

			return &sourceError{error: busyForError("7")}
		})
		if err != nil || attempts != 2 {
			t.Fatalf("ask = %v after %d attempts, want 2", err, attempts)
		}

		if !six.Load() || eight.Load() {
			t.Errorf("the next attempt came after 6 s: %t, and after 8 s: %t; want it after the 7 s", six.Load(), eight.Load())
		}
	})
}

// TestARefusedConnectionIsAFailedAttempt: a server that restarts refuses the
// connection for a moment, which is neither a cut-off nor a time that ran out.
func TestARefusedConnectionIsAFailedAttempt(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		attempts := 0

		c := NewClient()

		err := c.ask(t.Context(), t.Context(), NAIFSPK, oneSource, c.hearing(t.Context()), func(context.Context, question) error {
			if attempts++; attempts == 1 {
				return &sourceError{error: busyForError("0")}
			}

			return &sourceError{error: &url.Error{Op: "Head", URL: "http://source.invalid/", Err: syscall.ECONNREFUSED}}
		})
		if !errors.Is(err, ErrRetriable) || !errors.Is(err, syscall.ECONNREFUSED) || attempts != 4 {
			t.Errorf("ask = %v after %d attempts, want ErrRetriable and ECONNREFUSED after 4", err, attempts)
		}
	})
}

// busyForError is a source's 503 with a Retry-After.
type busyForError string

func (busyForError) Error() string { return "busy" }

func (busyForError) HTTPStatus() int { return http.StatusServiceUnavailable }

func (b busyForError) RetryAfter() string { return string(b) }

// TestADownloadsTimeoutBoundsItsAttempts: a source that fails and then says
// nothing is given up when the endpoint's time for a download is over, and the
// error is that of a source which was tried again. The caller has not ended
// anything, and the host, which has answered, is not remembered as silent.
func TestADownloadsTimeoutBoundsItsAttempts(t *testing.T) {
	t.Parallel()

	getFile := func(ctx context.Context, c *Client) error {
		_, _, err := c.GetFile(ctx, NAIFSPK, interruptedName)

		return err
	}

	exists := func(ctx context.Context, c *Client) error {
		_, err := c.Exists(ctx, NAIFSPK, interruptedName)

		return err
	}

	busy := status(http.StatusServiceUnavailable)

	for name, tc := range map[string]struct {
		ask     func(ctx context.Context, c *Client) error
		script  []answer
		asked   []string
		request bool // the error is that of a request with no answer
	}{
		"GetFile, no second HEAD": {getFile, []answer{busy, stall}, []string{"HEAD", "HEAD"}, true},
		"Exists, no second HEAD":  {exists, []answer{busy, stall}, []string{"HEAD", "HEAD"}, true},
		"no file":                 {getFile, []answer{serveRetried, stall}, []string{"HEAD", "GET bytes=0-"}, true},
		"no file, later": {
			getFile, []answer{busy, serveRetried, stall}, []string{"HEAD", "HEAD", "GET bytes=0-"}, true,
		},
		"half of the file": {getFile, []answer{serveRetried, stallAt(400)}, []string{"HEAD", "GET bytes=0-"}, false},
		// Its size is asked for with a GET of one byte.
		"no size": {getFile, []answer{status(http.StatusOK), stall}, []string{"HEAD", "GET bytes=0-0"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, s := scripted(t, tc.script...)
			patience(t, c, enough)

			// The caller has more time than the endpoint, and would say so itself.
			ctx, cancel := context.WithTimeout(t.Context(), 10*enough)
			defer cancel()

			err := tc.ask(ctx, c)
			if !errors.Is(err, ErrRetriable) || !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrUnreachable) {
				t.Errorf("%v; want ErrRetriable, a deadline, and not ErrUnreachable", err)
			}

			if strings.Contains(err.Error(), "partial") {
				t.Errorf("%v; blames the cache", err)
			}

			if _, request := errors.AsType[*url.Error](err); request != tc.request {
				t.Errorf("%v; is that of a request with no answer: %t, want %t", err, request, tc.request)
			}

			assertAsked(t, s, tc.asked...)
			assertNotSilent(t, c)
		})
	}
}

// TestTheTimeRunsOutWhileTheSourceWaits: it is over when the source has done what it
// was asked, and the cache is the next to notice. The cache is not to blame for that.
// Nor is the source when it was the download policy that took so long.
func TestTheTimeRunsOutWhileTheSourceWaits(t *testing.T) {
	t.Parallel()

	tooLong := func() { time.Sleep(enough + 200*time.Millisecond) }

	slowPolicy := func(size int) func(c *Client, fc *faultCache, partial string) []ReadOption {
		return func(c *Client, _ *faultCache, _ string) []ReadOption {
			c.SetPolicy(func(_ Endpoint, asked int64) error {
				if asked == int64(size) {
					tooLong()
				}

				return nil
			})

			return nil
		}
	}

	for name, tc := range map[string]struct {
		script []answer
		slow   func(c *Client, fc *faultCache, partial string) []ReadOption
		tried  bool // is ErrRetriable
		asked  []string
	}{
		"a policy asked about the HEAD's size": {
			slow: slowPolicy(len(retriedFile)), asked: []string{"HEAD"},
		},
		"a policy asked about the GET's size": {
			script: []answer{status(http.StatusOK, "ETag", `"v1"`, "Content-Length", "900")},
			slow:   slowPolicy(len(retriedFile)), asked: []string{"HEAD", "GET bytes=0-"},
		},
		"a cache that looks for a partial": {
			slow: func(_ *Client, fc *faultCache, partial string) []ReadOption {
				fc.statTakes[partial], fc.statErr[partial] = enough+200*time.Millisecond, context.DeadlineExceeded

				return nil
			},
			tried: true, asked: []string{"HEAD"},
		},
		"a check of the copy": {
			slow: func(c *Client, _ *faultCache, _ string) []ReadOption {
				c.SetDataDir(testutil.FileURL(t, t.TempDir())) // a cache that minds the time

				return []ReadOption{WithValidate(func(io.Reader) error {
					tooLong()

					return nil
				})}
			},
			tried: true, asked: []string{"HEAD", "GET bytes=0-"},
		},
		"a reader of the copy": {
			slow: func(c *Client, _ *faultCache, _ string) []ReadOption {
				c.SetDataDir(testutil.FileURL(t, t.TempDir()))

				ep, _ := c.Lookup(NAIFSPK)
				ep.Mutable = true
				c.SetEndpoint(ep)

				cacheEarlierVersion(t.Context(), t, c) // only an update is read before it is stored

				return []ReadOption{WithRead(func(fsys FS, key string) error {
					tooLong()

					_, err := fs.ReadFile(fsys, key)

					return err //nolint:wrapcheck // as the reader met it
				})}
			},
			tried: true, asked: []string{"HEAD", "HEAD", "HEAD", "GET bytes=0-"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, fc, s := faultScripted(t, tc.script...)
			patience(t, c, enough)

			_, prefix, err := c.CacheDir(t.Context(), NAIFSPK)
			if err != nil {
				t.Fatal(err)
			}

			opts := tc.slow(c, fc, file.PartialKey(prefix+interruptedName))

			_, _, err = c.GetFile(t.Context(), NAIFSPK, interruptedName, opts...)
			if !errors.Is(err, ErrDownloadFailed) || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("GetFile: %v, want ErrDownloadFailed and a deadline", err)
			}

			if said := err.Error(); errors.Is(err, ErrRetriable) != tc.tried || strings.Contains(said, "policy") == tc.tried {
				t.Errorf("GetFile: %v; want ErrRetriable: %t, and the policy named: %t", err, tc.tried, !tc.tried)
			}

			for _, blamed := range []string{"partial", "staging", "promote"} {
				if strings.Contains(err.Error(), blamed) {
					t.Errorf("GetFile: %v; blames the cache", err)
				}
			}

			assertAsked(t, s, tc.asked...)
		})
	}
}

// TestNoAnswerIsToldFromOtherErrors: only an error of a request that got no
// response is a host that gave no answer.
func TestNoAnswerIsToldFromOtherErrors(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"nothing":               {nil, false},
		"an API's":              {fmt.Errorf("asked: %w", api.ErrNoResponse), true},
		"a file source's":       {fmt.Errorf("asked: %w", &url.Error{Op: "Head", URL: "http://source.invalid/", Err: io.EOF}), true},
		"a URL it cannot parse": {&url.Error{Op: "parse", URL: "http://source.invalid/%zz", Err: url.EscapeError("%zz")}, false},
		"a status":              {busyForError(""), false},
		"a file on disk":        {&fs.PathError{Op: "open", Path: "a", Err: syscall.ENOENT}, false},
	} {
		if got := noAnswerIn(tc.err); got != tc.want {
			t.Errorf("%s, %v: %t, want %t", name, tc.err, got, tc.want)
		}
	}
}

// TestExistsAsksAFailingSourceAgain: Exists keeps to the same rule, so that a
// busy moment is not an answer, and it does not wait for a silent host twice.
func TestExistsAsksAFailingSourceAgain(t *testing.T) {
	t.Parallel()

	busy := status(http.StatusServiceUnavailable, "Retry-After", "0")

	for name, tc := range map[string]struct {
		script []answer
		asked  int
		exists bool
		is     error
	}{
		"there after two failures": {script: []answer{busy, busy}, asked: 3, exists: true},
		"gone after a failure":     {script: []answer{busy, status(http.StatusNotFound)}, asked: 2},
		"never an answer to it":    {script: []answer{busy, busy, busy, busy}, asked: 4, is: ErrRetriable},
		// The HEAD's 405 has a GET follow it.
		"there after one silence": {
			script: []answer{closing(status(http.StatusMethodNotAllowed)), hangUp}, asked: 3, exists: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, s := scripted(t, tc.script...)

			exists, err := c.Exists(t.Context(), NAIFSPK, interruptedName)
			if exists != tc.exists || !errors.Is(err, tc.is) {
				t.Errorf("Exists = %t, %v; want %t, %v", exists, err, tc.exists, tc.is)
			}

			if got := s.requests(); len(got) != tc.asked {
				t.Errorf("the source was asked %d times, want %d: %q", len(got), tc.asked, got)
			}

			assertNotSilent(t, c)
		})
	}

	for name, silence := range silences {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, s := scripted(t, silence)
			patience(t, c, enough)

			for _, call := range []string{"first", "second"} {
				exists, err := c.Exists(t.Context(), NAIFSPK, interruptedName)
				if exists || !errors.Is(err, ErrUnreachable) || errors.Is(err, ErrRetriable) {
					t.Errorf("the %s Exists = %t, %v; want ErrUnreachable and not ErrRetriable", call, exists, err)
				}

				assertAsked(t, s, "HEAD")
			}
		})
	}
}

// TestExistsOfASourceThatIsNotThere: a directory that is missing, as one is on a
// drive that is not mounted, has not said that the file is.
func TestExistsOfASourceThatIsNotThere(t *testing.T) {
	t.Parallel()

	c, _ := scripted(t)
	if err := c.SetURL(NAIFSPK, testutil.FileURL(t, filepath.Join(t.TempDir(), "unmounted"))+"/"); err != nil {
		t.Fatal(err)
	}

	if exists, err := c.Exists(t.Context(), NAIFSPK, interruptedName); err == nil || exists {
		t.Errorf("Exists = %t, %v; want an error", exists, err)
	}
}

// TestExistsOfAnEndpointWithNoTimeout: an endpoint that registers no time for a
// download has [DefaultDownloadTimeout], for this question too.
func TestExistsOfAnEndpointWithNoTimeout(t *testing.T) {
	t.Parallel()

	c, _ := scripted(t)
	patience(t, c, 0)

	if exists, err := c.Exists(t.Context(), NAIFSPK, interruptedName); !exists || err != nil {
		t.Errorf("Exists = %t, %v; want true", exists, err)
	}
}

// listen has the process-wide logger call each, when it is not nil, on the line
// that says that a source will be asked again, and returns the messages of remote's
// file downloads so far.
func listen(t *testing.T, each func()) (said func() []string) {
	t.Helper()

	h := &messages{each: each}

	logging.Set(slog.New(h))
	t.Cleanup(func() { logging.Set(nil) })

	return func() []string {
		h.mu.Lock()
		defer h.mu.Unlock()

		return slices.Clone(h.said)
	}
}

// messages is a [slog.Handler] that keeps the messages it is given, each with its
// level and with the size or the number of the attempt it speaks of.
type messages struct {
	mu   sync.Mutex
	said []string
	each func()
}

func (*messages) Enabled(context.Context, slog.Level) bool { return true }

func (m *messages) Handle(_ context.Context, r slog.Record) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	said := r.Level.String() + " " + r.Message

	r.Attrs(func(a slog.Attr) bool {
		switch a.Key {
		case "attempt":
			said += ": attempt " + a.Value.String()
		case "bytes":
			said += ": " + a.Value.String() + " bytes"
		}

		return true
	})

	m.said = append(m.said, said)
	if m.each != nil && r.Message == "asking the source again" {
		m.each()
	}

	return nil
}

func (m *messages) WithAttrs([]slog.Attr) slog.Handler { return m }

func (m *messages) WithGroup(string) slog.Handler { return m }

// What a check or the cache says is theirs, though the time ends meanwhile.
func TestARefusalOutlastsTheTime(t *testing.T) {
	t.Parallel()

	tooLong := enough + 200*time.Millisecond

	t.Run("of a check", func(t *testing.T) {
		t.Parallel()

		c, s := scripted(t)
		patience(t, c, enough)

		_, _, err := c.GetFile(t.Context(), NAIFSPK, interruptedName, WithValidate(func(io.Reader) error {
			time.Sleep(tooLong)

			return errUnreadable
		}))
		if !errors.Is(err, errUnreadable) || errors.Is(err, ErrRetriable) || errors.Is(err, ErrDownloadFailed) {
			t.Errorf("GetFile: %v, want the check's refusal alone", err)
		}

		assertAsked(t, s, "HEAD", "GET bytes=0-")
	})

	// As a file that another program holds open on Windows.
	t.Run("of the cache", func(t *testing.T) {
		t.Parallel()

		c, fc, s := faultScripted(t)
		patience(t, c, enough)

		_, prefix, err := c.CacheDir(t.Context(), NAIFSPK)
		if err != nil {
			t.Fatal(err)
		}

		partial := file.PartialKey(prefix + interruptedName)
		fc.statTakes[partial], fc.statErr[partial] = tooLong, errors.Join(syscall.EACCES, context.DeadlineExceeded)

		_, _, err = c.GetFile(t.Context(), NAIFSPK, interruptedName)
		if !errors.Is(err, syscall.EACCES) || errors.Is(err, ErrRetriable) {
			t.Errorf("GetFile: %v, want the cache's refusal", err)
		}

		assertAsked(t, s, "HEAD")
	})
}
