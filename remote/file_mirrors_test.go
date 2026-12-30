package remote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/TuSKan/astrogo/internal/testutil"
	"github.com/TuSKan/astrogo/remote/file"
)

// A file that more than one host has (#1382).

// theirName is what the mirror of a test calls interruptedName.
const theirName = "theirs.fits"

// mirrored is [scripted], of a file that a mirror has too, under a name of its own.
// The endpoint's host answers as ours says, and the mirror as theirs says, before
// each serves the file. A host is waited for longer than any answer here takes.
func mirrored(t *testing.T, ours, theirs []answer) (c *Client, host, mirror *scriptedSource) {
	t.Helper()

	c, host = scripted(t, ours...)
	mirror = &scriptedSource{script: theirs}

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/maps/"+theirName {
			t.Errorf("the mirror was asked for %s, want its own name for the file", r.URL.Path)
		}

		if sent := r.Header.Get("Authorization"); sent != "" {
			t.Errorf("the mirror was sent the Authorization header %q", sent)
		}

		mirror.ServeHTTP(w, r)
	}))
	srv.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, slog.LevelError)
	srv.Start()
	t.Cleanup(srv.Close)

	ep, _ := c.Lookup(NAIFSPK)
	ep.Mirrors = []Mirror{{URL: srv.URL + "/maps/", Serves: map[string]string{interruptedName: theirName}}}
	ep.Timeout = time.Minute
	c.SetEndpoint(ep)

	return c, host, mirror
}

// leaving has c leave a host that sends nothing for d when it has another one. A
// call that does not leave it ends all the same, and fails.
func leaving(t *testing.T, c *Client, d time.Duration) {
	t.Helper()

	ep, _ := c.Lookup(NAIFSPK)
	ep.Timeout, ep.DownloadTimeout = d, 20*time.Second
	c.SetEndpoint(ep)
}

// serving is a server of body, with etag, that breaks off before byte cut.
func serving(body []byte, etag string, cut int) answer {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", etag)

		first, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(r.Header.Get("Range"), "bytes="), "-"))
		if err != nil {
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))

			return
		}

		w.Header().Set("Content-Length", strconv.Itoa(len(body)-first))
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", first, len(body)-1, len(body)))
		w.WriteHeader(http.StatusPartialContent)

		_, _ = w.Write(body[first:cut])
	}
}

// always is a script that answers every request with do.
func always(do answer) []answer { return slices.Repeat([]answer{do}, 50) }

// notTheFile is as long as retriedFile, and another file.
var notTheFile = bytes.Repeat([]byte("?"), len(retriedFile))

// serveNotTheFile is a host that has notTheFile in place of the file.
var serveNotTheFile = serving(notTheFile, `"other"`, len(notTheFile))

// refusingNotTheFile is a check that refuses notTheFile alone.
func refusingNotTheFile(r io.Reader) error {
	got, err := io.ReadAll(r)
	if err != nil {
		return err //nolint:wrapcheck // a test's own check
	}

	if bytes.Equal(got, notTheFile) {
		return errUnreadable
	}

	return nil
}

// TestAMirrorIsAskedForAFileItsHostDoesNotGive: at once, whatever the reason, and
// the host is not asked again when the mirror gives the file.
func TestAMirrorIsAskedForAFileItsHostDoesNotGive(t *testing.T) {
	t.Parallel()

	const whole = "GET bytes=0-"

	for name, tc := range map[string]struct {
		host   []answer
		asked  []string // of the host
		theirs []string // of the mirror, when it is not all of the file
		hash   bool     // on record
		opts   []ReadOption
	}{
		"forbidden":            {host: always(status(http.StatusForbidden)), asked: []string{"HEAD", "GET bytes=0-0"}},
		"unauthorized":         {host: always(status(http.StatusUnauthorized)), asked: []string{"HEAD", "GET bytes=0-0"}},
		"not there":            {host: always(status(http.StatusNotFound)), asked: []string{"HEAD"}},
		"gone":                 {host: always(status(http.StatusGone)), asked: []string{"HEAD"}},
		"not implemented":      {host: always(status(http.StatusNotImplemented)), asked: []string{"HEAD"}},
		"busy":                 {host: []answer{status(http.StatusServiceUnavailable)}, asked: []string{"HEAD"}},
		"busy for a day":       {host: []answer{status(http.StatusServiceUnavailable, "Retry-After", "86400")}, asked: []string{"HEAD"}},
		"too many requests":    {host: []answer{status(http.StatusTooManyRequests, "Retry-After", "30")}, asked: []string{"HEAD"}},
		"a server error":       {host: []answer{status(http.StatusInternalServerError)}, asked: []string{"HEAD"}},
		"no answer":            {host: always(closing(hangUp)), asked: []string{"HEAD"}},
		"busy after the HEAD":  {host: []answer{serveRetried, status(http.StatusServiceUnavailable)}, asked: []string{"HEAD", whole}},
		"refused after a HEAD": {host: []answer{serveRetried, status(http.StatusForbidden)}, asked: []string{"HEAD", whole}},
		"cut off":              {host: []answer{serveRetried, cutAt(400)}, asked: []string{"HEAD", whole}},
		"cut off, with the hash on record": {
			host: []answer{serveRetried, cutAt(400)}, asked: []string{"HEAD", whole}, hash: true,
			theirs: []string{"HEAD", "GET bytes=400-"},
		},
		"another file than the one on record": {
			host: always(serveNotTheFile), asked: []string{"HEAD", whole}, hash: true,
		},
		"a file that its caller's check refuses": {
			host: always(serveNotTheFile), asked: []string{"HEAD", whole},
			opts: []ReadOption{WithValidate(refusingNotTheFile)},
		},
		"a file that its caller cannot read": {
			host: always(serveNotTheFile), asked: []string{"HEAD", whole},
			opts: []ReadOption{WithRead(func(fsys FS, key string) error {
				got, err := fs.ReadFile(fsys, key)

				return errors.Join(err, refusingNotTheFile(bytes.NewReader(got)))
			})},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, host, mirror := mirrored(t, tc.host, nil)
			c.SetAPIOptions(WithAuthToken("Bearer", "secret"))

			if tc.hash {
				recording(t, c, retriedFile)
			}

			assertRetried(t, c, tc.opts...)
			assertAsked(t, host, tc.asked...)

			if tc.theirs == nil {
				tc.theirs = []string{"HEAD", whole}
			}

			assertAsked(t, mirror, tc.theirs...)

			// It is in the cache now, and nobody is asked.
			assertRetried(t, c, tc.opts...)
			assertAsked(t, host, tc.asked...)
			assertAsked(t, mirror, tc.theirs...)
		})
	}
}

