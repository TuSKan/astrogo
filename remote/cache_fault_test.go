package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/internal/testutil"
	"github.com/TuSKan/astrogo/remote/file"
)

// errCacheFault is what faultCache's injected failures return.
var errCacheFault = errors.New("injected cache fault")

// faultWritten is when these tests' objects were written: the time plays no
// part in what they test.
var faultWritten = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// faultCaches maps a cachefault:// URL's host to the faultCache it opens.
var faultCaches sync.Map

// registerFaultCaches registers the cachefault scheme, once per test binary:
// registering a scheme twice panics.
var registerFaultCaches = sync.OnceFunc(func() {
	file.Register("cachefault", func(u *url.URL) (fs.FS, error) {
		fc, ok := faultCaches.Load(u.Host)
		if !ok {
			return nil, fs.ErrNotExist
		}

		return fc.(*faultCache), nil //nolint:forcetypeassert // only *faultCache is ever stored
	})
})

// faultCache is a local cache directory that fails where a test says: listing
// a directory, describing an entry or a name, opening, creating or removing a
// name, or creating the lock.
type faultCache struct {
	inner fs.FS

	mu         sync.Mutex
	readDirs   map[string]int   // listings of each directory so far
	failListAt map[string]int   // fail a directory's nth listing, from 1; -1 fails every one
	missingDir map[string]bool  // report the directory as absent
	infoErr    map[string]error // what Info of a name returns
	statTakes  map[string]time.Duration
	statErr    map[string]error
	openErr    map[string]error
	createErr  map[string]error
	removeErr  map[string]error
	exclErr    error
}

// testHosts counts the hosts that testHost gave.
var testHosts atomic.Int64

// testHost is the host of a URL for t alone, another one in every run of t: what
// a mem:// one holds, or was registered under it, stays, and a later run under
// -count would find that of the first.
func testHost(t *testing.T) string {
	t.Helper()

	name := strings.NewReplacer("/", "-", "_", "-").Replace(strings.ToLower(t.Name()))

	return fmt.Sprintf("%s-%d", name, testHosts.Add(1))
}

// newFaultCache returns a client over a faultCache wrapping a fresh
// directory, and that directory's OS path.
func newFaultCache(ctx context.Context, t *testing.T) (c *Client, fc *faultCache, dir string) {
	t.Helper()
	registerFaultCaches()

	dir = t.TempDir()

	inner, err := OpenFS(ctx, testutil.FileURL(t, dir))
	if err != nil {
		t.Fatal(err)
	}

	fc = &faultCache{
		inner:      inner,
		readDirs:   map[string]int{},
		failListAt: map[string]int{},
		missingDir: map[string]bool{},
		infoErr:    map[string]error{},
		statTakes:  map[string]time.Duration{},
		statErr:    map[string]error{},
		openErr:    map[string]error{},
		createErr:  map[string]error{},
		removeErr:  map[string]error{},
	}

	host := testHost(t)
	faultCaches.Store(host, fc)

	c = NewClient()
	c.SetDataDir("cachefault://" + host)

	return c, fc, dir
}

func (f *faultCache) Stat(name string) (fs.FileInfo, error) {
	time.Sleep(f.statTakes[name])

	if err := f.statErr[name]; err != nil {
		return nil, err
	}

	//nolint:wrapcheck // a test double passing the inner filesystem's answer through
	return fs.Stat(f.inner, name)
}

func (f *faultCache) Open(name string) (fs.File, error) {
	if err := f.openErr[name]; err != nil {
		return nil, err
	}

	//nolint:wrapcheck // a test double passing the inner filesystem's answer through
	return f.inner.Open(name)
}

func (f *faultCache) ReadDir(name string) ([]fs.DirEntry, error) {
	f.mu.Lock()
	f.readDirs[name]++
	n, at, missing := f.readDirs[name], f.failListAt[name], f.missingDir[name]
	f.mu.Unlock()

	switch {
	case missing:
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrNotExist}
	case at == -1 || at == n:
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: errCacheFault}
	}

	entries, err := fs.ReadDir(f.inner, name)
	for i, e := range entries {
		entries[i] = faultEntry{e, f.infoErr[path.Join(name, e.Name())]}
	}

	return entries, err //nolint:wrapcheck // a test double passing the inner filesystem's answer through
}

