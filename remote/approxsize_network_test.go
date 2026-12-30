//go:build network

package remote_test

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"maps"
	"net"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/internal/testutil"
	"github.com/TuSKan/astrogo/remote"
)

// TestListedFilesFitTheirApproxSize holds every downloadable endpoint that
// lists a fixed file manifest to a size budget that covers each file it lists, at
// each host that has it. A mirror has to give the last bytes of the file alone too,
// as it is asked to where another host broke off.
//
// A size cap is checked against an endpoint's ApproxSize before a request and
// against the size the source reports after it, so a policy capping downloads
// at an endpoint's ApproxSize refuses a file even a few bytes larger than it. Two were (#659): each SFD hemisphere is 67,115,520 bytes against
// a budget of 64 MiB, its FITS header over, and OpenNGC's NGC.csv is 3,876,288
// bytes against 2,000,000.
func TestListedFilesFitTheirApproxSize(t *testing.T) {
	for _, ep := range remote.Endpoints() {
		if !ep.Enabled || !ep.Downloadable || len(ep.Files) == 0 || ep.ApproxSize <= 0 {
			continue
		}

		t.Run(string(ep.ID), func(t *testing.T) { fitItsApproxSize(t, ep, ep.URL, ep.Files) })

		for _, m := range ep.Mirrors {
			names := slices.Sorted(maps.Values(m.Serves))
			if m.Serves == nil {
				names = ep.Files
			}

			u, err := url.Parse(m.URL)
			if err != nil {
				t.Fatalf("parse %s: %v", m.URL, err)
			}

			t.Run(string(ep.ID)+" at "+u.Hostname(), func(t *testing.T) {
				fsys := fitItsApproxSize(t, ep, m.URL, names)

				for _, name := range names {
					assertGivesItsEnd(t, fsys, name)
				}
			})
		}
	}
}

// fitItsApproxSize fails t if a file of names at base is larger than ep's
// ApproxSize, and returns the filesystem there.
func fitItsApproxSize(t *testing.T, ep remote.Endpoint, base string, names []string) remote.FS {
	t.Helper()

	u, err := url.Parse(base)
	if err != nil {
		t.Fatalf("parse %s: %v", base, err)
	}

	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}

	if host := net.JoinHostPort(u.Hostname(), port); !testutil.Reachable(host) {
		t.Skipf("%s is unreachable", host)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	t.Cleanup(cancel)

	fsys, err := remote.OpenFS(ctx, base)
	if err != nil {
		t.Fatalf("OpenFS(%s): %v", base, err)
	}

	for _, name := range names {
		info, err := fs.Stat(fsys, name)
		if err != nil {
			testutil.SkipOnUpstreamFailure(t, err)
			t.Fatalf("Stat(%s): %v", name, err)
		}

		if info.Size() > ep.ApproxSize {
			t.Errorf("%s is %d bytes and %s's ApproxSize is %d: a grant of ApproxSize refuses it",
				name, info.Size(), ep.ID, ep.ApproxSize)
		}
	}

	return fsys
}

// assertGivesItsEnd fails t unless the host of fsys gives the end of the file name
// when it is asked for no more.
func assertGivesItsEnd(t *testing.T, fsys remote.FS, name string) {
	t.Helper()

	f, err := remote.Open(t.Context(), fsys, name)
	if err != nil {
		testutil.SkipOnUpstreamFailure(t, err)
		t.Fatalf("Open(%s): %v", name, err)
	}

	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		t.Fatalf("Stat(%s): %v", name, err)
	}

	const end = 2880

	if n, err := f.ReadAt(make([]byte, end), info.Size()-end); n != end || err != nil && !errors.Is(err, io.EOF) {
		testutil.SkipOnUpstreamFailure(t, err)
		t.Errorf("the last %d bytes of %s: %d, %v", end, name, n, err)
	}
}