// TestAMirrorIsNotAsked while the endpoint's host gives the file, for a file that
// the mirror does not have, or for a failure that is not the host's.
func TestAMirrorIsNotAsked(t *testing.T) {
	t.Parallel()

	refuse := WithValidate(func(io.Reader) error { return errRejectEverything })

	for name, tc := range map[string]struct {
		host    []answer
		prepare func(t *testing.T, c *Client)
		opts    []ReadOption
		is      error
		asked   []string // of the host
	}{
		"the host has the file": {asked: []string{"HEAD", "GET bytes=0-"}},
		"the mirror has other files": {
			host: always(status(http.StatusForbidden)), is: fs.ErrPermission, asked: []string{"HEAD", "GET bytes=0-0"},
			prepare: func(_ *testing.T, c *Client) {
				ep, _ := c.Lookup(NAIFSPK)
				ep.Mirrors[0].Serves = map[string]string{"another file": theirName}
				c.SetEndpoint(ep)
			},
		},
		"the URL is the caller's": {
			host: always(status(http.StatusForbidden)), is: fs.ErrPermission, asked: []string{"HEAD", "GET bytes=0-0"},
			prepare: func(t *testing.T, c *Client) {
				t.Helper()

				ep, _ := c.Lookup(NAIFSPK)
				if err := c.SetURL(NAIFSPK, ep.URL); err != nil {
					t.Fatal(err)
				}
			},
		},
		"the policy refuses its size": {
			is: ErrDownloadDenied, asked: []string{"HEAD"},
			prepare: func(_ *testing.T, c *Client) {
				c.SetPolicy(func(_ Endpoint, size int64) error {
					if size == int64(len(retriedFile)) {
						return errRejectEverything
					}

					return nil
				})
			},
		},
		"the caller refuses the file on record": {
			is: errRejectEverything, asked: []string{"HEAD", "GET bytes=0-"}, opts: []ReadOption{refuse},
			prepare: func(t *testing.T, c *Client) { t.Helper(); recording(t, c, retriedFile) },
		},
		"the client goes offline": {
			is: file.ErrHTTPStatus, asked: []string{"HEAD"},
			prepare: func(t *testing.T, c *Client) {
				t.Helper()

				// A host of this machine is one that offline mode leaves, so the
				// endpoint is disabled in its place.
				c.SetAPIOptions(WithRetryPolicy(func(Attempt) bool { c.Disable(NAIFSPK); return true }))
			},
			host: always(status(http.StatusServiceUnavailable)),
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, host, mirror := mirrored(t, tc.host, nil)
			if tc.prepare != nil {
				tc.prepare(t, c)
			}

			if _, _, err := c.GetFile(t.Context(), NAIFSPK, interruptedName, tc.opts...); !errors.Is(err, tc.is) {
				t.Errorf("GetFile: %v, want %v", err, tc.is)
			}

			assertAsked(t, host, tc.asked...)
			assertAsked(t, mirror)
		})
	}
}

// mirroredWithoutRoom is [mirrored], with a cache that takes no download.
func mirroredWithoutRoom(t *testing.T, ours []answer) (c *Client, host, mirror *scriptedSource) {
	t.Helper()

	source, host, mirror := mirrored(t, ours, nil)
	ep, _ := source.Lookup(NAIFSPK)

	c, fc, _ := newFaultCache(t.Context(), t)
	c.SetEndpoint(ep)

	_, prefix, err := c.CacheDir(t.Context(), NAIFSPK)
	if err != nil {
		t.Fatal(err)
	}

	fc.createErr[file.PartialKey(prefix+interruptedName)] = errCacheFault

	return c, host, mirror
}

// TestACacheThatCannotBeWrittenIsNoHostsFault: another one would not help.
func TestACacheThatCannotBeWrittenIsNoHostsFault(t *testing.T) {
	t.Parallel()

	c, _, mirror := mirroredWithoutRoom(t, nil)

	if _, _, err := c.GetFile(t.Context(), NAIFSPK, interruptedName); !errors.Is(err, errCacheFault) || errors.Is(err, ErrRetriable) {
		t.Errorf("GetFile: %v, want the cache's own error", err)
	}

	assertAsked(t, mirror)
}

// TestACacheThatCannotBeReadIsNoHostsFault either, when it is the caller's check that
// finds out.
func TestACacheThatCannotBeReadIsNoHostsFault(t *testing.T) {
	t.Parallel()

	c, host, mirror := mirrored(t, nil, nil)

	_, _, err := c.GetFile(t.Context(), NAIFSPK, interruptedName, WithRead(func(_ FS, key string) error {
		return &fs.PathError{Op: "read", Path: key, Err: errCacheFault}
	}))
	if !errors.Is(err, errCacheFault) {
		t.Errorf("GetFile: %v, want the cache's own error", err)
	}

	assertAsked(t, host, "HEAD", "GET bytes=0-")
	assertAsked(t, mirror)
}

// TestABusyHostIsAskedAgainAfterItsMirror: only when the mirror does not have the
// file, and from where the host broke off.
func TestABusyHostIsAskedAgainAfterItsMirror(t *testing.T) {
	t.Parallel()

	missing := always(status(http.StatusNotFound))

	for name, tc := range map[string]struct {
		host, mirror  []answer
		asked, theirs []string
	}{
		"busy": {
			host: []answer{status(http.StatusServiceUnavailable)}, mirror: missing,
			asked: []string{"HEAD", "HEAD", "GET bytes=0-"}, theirs: []string{"HEAD"},
		},
		"cut off": {
			host: []answer{serveRetried, cutAt(400)}, mirror: missing,
			asked: []string{"HEAD", "GET bytes=0-", "HEAD", "GET bytes=400-"}, theirs: []string{"HEAD"},
		},
		"both are busy": {
			host:   []answer{status(http.StatusServiceUnavailable)},
			mirror: []answer{status(http.StatusServiceUnavailable, "Retry-After", "30")},
			asked:  []string{"HEAD", "HEAD", "GET bytes=0-"}, theirs: []string{"HEAD"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, host, mirror := mirrored(t, tc.host, tc.mirror)

			assertRetried(t, c)
			assertAsked(t, host, tc.asked...)
			assertAsked(t, mirror, tc.theirs...)
		})
	}
}

