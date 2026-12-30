package file

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

// What a download that did not finish leaves behind, and what the next one makes
// of it (#1385).

// errRefused is a validator's.
var errRefused = errors.New("refused")

// partialCacheKey is the cache key these tests download to.
const partialCacheKey = "jpl/de440s.bsp"

// errCrash is every operation on a [crashFS] after its last one.
var errCrash = errors.New("the process is gone")

// crashFS is the filesystem of a process that dies: it is changed mutations
// times, and after that nothing works. written is called after every change.
type crashFS struct {
	fs.FS

	state *crashState
}

type crashState struct {
	mutations int
	died      bool // something was asked of it after the last change
	written   func()
}

func (c crashFS) WithContext(ctx context.Context) fs.FS {
	return crashFS{WithContext(ctx, c.FS), c.state}
}

func (c crashFS) Open(name string) (fs.File, error) {
	if c.dead() {
		return nil, errCrash
	}

	return c.FS.Open(name) //nolint:wrapcheck // a test double passing the inner filesystem's answer through
}

func (c crashFS) Remove(name string) error {
	//nolint:forcetypeassert // a test double over a filesystem that removes
	return c.step(func() error { return c.FS.(RemoveFS).Remove(name) })
}

func (c crashFS) Create(name string) (io.WriteCloser, error) {
	if c.dead() {
		return nil, errCrash
	}

	w, err := c.FS.(CreateFS).Create(name) //nolint:forcetypeassert // a test double over a filesystem that creates

	return crashWriter{w, c}, err //nolint:wrapcheck // a test double passing the inner filesystem's answer through
}

// dead reports whether the process has made its last change.
func (c crashFS) dead() bool {
	c.state.died = c.state.died || c.state.mutations == 0

	return c.state.died
}

// step is one change to the filesystem.
func (c crashFS) step(change func() error) error {
	if c.dead() {
		return errCrash
	}

	c.state.mutations--

	defer c.state.written()

	return change()
}

// crashWriter is a write whose Close is the change.
type crashWriter struct {
	io.WriteCloser

	fsys crashFS
}

func (w crashWriter) Close() error {
	err := w.fsys.step(w.WriteCloser.Close)
	if errors.Is(err, errCrash) {
		abort(w.WriteCloser) // nothing of it is ever seen, but the test's own handle
	}

	return err
}

func (w crashWriter) Abort() error {
	//nolint:wrapcheck,forcetypeassert // a test double over a writer that aborts
	return w.WriteCloser.(AbortWriter).Abort()
}

// backends opens an empty filesystem of each kind the cache can be on.
var backends = map[string]func(t *testing.T) fs.FS{
	"file": func(t *testing.T) fs.FS {
		t.Helper()

		fsys, err := OpenFS(mustLocalURL(t, t.TempDir()))
		if err != nil {
			t.Fatalf("OpenFS: %v", err)
		}

		return fsys
	},
	"mem": func(*testing.T) fs.FS { return &memFS{store: &memStore{objects: map[string]memObject{}}} },
}

// put writes an object.
func put(t *testing.T, fsys fs.FS, key string, content []byte) {
	t.Helper()

	if err := WriteFile(t.Context(), fsys, key, bytes.NewReader(content)); err != nil {
		t.Fatalf("write %s: %v", key, err)
	}
}

// held is the object at key, or nil when there is none.
func held(t *testing.T, fsys fs.FS, key string) []byte {
	t.Helper()

	b, err := fs.ReadFile(fsys, key)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("read %s: %v", key, err)
	}

	return b
}

// cutAfter is a body that gives b and is then cut off.
func cutAfter(b []byte) io.Reader {
	return io.MultiReader(bytes.NewReader(b), iotest.ErrReader(io.ErrUnexpectedEOF))
}

