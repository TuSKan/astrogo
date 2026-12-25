package plan

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/catalog/resolve"
	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/internal/remotetest"
	"github.com/TuSKan/astrogo/remote"

	"github.com/TuSKan/astrogo/internal/testutil"
	"github.com/TuSKan/astrogo/unit"
)

// TestPlanetConstructorsIncludesPluto is a regression test: Pluto has its
// own NewPluto constructor (plan/planet.go) and a supported magnitude
// model, but was originally missing from VisibleTonight's planetConstructors
// list — silently excluding it from every result regardless of real
// brightness, unlike every other planet.
func TestPlanetConstructorsIncludesPluto(t *testing.T) {
	for _, ctor := range planetConstructors {
		p := ctor(nil)
		if p.Name() == "Pluto" {
			return
		}
	}

	t.Error("expected planetConstructors to include a Pluto constructor")
}

// TestGatherPlanetaryMoonsSkipsWhenDownloadsAreRefused verifies
// gatherPlanetaryMoons degrades gracefully — no candidates and the reason
// recorded, not an error or panic — when none of its kernels can actually be
// fetched (the download policy refuses them, nothing is pre-seeded),
// matching this package's established "skip an unavailable candidate rather
// than fail the whole query" convention (candidateFromTarget,
// gatherCandidates).
//
// This captures and restores only remote.NAIFSPK's own state (via
// remote.Capture/Restore) rather than calling remote.Reset(), which leaves
// the data directory pointed at this test's temporary bucket. When a
// TestMain also granted download consent, that broke three otherwise
// unrelated eclipse/moon-phase tests under `-tags=integration`.
func TestGatherPlanetaryMoonsSkipsWhenDownloadsAreRefused(t *testing.T) {
	t.Cleanup(remote.Capture(remote.NAIFSPK).Restore)
	remotetest.RefuseDownloads(t, remote.NAIFSPK)
	remote.SetDataDir(testutil.FileURL(t, t.TempDir()))

	at := []epoch.Time{epoch.Date(2026, time.August, 1, 0, 0, 0, 0, time.UTC)}

	// An untagged build is offline, and refuses before the policy is asked.
	refused := func(err error) bool {
		return errors.Is(err, remote.ErrOffline) || errors.Is(err, remote.ErrDownloadDenied)
	}

	var gathering skips
	if moons := gatherPlanetaryMoons(context.Background(), screen{at, 30}, &gathering); len(moons) != 0 {
		t.Errorf("expected no candidates with downloads refused, got %d", len(moons))
	}

	if err := gathering.err(); !errors.Is(err, ErrIncomplete) || !refused(err) {
		t.Errorf("gathering recorded %v, want ErrIncomplete and the refusal", err)
	}

	// A search that was given its moons opens their kernels itself, and one
	// that is no longer there costs it that kernel's moons and nothing else.
	var opening skips

	io := moonCandidate{kernel: moonSpecs["io"].kernel, target: resolve.Target{Name: "Io", Kind: resolve.KindPlanetaryMoon}}

	candidates, providers := openMoons(context.Background(), []moonCandidate{io}, &opening)
	if len(candidates) != 0 || len(providers) != 0 {
		t.Errorf("opened %d moons and %d kernels with downloads refused, want none", len(candidates), len(providers))
	}

	if err := opening.err(); !refused(err) {
		t.Errorf("opening recorded %v, want the refusal", err)
	}
}

// TestNeedsSmallBodyEphemeris is a regression test for a real bug found
// during exploration: Ceres/Eris/Haumea/Makemake (resolve.KindDwarfPlanet)
// never reached VisibleTonight's Stage-2 real-ephemeris/magnitude fetch,
// because the Kind gate at candidateFromTarget/gatherCandidates only
// checked KindAsteroid/KindComet — a KindDwarfPlanet target silently fell
// through to a zero-coordinate DeepSkyObject with no magnitude and was
// dropped. KindInterstellar needs the same treatment (SBDB resolves it by
// designation with no coordinate of its own, exactly like an asteroid).
func TestNeedsSmallBodyEphemeris(t *testing.T) {
	cases := []struct {
		kind resolve.Kind
		want bool
	}{
		{resolve.KindAsteroid, true},
		{resolve.KindComet, true},
		{resolve.KindDwarfPlanet, true},
		{resolve.KindInterstellar, true},
		{resolve.KindStar, false},
		{resolve.KindPlanet, false},
		{resolve.KindMoon, false},
		{resolve.KindPlanetaryMoon, false},
		{resolve.KindSatellite, false},
		{resolve.KindGalaxy, false},
		{resolve.KindOther, false},
	}

	for _, c := range cases {
		if got := needsSmallBodyEphemeris(c.kind); got != c.want {
			t.Errorf("needsSmallBodyEphemeris(%v) = %v, want %v", c.kind, got, c.want)
		}
	}
}