// TestAFileThatNoHostGives: the error holds what each of them said, by name. The
// file is not there only when all of them say that it is not, since one that could
// not be asked may have it.
func TestAFileThatNoHostGives(t *testing.T) {
	t.Parallel()

	busy, missing, forbidden := always(status(http.StatusServiceUnavailable, "Retry-After", "0")),
		always(status(http.StatusNotFound)), always(status(http.StatusForbidden))

	for name, tc := range map[string]struct {
		host, mirror []answer
		is           []error
		not          []error
		asked        [2]int // the requests to each
	}{
		"both say it is missing":       {missing, missing, []error{fs.ErrNotExist}, []error{ErrRetriable}, [2]int{1, 1}},
		"missing, and busy":            {missing, busy, []error{ErrRetriable}, []error{fs.ErrNotExist}, [2]int{1, 4}},
		"busy, and missing":            {busy, missing, []error{ErrRetriable}, []error{fs.ErrNotExist}, [2]int{4, 1}},
		"forbidden, and missing":       {forbidden, missing, []error{fs.ErrPermission}, []error{fs.ErrNotExist}, [2]int{2, 1}},
		"missing, and gives no answer": {missing, always(closing(hangUp)), []error{ErrUnreachable}, []error{fs.ErrNotExist}, [2]int{1, 1}},
		"both are busy":                {busy, busy, []error{ErrRetriable, file.ErrHTTPStatus}, nil, [2]int{4, 4}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, host, mirror := mirrored(t, tc.host, tc.mirror)
			ep, _ := c.Lookup(NAIFSPK)

			_, _, err := c.GetFile(t.Context(), NAIFSPK, interruptedName)
			for _, want := range append(tc.is, ErrDownloadFailed) {
				if !errors.Is(err, want) {
					t.Errorf("GetFile: %v, want %v", err, want)
				}
			}

			for _, unwanted := range tc.not {
				if errors.Is(err, unwanted) {
					t.Errorf("GetFile: %v, which must not be %v", err, unwanted)
				}
			}

			for _, base := range []string{ep.URL, ep.Mirrors[0].URL} {
				if !strings.Contains(err.Error(), hostOf(base)) {
					t.Errorf("GetFile: %v, which does not name %s", err, hostOf(base))
				}
			}

			if asked := [2]int{len(host.requests()), len(mirror.requests())}; asked != tc.asked {
				t.Errorf("the host and its mirror were asked %d times, want %d", asked, tc.asked)
			}
		})
	}
}

// TestAHostThatSaysNothingIsLeftForItsMirror after as long as an API has to
// answer, and remembered, so the next file is asked of the mirror at once.
func TestAHostThatSaysNothingIsLeftForItsMirror(t *testing.T) {
	t.Parallel()

	c, host, mirror := mirrored(t, always(stall), nil)
	leaving(t, c, enough)

	assertRetried(t, c)
	assertAsked(t, host, "HEAD")
	assertAsked(t, mirror, "HEAD", "GET bytes=0-")

	assertLeftAfter(t, c, enough)

	_, prefix, err := c.CacheDir(t.Context(), NAIFSPK)
	if err != nil {
		t.Fatal(err)
	}

	if err := c.EvictCached(t.Context(), prefix+interruptedName); err != nil {
		t.Fatal(err)
	}

	assertRetried(t, c)
	assertAsked(t, host, "HEAD")
	assertAsked(t, mirror, "HEAD", "GET bytes=0-", "HEAD", "GET bytes=0-")
}

// assertLeftAfter checks that c remembers the endpoint's own host, for having sent
// nothing for d.
func assertLeftAfter(t *testing.T, c *Client, d time.Duration) {
	t.Helper()

	ep, _ := c.Lookup(NAIFSPK)

	err := c.answering(hostOf(ep.URL))
	if want := fmt.Sprintf("sent nothing for %v", d); !errors.Is(err, ErrUnreachable) || !strings.Contains(err.Error(), want) {
		t.Errorf("the host is remembered with %v, want ErrUnreachable and that it %s", err, want)
	}
}

// TestWithTimeoutIsHowLongAHostIsWaitedFor, over the endpoint's own Timeout, when
// its file is to be had elsewhere.
func TestWithTimeoutIsHowLongAHostIsWaitedFor(t *testing.T) {
	t.Parallel()

	c, host, mirror := mirrored(t, always(stall), nil)
	leaving(t, c, time.Minute)
	c.SetAPIOptions(WithTimeout(enough))

	assertRetried(t, c)
	assertLeftAfter(t, c, enough)
	assertAsked(t, host, "HEAD")
	assertAsked(t, mirror, "HEAD", "GET bytes=0-")
}

// TestAMirrorThatGivesNoAnswerIsRemembered, like a host asked first, when it was
// not the time that ran out.
func TestAMirrorThatGivesNoAnswerIsRemembered(t *testing.T) {
	t.Parallel()

	c, _, mirror := mirrored(t, always(status(http.StatusForbidden)), always(closing(hangUp)))
	ep, _ := c.Lookup(NAIFSPK)

	for range 2 {
		_, _, err := c.GetFile(t.Context(), NAIFSPK, interruptedName)
		if !errors.Is(err, ErrUnreachable) || !errors.Is(err, fs.ErrPermission) {
			t.Errorf("GetFile: %v, want the host's 403 and ErrUnreachable", err)
		}

		// Each host's own failure follows its name, and nothing comes before the first.
		if want := fmt.Sprintf("remote: fetch from %s: %s: ", NAIFSPK, hostOf(ep.URL)); !strings.HasPrefix(err.Error(), want) {
			t.Errorf("GetFile: %v, want it to begin with %q", err, want)
		}
	}

	if err := c.answering(hostOf(ep.Mirrors[0].URL)); !errors.Is(err, ErrUnreachable) {
		t.Errorf("the mirror is remembered with %v, want ErrUnreachable", err)
	}

	assertAsked(t, mirror, "HEAD")
}

// TestHostsThatFallSilentDuringACall, as another call finds out, are not asked, and
// the download has failed.
func TestHostsThatFallSilentDuringACall(t *testing.T) {
	t.Parallel()

	c, host, mirror := mirrored(t, nil, nil)
	ep, _ := c.Lookup(NAIFSPK)
	from := sourcesOf(ep, interruptedName)

	for _, s := range from {
		_ = c.heard(t.Context(), s.host(), &url.Error{Op: "Head", URL: s.base, Err: io.EOF})
	}

	cache, prefix, err := c.CacheDir(t.Context(), NAIFSPK)
	if err != nil {
		t.Fatal(err)
	}

	own, err := openSource(t.Context(), NAIFSPK, from[0])
	if err != nil {
		t.Fatal(err)
	}

	_, err = c.fetchInto(t.Context(), NAIFSPK, ep, from, own, cache, interruptedName, prefix+interruptedName,
		time.Minute, readConfig{hearing: c.hearing(t.Context())})
	if !errors.Is(err, ErrDownloadFailed) || !errors.Is(err, ErrUnreachable) || !strings.Contains(err.Error(), interruptedName) {
		t.Errorf("fetchInto: %v, want ErrDownloadFailed and ErrUnreachable, and the file's name", err)
	}

	assertAsked(t, host)
	assertAsked(t, mirror)
}

// after is do, by a server that takes d to answer.
func after(d time.Duration, do answer) answer {
	return func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(d)
		do(w, r)
	}
}

