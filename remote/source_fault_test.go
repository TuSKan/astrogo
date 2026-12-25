package remote

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/TuSKan/astrogo/internal/testutil"
	"github.com/TuSKan/astrogo/remote/file"
)

// errStatFault is what a file of a [faultSource] says in place of its metadata.
var errStatFault = errors.New("injected stat fault")

// faultSources maps a sourcefault:// URL's host to the filesystem it opens.
var faultSources sync.Map

// registerFaultSources registers the sourcefault scheme, once per test binary:
// registering a scheme twice panics.
var registerFaultSources = sync.OnceFunc(func() {
	file.Register("sourcefault", func(u *url.URL) (fs.FS, error) {
		src, ok := faultSources.Load(u.Host)
		if !ok {
			return nil, fs.ErrNotExist
		}

		return src.(fs.FS), nil //nolint:forcetypeassert // only an fs.FS is ever stored
	})
})

// faultSource is a source whose open files give their metadata failAt-1 times,
// and fail from then on.
type faultSource struct {
	fs.FS

	failAt int
}

func (s faultSource) WithContext(context.Context) fs.FS { return s }

func (s faultSource) Open(name string) (fs.File, error) {
	f, err := s.FS.Open(name)
	if err != nil {
		return nil, err //nolint:wrapcheck // a test double passing the inner filesystem's answer through
	}

	return &faultSourceFile{File: f, left: s.failAt - 1}, nil
}

type faultSourceFile struct {
	fs.File

	left int
}

func (f *faultSourceFile) Stat() (fs.FileInfo, error) {
	if f.left--; f.left < 0 {
		return nil, errStatFault
	}

	return f.File.Stat() //nolint:wrapcheck // a test double passing the inner file's answer through
}

// clientOf returns a client that asks src for the files of NAIFSPK.
func clientOf(t *testing.T, src fs.FS) *Client {
	t.Helper()
	registerFaultSources()

	host := strings.NewReplacer("/", "-", "_", "-").Replace(strings.ToLower(t.Name()))
	faultSources.Store(host, src)

	c := NewClient()
	c.SetDataDir(testutil.FileURL(t, t.TempDir()))

	if err := c.SetURL(NAIFSPK, "sourcefault://"+host); err != nil {
		t.Fatal(err)
	}

	return c
}

// sourceWithKernel is a filesystem that holds kernel.bsp.
func sourceWithKernel(t *testing.T) fs.FS {
	t.Helper()

	src, err := OpenFS(t.Context(), testutil.FileURL(t, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}

	if err := WriteFile(t.Context(), src, "kernel.bsp", strings.NewReader("a kernel")); err != nil {
		t.Fatal(err)
	}

	return src
}

// TestGetFileOfASourceThatLosesItsMetadata: a source is asked what the file is
// when it is opened, when its first bytes are here, and before the copy is
// promoted. One that can no longer say so fails the call, and nothing is cached.
func TestGetFileOfASourceThatLosesItsMetadata(t *testing.T) {
	t.Parallel()

	for failAt := 1; failAt <= 4; failAt++ {
		t.Run(fmt.Sprint("at the time ", failAt), func(t *testing.T) {
			t.Parallel()

			c := clientOf(t, faultSource{FS: sourceWithKernel(t), failAt: failAt})

			fsys, key, err := c.GetFile(t.Context(), NAIFSPK, "kernel.bsp")
			if failAt == 4 {
				if err != nil {
					t.Fatalf("GetFile: %v, of a source that says three times what the file is", err)
				}

				if got := readCached(t, fsys, key); got != "a kernel" {
					t.Errorf("cached %q, want the source's file", got)
				}

				return
			}

			if !errors.Is(err, ErrDownloadFailed) || !errors.Is(err, errStatFault) {
				t.Errorf("GetFile: %v, want ErrDownloadFailed and the source's error", err)
			}

			cached, err := c.CacheContents(t.Context())
			if err != nil {
				t.Fatal(err)
			}

			for _, o := range cached {
				if strings.HasSuffix(o.Key, "kernel.bsp") {
					t.Errorf("cached %s of a source that failed", o.Key)
				}
			}
		})
	}
}

// TestGetFileOfASourceThatCannotBeCanceled: a download that its caller cannot
// abandon is refused before a byte moves.
func TestGetFileOfASourceThatCannotBeCanceled(t *testing.T) {
	t.Parallel()

	c := clientOf(t, struct{ fs.FS }{sourceWithKernel(t)})

	if _, _, err := c.GetFile(t.Context(), NAIFSPK, "kernel.bsp"); !errors.Is(err, ErrDownloadFailed) || !errors.Is(err, file.ErrNoContext) {
		t.Errorf("GetFile: %v, want ErrDownloadFailed and file.ErrNoContext", err)
	}
}
