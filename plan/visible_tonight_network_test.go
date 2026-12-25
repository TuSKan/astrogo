//go:build network

package plan_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/catalog/resolve"
	"github.com/TuSKan/astrogo/catalog/sbdb"
	"github.com/TuSKan/astrogo/catalog/simbad"
	"github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/plan"
	"github.com/TuSKan/astrogo/remote"
	"github.com/TuSKan/astrogo/unit"

	"github.com/TuSKan/astrogo/internal/remotetest"
	"github.com/TuSKan/astrogo/internal/testutil"
)

// requireJPL skips the test when JPL's SBDB/Horizons services are
// unreachable — per this project's network test policy, a reachability
// failure must never fail CI outright.
func requireJPL(t *testing.T) {
	t.Helper()

	testutil.RequireReachable(t, "ssd-api.jpl.nasa.gov:443")
}

// simbadControl is a request a working SIMBAD cannot reject, for
// testutil.SkipOnDegradedService: one main_id from basic, a table and column
// SIMBAD has served for as long as it has had a TAP service. The reachability
// check misses an outage that still accepts connections, as SIMBAD's whole web
// application answering 404 did on 2026-11-10 (#1026).
//
// Its deadline starts when it runs, not when the test did.
func simbadControl(t *testing.T) func() error {
	t.Helper()

	syncURL, err := remote.URL(remote.SIMBAD)
	if err != nil {
		t.Fatalf("SIMBAD endpoint: %v", err)
	}

	// The mirrors remote asks while SIMBAD's own host is not serving, so the
	// control asks the host that answered the request under test.
	ep, _ := remote.Lookup(remote.SIMBAD)

	return func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		return testutil.TAPControl(ctx, syncURL, "basic", "main_id", remotetest.MirrorURLs(ep)...)()
	}
}

// TestVisibleTonight_MinorBodiesRespectMagLimit is the live end-to-end
// test of the asteroid/comet path (catalog/sbdb.SearchBright Stage 1 +
// VisibleTonight's per-candidate Stage-2 real ephemeris fetch): a tight
// magLimit=2 must exclude every asteroid/comet (no known one has ever been
// observed brighter than ~mag 5.1 — a physical fact, not a coincidence of
// tonight's geometry), while a loose magLimit=5 exercises the real
// Horizons small-body SPK fetch for whatever candidates Stage 1 surfaces.
// Real bright-enough candidates existing on any given test-run night
// depends on live astronomical circumstances outside this test's control,
// so magLimit=5 doesn't assert a minimum count — only that the pipeline
// completes without error and that anything it does find is self-consistent.
func TestVisibleTonight_MinorBodiesRespectMagLimit(t *testing.T) {
	requireJPL(t)

	t.Cleanup(remote.Capture(remote.NAIFSPK, remote.NAIFLSK, remote.JPLHorizonsSPK).Restore)
	remote.SetDataDir(testutil.FileURL(t, t.TempDir()))

	site := quintaCalixtoSite(t)
	sources := []resolve.BrightObjectSearcher{sbdb.New()}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	tight, err := plan.VisibleTonight(ctx, site, testNight, sources, ephemeris.Default(), 2)
	acceptOnlySBDBsCut(t, "VisibleTonight (magLimit=2)", err)

	for _, r := range tight {
		if r.Target.Kind == resolve.KindAsteroid || r.Target.Kind == resolve.KindComet {
			t.Errorf("expected no asteroid/comet at magLimit=2, got %+v", r.Target)
		}
	}

	loose, err := plan.VisibleTonight(ctx, site, testNight, sources, ephemeris.Default(), 5)
	acceptOnlySBDBsCut(t, "VisibleTonight (magLimit=5)", err)

	for _, r := range loose {
		if r.Target.Kind != resolve.KindAsteroid && r.Target.Kind != resolve.KindComet {
			continue
		}

		w := best(t, r)
		if w.ApparentMag >= 5 {
			t.Errorf("minor body %q ApparentMag = %v, want < 5 (magLimit)", r.Target.Name, w.ApparentMag)
		}

		if r.Target.Name == "" || r.Target.SPKID == "" {
			t.Errorf("expected populated Name/SPKID for a real minor body, got %+v", r.Target)
		}

		t.Logf("found minor body: %s (%s), mag=%.2f, constellation=%s", r.Target.Name, r.Target.Kind, w.ApparentMag, w.Constellation)
	}
}