// TestTheLastHostIsWaitedFor as long as the call has, however long it says
// nothing: there is no other one to ask. It is the only one of an endpoint, the
// last of several, or the one left beside another that is remembered as silent.
func TestTheLastHostIsWaitedFor(t *testing.T) {
	t.Parallel()

	const patient = 50 * time.Millisecond

	slow := []answer{after(6*patient, serveRetried), after(6*patient, serveRetried)}

	t.Run("the only one", func(t *testing.T) {
		t.Parallel()

		c, s := scripted(t, slow...)
		leaving(t, c, patient)

		assertRetried(t, c)
		assertAsked(t, s, "HEAD", "GET bytes=0-")
	})

	t.Run("after one that has not the file", func(t *testing.T) {
		t.Parallel()

		c, _, mirror := mirrored(t, always(status(http.StatusNotFound)), slow)

		// The first has long enough to answer, on a busy machine too.
		leaving(t, c, enough)

		mirror.script = []answer{after(enough+6*patient, serveRetried)}

		assertRetried(t, c)
		assertAsked(t, mirror, "HEAD", "GET bytes=0-")
	})

	t.Run("beside one that is silent", func(t *testing.T) {
		t.Parallel()

		c, host, mirror := mirrored(t, slow, nil)
		leaving(t, c, patient)

		ep, _ := c.Lookup(NAIFSPK)
		theirs := ep.Mirrors[0].URL
		_ = c.heard(t.Context(), hostOf(theirs), &url.Error{Op: "Head", URL: theirs, Err: io.EOF})

		assertRetried(t, c)
		assertAsked(t, host, "HEAD", "GET bytes=0-")
		assertAsked(t, mirror)
	})
}

// TestHostsThatAreAllSilentAreNotAsked: the call fails at once, naming each.
func TestHostsThatAreAllSilentAreNotAsked(t *testing.T) {
	t.Parallel()

	c, host, mirror := mirrored(t, nil, nil)
	ep, _ := c.Lookup(NAIFSPK)

	for _, base := range []string{ep.URL, ep.Mirrors[0].URL} {
		_ = c.heard(t.Context(), hostOf(base), &url.Error{Op: "Head", URL: base, Err: io.EOF})
	}

	_, _, err := c.GetFile(t.Context(), NAIFSPK, interruptedName)
	_, existsErr := c.Exists(t.Context(), NAIFSPK, interruptedName)

	if !errors.Is(err, ErrUnreachable) || !errors.Is(err, ErrDownloadFailed) || !errors.Is(existsErr, ErrUnreachable) {
		t.Errorf("GetFile: %v, and Exists: %v; want ErrUnreachable from both, and ErrDownloadFailed from the first", err, existsErr)
	}

	for _, base := range []string{ep.URL, ep.Mirrors[0].URL} {
		if !strings.Contains(err.Error(), hostOf(base)) || !strings.Contains(existsErr.Error(), hostOf(base)) {
			t.Errorf("GetFile: %v, and Exists: %v; want %s in both", err, existsErr, hostOf(base))
		}
	}

	assertAsked(t, host)
	assertAsked(t, mirror)
}

// TestAHostThatStopsInMidFileIsLeftForItsMirror: it is not remembered, since it
// answered, and it is asked again, from where it stopped, when the mirror has
// nothing.
func TestAHostThatStopsInMidFileIsLeftForItsMirror(t *testing.T) {
	t.Parallel()

	t.Run("that has the file", func(t *testing.T) {
		t.Parallel()

		c, host, mirror := mirrored(t, []answer{serveRetried, stallAt(400)}, nil)
		recording(t, c, retriedFile)
		leaving(t, c, enough)

		assertRetried(t, c)
		assertNotSilent(t, c)
		assertAsked(t, host, "HEAD", "GET bytes=0-")
		assertAsked(t, mirror, "HEAD", "GET bytes=400-")
	})

	t.Run("that has not", func(t *testing.T) {
		t.Parallel()

		c, host, mirror := mirrored(t, []answer{serveRetried, stallAt(500)}, always(status(http.StatusNotFound)))
		leaving(t, c, enough)

		assertRetried(t, c)
		assertNotSilent(t, c)
		assertAsked(t, host, "HEAD", "GET bytes=0-", "HEAD", "GET bytes=500-")
		assertAsked(t, mirror, "HEAD")
	})
}

// TestAHostThatServesAFileOfAnotherLengthIsLeft for its mirror, as it is by a call
// that has only this host.
func TestAHostThatServesAFileOfAnotherLengthIsLeft(t *testing.T) {
	t.Parallel()
	registerMisjudgedSource()

	c, _, mirror := mirrored(t, nil, nil)

	ep, _ := c.Lookup(NAIFSPK)
	ep.URL = "misjudged://size/?is=2000"
	c.SetEndpoint(ep)

	assertRetried(t, c)
	assertAsked(t, mirror, "HEAD", "GET bytes=0-")
}

// TestAHostWhoseFileChangesMeanwhileIsLeft for its mirror: what it gave may be of
// two versions.
func TestAHostWhoseFileChangesMeanwhileIsLeft(t *testing.T) {
	t.Parallel()

	c, _, mirror := mirrored(t, nil, nil)

	dir := t.TempDir()
	theirs := filepath.Join(dir, interruptedName)

	if err := os.WriteFile(theirs, retriedFile, 0o600); err != nil {
		t.Fatal(err)
	}

	ep, _ := c.Lookup(NAIFSPK)
	ep.URL = testutil.FileURL(t, dir) + "/"
	c.SetEndpoint(ep)

	var change sync.Once

	assertRetried(t, c, WithProgress(func(int64, int64) {
		change.Do(func() {
			at := time.Date(2020, 2, 11, 14, 21, 6, 0, time.UTC)
			if err := os.Chtimes(theirs, at, at); err != nil {
				t.Error(err)
			}
		})
	}))
	assertAsked(t, mirror, "HEAD", "GET bytes=0-")
}

// TestAMirrorThatCannotBeOpened is one more host that failed.
func TestAMirrorThatCannotBeOpened(t *testing.T) {
	t.Parallel()

	c, _, _ := mirrored(t, always(status(http.StatusForbidden)), nil)

	ep, _ := c.Lookup(NAIFSPK)
	ep.Mirrors[0].URL = "nosuchscheme://there/"
	c.SetEndpoint(ep)

	if _, _, err := c.GetFile(t.Context(), NAIFSPK, interruptedName); !errors.Is(err, fs.ErrPermission) || !errors.Is(err, ErrUnknownScheme) {
		t.Errorf("GetFile: %v, want the host's 403 and ErrUnknownScheme", err)
	}

	if _, err := c.Exists(t.Context(), NAIFSPK, interruptedName); !errors.Is(err, fs.ErrPermission) || !errors.Is(err, ErrUnknownScheme) {
		t.Errorf("Exists: %v, want the host's 403 and ErrUnknownScheme", err)
	}
}

// TestADamagedPartOfAFileOnRecord that a mirror went on from is not the mirror's
// fault: it is asked for the whole file.
func TestADamagedPartOfAFileOnRecord(t *testing.T) {
	t.Parallel()

	c, host, mirror := mirrored(t, []answer{serveNotTheFile, serving(notTheFile, `"other"`, 400)}, nil)
	recording(t, c, retriedFile)

	assertRetried(t, c)
	assertAsked(t, host, "HEAD", "GET bytes=0-")
	assertAsked(t, mirror, "HEAD", "GET bytes=400-", "HEAD", "GET bytes=0-")
}

