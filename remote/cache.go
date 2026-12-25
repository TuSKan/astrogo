package remote

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"time"

	"github.com/TuSKan/astrogo/remote/file"
)

// CachedObject is one object in the cache, with what downloading and
// recording it left beside it.
type CachedObject struct {
	// Key names the object within the cache, as [GetFile] returns it: the
	// endpoint's prefix ([CacheDir]) and the object's name.
	Key string

	// Size is the bytes the cache holds for Key: the object and what lies
	// beside it, a recorded ETag, a lock, an interrupted download's partial
	// body. The Sizes of all objects add up to the whole cache.
	Size int64

	// ModTime is when the object was written to the cache, by [GetFile] or
	// [WriteFile]. Reading it changes nothing, so this is not when it was last
	// used. For a Partial object it is the newest of what lies there.
	ModTime time.Time

	// Partial reports that only what a download leaves on the way is cached
	// under Key: the partial body of one that was interrupted, which the next
	// GetFile resumes if the source still serves the same file, or of one still
	// running. There is no complete object.
	Partial bool
}

// CacheContents lists every object in the cache ([DataDirURL]), sorted by key.
// Each bookkeeping object, a recorded ETag, a download lock or a partial body,
// is counted with the object it belongs to rather than listed on its own.
//
// It reads the cache's listing and opens nothing. A cache whose backend cannot
// list, such as an http:// one, is reported as an error; an empty or
// not-yet-created cache lists nothing.
func CacheContents(ctx context.Context) ([]CachedObject, error) {
	return Default().CacheContents(ctx)
}

// CacheContents lists every object in this client's cache. See the
// package-level [CacheContents].
func (c *Client) CacheContents(ctx context.Context) ([]CachedObject, error) {
	fsys, err := c.DataDir(ctx)
	if err != nil {
		return nil, err
	}

	byKey := make(map[string]*CachedObject)

	walk := func(name string, d fs.DirEntry, err error) error {
		switch {
		case err != nil && name == "." && errors.Is(err, fs.ErrNotExist):
			return fs.SkipAll
		case err != nil:
			return err
		case d.IsDir():
			return nil
		}

		info, err := d.Info()
		if errors.Is(err, fs.ErrNotExist) {
			// Removed since the directory was listed: a download finishing, or
			// an eviction.
			return nil
		}

		if err != nil {
			return err //nolint:wrapcheck // wrapped once below, with what was being listed
		}

		key := file.StagingOwner(name)

		obj, ok := byKey[key]
		if !ok {
			obj = &CachedObject{Key: key, Partial: true}
			byKey[key] = obj
		}

		obj.Size += info.Size()

		switch {
		case name == key:
			obj.Partial = false
			obj.ModTime = info.ModTime()
		case obj.Partial && info.ModTime().After(obj.ModTime):
			obj.ModTime = info.ModTime()
		}

		return nil
	}

	if err := fs.WalkDir(file.WithContext(ctx, fsys), ".", walk); err != nil {
		return nil, fmt.Errorf("remote: list the cache %s: %w", c.DataDirURL(), err)
	}

	out := make([]CachedObject, 0, len(byKey))
	for _, obj := range byKey {
		out = append(out, *obj)
	}

	slices.SortFunc(out, func(a, b CachedObject) int { return cmp.Compare(a.Key, b.Key) })

	return out, nil
}

// EvictCached removes key from the cache ([DataDirURL]), with everything that
// lies beside it: a recorded ETag, and an interrupted download's partial body.
// key is a [CachedObject.Key] from [CacheContents], or a key [GetFile]
// returned. The next GetFile of it fetches it again.
//
// A key a download is writing at that moment, in this process or another, is
// refused with [ErrCacheBusy], and nothing is removed: EvictCached does not
// wait for a download, which can run for minutes. A download lock older than
// 30 minutes is taken to be a crashed process's and does not stop it.
//
// A key with nothing cached under it reports [fs.ErrNotExist], and one that
// is not a valid cache key, or names a bookkeeping object rather than the
// object it belongs to, [fs.ErrInvalid]. A reader that opened the object
// before it was removed can go on reading it.
func EvictCached(ctx context.Context, key string) error {
	return Default().EvictCached(ctx, key)
}

// EvictCached removes key from this client's cache. See the package-level
// [EvictCached].
func (c *Client) EvictCached(ctx context.Context, key string) error {
	if !fs.ValidPath(key) || key == "." || file.StagingOwner(key) != key {
		return fmt.Errorf("remote: evict %q: %w", key, fs.ErrInvalid)
	}

	fsys, err := c.DataDir(ctx)
	if err != nil {
		return err
	}

	// Looked for before the lock is taken, since taking it writes beside key:
	// evicting what was never cached must leave nothing behind.
	names, err := cachedUnder(ctx, fsys, key)
	if err != nil {
		return fmt.Errorf("remote: evict %s: %w", key, err)
	}

	if len(names) == 0 {
		return fmt.Errorf("remote: evict %s: %w", key, fs.ErrNotExist)
	}

	release, ok, err := file.TryLock(ctx, fsys, key)
	if err != nil {
		return fmt.Errorf("remote: evict %s: %w", key, err)
	}

	if !ok {
		return fmt.Errorf("remote: evict %s: %w", key, ErrCacheBusy)
	}

	defer release()

	// Listed again under the lock: a download may have finished in between.
	if names, err = cachedUnder(ctx, fsys, key); err != nil {
		return fmt.Errorf("remote: evict %s: %w", key, err)
	}

	lock := key + ".lock"

	var errs []error

	for _, name := range names {
		if name == lock {
			continue // TryLock's own, removed by release
		}

		if err := file.Remove(ctx, fsys, name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}

	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("remote: evict %s: %w", key, err)
	}

	return nil
}

// cachedUnder lists the names in fsys that belong to key: the object and its
// bookkeeping. A directory that does not exist holds none.
func cachedUnder(ctx context.Context, fsys FS, key string) ([]string, error) {
	dir := path.Dir(key)

	entries, err := fs.ReadDir(file.WithContext(ctx, fsys), dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("list %s: %w", dir, err)
	}

	var names []string

	for _, e := range entries {
		if name := path.Join(dir, e.Name()); !e.IsDir() && file.StagingOwner(name) == key {
			names = append(names, name)
		}
	}

	return names, nil
}