// acceptOnlySBDBsCut fails the test on any error from VisibleTonight except
// the one SBDB's candidate list now always carries.
//
// A skipped candidate is reported, not swallowed — that is what ErrIncomplete
// is for — so an unreachable or overloaded Horizons arrives here rather than
// as a missing row. CLAUDE.md's rule for this tier is to skip on external
// downtime and never fail CI for it; the TCP pre-check in requireJPL cannot
// see a 503, which happens one layer deeper (#244).
//
// SBDB's cut is the one other reason allowed. sbdb.SearchBright keeps 50
// candidates of each kind and says so with resolve.ErrTruncated when there
// are more (#776). At these limits neither kind reaches 50 any more:
// asteroids are bounded by perihelion and comets by where their orbits have
// them on the night (#779), and measured live neither call is cut. On
// another night or at a looser limit there can be more than 50, and neither
// assertion here depends on the bodies cut, so the report is accepted and
// logged; any other reason still fails.
func acceptOnlySBDBsCut(t *testing.T, call string, err error) {
	t.Helper()

	if err == nil {
		return
	}

	testutil.SkipOnUpstreamFailure(t, err)

	if !errors.Is(err, plan.ErrIncomplete) {
		t.Fatalf("%s: %v", call, err)
	}

	for _, reason := range flattenReasons(err) {
		if !errors.Is(reason, resolve.ErrTruncated) {
			t.Fatalf("%s reported a skip other than SBDB's cut: %v", call, reason)
		}
	}

	t.Logf("%s: SBDB's candidate list was cut, as it reports (#779): %v", call, err)
}