// TestAVersionThatWasRefusedIsNotFetchedAgain from its host, whose mirror is asked
// after no more than a look at it. One host's refused version is not the other's.
func TestAVersionThatWasRefusedIsNotFetchedAgain(t *testing.T) {
	t.Parallel()

	c, host, mirror := mirrored(t, always(serveNotTheFile), append([]answer{
		serveNotTheFile, serveNotTheFile,
	}, always(serveRetried)...))
	recording(t, c, retriedFile)

	_, _, err := c.GetFile(t.Context(), NAIFSPK, interruptedName)
	if !errors.Is(err, errWrongHash) || !errors.Is(err, ErrDownloadFailed) || errors.Is(err, ErrRejectedSource) {
		t.Errorf("GetFile: %v, want both hosts' wrong hash", err)
	}

	assertRetried(t, c)
	assertAsked(t, host, "HEAD", "GET bytes=0-", "HEAD")
	assertAsked(t, mirror, "HEAD", "GET bytes=0-", "HEAD", "GET bytes=0-")
}

// TestARefusedVersionThatOnlyTheFileNames: the host's metadata has another ETag than
// the file, so that this is the version refused before shows with its first bytes.
// Its mirror is asked then.
func TestARefusedVersionThatOnlyTheFileNames(t *testing.T) {
	t.Parallel()

	head := serving(notTheFile, `"of the metadata"`, len(notTheFile))
	c, host, mirror := mirrored(t, []answer{head, serveNotTheFile, head, serveNotTheFile}, nil)
	valid := WithValidate(refusingNotTheFile)

	assertRetried(t, c, valid)

	_, prefix, err := c.CacheDir(t.Context(), NAIFSPK)
	if err != nil {
		t.Fatal(err)
	}

	if err := c.EvictCached(t.Context(), prefix+interruptedName); err != nil {
		t.Fatal(err)
	}

	checked := 0

	assertRetried(t, c, WithValidate(func(io.Reader) error {
		checked++

		return nil
	}))

	if checked != 1 {
		t.Errorf("%d copies were checked, want the mirror's alone", checked)
	}

	assertAsked(t, host, "HEAD", "GET bytes=0-", "HEAD", "GET bytes=0-")
	assertAsked(t, mirror, "HEAD", "GET bytes=0-", "HEAD", "GET bytes=0-")
}

// TestTheFileOnRecordIsReadOnce by the caller, though another host is left to be
// asked: that one would have the same.
func TestTheFileOnRecordIsReadOnce(t *testing.T) {
	t.Parallel()

	c, _, mirror := mirrored(t, nil, nil)
	recording(t, c, retriedFile)

	read := 0

	assertRetried(t, c, WithRead(func(FS, string) error {
		read++

		return nil
	}))

	if read != 1 {
		t.Errorf("the file was read %d times, want once", read)
	}

	assertAsked(t, mirror)
}

// TestThePartOfAFileOnRecord is kept under that file's hash, whichever host it came
// from.
func TestThePartOfAFileOnRecord(t *testing.T) {
	t.Parallel()

	ep := Endpoint{SHA256: map[string]string{"north": "aa", "south": "bb"}}

	first, second := partialTag(ep, "north", firstSource, `"v1"`), partialTag(ep, "north", secondSource, "")
	if first != second || first == "" {
		t.Errorf("a part from one host is kept under %q and from the other under %q, want the same", first, second)
	}

	if south := partialTag(ep, "south", firstSource, `"v1"`); south == first {
		t.Errorf("parts of two files are both kept under %q", south)
	}
}

// TestARefusalByTheCallerOfEveryHostsFile is the check's own error, and nothing is
// left in the cache.
func TestARefusalByTheCallerOfEveryHostsFile(t *testing.T) {
	t.Parallel()

	for name, refuse := range map[string]ReadOption{
		"WithValidate": WithValidate(func(io.Reader) error { return errRejectEverything }),
		"WithRead":     WithRead(func(FS, string) error { return errRejectEverything }),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, host, mirror := mirrored(t, nil, nil)

			if err := assertRefused(t, c, errRejectEverything, refuse); errors.Is(err, ErrRetriable) {
				t.Errorf("GetFile: %v, which must not be ErrRetriable", err)
			}

			assertAsked(t, host, "HEAD", "GET bytes=0-")
			assertAsked(t, mirror, "HEAD", "GET bytes=0-")

			assertRefused(t, c, ErrRejectedSource, refuse) //nolint:errcheck // what it is, is all that matters
			assertAsked(t, host, "HEAD", "GET bytes=0-", "HEAD")
			assertAsked(t, mirror, "HEAD", "GET bytes=0-", "HEAD")
		})
	}
}

// errNoSuchMember is a check's own error of a file that came, and that has not in it
// what the check looked for.
var errNoSuchMember = fmt.Errorf("no such member: %w", fs.ErrNotExist)

// TestARefusalIsNotAMissingFile, whatever the check's error matches: it is there to
// be found beside what the other host said, and hides nothing.
func TestARefusalIsNotAMissingFile(t *testing.T) {
	t.Parallel()

	refuse := WithRead(func(FS, string) error { return errNoSuchMember })

	c, _, _ := mirrored(t, nil, always(status(http.StatusForbidden)))
	if err := assertRefused(t, c, errNoSuchMember, refuse); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("GetFile: %v, want the mirror's 403 too", err)
	}

	// The mirror's 404 does not count, since the host has the file.
	var answered interface{ HTTPStatus() int }

	c, _, _ = mirrored(t, nil, always(status(http.StatusNotFound)))
	if err := assertRefused(t, c, errNoSuchMember, refuse); errors.As(err, &answered) || errors.Is(err, ErrDownloadFailed) {
		t.Errorf("GetFile: %v, want an error that matches the check's alone", err)
	}
}

// TestThePolicyHearsOfEachSizeOnce, whichever host gives it, and its refusal names
// the one that did.
func TestThePolicyHearsOfEachSizeOnce(t *testing.T) {
	t.Parallel()

	const registered = 5000

	// The host is asked for its size twice, and the mirror in between. That gives
	// nothing, so what the host gave is still there to go on from.
	c, host, mirror := mirrored(t, []answer{serveRetried, cutAt(400)},
		[]answer{serving(notTheFile[:300], `"short"`, 300), status(http.StatusServiceUnavailable, "Retry-After", "60")})

	ep, _ := c.Lookup(NAIFSPK)
	ep.ApproxSize = registered
	c.SetEndpoint(ep)

	var asked []int64

	c.SetPolicy(func(_ Endpoint, size int64) error {
		asked = append(asked, size)

		return nil
	})

	assertRetried(t, c)
	assertAsked(t, host, "HEAD", "GET bytes=0-", "HEAD", "GET bytes=400-")
	assertAsked(t, mirror, "HEAD", "GET bytes=0-")

	if want := []int64{registered, int64(len(retriedFile)), 300}; !slices.Equal(asked, want) {
		t.Errorf("the policy was asked about %d, want %d", asked, want)
	}

	c, _, _ = mirrored(t, always(status(http.StatusForbidden)), nil)

	ep, _ = c.Lookup(NAIFSPK)
	ep.ApproxSize = registered
	c.SetEndpoint(ep)
	c.SetPolicy(func(_ Endpoint, size int64) error {
		if size != registered {
			return errRejectEverything
		}

		return nil
	})

	_, _, err := c.GetFile(t.Context(), NAIFSPK, interruptedName)
	if !errors.Is(err, ErrDownloadDenied) || !strings.Contains(err.Error(), "1000 bytes from "+ep.Mirrors[0].URL) {
		t.Errorf("GetFile: %v, want ErrDownloadDenied of what %s has", err, ep.Mirrors[0].URL)
	}
}

