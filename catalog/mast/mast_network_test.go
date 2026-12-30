//go:build network

package mast

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/coord"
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

// skipWhileSIMBADIsOut skips the test when err is MAST's report that it could not
// connect to SIMBAD, which is then no fault of the provider's: "SantaError: Unable
// to connect to SimbadCFA Service". The "Disabled resolver SIMBAD" that comes
// with every answer since is no such report.
func skipWhileSIMBADIsOut(t *testing.T, err error) {
	t.Helper()

	if errors.Is(err, ErrAPIError) && strings.Contains(err.Error(), "SantaError: Unable to connect to Simbad") {
		t.Skipf("MAST cannot reach SIMBAD, and says so: %v", err)
	}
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
		skipWhileSIMBADIsOut(t, err)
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

// TestMASTDoesNotTakeANebulaForAStar: lam Cen is a star, and IC 2944 the nebula
// beside it, whose name NED gives with the star's position. While MAST cannot
// reach SIMBAD the name is an error, and with SIMBAD it is the star's.
func TestMASTDoesNotTakeANebulaForAStar(t *testing.T) {
	requireMast(t)

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	got, err := New().Resolve(ctx, "lam Cen")
	if err != nil {
		skipWhileSIMBADIsOut(t, err)
		testutil.SkipOnUpstreamFailure(t, err)
		t.Fatalf("Resolve: %v", err)
	}

	// SIMBAD's name for it, as "* alf Cen" is for its neighbor.
	if resolve.Normalize(got.ID) != resolve.Normalize("* lam Cen") || !got.HasCoord {
		t.Errorf("Resolve(lam Cen) = %q, with a position %t; want the star", got.ID, got.HasCoord)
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

// TestTESSLightCurvesWithinNetwork lists the TESS light curves within 0.2°
// of WASP-4 at MAST: WASP-4's among them, at its TESS Input Catalog
// position, and every star within the cone.
func TestTESSLightCurvesWithinNetwork(t *testing.T) {
	requireMast(t)

	// MAST takes up to minutes to search a cone, within the endpoint's
	// timeout.
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()

	curves, err := TESSLightCurvesWithin(ctx, wasp4Position, angle.Deg(.2))
	if err != nil {
		testutil.SkipOnUpstreamFailure(t, err)
		t.Fatalf("TESSLightCurvesWithin: %v", err)
	}

	stars := map[int64]bool{}
	sector2 := false

	for _, c := range curves {
		stars[c.TIC] = true

		if sep := coord.Separation(wasp4Position, c.Position); !(sep.Degrees() <= .2) {
			t.Errorf("TIC %d is %v from WASP-4", c.TIC, sep)
		}

		if c.TIC == wasp4 && c.Sector == 2 && c.Exposure.Seconds() == 120 {
			sector2 = c.Position.Equal(wasp4Position) &&
				c.Name == "s0002/0000/0004/0202/6209/tess2018234235059-s0002-0000000402026209-0121-s_lc.fits"
		}
	}

	// Three stars on 2026-12-16: WASP-4, TIC 144276409 and TIC 360147535.
	if !sector2 || len(stars) < 3 {
		t.Errorf("%d light curves of %d stars, and WASP-4's of sector 2 found: %v", len(curves), len(stars), sector2)
	}
}
