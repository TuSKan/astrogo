package file_test

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/remote/file"
)

// The validator machinery, which decides two things that both cost a
// multi-gigabyte download when they are wrong: whether a cached object is still
// current, and whether a partial one can be resumed onto.
//
// It replaced gocloud's per-object metadata map, which io/fs has no equivalent
// of, so none of it is inherited behavior — all of it is new and all of it is
// load-bearing.

// stubInfo is an fs.FileInfo with whatever Sys and ModTime a case needs.
type stubInfo struct {
	size    int64
	modTime time.Time
	sys     any
}

func (s stubInfo) Name() string       { return "object.dat" }
func (s stubInfo) Size() int64        { return s.size }
func (s stubInfo) Mode() fs.FileMode  { return 0o444 }
func (s stubInfo) ModTime() time.Time { return s.modTime }
func (s stubInfo) IsDir() bool        { return false }
func (s stubInfo) Sys() any           { return s.sys }

// TestETagPrefersTheServersOwn walks the three answers, in the order the
// function tries them.
func TestETagPrefersTheServersOwn(t *testing.T) {
	t.Parallel()

	epoch := time.Unix(1_700_000_000, 0)

	strong := http.Header{}
	strong.Set("ETag", `"abc123"`)

	noTag := http.Header{}
	noTag.Set("Content-Type", "application/octet-stream")

	t.Run("a server ETag wins, unquoted", func(t *testing.T) {
		t.Parallel()

		got := file.ETag(stubInfo{size: 10, modTime: epoch, sys: strong})
		if got != "abc123" {
			t.Errorf("ETag = %q, want the server's %q with its quotes stripped", got, "abc123")
		}
	})

	t.Run("no server ETag synthesizes a weak one", func(t *testing.T) {
		t.Parallel()

		got := file.ETag(stubInfo{size: 10, modTime: epoch, sys: noTag})
		if got == "" {
			t.Fatal("ETag is empty although size and modification time are both known")
		}

		if !strings.HasPrefix(got, "W/") {
			t.Errorf("ETag = %q, want a W/ prefix marking it weak", got)
		}

		// It has to change when either input does, or it validates nothing.
		bigger := file.ETag(stubInfo{size: 11, modTime: epoch, sys: noTag})
		if bigger == got {
			t.Error("a different size produced the same validator")
		}

		later := file.ETag(stubInfo{size: 10, modTime: epoch.Add(time.Second), sys: noTag})
		if later == got {
			t.Error("a different modification time produced the same validator")
		}
	})

	t.Run("nothing to go on is empty, not a validator that matches itself", func(t *testing.T) {
		t.Parallel()

		if got := file.ETag(stubInfo{size: 10}); got != "" {
			t.Errorf("ETag = %q for a zero modification time, want \"\" — a validator built "+
				"from nothing would report unchanged for ever", got)
		}
	})
}

// TestETagIsWrittenAsItAlwaysWas: it is on record beside every cached copy that
// can go out of date, and one that is written otherwise has them all fetched
// again.
func TestETagIsWrittenAsItAlwaysWas(t *testing.T) {
	t.Parallel()

	for header, want := range map[string]string{
		"":        "W/10-1700000000000000000",
		`""`:      "W/10-1700000000000000000",
		`"abc"`:   "abc",
		"abc":     "abc",
		`W/"abc"`: `W/"abc`,
		`w/"abc"`: `w/"abc`,
	} {
		info := stubInfo{size: 10, modTime: time.Unix(1_700_000_000, 0), sys: http.Header{"Etag": {header}}}
		if got := file.ETag(info); got != want {
			t.Errorf("ETag of the header %s = %s, want %s", header, got, want)
		}
	}

	for want, mod := range map[string]time.Time{
		"W/10-0":                   time.Unix(0, 0),
		"W/10-1700000000123456700": time.Unix(1_700_000_000, 123_456_700),
	} {
		if got := file.ETag(stubInfo{size: 10, modTime: mod}); got != want {
			t.Errorf("ETag at %v = %s, want %s", mod, got, want)
		}
	}
}

