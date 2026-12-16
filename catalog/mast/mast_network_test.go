//go:build network

package mast

import (
	"context"
	"io/fs"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/internal/testutil"
	"github.com/TuSKan/astrogo/remote"

	"github.com/TuSKan/astrogo/catalog/resolve"
)

// requireMast skips the test when the MAST API is unreachable — per this
// project's network test policy, a reachability failure must never fail CI
// outright.
func requireMast(t *testing.T) {
	t.Helper()

	testutil.RequireReachable(t, "mast.stsci.edu:443")
}

func TestMastNetworkResolve(t *testing.T) {
	requireMast(t)

	prov := New()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// STScI MAST Name Lookup for Vega
	req := resolve.ObjectRequest{Query: "Vega", Limit: 1}

	iter := prov.ResolveObject(ctx, req)

	var targets []resolve.Target

	iter(func(tar resolve.Target, err error) bool {
		testutil.SkipOnUpstreamFailure(t, err)

		if err != nil {
			t.Fatalf("Live network failed: %v", err)
		}

		targets = append(targets, tar)

		return true
	})

	if len(targets) == 0 {
		t.Fatalf("Expected resolving Vega through MAST CAOM")
	}

	if !targets[0].HasCoord {
		t.Fatalf("Expected ICRS coordinates mapped properly")
	}
}

// TestTESSLightCurvesNetwork lists WASP-4's TESS light curves at MAST and
// finds sector 2's under remote.TESSTargets, asking the archive for its size
// without downloading it.
func TestTESSLightCurvesNetwork(t *testing.T) {
	requireMast(t)
	testutil.RequireReachable(t, "archive.stsci.edu:443")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	curves, err := TESSLightCurves(ctx, wasp4)
	if err != nil {
		testutil.SkipOnUpstreamFailure(t, err)
		t.Fatalf("TESSLightCurves: %v", err)
	}

	var sector2 *TESSLightCurve

	for i, c := range curves {
		if c.Sector == 2 && c.Exposure.Seconds() == 120 {
			sector2 = &curves[i]
		}
	}

	if sector2 == nil {
		t.Fatalf("no 2-minute light curve of sector 2 among %d", len(curves))
	}

	u, err := remote.URL(remote.TESSTargets)
	if err != nil {
		t.Fatalf("URL: %v", err)
	}

	fsys, err := remote.OpenFS(ctx, u)
	if err != nil {
		t.Fatalf("OpenFS(%s): %v", u, err)
	}

	info, err := fs.Stat(fsys, sector2.Name)
	if err != nil {
		testutil.SkipOnUpstreamFailure(t, err)
		t.Fatalf("Stat(%s): %v", sector2.Name, err)
	}

	// The file measured 2,004,480 bytes on 2026-12-16.
	if info.Size() < 1<<20 {
		t.Errorf("%s is %d bytes, too few for a sector's light curve", sector2.Name, info.Size())
	}
}
