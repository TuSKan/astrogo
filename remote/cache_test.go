package remote

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/internal/testutil"
	"github.com/TuSKan/astrogo/remote/file"
)

// cacheClient returns a client whose cache is a fresh directory, and that
// directory's OS path, for writing and checking files the way another process
// would.
func cacheClient(t *testing.T) (c *Client, dir string) {
	t.Helper()

	dir = t.TempDir()
	c = NewClient()
	c.SetDataDir(testutil.FileURL(t, dir))

	return c, dir
}

// putCached writes name under dir with size bytes and modification time at.
func putCached(t *testing.T, dir, name string, size int, at time.Time) {
	t.Helper()

	p := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(p, []byte(strings.Repeat("x", size)), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.Chtimes(p, at, at); err != nil {
		t.Fatal(err)
	}
}

// filesUnder lists every file under dir as a slash-separated name, sorted.
func filesUnder(t *testing.T, dir string) []string {
	t.Helper()

	var names []string

	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}

		rel, relErr := filepath.Rel(dir, p)
		if relErr != nil {
			t.Fatal(relErr)
		}

		names = append(names, filepath.ToSlash(rel))

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	slices.Sort(names)

	return names
}

// TestCacheContentsCountsBookkeepingWithItsObject: every file under the cache
// is counted once, with the object it belongs to. An object's time is its own,
// not its sidecar's, and a partial download with no object is Partial, timed
// by the newest of what lies there.
func TestCacheContentsCountsBookkeepingWithItsObject(t *testing.T) {
	t.Parallel()

	c, dir := cacheClient(t)

	old := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	newer := old.Add(48 * time.Hour)

	putCached(t, dir, "jpl/planets/de440s.bsp", 100, old)
	putCached(t, dir, "iers/finals2000A.data", 50, old)
	putCached(t, dir, "iers/finals2000A.data.etag", 10, newer)
	putCached(t, dir, "jpl/planets/de441.bsp.part", 30, old)
	putCached(t, dir, "jpl/planets/de441.bsp.part.etag", 8, newer)
	putCached(t, dir, "jpl/planets/de441.bsp.part.astrogo-7-1.part", 5, old)
	putCached(t, dir, "top.csv", 3, old)

	got, err := c.CacheContents(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	want := []CachedObject{
		{Key: "iers/finals2000A.data", Size: 60, ModTime: old},
		{Key: "jpl/planets/de440s.bsp", Size: 100, ModTime: old},
		{Key: "jpl/planets/de441.bsp", Size: 43, ModTime: newer, Partial: true},
		{Key: "top.csv", Size: 3, ModTime: old},
	}

	if len(got) != len(want) {
		t.Fatalf("CacheContents = %+v, want %+v", got, want)
	}

	var total int64

	for i := range want {
		total += got[i].Size

		if got[i].Key != want[i].Key || got[i].Size != want[i].Size || got[i].Partial != want[i].Partial ||
			!got[i].ModTime.Equal(want[i].ModTime) {
			t.Errorf("object %d = %+v, want %+v", i, got[i], want[i])
		}
	}

	if total != 100+50+10+30+8+5+3 {
		t.Errorf("sizes add up to %d, want every byte under the cache, 206", total)
	}
}

// TestCacheContentsOfAnEmptyCache: a cache with nothing in it lists nothing,
// whether its directory is empty or was never created.
func TestCacheContentsOfAnEmptyCache(t *testing.T) {
	t.Parallel()

	c, _ := cacheClient(t)

	if got, err := c.CacheContents(context.Background()); err != nil || len(got) != 0 {
		t.Errorf("empty cache: %+v, err %v", got, err)
	}

	missing := NewClient()
	missing.SetDataDir(testutil.FileURL(t, t.TempDir()) + "never-made/?create_dir=true")

	if got, err := missing.CacheContents(context.Background()); err != nil || len(got) != 0 {
		t.Errorf("uncreated cache: %+v, err %v", got, err)
	}
}

// TestEvictCachedRemovesTheObjectAndItsBookkeeping removes an object with its
// recorded ETag, partial body, the partial's ETag and a crashed write's
// staging, and leaves its neighbors, including one whose name starts with it.
func TestEvictCachedRemovesTheObjectAndItsBookkeeping(t *testing.T) {
	t.Parallel()

	c, dir := cacheClient(t)
	at := time.Now()

	for _, name := range []string{
		"iers/finals2000A.data",
		"iers/finals2000A.data.etag",
		"iers/finals2000A.data.part",
		"iers/finals2000A.data.part.etag",
		"iers/finals2000A.data.astrogo-99-1.part",
		"iers/finals2000A.data.bak",
		"iers/finals2000A.dataset",
		"jpl/finals2000A.data",
	} {
		putCached(t, dir, name, 4, at)
	}

	if err := c.EvictCached(context.Background(), "iers/finals2000A.data"); err != nil {
		t.Fatal(err)
	}

	want := []string{"iers/finals2000A.data.bak", "iers/finals2000A.dataset", "jpl/finals2000A.data"}
	if got := filesUnder(t, dir); !slices.Equal(got, want) {
		t.Errorf("after EvictCached: %v, want %v", got, want)
	}
}

// TestEvictCachedRefusesADownloadInProgress: while a download holds the key's
// lock, in this process or as another process's lock object, eviction is
// refused with ErrCacheBusy and removes nothing. Once the lock is released, or
// is past the 30 minutes no download holds one, the key is evicted, the lock
// object included.
func TestEvictCachedRefusesADownloadInProgress(t *testing.T) {
	t.Parallel()

	c, dir := cacheClient(t)
	ctx := context.Background()

	const key = "jpl/planets/de440s.bsp"

	putCached(t, dir, key+".part", 64, time.Now())

	fsys, err := c.DataDir(ctx)
	if err != nil {
		t.Fatal(err)
	}

	release, err := file.AcquireLock(ctx, fsys, key, 0)
	if err != nil {
		t.Fatal(err)
	}

	if err := c.EvictCached(ctx, key); !errors.Is(err, ErrCacheBusy) {
		t.Errorf("while this process downloads: %v, want ErrCacheBusy", err)
	}

	release()

	if got := filesUnder(t, dir); !slices.Equal(got, []string{key + ".part"}) {
		t.Fatalf("a refused eviction changed the cache: %v", got)
	}

	// Another process's download: its lock object, fresh, then stale.
	putCached(t, dir, key+".lock", 0, time.Now())

	if err := c.EvictCached(ctx, key); !errors.Is(err, ErrCacheBusy) {
		t.Errorf("while another process downloads: %v, want ErrCacheBusy", err)
	}

	putCached(t, dir, key+".lock", 0, time.Now().Add(-31*time.Minute))

	if err := c.EvictCached(ctx, key); err != nil {
		t.Fatalf("with a crashed process's lock: %v", err)
	}

	if got := filesUnder(t, dir); len(got) != 0 {
		t.Errorf("after evicting past a stale lock: %v, want nothing", got)
	}
}

// TestEvictCachedOfWhatIsNotCached reports fs.ErrNotExist and writes nothing:
// no lock, and no directory for the key's prefix.
func TestEvictCachedOfWhatIsNotCached(t *testing.T) {
	t.Parallel()

	c, dir := cacheClient(t)
	putCached(t, dir, "iers/finals2000A.data", 4, time.Now())

	for _, key := range []string{"jpl/planets/de440s.bsp", "iers/other.data"} {
		if err := c.EvictCached(context.Background(), key); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("EvictCached(%q): %v, want fs.ErrNotExist", key, err)
		}
	}

	if got := filesUnder(t, dir); !slices.Equal(got, []string{"iers/finals2000A.data"}) {
		t.Errorf("evicting nothing changed the cache: %v", got)
	}

	if _, err := os.Stat(filepath.Join(dir, "jpl")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("evicting nothing made a directory: %v", err)
	}
}