// TestResumeTagIsAProof: what is kept of a download, and gone on with, is what
// has one.
func TestResumeTagIsAProof(t *testing.T) {
	t.Parallel()

	const (
		modified = "Wed, 19 Jun 2013 14:47:30 GMT"
		later    = "Thu, 20 Jun 2013 14:47:30 GMT" // by a day
		date     = "Wed, 01 Jul 2026 00:00:00 GMT"
	)

	dated := `"` + modified + `", 5257 bytes`

	for _, tc := range []struct {
		name                 string
		etag, modified, date string // the headers
		want                 string
	}{
		{"a strong ETag", `"3f-5e"`, "", "", `"3f-5e"`},
		{"a strong ETag, whatever the times", `"3f-5e"`, date, modified, `"3f-5e"`},
		{"a strong ETag, to the letter", `"3F-5e="`, "", "", `"3F-5e="`},
		{"a weak ETag", `W/"3f-5e"`, "", "", ""},
		{"a weak ETag, of digits", `W/"30-55"`, "", "", ""},
		{"a weak ETag, in lower case", `w/"3f-5e"`, "", "", ""},
		{"a weak ETag, beside a Last-Modified", `W/"3f-5e"`, modified, date, ""},
		{"an ETag without quotes", "3f-5e", "", "", ""},
		{"an ETag without quotes, beside a Last-Modified", "3f-5e", modified, date, ""},
		{"an ETag without its last quote", `"3f-5e`, "", "", ""},
		{"an ETag without its first quote", `3f-5e"`, "", "", ""},
		{"an ETag that is a quote", `"`, "", "", ""},
		{"an ETag of nothing", `""`, "", "", ""},
		{"an ETag of nothing, beside a Last-Modified", `""`, modified, date, ""},
		{"an ETag in two pairs of quotes", `"W/"3f-5e""`, "", "", ""},
		{"a Last-Modified", "", modified, date, dated},
		{"a Last-Modified in another format", "", "Wednesday, 19-Jun-13 14:47:30 GMT", date, dated},
		{"a Last-Modified, a day old", "", modified, later, dated},
		{"a Last-Modified, a day old less a second", "", modified, "Thu, 20 Jun 2013 14:47:29 GMT", ""},
		{"a Last-Modified, of this second", "", modified, modified, ""},
		{"a Last-Modified after the Date", "", date, modified, ""},
		{"a Last-Modified without a Date", "", modified, "", ""},
		{"a Last-Modified beside a Date that is none", "", modified, "yesterday", ""},
		{"a Last-Modified beside a Date in 9999", "", modified, "Fri, 31 Dec 9999 23:59:59 GMT", ""},
		{"a Last-Modified in 1601", "", "Mon, 01 Jan 1601 00:00:00 GMT", date, ""},
		{"a Last-Modified in 1970", "", "Thu, 01 Jan 1970 00:00:00 GMT", date, ""},
		{"a Last-Modified in 1980", "", "Tue, 01 Jan 1980 00:00:00 GMT", date, ""},
		{"a Last-Modified in 1994", "", "Sat, 01 Jan 1994 00:00:00 GMT", date, `"Sat, 01 Jan 1994 00:00:00 GMT", 5257 bytes`},
		{"a Last-Modified in 9999", "", "Fri, 31 Dec 9999 23:59:59 GMT", date, ""},
		{"no Last-Modified", "", "", date, ""},
		{"nothing", "", "", "", ""},
	} {
		info := stubInfo{size: 5257, sys: http.Header{"Etag": {tc.etag}, "Date": {tc.date}}}
		if tc.modified != "" {
			var err error
			if info.modTime, err = http.ParseTime(tc.modified); err != nil {
				t.Fatal(err)
			}
		}

		if got := file.ResumeTag(info); got != tc.want {
			t.Errorf("%s: ResumeTag = %s, want %s", tc.name, got, tc.want)
		}
	}

	// A cache can write its own time as the Date, here one two days after the
	// Last-Modified, and say beside it how old the answer is.
	for age, want := range map[string]string{
		"0": dated, "86400": dated, "86401": "", "2147483647": "", "18446744073709551615": "",
		"-1": "", "1.5": "", "a day": "", "0, 86401": "",
	} {
		header := http.Header{"Date": {"Fri, 21 Jun 2013 14:47:30 GMT"}, "Age": {age}}

		info := stubInfo{size: 5257, modTime: time.Date(2013, 6, 19, 14, 47, 30, 0, time.UTC), sys: header}
		if got := file.ResumeTag(info); got != want {
			t.Errorf("a Last-Modified in an answer of the Age %q: ResumeTag = %s, want %s", age, got, want)
		}
	}

	// A server's clock can be ahead of this one, but not by days.
	for ahead, want := range map[time.Duration]string{time.Minute: dated, 36 * time.Hour: ""} {
		header := http.Header{"Date": {time.Now().Add(ahead).UTC().Format(http.TimeFormat)}}

		info := stubInfo{size: 5257, modTime: time.Date(2013, 6, 19, 14, 47, 30, 0, time.UTC), sys: header}
		if got := file.ResumeTag(info); got != want {
			t.Errorf("a Last-Modified beside a Date %v ahead of now: ResumeTag = %s, want %s", ahead, got, want)
		}
	}

	second := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	for name, tc := range map[string]struct {
		mod  time.Time
		want string
	}{
		"a disk's time":                {second.Add(1_234_500), "W/5257-1767323045001234500"},
		"a disk's time, to the second": {second, ""},
		"no time":                      {time.Time{}, ""},
	} {
		if got := file.ResumeTag(stubInfo{size: 5257, modTime: tc.mod}); got != tc.want {
			t.Errorf("%s: ResumeTag = %s, want %s", name, got, tc.want)
		}
	}

	// The time is GMT in the tag, wherever it was read.
	there := time.Date(2013, 6, 19, 7, 47, 30, 0, time.FixedZone("PDT", -7*60*60))
	if got := file.ResumeTag(stubInfo{size: 5257, modTime: there, sys: http.Header{"Date": {date}}}); got != dated {
		t.Errorf("ResumeTag at %v = %s, want %s", there, got, dated)
	}
}