func (f *faultCache) Create(name string) (io.WriteCloser, error) {
	if err := f.createErr[name]; err != nil {
		return nil, err
	}

	//nolint:wrapcheck,forcetypeassert // a test double over a local filesystem, which creates
	return f.inner.(file.CreateFS).Create(name)
}

func (f *faultCache) Remove(name string) error {
	if err := f.removeErr[name]; err != nil {
		return err
	}

	//nolint:wrapcheck,forcetypeassert // a test double over a local filesystem, which removes
	return f.inner.(file.RemoveFS).Remove(name)
}

func (f *faultCache) CreateExcl(name string) (io.WriteCloser, error) {
	if f.exclErr != nil {
		return nil, f.exclErr
	}

	//nolint:wrapcheck,forcetypeassert // a test double over a local filesystem, which creates exclusively
	return f.inner.(file.CreateExclFS).CreateExcl(name)
}

// faultEntry is a directory entry whose Info fails with err, when set.
type faultEntry struct {
	fs.DirEntry

	err error
}

func (e faultEntry) Info() (fs.FileInfo, error) {
	if e.err != nil {
		return nil, e.err
	}

	//nolint:wrapcheck // a test double passing the inner entry's answer through
	return e.DirEntry.Info()
}

// TestCacheContentsOfACacheWithNoRoot: a cache whose root does not exist yet
// holds nothing, and lists nothing.
func TestCacheContentsOfACacheWithNoRoot(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	c, fc, _ := newFaultCache(ctx, t)
	fc.missingDir["."] = true

	if got, err := c.CacheContents(ctx); err != nil || len(got) != 0 {
		t.Errorf("CacheContents = %+v, err %v, want nothing", got, err)
	}
}

// TestCacheContentsReportsWhatItCannotList: a directory that cannot be listed,
// or an entry that cannot be described, fails the listing rather than leaving
// part of the cache out of a total. An entry removed between the listing and
// its description is simply gone.
func TestCacheContentsReportsWhatItCannotList(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	c, fc, dir := newFaultCache(ctx, t)
	putCached(t, dir, "jpl/de440s.bsp", 5, faultWritten)
	putCached(t, dir, "jpl/de442.bsp", 7, faultWritten)

	fc.infoErr["jpl/de440s.bsp"] = fs.ErrNotExist

	got, err := c.CacheContents(ctx)
	if err != nil || len(got) != 1 || got[0].Key != "jpl/de442.bsp" {
		t.Errorf("with an entry gone before its Info: %+v, err %v, want jpl/de442.bsp alone", got, err)
	}

	fc.infoErr["jpl/de440s.bsp"] = errCacheFault

	if got, err := c.CacheContents(ctx); !errors.Is(err, errCacheFault) {
		t.Errorf("with an entry that cannot be described: %+v, err %v, want the fault", got, err)
	}

	delete(fc.infoErr, "jpl/de440s.bsp")
	fc.failListAt["jpl"] = -1

	if got, err := c.CacheContents(ctx); !errors.Is(err, errCacheFault) {
		t.Errorf("with a directory that cannot be listed: %+v, err %v, want the fault", got, err)
	}
}

// TestEvictCachedReportsWhatItCannotDo: a key whose directory cannot be
// listed, before the lock or under it, whose lock cannot be created, or one of
// whose files cannot be removed, is an error naming the cause. The files that
// could be removed are.
func TestEvictCachedReportsWhatItCannotDo(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	const key = "iers/finals2000A.data"

	for name, setup := range map[string]func(*faultCache){
		"listing before the lock": func(fc *faultCache) { fc.failListAt["iers"] = 1 },
		"listing under the lock":  func(fc *faultCache) { fc.failListAt["iers"] = 2 },
		"creating the lock":       func(fc *faultCache) { fc.exclErr = errCacheFault },
		"removing the ETag":       func(fc *faultCache) { fc.removeErr[key+file.SourceETagSuffix] = errCacheFault },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, fc, dir := newFaultCache(ctx, t)
			putCached(t, dir, key, 4, faultWritten)
			putCached(t, dir, key+file.SourceETagSuffix, 2, faultWritten)
			setup(fc)

			if err := c.EvictCached(ctx, key); !errors.Is(err, errCacheFault) {
				t.Errorf("EvictCached: %v, want the fault", err)
			}

			if name == "removing the ETag" {
				if got := filesUnder(t, dir); len(got) != 1 || got[0] != key+file.SourceETagSuffix {
					t.Errorf("left %v, want only the ETag that could not be removed", got)
				}
			}
		})
	}
}
