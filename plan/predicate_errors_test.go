package plan

import (
	"bytes"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/coord"
	eph "github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/logging"
	"github.com/TuSKan/astrogo/unit"
)

var errConstraintUnavailable = errors.New("predicate_errors_test: constraint could not be evaluated")

// failingConstraint cannot answer — the shape of an ephemeris lookup that
// failed or a provider that could not be reached.
type failingConstraint struct{}

func (failingConstraint) Check(_ Observable, _ *Site, _ epoch.Time) (Result, error) {
	return Result{}, errConstraintUnavailable
}

var errPositionUnavailable = errors.New("predicate_errors_test: position could not be computed")

// unreachableTarget is an Observable whose position lookup always fails — a
// target whose ephemeris provider is down.
type unreachableTarget struct{}

func (unreachableTarget) Name() string { return "Unreachable" }

func (unreachableTarget) Position(_ epoch.Time) (coord.ICRS, error) {
	return coord.ICRS{}, errPositionUnavailable
}

func (unreachableTarget) GetDetails(_ *coord.Context, _ DetailOverrides) (*TargetDetails, error) {
	return nil, errPositionUnavailable
}

// brightUnreachableTarget is one with a magnitude. A search looks for no other
// kind: without a magnitude there is nothing to list, wherever it is.
type brightUnreachableTarget struct{ unreachableTarget }

func (brightUnreachableTarget) StaticMagnitude() (float64, bool) { return 1, true }

// predicateSite builds the site these tests share.
func predicateSite(t *testing.T) *Site {
	t.Helper()

	loc, err := coord.NewGeodetic(angle.Latitude{}, angle.Longitude{}, 0)
	if err != nil {
		t.Fatalf("NewGeodetic: %v", err)
	}

	site, err := NewSite("predicates", loc.Lat(), loc.Lon(), loc.Height())
	if err != nil {
		t.Fatalf("NewSite: %v", err)
	}

	return site
}

// TestSchedulerReportsAConstraintThatCannotBeEvaluated is the fix for #177.
//
// # What was wrong
//
// checkConstraintsInterval (then checkConstraintsIntervalCtx) read
// `if err != nil || !res.Pass` and returned a
// bare false. So a constraint that could not be evaluated was indistinguishable
// from one the target genuinely failed: the block was dropped, and the caller
// received a schedule that looked complete.
//
// Constraint.Check returns an error precisely because a check can fail rather
// than merely be false. Discarding that at the last step is the shape of #102,
// where a swallowed error turned a CDS outage into "target not found".
//
// A schedule silently missing a block is the worst version of this, because
// nothing about the result invites suspicion.
//
// The block's score is one more check of the constraints, at its midpoint. A
// failure met there alone ends the schedule like any other, and does not leave
// the block placed with its priority for a score.
func TestSchedulerReportsAConstraintThatCannotBeEvaluated(t *testing.T) {
	t.Parallel()

	site := predicateSite(t)
	start := fixedEpoch()
	window := Window{Start: start, End: start.Add(unit.Hours(1))}
	block := &Block{ID: "B1", Target: NewStar("T", angle.Zero(), angle.Zero()), Duration: unit.Minutes(10)}

	// The step is the block's length, so its midpoint is not checked before it
	// is scored. With no transition model the block starts with the window.
	step := unit.Minutes(10)
	atMidpoint := endOnlyFailingConstraint{at: start.Add(unit.Minutes(5))}

	for _, tc := range []struct {
		name       string
		constraint Constraint
		strategy   Strategy
	}{
		{"greedy", failingConstraint{}, &GreedyStrategy{Step: step}},
		{"priority", failingConstraint{}, &PriorityStrategy{Step: step}},
		{"swap-optimized", failingConstraint{}, &SwapOptimizedStrategy{Step: step}},
		{"greedy, at the midpoint", atMidpoint, &GreedyStrategy{Step: step}},
		{"priority, at the midpoint", atMidpoint, &PriorityStrategy{Step: step}},
		{"swap-optimized, at the midpoint", atMidpoint, &SwapOptimizedStrategy{Step: step}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			planner, err := NewPlanner(site, []Constraint{tc.constraint})
			if err != nil {
				t.Fatalf("NewPlanner: %v", err)
			}

			sched, err := NewScheduler(planner, tc.strategy, nil).BuildSchedule(window, []*Block{block})
			if !errors.Is(err, errConstraintUnavailable) {
				t.Fatalf("BuildSchedule returned %v (schedule %v), want it to wrap the "+
					"constraint's error.\n  A constraint that cannot be evaluated is not "+
					"a constraint the target failed; dropping the block leaves the "+
					"caller a schedule that looks complete.", err, sched)
			}

			if !strings.Contains(err.Error(), "block B1: ") {
				t.Errorf("BuildSchedule returned %q, want it to name block B1", err)
			}
		})
	}
}