// TestResumeTagTellsVersionsApart by the size as well, since a file can be
// replaced by one that is given the same time.
func TestResumeTagTellsVersionsApart(t *testing.T) {
	t.Parallel()

	seen := map[string]stubInfo{}

	for _, info := range []stubInfo{
		{size: 5257, modTime: time.Date(2013, 6, 19, 14, 47, 30, 0, time.UTC)},
		{size: 5258, modTime: time.Date(2013, 6, 19, 14, 47, 30, 0, time.UTC)},
		{size: 5257, modTime: time.Date(2013, 6, 19, 14, 47, 31, 0, time.UTC)},
		{size: 5257, modTime: time.Date(2014, 6, 19, 14, 47, 30, 0, time.UTC)},
	} {
		info.sys = http.Header{"Date": {"Wed, 01 Jul 2026 00:00:00 GMT"}}

		tag := file.ResumeTag(info)
		if other, ok := seen[tag]; ok || tag == "" {
			t.Errorf("ResumeTag of %d bytes at %v = %q, that of %d bytes at %v", info.size, info.modTime, tag, other.size, other.modTime)
		}

		seen[tag] = info
	}
}

// TestETagReadsARealHTTPResponse is the other half: the stub above asserts the
// logic, this asserts that the HTTP backend actually puts its header where ETag
// looks for it. A correct function reading a header nobody supplies is worth
// nothing.
func TestETagReadsARealHTTPResponse(t *testing.T) {
	t.Parallel()

	const tag = `"deadbeef"`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("ETag", tag)
		w.Header().Set("Content-Length", "5")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	fsys, err := file.OpenFS(srv.URL + "/pub/")
	if err != nil {
		t.Fatal(err)
	}

	info, err := fs.Stat(fsys, "kernel.bsp")
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}

	if got := file.ETag(info); got != "deadbeef" {
		t.Errorf("ETag = %q, want %q — the backend is not exposing its header through Sys",
			got, "deadbeef")
	}
}