// TestACrashMixesNoTwoVersions kills a download before each of the changes it
// makes to the cache, in turn, and has the next process take up what is left.
//
// Whatever that is, a partial beside a tag must be of the version the tag names,
// since the next download goes on from it with that version's bytes. And one
// that can be gone on with must have its tag, or it was kept for nothing.
func TestACrashMixesNoTwoVersions(t *testing.T) {
	t.Parallel()

	versions := map[string][]byte{
		"v1": bytes.Repeat([]byte("1"), 1000),
		"v2": bytes.Repeat([]byte("2"), 900),
		"":   bytes.Repeat([]byte("3"), 800), // which nothing proves the same twice
	}

	pKey := PartialKey(partialCacheKey)

	consistent := func(t *testing.T, fsys fs.FS) {
		t.Helper()

		partial, recorded := held(t, fsys, pKey), string(held(t, fsys, pKey+SourceETagSuffix))
		if len(partial) == 0 {
			return
		}

		for tag, body := range versions {
			if body[0] == partial[0] && recorded != tag {
				t.Fatalf("a partial of the version %q beside the tag %q", tag, recorded)
			}
		}
	}

	// How a download starts: from what is there, as remote.GetFile's does, or
	// from the start whatever is there, as that of a source that cannot seek.
	starts := map[string]func(t *testing.T, fsys fs.FS, tag string, body []byte, cut bool) error{
		"on": download,
		"over": func(t *testing.T, fsys fs.FS, tag string, body []byte, cut bool) error {
			t.Helper()

			return downloadFrom(t, fsys, tag, body, 0, cut)
		},
	}

	for backend, open := range backends {
		for start, downloads := range starts {
			for tag, body := range versions {
				for _, cut := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s/going %s from v1 with %q/cut=%v", backend, start, tag, cut), func(t *testing.T) {
						t.Parallel()

						for mutations, died := 0, true; died; mutations++ {
							for next := range versions {
								fsys := open(t)
								put(t, fsys, pKey, versions["v1"][:300])
								put(t, fsys, pKey+SourceETagSuffix, []byte("v1"))

								state := &crashState{mutations: mutations, written: func() { consistent(t, fsys) }}

								_ = downloads(t, crashFS{fsys, state}, tag, body, cut)
								died = state.died

								if !died && mutations == 0 {
									t.Fatal("a download that changed nothing in the cache")
								}

								// The next process, which the source may well serve
								// the old version again.
								if err := download(t, fsys, next, versions[next], false); err != nil {
									t.Fatalf("after a crash at change %d, the next download, of %q: %v", mutations, next, err)
								}

								if got := held(t, fsys, partialCacheKey); !bytes.Equal(got, versions[next]) {
									t.Fatalf("after a crash at change %d, the cache holds %.20q..., not %q", mutations, got, next)
								}

								if left := held(t, fsys, pKey); left != nil {
									t.Fatalf("after a crash at change %d, %d bytes of partial are left", mutations, len(left))
								}
							}
						}
					})
				}
			}
		}
	}
}

// download gets body, the version tag names, as remote.GetFile does:
// from where the last one got to, and only 200 bytes of it when cut.
func download(t *testing.T, fsys fs.FS, tag string, body []byte, cut bool) error {
	t.Helper()

	offset, err := ResumePoint(t.Context(), fsys, partialCacheKey, tag)
	if err != nil {
		return err
	}

	return downloadFrom(t, fsys, tag, body, int(offset), cut)
}

func downloadFrom(t *testing.T, fsys fs.FS, tag string, body []byte, offset int, cut bool) error {
	t.Helper()

	rest := io.Reader(bytes.NewReader(body[min(offset, len(body)):]))
	if cut {
		rest = cutAfter(body[min(offset, len(body)):min(offset+200, len(body))])
	}

	return StageAndPromote(t.Context(), fsys, partialCacheKey, rest, int64(offset), tag, nil)
}

// TestADownloadCutOffIsGoneOnWithIfItHasATag: what a cut-off transfer leaves.
func TestADownloadCutOffIsGoneOnWithIfItHasATag(t *testing.T) {
	t.Parallel()

	body := payload(1000)
	pKey := PartialKey(partialCacheKey)

	for name, tc := range map[string]struct {
		tag    string
		resume bool
	}{
		"a tag":  {`"3f-5e"`, true},
		"no tag": {"", false},
	} {
		for backend, open := range backends {
			t.Run(name+"/"+backend, func(t *testing.T) {
				t.Parallel()

				fsys := open(t)

				// Each attempt gets 200 bytes further, or as far as the last.
				for attempt := 1; attempt <= 3; attempt++ {
					if err := download(t, fsys, tc.tag, body, true); !errors.Is(err, io.ErrUnexpectedEOF) {
						t.Fatalf("attempt %d: %v, want io.ErrUnexpectedEOF", attempt, err)
					}

					want := body[:200*attempt]
					if !tc.resume {
						want = nil
					}

					if got := held(t, fsys, pKey); !bytes.Equal(got, want) {
						t.Fatalf("attempt %d left %d bytes, want %d of the file", attempt, len(got), len(want))
					}

					if got := held(t, fsys, partialCacheKey); got != nil {
						t.Fatalf("attempt %d cached %d bytes", attempt, len(got))
					}
				}

				if err := download(t, fsys, tc.tag, body, false); err != nil {
					t.Fatalf("the last attempt: %v", err)
				}

				if got := held(t, fsys, partialCacheKey); !bytes.Equal(got, body) {
					t.Errorf("the cache holds %d bytes that are not the file", len(got))
				}

				for _, key := range []string{pKey, pKey + SourceETagSuffix} {
					if left := held(t, fsys, key); left != nil {
						t.Errorf("%s is left", key)
					}
				}
			})
		}
	}
}