// TestFindReportsAConstraintThatCannotBeEvaluated covers the other bisection
// predicate, in the visibility solver rather than the scheduler.
//
// Find's own signature already returned an error; only the closure driving the
// interval search discarded one.
func TestFindReportsAConstraintThatCannotBeEvaluated(t *testing.T) {
	t.Parallel()

	site := predicateSite(t)
	start := fixedEpoch()

	_, err := Find(
		mockObject{pos: coord.NewICRS(angle.Zero(), angle.Zero())},
		site,
		Window{Start: start, End: start.Add(unit.Hours(2))}, unit.Minutes(10),
		failingConstraint{},
	)

	if !errors.Is(err, errConstraintUnavailable) {
		t.Errorf("Find returned %v, want it to wrap the constraint's error", err)
	}
}

// TestObservableWindowsReportsAFailureDuringRefinement covers the subtler half.
//
// ObservableWindows already propagated the error from its sampling loop. The
// closure handed to the bisection did not — so a check that failed *during*
// bisection did not drop the window, it moved the refined boundary, and the
// caller got a rise or set time that was quietly wrong rather than absent.
func TestObservableWindowsReportsAFailureDuringRefinement(t *testing.T) {
	t.Parallel()

	site := predicateSite(t)
	start := fixedEpoch()

	_, err := ObservableWindows(
		NewStar("T", angle.Zero(), angle.Zero()),

		site, Window{Start: start, End: start.Add(unit.Hours(2))},

		unit.Minutes(10),

		failingConstraint{})

	if !errors.Is(err, errConstraintUnavailable) {
		t.Errorf("ObservableWindows returned %v, want it to wrap the constraint's error", err)
	}
}

// TestVisibleTonightReportsWhyACandidateWasSkipped covers the one place that
// deliberately keeps skipping.
//
// VisibleTonight's contract is to skip a candidate it cannot evaluate rather
// than fail the whole query — one unreachable kernel should not cost the caller
// the other forty. But every skip returned the same bare false as "too faint"
// or "never rises", so a night's list could come back short because a provider
// was down and nothing said which it was.
//
// The skip stays. What changed is that the reason now leaves the function: a
// Warn line for a human, and an error a program can test with errors.Is. A log
// line is not a signal a caller can act on.
func TestVisibleTonightReportsWhyACandidateWasSkipped(t *testing.T) {
	// Not parallel: it installs the process-wide logger.
	defer logging.Set(nil)

	var buf bytes.Buffer

	logging.Set(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn})))

	start := fixedEpoch()

	// A candidate whose position cannot be computed — the shape of a target
	// backed by an ephemeris provider that could not be reached. The step is
	// a legal one (ObservableWindows rejects anything over 15m outright), so
	// the only thing that can fail here is the lookup itself.
	site := predicateSite(t)
	w := Window{Start: start, End: start.Add(unit.Hours(2))}
	cfg := visibleConfig{step: unit.Minutes(10), minAltitude: angle.Deg(10)}

	search, err := newVisibleSearch(site, w, eph.Default(), 6, cfg)
	if err != nil {
		t.Fatalf("newVisibleSearch: %v", err)
	}

	var dropped skips

	// Several of them: the caller is told how many, in one line.
	candidates := slices.Repeat([]visibleCandidate{{obj: brightUnreachableTarget{}}}, 3)
	if visible := search.run(t.Context(), candidates, &dropped); len(visible) != 0 {
		t.Fatal("precondition: these candidates should not evaluate cleanly")
	}

	if why := dropped.err(); !errors.Is(why, errPositionUnavailable) {
		t.Errorf("the search recorded %v, want it to wrap the lookup's error.\n"+
			"  Without it the caller cannot tell an unreachable provider from a target that is simply not up.", why)
	}

	logSearch(t.Context(), site, 0, len(candidates), nil, &dropped)

	out := buf.String()
	if strings.Count(out, "level=WARN") != 1 || !strings.Contains(out, "skipped=3") ||
		!strings.Contains(out, "3 candidate: "+errPositionUnavailable.Error()) {
		t.Errorf("want one warning giving the count and the reason, got:\n%s\n"+
			"  The skip is deliberate, but a silent one leaves the caller a "+
			"short list with no way to tell why.", out)
	}
}