// TestEvictCachedRefusesWhatIsNotACacheKey: an invalid path, the cache's root,
// and a bookkeeping name are refused with fs.ErrInvalid before the cache is
// touched.
func TestEvictCachedRefusesWhatIsNotACacheKey(t *testing.T) {
	t.Parallel()

	c, dir := cacheClient(t)
	putCached(t, dir, "jpl/de440s.bsp.part", 4, time.Now())

	for _, key := range []string{"", ".", "../de440s.bsp", "/jpl/de440s.bsp", "jpl//de440s.bsp",
		"jpl/de440s.bsp.part", "jpl/de440s.bsp.lock", "iers/finals2000A.data.etag"} {
		if err := c.EvictCached(context.Background(), key); !errors.Is(err, fs.ErrInvalid) {
			t.Errorf("EvictCached(%q): %v, want fs.ErrInvalid", key, err)
		}
	}

	if got := filesUnder(t, dir); !slices.Equal(got, []string{"jpl/de440s.bsp.part"}) {
		t.Errorf("refused keys changed the cache: %v", got)
	}
}

// TestCacheContentsAndEvictCachedAfterGetFile runs both over what GetFile
// itself leaves: a Mutable endpoint's object and its recorded ETag are one
// object, eviction leaves nothing, and the next GetFile fetches it again.
func TestCacheContentsAndEvictCachedAfterGetFile(t *testing.T) {
	t.Parallel()

	c, dir := cacheClient(t)
	ctx := context.Background()

	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "finals2000A.all"), []byte("bulletin"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := c.SetURL(IERSFinals2000A, testutil.FileURL(t, src)); err != nil {
		t.Fatal(err)
	}

	fetch := func() string {
		t.Helper()

		_, key, err := c.GetFile(ctx, IERSFinals2000A, "finals2000A.all", WithCacheName("finals2000A.data"))
		if err != nil {
			t.Fatal(err)
		}

		return key
	}

	key := fetch()

	if got := filesUnder(t, dir); !slices.Equal(got, []string{key, key + file.SourceETagSuffix}) {
		t.Fatalf("GetFile of a Mutable endpoint left %v, want the object and its ETag", got)
	}

	objects, err := c.CacheContents(ctx)
	if err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(filepath.Join(dir, filepath.FromSlash(key+file.SourceETagSuffix)))
	if err != nil {
		t.Fatal(err)
	}

	if len(objects) != 1 || objects[0].Key != key || objects[0].Size != int64(len("bulletin"))+info.Size() || objects[0].Partial {
		t.Errorf("CacheContents = %+v, want %s alone, %d bytes with its ETag", objects, key, int64(len("bulletin"))+info.Size())
	}

	if err := c.EvictCached(ctx, objects[0].Key); err != nil {
		t.Fatal(err)
	}

	if got := filesUnder(t, dir); len(got) != 0 {
		t.Fatalf("after EvictCached: %v, want nothing", got)
	}

	if again := fetch(); again != key {
		t.Errorf("fetched again under %q, want %q", again, key)
	}

	if got := filesUnder(t, dir); !slices.Equal(got, []string{key, key + file.SourceETagSuffix}) {
		t.Errorf("after fetching again: %v", got)
	}
}