// TestADownloadCutOffBeforeItBeganLeavesNoPartial, which would be one of no
// bytes.
func TestADownloadCutOffBeforeItBeganLeavesNoPartial(t *testing.T) {
	t.Parallel()

	fsys := backends["file"](t)

	err := StageAndPromote(t.Context(), fsys, partialCacheKey, cutAfter(nil), 0, "v1", nil)
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("StageAndPromote = %v, want io.ErrUnexpectedEOF", err)
	}

	// Nor its ETag, which would be listed as a download that was interrupted.
	for _, key := range []string{PartialKey(partialCacheKey), PartialKey(partialCacheKey) + SourceETagSuffix} {
		if there, err := Exists(t.Context(), fsys, key); there || err != nil {
			t.Errorf("Exists(%s) = %v, %v, want false", key, there, err)
		}
	}
}

// TestASourceIsAskedBeforeTheCacheIsTouched: a partial can be gigabytes, and to
// go on from it is to copy it. A source that has nothing to give is not worth
// that, nor what an earlier download left.
func TestASourceIsAskedBeforeTheCacheIsTouched(t *testing.T) {
	t.Parallel()

	pKey := PartialKey(partialCacheKey)

	for _, offset := range []int64{0, 4} {
		inner := backends["mem"](t)
		put(t, inner, pKey, []byte("0123"))
		put(t, inner, pKey+SourceETagSuffix, []byte("v1"))

		state := &crashState{} // which dies of the first thing it is asked

		// A read that gives nothing, not even an error, is not the answer yet.
		reads := 0
		body := readerFunc(func([]byte) (int, error) {
			if reads++; reads == 1 {
				return 0, nil
			}

			return 0, &statusError{code: http.StatusServiceUnavailable}
		})

		err := StageAndPromote(t.Context(), crashFS{inner, state}, partialCacheKey, body, offset, "v1", nil)
		if !errors.Is(err, ErrHTTPStatus) || state.died {
			t.Errorf("from %d: %v, with the cache used: %v, want the source's 503 and an unused cache", offset, err, state.died)
		}
	}
}

// TestAPartialThatIsCompleteIsNotCopied to add nothing to it.
func TestAPartialThatIsCompleteIsNotCopied(t *testing.T) {
	t.Parallel()

	inner := backends["mem"](t)
	put(t, inner, PartialKey(partialCacheKey), []byte("0123"))
	put(t, inner, PartialKey(partialCacheKey)+SourceETagSuffix, []byte("v1"))

	var written []string

	fsys := strictFS{FS: inner, open: map[string]int{}, closed: func(name string) { written = append(written, name) }}

	if err := download(t, fsys, "v1", []byte("0123"), false); err != nil {
		t.Fatalf("a download of nothing more: %v", err)
	}

	if got := string(held(t, inner, partialCacheKey)); got != "0123" || !slices.Equal(written, []string{partialCacheKey}) {
		t.Errorf("the cache holds %q after writing %q, want the partial promoted and nothing else written", got, written)
	}
}

// TestADownloadItsCallerEndedDoesNotCopyThePartial, whose bytes are kept
// already.
func TestADownloadItsCallerEndedDoesNotCopyThePartial(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())

	inner := backends["mem"](t)
	put(t, inner, PartialKey(partialCacheKey), []byte("0123"))
	put(t, inner, PartialKey(partialCacheKey)+SourceETagSuffix, []byte("v1"))

	body := strings.NewReader("45")
	ended := readerFunc(func(p []byte) (int, error) {
		cancel()

		return body.Read(p)
	})

	if err := StageAndPromote(ctx, inner, partialCacheKey, ended, 4, "v1", nil); !errors.Is(err, context.Canceled) {
		t.Errorf("StageAndPromote = %v, want context.Canceled", err)
	}

	if got := string(held(t, inner, PartialKey(partialCacheKey))); got != "0123" {
		t.Errorf("the partial is %q, want the old one", got)
	}
}

// TestAPartialIsRemovedOnlyAtTheWordOfItsSource: of one that was asked for the
// bytes after it, and in a call that is not over, whose reason can be what the
// source of another file said.
func TestAPartialIsRemovedOnlyAtTheWordOfItsSource(t *testing.T) {
	t.Parallel()

	pKey := PartialKey(partialCacheKey)

	for name, tc := range map[string]struct {
		offset int64
		gives  string // before it fails
		ended  bool   // by the caller, then
		left   string
	}{
		"asked to go on":                         {offset: 4, left: ""},
		"asked to go on, and gives some":         {offset: 4, gives: "45", left: ""},
		"asked for the start":                    {offset: 0, left: "0123"},
		"asked to go on, but ended":              {offset: 4, ended: true, left: "0123"},
		"asked to go on, gives some, then ended": {offset: 4, gives: "45", ended: true, left: "012345"},
	} {
		for says, err := range map[string]error{
			"changed":     errChanged,
			"too short":   errTooShort,
			"a wrong 206": &statusError{code: http.StatusPartialContent},
		} {
			t.Run(name+"/"+says, func(t *testing.T) {
				t.Parallel()

				ctx, end := context.WithCancel(t.Context())
				defer end()

				fsys := backends["mem"](t)
				put(t, fsys, pKey, []byte("0123"))
				put(t, fsys, pKey+SourceETagSuffix, []byte("v1"))

				body := io.MultiReader(strings.NewReader(tc.gives), readerFunc(func([]byte) (int, error) {
					if tc.ended {
						end()
					}

					return 0, err
				}))

				if got := StageAndPromote(ctx, fsys, partialCacheKey, body, tc.offset, "v1", nil); !errors.Is(got, err) {
					t.Errorf("StageAndPromote = %v, want %v", got, err)
				}

				if got := string(held(t, fsys, pKey)); got != tc.left {
					t.Errorf("the partial is %q, want %q", got, tc.left)
				}
			})
		}
	}
}