// TestVisibleTonight_PlanetaryMoons is the live end-to-end test of
// plan.WithPlanetaryMoons(): a real SPK fetch for at least one planetary
// satellite kernel, feeding into the same downstream pipeline (windows,
// rise/transit/peak/set, extinction) every other category goes through.
//
// A download policy caps NAIFSPK at ~110 MB — just above Mars's short-span
// kernel (mar099s.bsp, ~64 MB) and Neptune's (nep097.bsp, ~100 MB) — rather
// than leaving it unlimited like the sibling test above: unlike a per-body Horizons SPK (KB-MB scale) or even de440s
// (~32 MB), the full planetaryMoons set spans six kernels totaling ~2.4 GB
// (Jupiter's alone is ~1.1 GB), which would make this an unreasonably
// expensive test to run routinely. A kernel the policy refuses is skipped by
// gatherPlanetaryMoons, so this still
// exercises the real fetch-and-compute path for Phobos/Deimos/Triton
// without paying for Jupiter/Saturn/Uranus/Pluto's far larger kernels every
// run.
//
// Those skips are reported, though. This comment used to add "not a test
// failure", and that stopped being true when VisibleTonight began returning
// ErrIncomplete for anything it dropped — correctly, since a caller who
// cannot tell a short list from a short list plus an unreachable JPL is the
// defect ErrIncomplete exists to fix. So this test induces four denials on
// purpose and then has to accept the report of them, while still failing on
// any reason that is not the cap it set itself (#244).
//
// magLimit=16 is loose enough for Triton (~mag 13.5) and Phobos/Deimos
// (~mag 11-13 from Earth, effectively never actually visible at Mars's
// real distance, but included for completeness) to have a chance; whether
// any specific moon clears the horizon and its own brightness bound on any
// given test-run night depends on real astronomical circumstances outside
// this test's control, so — like the sibling test above — this doesn't
// assert a minimum count, only that the pipeline completes without error
// and that anything found is self-consistent.
func TestVisibleTonight_PlanetaryMoons(t *testing.T) {
	requireJPL(t)

	t.Cleanup(remote.Capture(remote.NAIFSPK, remote.NAIFLSK).Restore)
	remote.SetDataDir(testutil.FileURL(t, t.TempDir()))
	remote.SetPolicy(func(ep remote.Endpoint, size int64) error {
		if ep.ID == remote.NAIFSPK && size > 110<<20 {
			return errOverMoonBudget
		}

		return nil
	})

	site := quintaCalixtoSite(t)

	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()

	results, err := plan.VisibleTonight(ctx, site, testNight, nil, ephemeris.Default(), 16, plan.WithPlanetaryMoons())
	if err != nil {
		testutil.SkipOnUpstreamFailure(t, err)

		if !errors.Is(err, plan.ErrIncomplete) {
			t.Fatalf("VisibleTonight with WithPlanetaryMoons: %v", err)
		}

		// Every reason has to be the cap this test set. A kernel that failed
		// to parse, or a site that could not be resolved, is precisely what
		// this test would otherwise stop reporting.
		//
		// A policy's refusal wraps two errors, remote.ErrDownloadDenied and
		// the policy's own reason, and flattenReasons takes any error with
		// several wrapped errors apart. So each refused kernel arrives as two
		// siblings, the sentinel and errOverMoonBudget, and the second does
		// not match the first: asking for ErrDownloadDenied alone failed on
		// every refusal.
		for _, reason := range flattenReasons(err) {
			if !errors.Is(reason, remote.ErrDownloadDenied) && !errors.Is(reason, errOverMoonBudget) {
				t.Fatalf("VisibleTonight reported a skip this test did not cause: %v", reason)
			}
		}

		t.Logf("expected incompleteness from this test's own download cap: %v", err)
	}

	for _, r := range results {
		if r.Target.Kind != resolve.KindPlanetaryMoon {
			continue
		}

		if r.Target.Name == "" {
			t.Errorf("expected a populated Name for a planetary moon, got %+v", r.Target)
		}

		w := best(t, r)
		if w.ApparentMag >= 16 {
			t.Errorf("planetary moon %q ApparentMag = %v, want < 16 (magLimit)", r.Target.Name, w.ApparentMag)
		}

		t.Logf("found planetary moon: %s, mag=%.2f, constellation=%s", r.Target.Name, w.ApparentMag, w.Constellation)
	}
}

// VisibleTonight considers every SIMBAD object brighter than its limit. It
// used to see only SIMBAD's 100 brightest, down to V 2.46, whatever the limit,
// because simbad.SearchBright took TOP 100 for a request with no limit (#603).
// At Paranal on this night it listed 86 SIMBAD objects at limit 4.5 that way;
// with every object it lists 632. The bound leaves room for SIMBAD's catalog
// and the night's geometry.
func TestVisibleTonightConsidersEverySIMBADObject(t *testing.T) {
	testutil.RequireReachable(t, "simbad.cds.unistra.fr:80")

	site, err := plan.NewSite("Paranal", angle.LatDeg(-24.6272), angle.LonDeg(-70.4045), unit.Meters(2640))
	if err != nil {
		t.Fatalf("NewSite: %v", err)
	}

	night := epoch.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)

	results, err := plan.VisibleTonight(context.Background(), site, night, []resolve.BrightObjectSearcher{simbad.New()}, ephemeris.Default(), 4.5)

	testutil.SkipOnDegradedService(t, err, simbadControl(t))

	if err != nil {
		t.Fatalf("VisibleTonight: %v", err)
	}

	var n int

	for _, o := range results {
		if o.Target.Catalog == "SIMBAD" {
			n++
		}
	}

	if n < 400 {
		t.Errorf("VisibleTonight listed %d SIMBAD objects at limit 4.5; some 630 clear the sky that night", n)
	}

	t.Logf("SIMBAD objects visible at limit 4.5: %d", n)
}

// errOverMoonBudget is the reason TestVisibleTonight_PlanetaryMoons' policy
// gives for a satellite kernel over its 110 MB cap.
var errOverMoonBudget = errors.New("over this test's 110 MB satellite-kernel budget")