// TestCacheContentsAndEvictCachedActOnTheDefaultClient: the package-level
// functions are the default client's.
func TestCacheContentsAndEvictCachedActOnTheDefaultClient(t *testing.T) {
	t.Cleanup(func() {
		SetDataDir("")
		Reset()
	})

	dir := t.TempDir()
	SetDataDir(testutil.FileURL(t, dir))
	putCached(t, dir, "openngc/NGC.csv", 7, time.Now())

	got, err := CacheContents(context.Background())
	if err != nil || len(got) != 1 || got[0].Key != "openngc/NGC.csv" || got[0].Size != 7 {
		t.Fatalf("CacheContents = %+v, err %v", got, err)
	}

	if err := EvictCached(context.Background(), "openngc/NGC.csv"); err != nil {
		t.Fatal(err)
	}

	if got := filesUnder(t, dir); len(got) != 0 {
		t.Errorf("after EvictCached: %v, want nothing", got)
	}
}

// TestCacheContentsAndEvictCachedReportAnUnopenableCache: a data directory
// that cannot be opened is an error from both, not an empty cache.
func TestCacheContentsAndEvictCachedReportAnUnopenableCache(t *testing.T) {
	t.Parallel()

	c := NewClient()
	c.SetDataDir("nosuchscheme://cache")

	if got, err := c.CacheContents(context.Background()); err == nil {
		t.Errorf("CacheContents = %+v, want an error", got)
	}

	if err := c.EvictCached(context.Background(), "openngc/NGC.csv"); err == nil {
		t.Error("EvictCached: nil, want an error")
	}
}