// TestAPartialThatIsNotWhatItWasIsNotGoneOnWith: one that ends before the byte
// the source was asked for, and one that cannot be read.
func TestAPartialThatIsNotWhatItWasIsNotGoneOnWith(t *testing.T) {
	t.Parallel()

	pKey := PartialKey(partialCacheKey)

	for _, unread := range []string{"", pKey} {
		inner := backends["mem"](t)
		put(t, inner, pKey, []byte("01"))
		put(t, inner, pKey+SourceETagSuffix, []byte("v1"))

		fsys := strictFS{FS: inner, open: map[string]int{}, unread: unread}

		err := StageAndPromote(t.Context(), fsys, partialCacheKey, strings.NewReader("456789"), 4, "v1", nil)
		if err == nil || errors.Is(err, errHeld) != (unread != "") {
			t.Errorf("StageAndPromote over a partial that cannot be read (%q) = %v", unread, err)
		}

		if got := held(t, inner, partialCacheKey); got != nil {
			t.Errorf("%q was cached", got)
		}

		if got := string(held(t, inner, pKey)); got != "01" {
			t.Errorf("the partial is %q, want the old one", got)
		}

		// What cannot be looked at is not taken for nothing, which would have it
		// written over.
		if n, err := ResumePoint(t.Context(), fsys, partialCacheKey, "v1"); unread != "" && (n != 0 || !errors.Is(err, errHeld)) {
			t.Errorf("ResumePoint = %d, %v, want errHeld", n, err)
		}
	}
}

// TestADownloadIsKeptUnderItsOwnTagAlone: a lock is honored for 30 minutes, so
// two downloads that take longer can overlap. When both are cut off, the bytes of
// one must not come to lie beside the tag of the other.
func TestADownloadIsKeptUnderItsOwnTagAlone(t *testing.T) {
	t.Parallel()

	older, newer := bytes.Repeat([]byte("1"), 1000), bytes.Repeat([]byte("2"), 1000)
	pKey := PartialKey(partialCacheKey)

	for backend, open := range backends {
		for _, offset := range []int{0, 100} {
			t.Run(fmt.Sprintf("%s/from %d", backend, offset), func(t *testing.T) {
				t.Parallel()

				fsys := open(t)

				if offset > 0 {
					put(t, fsys, pKey, older[:offset])
					put(t, fsys, pKey+SourceETagSuffix, []byte("v1"))
				}

				overtaken := readerFunc(func([]byte) (int, error) {
					if err := download(t, fsys, "v2", newer, true); !errors.Is(err, io.ErrUnexpectedEOF) {
						t.Errorf("the second download: %v, want io.ErrUnexpectedEOF", err)
					}

					return 0, io.ErrUnexpectedEOF
				})

				body := io.MultiReader(bytes.NewReader(older[offset:500]), overtaken)
				if err := StageAndPromote(t.Context(), fsys, partialCacheKey, body, int64(offset), "v1", nil); !errors.Is(err, io.ErrUnexpectedEOF) {
					t.Errorf("the first download: %v, want io.ErrUnexpectedEOF", err)
				}

				if got, tag := held(t, fsys, pKey), string(held(t, fsys, pKey+SourceETagSuffix)); !bytes.Equal(got, newer[:200]) || tag != "v2" {
					t.Errorf("%d bytes, %.10q..., are left under the tag %q, want the second's 200", len(got), got, tag)
				}
			})
		}
	}
}

// TestADownloadCutOffInItsFirstBytesEndsThere: an error can come with bytes, and
// a source that is read after it may give bytes of another version.
func TestADownloadCutOffInItsFirstBytesEndsThere(t *testing.T) {
	t.Parallel()

	fsys := seedFS(t, PartialKey(partialCacheKey), []byte("0123"))
	put(t, fsys, PartialKey(partialCacheKey)+SourceETagSuffix, []byte("v1"))

	reads := 0
	body := readerFunc(func(p []byte) (int, error) {
		if reads++; reads > 1 {
			return 0, io.EOF
		}

		return copy(p, "45"), io.ErrUnexpectedEOF
	})

	err := StageAndPromote(t.Context(), fsys, partialCacheKey, body, 4, "v1", nil)
	if !errors.Is(err, io.ErrUnexpectedEOF) || reads != 1 {
		t.Errorf("StageAndPromote = %v after %d reads, want io.ErrUnexpectedEOF after one", err, reads)
	}

	if got := string(held(t, fsys, PartialKey(partialCacheKey))); got != "012345" {
		t.Errorf("the partial is %q, want all 6 bytes", got)
	}
}