// TestSwapAndInsertPassesReportAConstraintFailure reaches the two passes
// directly.
//
// Going through Schedule cannot: SwapOptimizedStrategy seeds with a greedy
// pass, so a constraint that errors kills the seed before a swap is ever
// attempted, and the forwarding branches inside swapPass and insertPass stay
// unexecuted. Calling them with a schedule built by hand is the only way to
// exercise the paths this change added, and they are unexported, so an
// in-package test can.
//
// A constraint fails in the check of the whole placement, or for the first
// time at the placement's midpoint, where only its score is taken.
func TestSwapAndInsertPassesReportAConstraintFailure(t *testing.T) {
	t.Parallel()

	site := predicateSite(t)
	start := fixedEpoch()
	window := Window{Start: start, End: start.Add(unit.Hours(2))}

	b1 := &Block{ID: "B1", Target: NewStar("A", angle.Zero(), angle.Zero()), Duration: unit.Minutes(10)}
	b2 := &Block{ID: "B2", Target: NewStar("B", angle.Zero(), angle.Zero()), Duration: unit.Minutes(10)}
	b3 := &Block{ID: "B3", Target: NewStar("C", angle.Zero(), angle.Zero()), Duration: unit.Minutes(10)}

	strategy := &SwapOptimizedStrategy{}

	// The step is the blocks' length, so each placement is checked at its ends
	// alone and scored at an instant nothing has looked at. With no transition
	// model the blocks follow one another at once.
	step := unit.Minutes(10)

	for _, tc := range []struct {
		name       string
		constraint Constraint
		insert     bool
		block      string
	}{
		{"swap, the check", failingConstraint{}, false, "B2"},
		{"swap, the first score", endOnlyFailingConstraint{at: start.Add(unit.Minutes(5))}, false, "B2"},
		{"swap, the second score", endOnlyFailingConstraint{at: start.Add(unit.Minutes(15))}, false, "B1"},
		{"insert, the check", failingConstraint{}, true, "B3"},
		{"insert, the score", endOnlyFailingConstraint{at: start.Add(unit.Minutes(15))}, true, "B3"},
	} {
		planner, err := NewPlanner(site, []Constraint{tc.constraint})
		if err != nil {
			t.Fatalf("NewPlanner: %v", err)
		}

		// Two adjacent scheduled blocks, so a swap is actually considered. For
		// the insert pass, the same two with room between them for the
		// unscheduled one.
		second := start.Add(unit.Minutes(10))
		if tc.insert {
			second = start.Add(unit.Minutes(20))
		}

		const setup = unit.Duration(42)

		sched := &Schedule{
			Window: window,
			Blocks: []ScheduledBlock{
				{Block: b1, Window: Window{Start: start, End: start.Add(unit.Minutes(10))}},
				{Block: b2, Window: Window{Start: second, End: second.Add(unit.Minutes(10))}, SetupTime: setup},
			},
			Unscheduled: []UnscheduledBlock{{Block: b3}},
		}

		if tc.insert {
			_, err = strategy.insertPass(sched, planner, window, nil, step, plannerContexts(t, planner, start), nil)
		} else {
			_, err = strategy.swapPass(sched, planner, nil, step, plannerContexts(t, planner, start), nil, newTabuList(2), 0)
		}

		if !errors.Is(err, errConstraintUnavailable) || !strings.Contains(err.Error(), "block "+tc.block+": ") {
			t.Errorf("%s: returned %v, want it to wrap the constraint's error and name block %s", tc.name, err, tc.block)
		}

		// A placement that failed has not touched the block after it.
		if got := sched.Blocks[1].SetupTime; got != setup {
			t.Errorf("%s: the second block's setup time is %v after the error, want the %v it had", tc.name, got, setup)
		}
	}
}

