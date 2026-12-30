package dust

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"testing"

	"github.com/TuSKan/astrogo/internal/testutil"
	"github.com/TuSKan/astrogo/remote"
)

// errorPage is what a server answering with an error page under a 200 puts
// where a hemisphere should be.
const errorPage = "<html>503 Service Unavailable</html>"

// sfdCacheAndSource points remote.SFDDustMap's cache and source at fresh
// directories, for the rest of t. It returns the cache with the prefix the
// hemispheres are cached under, and the source.
func sfdCacheAndSource(t *testing.T) (cache remote.FS, prefix string, src remote.FS) {
	t.Helper()

	t.Cleanup(remote.Capture(remote.SFDDustMap).Restore)

	ctx := context.Background()

	remote.SetDataDir(testutil.FileURL(t, t.TempDir()))

	srcURL := testutil.FileURL(t, t.TempDir())
	if err := remote.SetURL(remote.SFDDustMap, srcURL); err != nil {
		t.Fatalf("SetURL: %v", err)
	}

	src, err := remote.OpenFS(ctx, srcURL)
	if err != nil {
		t.Fatalf("open source: %v", err)
	}

	cache, prefix, err = remote.CacheDir(ctx, remote.SFDDustMap)
	if err != nil {
		t.Fatalf("CacheDir: %v", err)
	}

	return cache, prefix, src
}

func put(t *testing.T, fsys remote.FS, key string, b []byte) {
	t.Helper()

	if err := remote.WriteFile(context.Background(), fsys, key, bytes.NewReader(b)); err != nil {
		t.Fatalf("write %s: %v", key, err)
	}
}

func isCached(t *testing.T, fsys remote.FS, key string) bool {
	t.Helper()

	_, err := fs.Stat(fsys, key)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Stat %s: %v", key, err)
	}

	return err == nil
}

// A source that serves anything but the hemisphere on record, a good map of
// something else included, is downloaded from once and never cached, and the next
// call is refused without downloading it again.
func TestSFDOpenRefusesAnotherFileThanTheMap(t *testing.T) {
	for name, body := range map[string][]byte{
		"an error page": []byte(errorPage),
		"another map":   hemisphereFITS(t, "1", [4]float64{1, 2, 3, 4}),
	} {
		t.Run(name, func(t *testing.T) {
			cache, prefix, src := sfdCacheAndSource(t)
			put(t, src, northFile, body)
			put(t, cache, prefix+southFile, hemisphereFITS(t, "-1", [4]float64{5, 6, 7, 8}))

			_, err := Open(context.Background())
			if !errors.Is(err, ErrSFD) || !errors.Is(err, remote.ErrDownloadFailed) || errors.Is(err, remote.ErrRejectedSource) {
				t.Fatalf("first Open: err %v, want ErrSFD and remote.ErrDownloadFailed", err)
			}

			if isCached(t, cache, prefix+northFile) {
				t.Error("a file that is not the map was cached")
			}

			if _, err := Open(context.Background()); !errors.Is(err, remote.ErrRejectedSource) {
				t.Fatalf("second Open, source unchanged: err %v, want remote.ErrRejectedSource", err)
			}
		})
	}
}

// Two hemispheres that are each a good map but not opposite ones are refused
// by Open, which reads both. Neither file is wrong on its own, so neither is
// removed: which one is mislabeled cannot be told from here.
func TestSFDOpenKeepsHemispheresItCannotBlame(t *testing.T) {
	cache, prefix, _ := sfdCacheAndSource(t)
	put(t, cache, prefix+northFile, hemisphereFITS(t, "-1", [4]float64{1, 2, 3, 4}))
	put(t, cache, prefix+southFile, hemisphereFITS(t, "-1", [4]float64{5, 6, 7, 8}))

	if _, err := Open(context.Background()); !errors.Is(err, ErrSFD) {
		t.Fatalf("Open over two south maps: err %v, want ErrSFD", err)
	}

	if !isCached(t, cache, prefix+northFile) {
		t.Error("a hemisphere that decodes was removed over a check between the two")
	}
}