// TestADownloadThatCannotBePromoted fails, and is kept for the next attempt.
func TestADownloadThatCannotBePromoted(t *testing.T) {
	t.Parallel()

	inner := backends["mem"](t)
	fsys := strictFS{FS: inner, failing: partialCacheKey, open: map[string]int{}}

	if err := download(t, fsys, "v1", []byte("0123"), false); !errors.Is(err, errHeld) {
		t.Errorf("a download whose promotion fails: %v, want errHeld", err)
	}

	if n, err := ResumePoint(t.Context(), inner, partialCacheKey, "v1"); n != 4 || err != nil {
		t.Errorf("ResumePoint = %d, %v, want all 4 bytes", n, err)
	}
}

// TestADownloadWhoseETagCannotBeRecordedIsNotStaged: its partial would say
// nothing of its version.
func TestADownloadWhoseETagCannotBeRecordedIsNotStaged(t *testing.T) {
	t.Parallel()

	inner := backends["mem"](t)
	fsys := strictFS{FS: inner, failing: PartialKey(partialCacheKey) + SourceETagSuffix, open: map[string]int{}}

	if err := download(t, fsys, "v1", payload(1000), true); !errors.Is(err, errHeld) {
		t.Errorf("a download whose ETag cannot be recorded: %v, want errHeld", err)
	}

	if got := held(t, inner, PartialKey(partialCacheKey)); got != nil {
		t.Errorf("%d bytes of partial were staged", len(got))
	}
}

// TestACheckIsBoundToItsCaller, so that one that reads gigabytes ends with it.
func TestACheckIsBoundToItsCaller(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	err := StageAndPromote(ctx, strictFS{FS: backends["mem"](t), open: map[string]int{}}, partialCacheKey,
		strings.NewReader("0123"), 0, "v1", func(fsys fs.FS, _ string) error {
			cancel()

			return fsys.(strictFS).ctx.Err() //nolint:forcetypeassert // the filesystem given above
		})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("a check whose caller has gone = %v, want context.Canceled", err)
	}
}

// TestAPartialOfAnEarlierAstrogoIsNotGoneOnWith: it kept one of any source, under
// what [ETag] gives, which for a server is never what [ResumeTag] gives.
func TestAPartialOfAnEarlierAstrogoIsNotGoneOnWith(t *testing.T) {
	t.Parallel()

	modified := time.Date(2013, 6, 19, 14, 47, 30, 0, time.UTC)

	for _, etag := range []string{`"v1"`, `W/"v1"`, "v1", `"`, ""} {
		info := httpInfo{size: 1000, modTime: modified, header: http.Header{
			"Etag": {etag}, "Date": {"Wed, 01 Jul 2026 00:00:00 GMT"},
		}}

		fsys := seedFS(t, PartialKey(partialCacheKey), payload(100))
		put(t, fsys, PartialKey(partialCacheKey)+SourceETagSuffix, []byte(ETag(info)))

		if n, err := ResumePoint(t.Context(), fsys, partialCacheKey, ResumeTag(info)); n != 0 || err != nil {
			t.Errorf("ResumePoint with the ETag header %s = %d, %v, want 0", etag, n, err)
		}
	}
}

// TestAPartialUnderNoTagIsNotGoneOnWith, also for a source that has none either: two
// of them are no more alike than two others.
func TestAPartialUnderNoTagIsNotGoneOnWith(t *testing.T) {
	t.Parallel()

	fsys := seedFS(t, PartialKey(partialCacheKey), payload(100))

	if n, err := ResumePoint(t.Context(), fsys, partialCacheKey, ""); n != 0 || err != nil {
		t.Errorf("ResumePoint = %d, %v, want 0", n, err)
	}
}

