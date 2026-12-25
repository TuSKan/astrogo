//go:build network

package remote_test

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/internal/testutil"
	"github.com/TuSKan/astrogo/remote"
)

// TestGetFileGoesOnWithAKernelOfNAIF cuts a kernel off on its way here and asks
// for it again (#1385). NAIF names no ETag, so that the second download is for
// the rest alone rests on what its server says of the times.
func TestGetFileGoesOnWithAKernelOfNAIF(t *testing.T) {
	if host := "naif.jpl.nasa.gov:443"; !testutil.Reachable(host) {
		t.Skipf("%s is unreachable", host)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	const (
		kernel = "lsk/naif0012.tls"
		cutAt  = 2000
	)

	get := func(source string) ([]byte, error) {
		c := remote.NewClient()
		c.SetDataDir(testutil.FileURL(t, t.TempDir()))

		if source != "" {
			if err := c.SetURL(remote.NAIFLSK, source); err != nil {
				t.Fatal(err)
			}

			// The first attempt, which the proxy cuts off.
			_, _, err := c.GetFile(ctx, remote.NAIFLSK, kernel)
			if !errors.Is(err, io.ErrUnexpectedEOF) {
				testutil.SkipOnUpstreamFailure(t, err)
				t.Fatalf("GetFile, cut off after %d bytes: %v, want io.ErrUnexpectedEOF", cutAt, err)
			}
		}

		fsys, key, err := c.GetFile(ctx, remote.NAIFLSK, kernel)
		if err != nil {
			return nil, err //nolint:wrapcheck // for the caller to skip on or to report
		}

		return fs.ReadFile(fsys, key)
	}

	whole, err := get("")
	if err != nil {
		testutil.SkipOnUpstreamFailure(t, err)
		t.Fatalf("GetFile: %v", err)
	}

	ep, _ := remote.Lookup(remote.NAIFLSK)

	naif, err := url.Parse(ep.URL)
	if err != nil {
		t.Fatal(err)
	}

	var asked []string // the Range of every GET, which come one at a time

	proxy := httptest.NewServer(&httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(naif) },
		// At once, or the bytes before the cut would never leave the proxy.
		FlushInterval: -1,
		ModifyResponse: func(r *http.Response) error {
			t.Logf("%s %s: %s, ETag %q, Last-Modified %q, Date %q, Content-Range %q", r.Request.Method, r.Request.Header.Get("Range"),
				r.Status, r.Header.Get("ETag"), r.Header.Get("Last-Modified"), r.Header.Get("Date"), r.Header.Get("Content-Range"))

			if r.Request.Method != http.MethodGet {
				return nil
			}

			if asked = append(asked, r.Request.Header.Get("Range")); len(asked) == 1 {
				r.Body = cutOff{io.LimitReader(r.Body, cutAt), r.Body}
			}

			return nil
		},
	})
	defer proxy.Close()

	got, err := get(proxy.URL + "/")
	if err != nil {
		testutil.SkipOnUpstreamFailure(t, err)
		t.Fatalf("GetFile of the rest: %v", err)
	}

	if !slices.Equal(got, whole) {
		t.Errorf("the kernel in two parts is %d bytes that are not its %d", len(got), len(whole))
	}

	if want := []string{"bytes=0-", "bytes=2000-"}; !slices.Equal(asked, want) {
		t.Errorf("NAIF was asked for %q, want %q", asked, want)
	}
}

// cutOff is a body of which the connection drops where its Reader ends.
type cutOff struct {
	io.Reader
	io.Closer
}

func (c cutOff) Read(p []byte) (int, error) {
	n, err := c.Reader.Read(p)
	if errors.Is(err, io.EOF) {
		err = io.ErrUnexpectedEOF
	}

	return n, err
}