// TestCandidateFromTarget_ElementsBearingTargetIsOffline confirms the
// Phase 3 "Kepler as the default" wiring: candidateFromTarget for an
// asteroid target carrying real published elements (HasElements=true)
// never reaches the network — remote.SetOffline(true) here would turn
// any real HTTP attempt into an error/skip (nil Observable), so a
// non-nil result with a nil closer (no SPK file handle at all) proves
// the whole call stayed on the offline Kepler path. WithSmallBodyKernels
// (cfg.forceSmallBodyKernels) must override this back to the kernel
// path even when elements are present.
func TestCandidateFromTarget_ElementsBearingTargetIsOffline(t *testing.T) {
	t.Cleanup(remote.Capture().Restore)

	// The cache is this test's own and empty: offline, a cached kernel is
	// served (#633), and the shared cache can hold Ceres's from another test.
	remote.SetDataDir(testutil.FileURL(t, t.TempDir()))
	remote.SetOffline(true)

	tgt := resolve.Target{
		Name:          "1 Ceres",
		ID:            "20000001",
		SPKID:         "20000001",
		Kind:          resolve.KindAsteroid,
		HasElements:   true,
		HasH:          true,
		H:             3.34,
		G:             0.12,
		Epoch:         epoch.Date(2026, time.June, 9, 0, 0, 0, 0, time.UTC),
		SemiMajorAxis: 2.77,
		Eccentricity:  0.0797,
		Inclination:   angle.Deg(10.6),
		AscendingNode: angle.Deg(80.2),
		ArgPeriapsis:  angle.Deg(73.3),
		MeanAnomaly:   angle.Deg(274),
	}

	start := tgt.Epoch
	end := start.Add(unit.Days(1))

	obj, closer, err := candidateFromTarget(context.Background(), tgt, start, end, visibleConfig{})
	if err != nil {
		t.Fatalf("candidateFromTarget: %v", err)
	}

	if obj == nil {
		t.Fatal("expected a non-nil Observable from the offline Kepler path, got nil")
	}

	if closer != nil {
		t.Error("expected a nil closer — a Kepler-backed candidate holds no SPK file handle to close")
	}

	if _, ok := obj.(*Asteroid); !ok {
		t.Errorf("got %T, want *Asteroid", obj)
	}

	// WithSmallBodyKernels must force the kernel path even with elements
	// present — since remote is offline, that path is expected to fail
	// and return a nil Observable (not the Kepler-backed one from above).
	// Built via the real exported option (not a direct struct literal),
	// so this also exercises WithSmallBodyKernels itself.
	var forcedCfg visibleConfig
	WithSmallBodyKernels()(&forcedCfg)

	obj2, _, err2 := candidateFromTarget(context.Background(), tgt, start, end, forcedCfg)
	if err2 == nil {
		t.Error("the forced kernel path failed offline but reported no reason")
	}

	if obj2 != nil {
		t.Errorf("expected WithSmallBodyKernels to force the (here, offline-failing) kernel path, got a non-nil %T", obj2)
	}
}

// TestGatherCandidates_SmallBodyPathOffline exercises gatherCandidates'
// concurrent small-body branch (parallel.Map over needsSmallBodyEphemeris
// targets, bounded by maxConcurrentEphemerisFetches) alongside its
// synchronous fast-path branch, in one call — nothing previously called
// gatherCandidates with a small-body-kind target at all. The asteroid
// target carries real elements (like
// TestCandidateFromTarget_ElementsBearingTargetIsOffline), so its Stage 2
// resolves via the offline Kepler path — deterministic, no network — while
// the star target takes the inline fast path. Both must survive into the
// final candidate slice, in their original order.
func TestGatherCandidates_SmallBodyPathOffline(t *testing.T) {
	at := epoch.Date(2026, time.June, 9, 0, 0, 0, 0, time.UTC)

	targets := []resolve.Target{
		{
			Name:     "A Star",
			Kind:     resolve.KindStar,
			HasCoord: true,
			Coord:    coord.NewICRS(angle.Deg(10), angle.Deg(20)),
		},
		{
			Name:          "1 Ceres",
			ID:            "20000001",
			SPKID:         "20000001",
			Kind:          resolve.KindAsteroid,
			HasElements:   true,
			HasH:          true,
			H:             3.34,
			G:             0.12,
			Epoch:         at,
			SemiMajorAxis: unit.AU(2.77),
			Eccentricity:  0.0797,
			Inclination:   angle.Deg(10.6),
			AscendingNode: angle.Deg(80.2),
			ArgPeriapsis:  angle.Deg(73.3),
			MeanAnomaly:   angle.Deg(274),
		},
	}

	start := at
	end := start.Add(unit.Days(1))

	candidates := gatherCandidates(context.Background(), targets, start, end, visibleConfig{}, &skips{})

	if len(candidates) != 2 {
		t.Fatalf("len(candidates) = %d, want 2", len(candidates))
	}

	if candidates[0].target.Name != "A Star" {
		t.Errorf("candidates[0].target.Name = %q, want %q (order preserved)", candidates[0].target.Name, "A Star")
	}

	if candidates[1].target.Name != "1 Ceres" {
		t.Errorf("candidates[1].target.Name = %q, want %q (order preserved)", candidates[1].target.Name, "1 Ceres")
	}

	if _, ok := candidates[1].obj.(*Asteroid); !ok {
		t.Errorf("candidates[1].obj = %T, want *Asteroid (from the offline Kepler path)", candidates[1].obj)
	}

	if candidates[1].closer != nil {
		t.Error("expected a nil closer for the Kepler-backed small-body candidate")
	}
}