// TestAResumedDownloadThatFails keeps the partial or removes it by what failed:
// the transfer, or the partial itself.
func TestAResumedDownloadThatFails(t *testing.T) {
	t.Parallel()

	const tag = "v1"

	pKey := PartialKey(partialCacheKey)

	for name, tc := range map[string]struct {
		body  string // what the source sends of "456789"
		ends  error  // and how it stops, nil for its end
		check error
		is    error
		left  string // of the partial, which was "0123"
	}{
		"cut off":                  {body: "45", ends: io.ErrUnexpectedEOF, is: io.ErrUnexpectedEOF, left: "012345"},
		"cut off before it began":  {ends: io.ErrUnexpectedEOF, is: io.ErrUnexpectedEOF, left: "0123"},
		"out of service":           {ends: &statusError{code: http.StatusServiceUnavailable}, is: ErrHTTPStatus, left: "0123"},
		"redirected to nowhere":    {ends: &statusError{code: http.StatusFound}, is: ErrHTTPStatus, left: "0123"},
		"not there yet":            {ends: &statusError{code: http.StatusAccepted}, is: ErrHTTPStatus, left: "0123"},
		"not there":                {ends: &statusError{code: http.StatusNotFound}, is: fs.ErrNotExist, left: "0123"},
		"another range":            {ends: &statusError{code: http.StatusPartialContent}, is: ErrHTTPStatus},
		"no such range":            {ends: &statusError{code: http.StatusRequestedRangeNotSatisfiable}, is: ErrHTTPStatus},
		"another version":          {ends: errChanged, is: errChanged},
		"another version, later":   {body: "45", ends: errChanged, is: errChanged},
		"refused by the validator": {body: "456789", check: errRefused, is: errRefused},
	} {
		for backend, open := range backends {
			t.Run(name+"/"+backend, func(t *testing.T) {
				t.Parallel()

				fsys := open(t)
				put(t, fsys, partialCacheKey, []byte("cached before"))
				put(t, fsys, pKey, []byte("0123"))
				put(t, fsys, pKey+SourceETagSuffix, []byte(tag))

				body := io.Reader(strings.NewReader(tc.body))
				if tc.ends != nil {
					body = io.MultiReader(body, iotest.ErrReader(tc.ends))
				}

				err := StageAndPromote(t.Context(), fsys, partialCacheKey, body, 4, tag,
					func(fs.FS, string) error { return tc.check })
				if !errors.Is(err, tc.is) {
					t.Fatalf("StageAndPromote = %v, want %v", err, tc.is)
				}

				if got := string(held(t, fsys, pKey)); got != tc.left {
					t.Errorf("the partial is %q, want %q", got, tc.left)
				}

				if got := string(held(t, fsys, pKey+SourceETagSuffix)); (got == tag) != (tc.left != "") {
					t.Errorf("the partial's ETag is %q beside the partial %q", got, tc.left)
				}

				if got := string(held(t, fsys, partialCacheKey)); got != "cached before" {
					t.Errorf("the copy cached before is %q", got)
				}
			})
		}
	}
}

// TestADownloadItsCallerEndedKeepsWhatArrived: a canceled or timed-out context
// stops the transfer, and not the writing down of what it brought.
func TestADownloadItsCallerEndedKeepsWhatArrived(t *testing.T) {
	t.Parallel()

	const tag = "v1"

	body := payload(1000)

	for backend, open := range backends {
		t.Run("while it ran/"+backend, func(t *testing.T) {
			t.Parallel()

			fsys := open(t)
			ctx, cancel := context.WithCancel(t.Context())

			ended := readerFunc(func([]byte) (int, error) {
				cancel()

				return 0, ctx.Err()
			})

			err := StageAndPromote(ctx, fsys, partialCacheKey, io.MultiReader(bytes.NewReader(body[:600]), ended), 0, tag, nil)
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("StageAndPromote = %v, want context.Canceled", err)
			}

			if n, err := ResumePoint(t.Context(), fsys, partialCacheKey, tag); n != 600 || err != nil {
				t.Errorf("ResumePoint = %d, %v, want 600", n, err)
			}
		})

		t.Run("while it was checked/"+backend, func(t *testing.T) {
			t.Parallel()

			fsys := open(t)
			ctx, cancel := context.WithCancel(t.Context())

			err := StageAndPromote(ctx, fsys, partialCacheKey, bytes.NewReader(body), 0, tag, func(fs.FS, string) error {
				cancel()

				return ctx.Err()
			})
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("StageAndPromote = %v, want context.Canceled", err)
			}

			if n, err := ResumePoint(t.Context(), fsys, partialCacheKey, tag); n != 1000 || err != nil {
				t.Errorf("ResumePoint = %d, %v, want 1000", n, err)
			}
		})

		t.Run("before it began/"+backend, func(t *testing.T) {
			t.Parallel()

			fsys := open(t)
			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			unread := readerFunc(func([]byte) (int, error) {
				t.Error("the source was read")

				return 0, io.EOF
			})

			if err := StageAndPromote(ctx, fsys, partialCacheKey, unread, 0, tag, nil); !errors.Is(err, context.Canceled) {
				t.Errorf("StageAndPromote = %v, want context.Canceled", err)
			}
		})
	}
}