// TestTheCallersEndIsNoHostsFault: the call ends with its context's error and what
// the hosts had said by then, and none is remembered as silent.
func TestTheCallersEndIsNoHostsFault(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	c, _, mirror := mirrored(t, always(status(http.StatusForbidden)), always(func(w http.ResponseWriter, r *http.Request) {
		cancel()
		stall(w, r)
	}))

	_, _, err := c.GetFile(ctx, NAIFSPK, interruptedName)
	if !errors.Is(err, context.Canceled) || !errors.Is(err, fs.ErrPermission) || errors.Is(err, ErrUnreachable) || errors.Is(err, ErrRetriable) {
		t.Errorf("GetFile: %v, want context.Canceled and the host's 403", err)
	}

	assertAsked(t, mirror, "HEAD")

	ep, _ := c.Lookup(NAIFSPK)
	for _, base := range []string{ep.URL, ep.Mirrors[0].URL} {
		if err := c.answering(hostOf(base)); err != nil {
			t.Errorf("a host is remembered as silent: %v", err)
		}
	}
}

// TestExistsAsksTheMirrorToo: a file is there when one host says so, and is not
// when all say that it is not. Anything else leaves it open.
func TestExistsAsksTheMirrorToo(t *testing.T) {
	t.Parallel()

	busy, missing, forbidden := always(status(http.StatusServiceUnavailable, "Retry-After", "0")),
		always(status(http.StatusNotFound)), always(status(http.StatusForbidden))

	for name, tc := range map[string]struct {
		host, mirror []answer
		exists       bool
		is           error
		asked        [2]int
	}{
		"at the host":              {nil, nil, true, nil, [2]int{1, 0}},
		"at the mirror":            {missing, nil, true, nil, [2]int{1, 1}},
		"at the mirror of a 403":   {forbidden, nil, true, nil, [2]int{2, 1}},
		"at the mirror of a 503":   {busy, nil, true, nil, [2]int{1, 1}},
		"at neither":               {missing, missing, false, nil, [2]int{1, 1}},
		"missing, and not to tell": {missing, busy, false, ErrRetriable, [2]int{1, 4}},
		"not to tell, and missing": {forbidden, missing, false, fs.ErrPermission, [2]int{2, 1}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, host, mirror := mirrored(t, tc.host, tc.mirror)

			exists, err := c.Exists(t.Context(), NAIFSPK, interruptedName)
			if exists != tc.exists || !errors.Is(err, tc.is) || tc.is == nil && err != nil {
				t.Errorf("Exists = %t, %v; want %t, %v", exists, err, tc.exists, tc.is)
			}

			if errors.Is(err, fs.ErrNotExist) {
				t.Errorf("Exists: %v, which must not be fs.ErrNotExist", err)
			}

			if asked := [2]int{len(host.requests()), len(mirror.requests())}; asked != tc.asked {
				t.Errorf("the host and its mirror were asked %d times, want %d", asked, tc.asked)
			}
		})
	}
}

// TestExistsLeavesASilentHost for its mirror, and the client remembers it.
func TestExistsLeavesASilentHost(t *testing.T) {
	t.Parallel()

	c, host, mirror := mirrored(t, always(stall), nil)
	leaving(t, c, enough)

	for range 2 {
		if exists, err := c.Exists(t.Context(), NAIFSPK, interruptedName); err != nil || !exists {
			t.Errorf("Exists = %t, %v; want true", exists, err)
		}
	}

	assertAsked(t, host, "HEAD")
	assertAsked(t, mirror, "HEAD", "HEAD")
}

// TestAHostThatWasNotAskedMayHaveTheFile: a call that ends, or an endpoint that is
// cut off, before the mirror's turn has not found the file missing.
func TestAHostThatWasNotAskedMayHaveTheFile(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		cut      func(c *Client, cancel func())
		is       error
		ofCaller bool // the call has no time of its own
	}{
		"the caller":            {func(_ *Client, cancel func()) { cancel() }, context.Canceled, true},
		"a disabled endpoint":   {func(c *Client, _ func()) { c.Disable(NAIFSPK) }, ErrEndpointDisabled, false},
		"the time for the call": {nil, context.DeadlineExceeded, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				c := NewClient()

				call, end := context.WithTimeout(t.Context(), time.Minute)
				defer end()

				caller, cancel := context.WithCancel(t.Context())
				defer cancel()

				if tc.ofCaller {
					call = caller
				}

				err := c.ask(caller, call, NAIFSPK, []source{firstSource, secondSource}, c.hearing(caller), func(_ context.Context, q question) error {
					if q.mirror {
						t.Error("the mirror is asked")
					}

					if tc.cut == nil {
						<-call.Done()
					} else {
						tc.cut(c, cancel)
					}

					return &sourceError{error: fs.ErrNotExist, final: true}
				})
				if !errors.Is(err, tc.is) || errors.Is(err, fs.ErrNotExist) {
					t.Errorf("ask = %v, want %v and not fs.ErrNotExist", err, tc.is)
				}

				if !strings.Contains(err.Error(), secondSource.host()+": not asked") {
					t.Errorf("ask = %v, which does not say that the mirror was not asked", err)
				}
			})
		})
	}
}

// TestADownloadFailsWhoeverWasNotAsked: the host has not the file, and the mirror had
// no turn. That is no missing file, and a failed download all the same.
func TestADownloadFailsWhoeverWasNotAsked(t *testing.T) {
	t.Parallel()

	var c *Client

	c, _, mirror := mirrored(t, always(func(w http.ResponseWriter, _ *http.Request) {
		c.Disable(NAIFSPK)
		w.WriteHeader(http.StatusNotFound)
	}), nil)

	_, _, err := c.GetFile(t.Context(), NAIFSPK, interruptedName)
	if !errors.Is(err, ErrDownloadFailed) || !errors.Is(err, ErrEndpointDisabled) || errors.Is(err, fs.ErrNotExist) {
		t.Errorf("GetFile: %v, want ErrDownloadFailed and ErrEndpointDisabled, and not fs.ErrNotExist", err)
	}

	assertAsked(t, mirror)
}