// TestRecordedETagRoundTrips covers the sidecar that replaced object metadata.
func TestRecordedETagRoundTrips(t *testing.T) {
	t.Parallel()

	fsys := newFS(t)

	const (
		key = "jpl/de440s.bsp"
		tag = "abc123"
	)

	if got := file.RecordedETag(t.Context(), fsys, key); got != "" {
		t.Errorf("an unrecorded key read back %q, want \"\"", got)
	}

	if err := file.WriteETag(t.Context(), fsys, key, tag); err != nil {
		t.Fatalf("WriteETag: %v", err)
	}

	if got := file.RecordedETag(t.Context(), fsys, key); got != tag {
		t.Errorf("RecordedETag = %q, want %q", got, tag)
	}

	// An empty tag writes nothing rather than an empty sidecar, so "no
	// validator" and "a validator that is the empty string" stay the same
	// answer and neither leaves a file behind.
	const other = "iers/finals2000A.data"

	if err := file.WriteETag(t.Context(), fsys, other, ""); err != nil {
		t.Fatalf("WriteETag with no tag: %v", err)
	}

	if _, err := fs.Stat(fsys, other+file.SourceETagSuffix); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("an empty ETag left a sidecar behind (%v)", err)
	}
}

// TestIsStagingNameRecognizesBookkeeping covers the predicate remote uses to
// tell its own scaffolding from a cached object when it walks a cache.
func TestIsStagingNameRecognizesBookkeeping(t *testing.T) {
	t.Parallel()

	for _, name := range []string{
		"jpl/de440s.bsp.lock",
		"jpl/de440s.bsp.part",
		"jpl/de440s.bsp.etag",
		"de440s.bsp.part",
	} {
		if !file.IsStagingName(name) {
			t.Errorf("IsStagingName(%q) = false, want true", name)
		}
	}

	for _, name := range []string{
		"jpl/de440s.bsp",
		"iers/finals2000A.data",
		"NGC.csv",
		// A name that merely contains a suffix rather than ending in one.
		"jpl/de440s.part.bsp",
	} {
		if file.IsStagingName(name) {
			t.Errorf("IsStagingName(%q) = true, want false — a real cached object", name)
		}
	}
}