// TestAPartialIsOnTheDiskBeforeItHasItsName: a power cut can leave a file with its
// name and its length and without its bytes, and the next download would go on
// from that. A partial that does not get to the disk is not kept.
func TestAPartialIsOnTheDiskBeforeItHasItsName(t *testing.T) {
	t.Parallel()

	pKey := PartialKey(partialCacheKey)

	for _, fault := range []error{nil, errHeld} {
		var did []string

		inner := backends["mem"](t)
		fsys := strictFS{
			FS: inner, open: map[string]int{},
			synced: func(name string) error {
				did = append(did, "sync "+name)

				return fault
			},
			closed: func(name string) { did = append(did, "close "+name) },
		}

		err := download(t, fsys, "v1", payload(1000), true)
		if !errors.Is(err, io.ErrUnexpectedEOF) || !errors.Is(err, cmp.Or(fault, io.ErrUnexpectedEOF)) {
			t.Errorf("a download cut off, with the disk's error %v: %v", fault, err)
		}

		want := []string{"close " + pKey + SourceETagSuffix, "sync " + pKey, "close " + pKey}
		if fault != nil {
			want = want[:2]
		}

		if !slices.Equal(did, want) {
			t.Errorf("with the disk's error %v, the cache was asked to %q, want %q", fault, did, want)
		}
	}

	// The cache's own backend can do that, and reports what the disk says.
	w, err := backends["file"](t).(CreateFS).Create(pKey) //nolint:forcetypeassert // the local backend creates
	if err != nil {
		t.Fatal(err)
	}

	disk, ok := w.(interface{ Sync() error })
	if !ok {
		t.Fatalf("a %T has no Sync", w)
	}

	if err := errors.Join(disk.Sync(), w.Close()); err != nil {
		t.Errorf("Sync and Close: %v", err)
	}

	if err := disk.Sync(); !errors.Is(err, fs.ErrClosed) {
		t.Errorf("Sync of a closed file = %v, want fs.ErrClosed", err)
	}
}

// strictFS is a filesystem that needs the bound context to the last, as one
// over a network would, and does not replace a file that is open. The one named
// failing cannot be written, and the one named unread not opened.
type strictFS struct {
	fs.FS

	ctx     context.Context //nolint:containedctx // as the backends'
	failing string
	unread  string
	open    map[string]int
	// closed, when set, is told the name of each file written, and synced that of
	// each that is to be on the disk.
	closed func(name string)
	synced func(name string) error
}

func (s strictFS) WithContext(ctx context.Context) fs.FS {
	s.FS, s.ctx = WithContext(ctx, s.FS), ctx

	return s
}

func (s strictFS) Open(name string) (fs.File, error) {
	if name == s.unread {
		return nil, &fs.PathError{Op: "open", Path: name, Err: errHeld}
	}

	f, err := s.FS.Open(name)
	if err != nil {
		return nil, err //nolint:wrapcheck // a test double passing the inner filesystem's answer through
	}

	s.open[name]++

	return strictFile{f, func() { s.open[name]-- }}, nil
}

func (s strictFS) Create(name string) (io.WriteCloser, error) {
	w, err := s.FS.(CreateFS).Create(name) //nolint:forcetypeassert // a test double over a filesystem that creates

	return strictWriter{w, s, name}, err //nolint:wrapcheck // a test double passing the inner filesystem's answer through
}

func (s strictFS) Remove(name string) error {
	if err := s.ctx.Err(); err != nil {
		return err //nolint:wrapcheck // a test double
	}

	//nolint:wrapcheck,forcetypeassert // a test double over a filesystem that removes
	return s.FS.(RemoveFS).Remove(name)
}

type strictFile struct {
	fs.File

	closed func()
}

func (f strictFile) Close() error {
	f.closed()

	return f.File.Close() //nolint:wrapcheck // a test double passing the inner file's answer through
}

type strictWriter struct {
	io.WriteCloser

	fsys strictFS
	name string
}

func (w strictWriter) Sync() error {
	if w.fsys.synced == nil {
		return nil
	}

	return w.fsys.synced(w.name)
}

func (w strictWriter) Close() error {
	err := w.fsys.ctx.Err()
	if w.name == w.fsys.failing || w.fsys.open[w.name] > 0 {
		err = errHeld
	}

	if err != nil {
		abort(w.WriteCloser)

		return err
	}

	if w.fsys.closed != nil {
		defer w.fsys.closed(w.name)
	}

	return w.WriteCloser.Close() //nolint:wrapcheck // a test double passing the inner writer's answer through
}

// TestADownloadItsCallerEndedIsWrittenDownWithoutIt: on a backend that takes the
// context's end for the write's.
func TestADownloadItsCallerEndedIsWrittenDownWithoutIt(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	fsys := strictFS{FS: backends["mem"](t), open: map[string]int{}}

	ended := readerFunc(func([]byte) (int, error) {
		cancel()

		return 0, ctx.Err()
	})

	err := StageAndPromote(ctx, fsys, partialCacheKey, io.MultiReader(strings.NewReader("0123"), ended), 0, "v1", nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("StageAndPromote = %v, want context.Canceled", err)
	}

	if n, err := ResumePoint(t.Context(), fsys, partialCacheKey, "v1"); n != 4 || err != nil {
		t.Errorf("ResumePoint = %d, %v, want 4", n, err)
	}

	// Nor does the next one replace the partial while it still reads it.
	if err := download(t, fsys, "v1", []byte("0123456789"), false); err != nil {
		t.Errorf("the next download: %v", err)
	}
}