// TestADownloadFromAMirrorIsLoggedOnce, and the mirror that gave it named. It is
// not parallel, for the logger is the process's.
func TestADownloadFromAMirrorIsLoggedOnce(t *testing.T) {
	c, _, _ := mirrored(t, []answer{serveRetried, cutAt(400)}, nil)
	said := listen(t, nil)

	assertRetried(t, c)

	want := []string{"WARN downloading: 1000 bytes", "INFO endpoint answered by a mirror"}
	if got := said(); !slices.Equal(got, want) {
		t.Errorf("logged %q, want %q", got, want)
	}
}

// TestADownloadThatTheCacheRefusedIsNoAnswer of the mirror's, in the log. It is not
// parallel, for the logger is the process's.
func TestADownloadThatTheCacheRefusedIsNoAnswer(t *testing.T) {
	c, _, mirror := mirroredWithoutRoom(t, always(status(http.StatusForbidden)))
	said := listen(t, nil)

	if _, _, err := c.GetFile(t.Context(), NAIFSPK, interruptedName); !errors.Is(err, errCacheFault) {
		t.Errorf("GetFile: %v, want the cache's own error", err)
	}

	if got, want := said(), []string{"WARN downloading: 1000 bytes"}; !slices.Equal(got, want) {
		t.Errorf("logged %q, want %q", got, want)
	}

	assertAsked(t, mirror, "HEAD", "GET bytes=0-")
}

// Two sources, for the tests of the order they are asked in.
var (
	firstSource  = source{base: "https://first.invalid/", name: "file"}
	secondSource = source{base: "https://second.invalid/", name: "file", mirror: true}
)

// TestTheOrderOfTheQuestions: each host once, and then each as its wait ends,
// whichever comes first. What one is waited for does not hold up the other.
func TestTheOrderOfTheQuestions(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		c := NewClient()
		began := time.Now()

		waits := map[string]string{firstSource.base: "7", secondSource.base: "2"}

		var got []string

		err := c.ask(t.Context(), t.Context(), NAIFSPK, []source{firstSource, secondSource}, c.hearing(t.Context()), func(_ context.Context, q question) error {
			got = append(got, fmt.Sprintf("%s after %v, others: %t", q.host(), time.Since(began).Round(time.Second), q.others))

			return &sourceError{error: busyForError(waits[q.base])}
		})

		want := []string{
			"https://first.invalid after 0s, others: true",
			"https://second.invalid after 0s, others: true",
			"https://second.invalid after 2s, others: true",
			"https://second.invalid after 4s, others: true",
			"https://second.invalid after 6s, others: true",
			"https://first.invalid after 7s, others: false",
			"https://first.invalid after 14s, others: false",
			"https://first.invalid after 21s, others: false",
		}
		if !slices.Equal(got, want) {
			t.Errorf("asked\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}

		if !errors.Is(err, ErrRetriable) || !errors.Is(err, busyForError("7")) || !errors.Is(err, busyForError("2")) {
			t.Errorf("ask = %v, want ErrRetriable and what both said", err)
		}
	})
}

// TestAHostWithLittleTimeLeftIsNotRemembered as silent: it was asked after another
// one had used the time up. One that had as long as an API has is.
func TestAHostWithLittleTimeLeftIsNotRemembered(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		first      time.Duration // what the first host takes
		ofCaller   bool          // the time is the caller's own
		ofHost     bool          // the second host's connection times out by itself
		remembered bool
	}{
		"little time":                 {first: 90 * time.Second},
		"enough time":                 {first: 10 * time.Second, remembered: true},
		"little time from the caller": {first: 90 * time.Second, ofCaller: true},
		"enough time from the caller": {first: 10 * time.Second, ofCaller: true},
		"time it did not need":        {first: 10 * time.Second, ofHost: true, remembered: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				c := NewClient()

				ep, _ := c.Lookup(NAIFSPK)
				ep.Timeout = 30 * time.Second
				c.SetEndpoint(ep)

				call, cancel := context.WithTimeout(t.Context(), 100*time.Second)
				defer cancel()

				caller := t.Context()
				if tc.ofCaller {
					caller = call
				}

				err := c.ask(caller, call, NAIFSPK, []source{firstSource, secondSource}, c.hearing(caller), func(ctx context.Context, q question) error {
					if !q.mirror {
						time.Sleep(tc.first)

						return &sourceError{error: q.heard(ctx, errRejectEverything)}
					}

					// Not that of the call: its connection has a limit of its own.
					if tc.ofHost {
						return &sourceError{error: q.heard(ctx, &url.Error{Op: "Head", URL: q.base, Err: context.DeadlineExceeded})}
					}

					<-ctx.Done()

					return &sourceError{error: q.heard(ctx, &url.Error{Op: "Head", URL: q.base, Err: ctx.Err()})}
				})
				if errors.Is(err, ErrUnreachable) == tc.ofCaller || !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, errRejectEverything) {
					t.Errorf("ask = %v, want context.DeadlineExceeded, what the first host said, and ErrUnreachable unless the caller's time ended", err)
				}

				if remembered := c.answering(secondSource.host()) != nil; remembered != tc.remembered {
					t.Errorf("the host is remembered as silent: %t, want %t", remembered, tc.remembered)
				}

				if err := c.answering(firstSource.host()); err != nil {
					t.Errorf("a host that answered is remembered as silent: %v", err)
				}
			})
		})
	}
}

// TestOnlyTheTimeASourceTakesCounts against it, not that of a check on its file.
func TestOnlyTheTimeASourceTakesCounts(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		c := NewClient()

		ep, _ := c.Lookup(NAIFSPK)
		ep.Timeout = 30 * time.Second
		c.SetEndpoint(ep)

		err := c.ask(t.Context(), t.Context(), NAIFSPK, []source{firstSource, secondSource}, c.hearing(t.Context()), func(ctx context.Context, q question) error {
			for range 3 {
				over := q.waiting()

				time.Sleep(29 * time.Second)
				over()
				time.Sleep(time.Hour)
			}

			if ctx.Err() != nil {
				t.Errorf("a source that took 29 s each time was left: %v", context.Cause(ctx))
			}

			over := q.waiting()
			defer over()

			time.Sleep(31 * time.Second)

			if ctx.Err() == nil || q.mirror {
				t.Errorf("a source that takes 31 s is not left; asked %s", q.host())
			}

			return nil
		})
		if err != nil {
			t.Errorf("ask = %v", err)
		}
	})
}