// seedStrategy returns a canned schedule without evaluating any constraint,
// standing in for SwapOptimizedStrategy's greedy seed.
//
// It exists because the seed and the passes share one constraint set: an
// always-failing constraint kills the greedy seed before a swap is attempted,
// so the error forwarding inside SwapOptimizedStrategy.Schedule is
// unreachable through the public entry point. Replacing the seed reaches it.
type seedStrategy struct{ sched *Schedule }

func (s seedStrategy) Schedule(_ *Planner, _ Window, _ []*Block, _ TransitionModel) (*Schedule, error) {
	return s.sched, nil
}

// TestSwapOptimizedScheduleForwardsAPassFailure covers the two error forwards
// in SwapOptimizedStrategy.Schedule.
//
// Two cases, because the passes run in order and the first to fail hides the
// second: with two adjacent blocks a swap is considered and swapPass fails;
// with one block no swap is possible, swapPass returns cleanly, and insertPass
// fails on the unscheduled block instead.
func TestSwapOptimizedScheduleForwardsAPassFailure(t *testing.T) {
	t.Parallel()

	site := predicateSite(t)

	planner, err := NewPlanner(site, []Constraint{failingConstraint{}})
	if err != nil {
		t.Fatalf("NewPlanner: %v", err)
	}

	start := fixedEpoch()
	window := Window{Start: start, End: start.Add(unit.Hours(2))}

	b1 := &Block{ID: "B1", Target: NewStar("A", angle.Zero(), angle.Zero()), Duration: unit.Minutes(10)}
	b2 := &Block{ID: "B2", Target: NewStar("B", angle.Zero(), angle.Zero()), Duration: unit.Minutes(10)}

	placed := func(b *Block, offset time.Duration) ScheduledBlock {
		return ScheduledBlock{
			Block: b,
			Window: Window{
				Start: start.Add(epoch.FromGoDuration(offset)),
				End:   start.Add(epoch.FromGoDuration(offset) + unit.Minutes(10)),
			},
		}
	}

	for _, tc := range []struct {
		name  string
		sched *Schedule
	}{
		{
			name: "swapPass fails",
			sched: &Schedule{
				Window: window,
				Blocks: []ScheduledBlock{placed(b1, 0), placed(b2, 10*time.Minute)},
			},
		},
		{
			name: "insertPass fails",
			sched: &Schedule{
				Window:      window,
				Blocks:      []ScheduledBlock{placed(b1, 0)},
				Unscheduled: []UnscheduledBlock{{Block: b2}},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			strategy := &SwapOptimizedStrategy{Base: seedStrategy{sched: tc.sched}, Step: unit.Minutes(1)}

			_, err := strategy.Schedule(planner, window, []*Block{b1, b2}, &BasicTransitionModel{BaseSetup: 0})
			if !errors.Is(err, errConstraintUnavailable) {
				t.Errorf("Schedule returned %v, want it to wrap the constraint's error", err)
			}
		})
	}
}

// endOnlyFailingConstraint fails at one exact instant and passes everywhere
// else.
type endOnlyFailingConstraint struct{ at epoch.Time }

func (c endOnlyFailingConstraint) Check(_ Observable, _ *Site, t epoch.Time) (Result, error) {
	if t.Equal(c.at) {
		return Result{}, errConstraintUnavailable
	}

	return Result{Pass: true}, nil
}

// TestConstraintFailureAtTheExactEndIsReported covers the interval check's
// last step.
//
// checkConstraintsInterval samples from start to end and then, if the two
// differ, checks the exact end instant separately — because a step that does
// not divide the interval leaves the endpoint unsampled, and a block whose
// last moment violates a constraint is not schedulable.
//
// That extra check has its own error path, and only a constraint that fails
// exactly there reaches it: an always-failing one returns from the loop's
// first step instead.
func TestConstraintFailureAtTheExactEndIsReported(t *testing.T) {
	t.Parallel()

	site := predicateSite(t)
	start := fixedEpoch()

	// A step that does not divide the interval, so the loop never lands on end.
	end := start.Add(unit.Minutes(25))

	ok, err := checkConstraintsInterval(
		NewStar("A", angle.Zero(), angle.Zero()),
		start, end, unit.Minutes(10), site, mustMoving(t, start, site.Location(), site.Refraction()), nil,
		endOnlyFailingConstraint{at: end},
	)

	if !errors.Is(err, errConstraintUnavailable) {
		t.Errorf("returned ok=%v err=%v, want the constraint's error from the "+
			"exact-end check", ok, err)
	}
}