// TestAPartialIsGoneAfterThePromotion, though the caller did not wait for that.
func TestAPartialIsGoneAfterThePromotion(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	inner := backends["mem"](t)
	fsys := strictFS{FS: inner, open: map[string]int{}, closed: func(name string) {
		if name == partialCacheKey {
			cancel()
		}
	}}

	if err := StageAndPromote(ctx, fsys, partialCacheKey, strings.NewReader("0123"), 0, "v1", nil); err != nil {
		t.Errorf("StageAndPromote = %v", err)
	}

	if got := held(t, inner, PartialKey(partialCacheKey)); got != nil {
		t.Errorf("the partial %q is left", got)
	}
}

// TestADownloadThatCannotBeWrittenPromotesNothing: least of all the partial it
// went on from, which is still there under the same name.
func TestADownloadThatCannotBeWrittenPromotesNothing(t *testing.T) {
	t.Parallel()

	inner := backends["mem"](t)
	put(t, inner, PartialKey(partialCacheKey), []byte("0123"))
	put(t, inner, PartialKey(partialCacheKey)+SourceETagSuffix, []byte("v1"))

	fsys := strictFS{FS: inner, failing: PartialKey(partialCacheKey), open: map[string]int{}}

	if err := download(t, fsys, "v1", []byte("0123456789"), false); !errors.Is(err, errHeld) {
		t.Errorf("a download whose partial does not close: %v, want errHeld", err)
	}

	if got := held(t, inner, partialCacheKey); got != nil {
		t.Errorf("%q was cached", got)
	}

	if got := string(held(t, inner, PartialKey(partialCacheKey))); got != "0123" {
		t.Errorf("the partial is %q, want the old one", got)
	}
}

// heldFS fails to remove a name as often as failures says.
type heldFS struct {
	fs.FS

	name     string
	err      error
	failures *int
}

func (h heldFS) WithContext(ctx context.Context) fs.FS {
	h.FS = WithContext(ctx, h.FS)

	return h
}

func (h heldFS) Create(name string) (io.WriteCloser, error) {
	//nolint:wrapcheck,forcetypeassert // a test double over a filesystem that creates
	return h.FS.(CreateFS).Create(name)
}

func (h heldFS) Remove(name string) error {
	if name == h.name && *h.failures > 0 {
		*h.failures--

		return &fs.PathError{Op: "remove", Path: name, Err: h.err}
	}

	//nolint:wrapcheck,forcetypeassert // a test double over a filesystem that removes
	return h.FS.(RemoveFS).Remove(name)
}

// TestAPartialThatCannotBeRemovedStaysWithItsOwnETag: a download of another
// version fails rather than put its ETag beside the old bytes.
func TestAPartialThatCannotBeRemovedStaysWithItsOwnETag(t *testing.T) {
	t.Parallel()

	pKey := PartialKey(partialCacheKey)

	for _, name := range []string{pKey, pKey + SourceETagSuffix} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			inner := seedFS(t, pKey, []byte("0123"))
			put(t, inner, pKey+SourceETagSuffix, []byte("v1"))

			failures := 100
			fsys := heldFS{FS: inner, name: name, err: errHeld, failures: &failures}

			if err := download(t, fsys, "v2", payload(1000), true); !errors.Is(err, errHeld) {
				t.Errorf("a download over what cannot be removed: %v, want errHeld", err)
			}

			partial, recorded := string(held(t, inner, pKey)), string(held(t, inner, pKey+SourceETagSuffix))
			if partial != "" && partial != "0123" || recorded != "v1" {
				t.Errorf("the cache holds the partial %q beside the ETag %q", partial, recorded)
			}
		})
	}
}

// TestAPartialHeldForAMomentIsWaitedFor: on Windows a virus scanner that reads
// what was just written keeps it from being removed.
func TestAPartialHeldForAMomentIsWaitedFor(t *testing.T) {
	t.Parallel()

	if len(renameRetryErrors) == 0 {
		t.Skip("no removal fails for being held open on this system")
	}

	pKey := PartialKey(partialCacheKey)

	for _, errno := range slices.Clone(renameRetryErrors) {
		inner := seedFS(t, pKey, []byte("0123"))
		put(t, inner, pKey+SourceETagSuffix, []byte("v1"))

		failures := 3
		body := payload(1000)

		if err := download(t, heldFS{FS: inner, name: pKey, err: errno, failures: &failures}, "v2", body, false); err != nil {
			t.Errorf("a download over a partial held for a moment: %v", err)
		}

		if got := held(t, inner, partialCacheKey); !bytes.Equal(got, body) {
			t.Errorf("the cache holds %d bytes that are not the file", len(got))
		}
	}
}

// TestStageAndPromoteNeedsAFilesystemToWriteTo on one that is read-only.
func TestStageAndPromoteNeedsAFilesystemToWriteTo(t *testing.T) {
	t.Parallel()

	err := StageAndPromote(t.Context(), shrunkFS{}, partialCacheKey, strings.NewReader("x"), 0, "v1", nil)
	if !errors.Is(err, ErrReadOnly) {
		t.Errorf("StageAndPromote = %v, want ErrReadOnly", err)
	}
}