// TestAHostThatIsLeftFailedForWantOfTime: that is an attempt like any other that took
// too long, so the host is asked again when the other one has not the file.
func TestAHostThatIsLeftFailedForWantOfTime(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		c := NewClient()

		ep, _ := c.Lookup(NAIFSPK)
		ep.Timeout = 30 * time.Second
		c.SetEndpoint(ep)

		asked := 0

		err := c.ask(t.Context(), t.Context(), NAIFSPK, []source{firstSource, secondSource}, c.hearing(t.Context()), func(ctx context.Context, q question) error {
			if q.mirror {
				return &sourceError{error: fs.ErrNotExist, final: true}
			}

			asked++

			over := q.waiting()
			defer over()

			time.Sleep(31 * time.Second)

			if ctx.Err() != nil {
				return &sourceError{error: context.Cause(ctx)}
			}

			return nil
		})
		if err != nil || asked != 2 {
			t.Errorf("ask = %v after %d questions to the first host, want its file at the second", err, asked)
		}
	})
}

// TestAHostHasTheTimeThatTheOtherIsBusy: there is no other one to turn to before that
// can be asked again.
func TestAHostHasTheTimeThatTheOtherIsBusy(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		answers, ends time.Duration // the second host, and the call
	}{
		"and answers":      {31 * time.Second, 31 * time.Second},
		"and is as silent": {time.Hour, 10 * time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				c := NewClient()

				ep, _ := c.Lookup(NAIFSPK)
				ep.Timeout = 30 * time.Second
				c.SetEndpoint(ep)

				began, busy := time.Now(), true

				err := c.ask(t.Context(), t.Context(), NAIFSPK, []source{firstSource, secondSource}, c.hearing(t.Context()), func(ctx context.Context, q question) error {
					if !q.mirror {
						if busy {
							busy = false

							return &sourceError{error: q.heard(ctx, busyForError("600"))}
						}

						return nil
					}

					over := q.waiting()
					defer over()

					select {
					case <-time.After(tc.answers):
						return nil
					case <-ctx.Done():
						return &sourceError{error: q.heard(ctx, &url.Error{Op: "Head", URL: q.base, Err: context.Cause(ctx)})}
					}
				})
				if took := time.Since(began); err != nil || took != tc.ends {
					t.Errorf("ask = %v after %v, want the file after %v", err, took, tc.ends)
				}
			})
		})
	}
}

// TestASilentHostIsLeftForTheNextThatIsFree: of three, the one that was asked first
// is asked again first, and then says nothing. The last one can be asked after a
// minute, and the second only after ten.
func TestASilentHostIsLeftForTheNextThatIsFree(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		c := NewClient()

		ep, _ := c.Lookup(NAIFSPK)
		ep.Timeout = 30 * time.Second
		c.SetEndpoint(ep)

		third := source{base: "https://third.invalid/", name: "file", mirror: true}
		busy := map[string]string{firstSource.base: "1", secondSource.base: "600", third.base: "60"}
		began := time.Now()

		var gave string

		err := c.ask(t.Context(), t.Context(), NAIFSPK, []source{firstSource, secondSource, third}, c.hearing(t.Context()), func(ctx context.Context, q question) error {
			if after, first := busy[q.base]; first {
				delete(busy, q.base)

				return &sourceError{error: q.heard(ctx, busyForError(after))}
			}

			if q.base != firstSource.base {
				gave = q.host()

				return nil
			}

			over := q.waiting()
			defer over()

			<-ctx.Done()

			return &sourceError{error: q.heard(ctx, &url.Error{Op: "Head", URL: q.base, Err: context.Cause(ctx)})}
		})
		if took := time.Since(began); err != nil || gave != third.host() || took != time.Minute {
			t.Errorf("ask = %v, with the file of %q after %v, want that of %q after a minute", err, gave, took, third.host())
		}
	})
}

// TestFileMirrorsOnRecord: a mirror of files is asked over TLS for names of its own
// in one directory, and only where a file cannot change. A file it has under
// another name has its hash on record, or nothing would say that it is the same.
func TestFileMirrorsOnRecord(t *testing.T) {
	t.Parallel()

	found := 0

	for _, ep := range NewClient().Endpoints() {
		if ep.Kind != KindFile {
			continue
		}

		hosts := append(make([]string, 0, 1+len(ep.Mirrors)), hostOf(ep.URL))

		for _, m := range ep.Mirrors {
			found++

			if ep.Mutable {
				t.Errorf("%s is Mutable and has the mirror %s, which cannot say what is current", ep.ID, m.URL)
			}

			if !strings.HasPrefix(m.URL, "https://") || !strings.HasSuffix(m.URL, "/") {
				t.Errorf("%s has the mirror %s, want an https:// directory", ep.ID, m.URL)
			}

			if slices.Contains(hosts, hostOf(m.URL)) {
				t.Errorf("%s has the host of %s twice", ep.ID, m.URL)
			}

			hosts = append(hosts, hostOf(m.URL))

			if m.Serves != nil && len(m.Serves) == 0 {
				t.Errorf("%s has the mirror %s, which lists nothing and is never asked", ep.ID, m.URL)
			}

			for name, there := range m.Serves {
				if ep.Files != nil && !slices.Contains(ep.Files, name) {
					t.Errorf("%s has a mirror of %s, which is not one of its files", ep.ID, name)
				}

				if name != there && ep.SHA256[name] == "" {
					t.Errorf("%s has a mirror of %s that calls it %s, and no hash on record", ep.ID, name, there)
				}
			}
		}
	}

	if found == 0 {
		t.Error("no file has a mirror, so this test checks nothing")
	}
}

// TestSourcesOfAFile: its own host first, then each mirror that has it.
func TestSourcesOfAFile(t *testing.T) {
	t.Parallel()

	ep := Endpoint{URL: "https://own.invalid/", Mirrors: []Mirror{
		{URL: "https://all.invalid/"},
		{URL: "https://some.invalid/", Serves: map[string]string{"a": "A"}},
		{URL: "https://none.invalid/", Serves: map[string]string{}},
	}}

	for name, want := range map[string][]source{
		"a": {{"https://own.invalid/", "a", false}, {"https://all.invalid/", "a", true}, {"https://some.invalid/", "A", true}},
		"b": {{"https://own.invalid/", "b", false}, {"https://all.invalid/", "b", true}},
	} {
		if got := sourcesOf(ep, name); !slices.Equal(got, want) {
			t.Errorf("sourcesOf %s = %v, want %v", name, got, want)
		}
	}
}

// TestTheDustMapsMirror: NERSC has both hemispheres under names of its own.
func TestTheDustMapsMirror(t *testing.T) {
	t.Parallel()

	ep, _ := NewClient().Lookup(SFDDustMap)

	for name, want := range map[string]string{
		"2902710": "https://portal.nersc.gov/cfs/cosmo/data/dust/v0_1/maps/SFD_i100_4096_ngp.fits",
		"2902711": "https://portal.nersc.gov/cfs/cosmo/data/dust/v0_1/maps/SFD_i100_4096_sgp.fits",
	} {
		if from := sourcesOf(ep, name); len(from) != 2 || from[1].base+from[1].name != want {
			t.Errorf("%s can be asked for at %v, want its own host and %s", name, from, want)
		}
	}
}