// TestMemFSWritePath covers the in-memory backend's own writes.
//
// mem:// exists precisely because fstest.MapFS cannot be written to, so its
// write path being untested would leave the one thing it is for unverified.
func TestMemFSWritePath(t *testing.T) {
	t.Parallel()

	fsys, err := file.OpenFS("mem://writepath")
	if err != nil {
		t.Fatal(err)
	}

	xfs, ok := fsys.(file.CreateExclFS)
	if !ok {
		t.Fatal("mem:// does not implement CreateExclFS, so it cannot host the download lock")
	}

	// Exclusive create: the name is claimed the instant it succeeds, so a
	// second attempt loses.
	w, err := xfs.CreateExcl("cache.lock")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := xfs.CreateExcl("cache.lock"); !errors.Is(err, fs.ErrExist) {
		t.Errorf("a second CreateExcl gave %v, want fs.ErrExist", err)
	}

	if _, err := io.WriteString(w, "held"); err != nil {
		t.Fatal(err)
	}

	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	if got, err := fs.ReadFile(fsys, "cache.lock"); err != nil || string(got) != "held" {
		t.Errorf("the lock object reads back as (%q, %v), want %q", got, err, "held")
	}

	// Remove frees it.
	rfs, ok := fsys.(file.RemoveFS)
	if !ok {
		t.Fatal("mem:// does not implement RemoveFS")
	}

	if err := rfs.Remove("cache.lock"); err != nil {
		t.Fatalf("Remove: %v", err)
	}

	if err := rfs.Remove("cache.lock"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("removing a name twice gave %v, want fs.ErrNotExist", err)
	}

	// Abort on an exclusive create gives the name back, so an abandoned lock
	// attempt does not block every later acquirer until staleLockAge.
	w2, err := xfs.CreateExcl("cache.lock")
	if err != nil {
		t.Fatal(err)
	}

	aw, ok := w2.(file.AbortWriter)
	if !ok {
		t.Fatalf("%T does not implement AbortWriter", w2)
	}

	if err := aw.Abort(); err != nil {
		t.Fatalf("Abort: %v", err)
	}

	if _, err := fs.Stat(fsys, "cache.lock"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("after Abort the lock is still there (%v)", err)
	}

	// And Abort on a buffered write publishes nothing.
	cfs, ok := fsys.(file.CreateFS)
	if !ok {
		t.Fatal("mem:// does not implement CreateFS")
	}

	w3, err := cfs.Create("kernel.bsp")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := io.WriteString(w3, "half a kernel"); err != nil {
		t.Fatal(err)
	}

	abortable, ok := w3.(file.AbortWriter)
	if !ok {
		t.Fatalf("%T does not implement AbortWriter", w3)
	}

	if err := abortable.Abort(); err != nil {
		t.Fatalf("Abort: %v", err)
	}

	if err := w3.Close(); err != nil {
		t.Fatalf("Close after Abort: %v", err)
	}

	if got, err := fs.ReadFile(fsys, "kernel.bsp"); err == nil && len(got) != 0 {
		t.Errorf("an aborted write published %q", got)
	}
}

// TestMemFSHonorsItsContext covers ContextFS on the in-memory backend, which
// implements it for the same reason the local one does: a check with an
// exception is one nobody can rely on.
func TestMemFSHonorsItsContext(t *testing.T) {
	t.Parallel()

	fsys, err := file.OpenFS("mem://ctx")
	if err != nil {
		t.Fatal(err)
	}

	if err := file.WriteFile(t.Context(), fsys, "k.bsp", strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}

	bound, err := file.RequireContext(t.Context(), fsys)
	if err != nil {
		t.Fatalf("RequireContext: %v", err)
	}

	if _, err := fs.ReadFile(bound, "k.bsp"); err != nil {
		t.Fatalf("a bound filesystem cannot read: %v", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	dead, err := file.RequireContext(ctx, fsys)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := fs.ReadFile(dead, "k.bsp"); err == nil {
		t.Error("a canceled context still read from mem://")
	}
}

// TestMemDirCannotBeReadAsAFile pins the one thing an open directory must
// refuse. fs.File gives a directory a Read method it cannot honor, and
// returning zero bytes and io.EOF instead of an error would make a caller that
// mistook a prefix for an object see an empty file rather than a mistake.
func TestMemDirCannotBeReadAsAFile(t *testing.T) {
	t.Parallel()

	fsys, err := file.OpenFS("mem://dirread")
	if err != nil {
		t.Fatal(err)
	}

	if err := file.WriteFile(t.Context(), fsys, "kernels/de440s.bsp",
		strings.NewReader("bytes")); err != nil {
		t.Fatal(err)
	}

	d, err := fsys.Open("kernels")
	if err != nil {
		t.Fatalf("Open a directory: %v", err)
	}

	defer func() { _ = d.Close() }()

	if _, err := d.Read(make([]byte, 8)); !errors.Is(err, fs.ErrInvalid) {
		t.Errorf("reading a directory gave %v, want fs.ErrInvalid", err)
	}

	// It is still a directory in every other respect.
	info, err := d.Stat()
	if err != nil {
		t.Fatal(err)
	}

	if !info.IsDir() {
		t.Error("Stat on an open directory does not report a directory")
	}
}
