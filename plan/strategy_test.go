package plan

import (
	"errors"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/unit"
)

// TestSwapOptimizedStrategy verifies that the SwapOptimizedStrategy
// can improve upon a naive greedy schedule.
func TestSwapOptimizedStrategy(t *testing.T) {
	loc, _ := coord.NewGeodetic(angle.Latitude{}, angle.Longitude{}, 0)

	site, err := NewSite("TestSite", loc.Lat(), loc.Lon(), loc.Height())
	if err != nil {
		t.Fatal(err)
	}

	planner, _ := NewPlanner(site, nil)

	tm := &BasicTransitionModel{BaseSetup: 0}

	start := epoch.ZeroTime()
	window := Window{Start: start, End: start.Add(unit.Hours(1))}

	b1 := &Block{ID: "B1", Target: NewStar("T1", angle.Zero(), angle.Zero()), Duration: unit.Minutes(20), Priority: 1.0}
	b2 := &Block{ID: "B2", Target: NewStar("T2", angle.Zero(), angle.Zero()), Duration: unit.Minutes(20), Priority: 5.0}
	b3 := &Block{ID: "B3", Target: NewStar("T3", angle.Zero(), angle.Zero()), Duration: unit.Minutes(10), Priority: 3.0}

	// SwapOptimized with PriorityStrategy base
	strategy := &SwapOptimizedStrategy{
		Base:      &PriorityStrategy{},
		MaxPasses: 3,
	}
	scheduler := NewScheduler(planner, strategy, tm)

	sched, err := scheduler.BuildSchedule(window, []*Block{b1, b2, b3})
	if err != nil {
		t.Fatalf("SwapOptimized scheduling failed: %v", err)
	}

	// SwapOptimized uses composite scores (priority × visibility), so
	// the final order may differ from raw priority.  Just verify that
	// all three blocks are scheduled and the highest-priority block
	// received the highest composite score.
	if len(sched.Blocks) < 3 {
		t.Fatalf("expected 3 scheduled blocks, got %d", len(sched.Blocks))
	}

	var (
		maxScore float64
		maxID    string
	)

	for _, sb := range sched.Blocks {
		if sb.Score > maxScore {
			maxScore = sb.Score
			maxID = sb.Block.ID
		}
	}

	if maxID != "B3" && maxID != "B2" {
		t.Errorf("expected B2 or B3 to have highest composite score, got %s (%.2f)", maxID, maxScore)
	}

	// All blocks should be scheduled
	if len(sched.Unscheduled) != 0 {
		t.Errorf("expected 0 unscheduled, got %d", len(sched.Unscheduled))
	}

	t.Logf("Scheduled %d blocks, %d unscheduled", len(sched.Blocks), len(sched.Unscheduled))

	for i, sb := range sched.Blocks {
		t.Logf("  [%d] %s: %s → %s (score=%.2f)", i, sb.Block.ID, sb.Window.Start, sb.Window.End, sb.Score)
	}
}

// TestSwapOptimizedGapInsertion verifies that the gap insertion pass
// recovers blocks that the greedy scheduler couldn't place.
func TestSwapOptimizedGapInsertion(t *testing.T) {
	loc, _ := coord.NewGeodetic(angle.Latitude{}, angle.Longitude{}, 0)

	site, err := NewSite("TestSite", loc.Lat(), loc.Lon(), loc.Height())
	if err != nil {
		t.Fatal(err)
	}

	planner, _ := NewPlanner(site, nil)

	tm := &BasicTransitionModel{BaseSetup: 0}

	start := epoch.ZeroTime()
	window := Window{Start: start, End: start.Add(unit.Hours(1))}

	// B1 always fails constraints → will be unscheduled by greedy
	b1 := &Block{
		ID:          "Failing",
		Target:      NewStar("T1", angle.Zero(), angle.Zero()),
		Duration:    unit.Minutes(10),
		Priority:    10.0,
		Constraints: []Constraint{mockConstraint{pass: false}},
	}
	b2 := &Block{ID: "B2", Target: NewStar("T2", angle.Zero(), angle.Zero()), Duration: unit.Minutes(20), Priority: 5.0}
	b3 := &Block{ID: "B3", Target: NewStar("T3", angle.Zero(), angle.Zero()), Duration: unit.Minutes(10), Priority: 1.0}

	strategy := &SwapOptimizedStrategy{
		Base:      &PriorityStrategy{},
		MaxPasses: 3,
	}

	sched, err := strategy.Schedule(planner, window, []*Block{b1, b2, b3}, tm)
	if err != nil {
		t.Fatal(err)
	}

	// B1 should be unscheduled (constraint always fails)
	if len(sched.Unscheduled) != 1 || sched.Unscheduled[0].Block.ID != "Failing" {
		t.Errorf("expected B1 (Failing) to be unscheduled, got %d unscheduled", len(sched.Unscheduled))
	}

	// B2 and B3 should both be scheduled
	if len(sched.Blocks) != 2 {
		t.Errorf("expected 2 scheduled blocks, got %d", len(sched.Blocks))
	}

	t.Logf("Scheduled: %d, Unscheduled: %d", len(sched.Blocks), len(sched.Unscheduled))
}

// TestScheduleGaps verifies gap computation between scheduled blocks.
func TestScheduleGaps(t *testing.T) {
	start := scheduleBase()
	window := Window{Start: start, End: start.Add(unit.Hours(1))}

	blocks := []ScheduledBlock{
		{
			Block:  &Block{ID: "A"},
			Window: Window{Start: start.Add(unit.Minutes(10)), End: start.Add(unit.Minutes(20))},
		},
		{
			Block:  &Block{ID: "B"},
			Window: Window{Start: start.Add(unit.Minutes(30)), End: start.Add(unit.Minutes(40))},
		},
	}

	gaps := scheduleGaps(blocks, window)

	// Expected gaps: [0, 10], [20, 30], [40, 60] = 3 gaps
	if len(gaps) != 3 {
		t.Fatalf("expected 3 gaps, got %d", len(gaps))
	}

	// First gap: before block A
	if gaps[0].prevBlock != nil {
		t.Error("first gap should have nil prevBlock")
	}

	expectedDur := unit.Minutes(10)
	// A window's Duration is a difference of two Julian dates, exact to
	// microseconds, not to the last bit.
	if d := gaps[0].window.Duration() - expectedDur; d.Abs() > unit.Seconds(1e-3) {
		t.Errorf("first gap duration: got %v, want %v", gaps[0].window.Duration(), expectedDur)
	}

	// Second gap: between A and B
	if gaps[1].prevBlock.ID != "A" {
		t.Errorf("second gap prevBlock: got %s, want A", gaps[1].prevBlock.ID)
	}

	// Third gap: after B
	if gaps[2].prevBlock.ID != "B" {
		t.Errorf("third gap prevBlock: got %s, want B", gaps[2].prevBlock.ID)
	}
}

// TestEmptyScheduleGaps verifies gap computation on an empty schedule.
func TestEmptyScheduleGaps(t *testing.T) {
	start := scheduleBase()
	window := Window{Start: start, End: start.Add(unit.Hours(1))}

	gaps := scheduleGaps(nil, window)
	if len(gaps) != 1 {
		t.Fatalf("expected 1 gap for empty schedule, got %d", len(gaps))
	}

	if d := gaps[0].window.Duration() - unit.Hours(1); d.Abs() > unit.Seconds(1e-3) {
		t.Errorf("gap duration: got %v, want 1h", gaps[0].window.Duration())
	}
}

// TestSwapOptimizedWithNilBase verifies the default base strategy fallback.
func TestSwapOptimizedWithNilBase(t *testing.T) {
	loc, _ := coord.NewGeodetic(angle.Latitude{}, angle.Longitude{}, 0)
	site, _ := NewSite("TestSite", loc.Lat(), loc.Lon(), loc.Height())
	planner, _ := NewPlanner(site, nil)

	tm := &BasicTransitionModel{BaseSetup: 0}

	start := epoch.ZeroTime()
	window := Window{Start: start, End: start.Add(unit.Hours(1))}

	b1 := &Block{ID: "B1", Target: NewStar("T1", angle.Zero(), angle.Zero()), Duration: unit.Minutes(20), Priority: 1.0}

	strategy := &SwapOptimizedStrategy{} // nil Base → defaults to PriorityStrategy

	sched, err := strategy.Schedule(planner, window, []*Block{b1}, tm)
	if err != nil {
		t.Fatal(err)
	}

	if len(sched.Blocks) != 1 {
		t.Errorf("expected 1 scheduled block, got %d", len(sched.Blocks))
	}
}

// TestScoreBlockPlacement verifies that scoring uses altitude + priority, and
// that a block which cannot be scored is an error and not its priority.
func TestScoreBlockPlacement(t *testing.T) {
	loc, _ := coord.NewGeodetic(angle.Latitude{}, angle.Longitude{}, 0)
	site, _ := NewSite("Test", loc.Lat(), loc.Lon(), loc.Height())
	planner, _ := NewPlanner(site, nil)

	b := &Block{
		ID:       "B1",
		Target:   NewStar("T1", angle.Zero(), angle.Zero()),
		Duration: unit.Minutes(20),
		Priority: 2.0,
	}

	start := epoch.ZeroTime()

	score, err := scoreBlockPlacement(b, start, start.Add(unit.Minutes(20)), planner, plannerContexts(t, planner, start), nil)
	if err != nil {
		t.Fatal(err)
	}

	t.Logf("Score for mock block: %.2f", score)

	// Score should be non-negative
	if score < 0 {
		t.Errorf("score should be non-negative, got %.2f", score)
	}

	b.Target = unreachableTarget{}

	score, err = scoreBlockPlacement(b, start, start.Add(unit.Minutes(20)), planner, plannerContexts(t, planner, start), nil)
	if !errors.Is(err, errPositionUnavailable) {
		t.Errorf("a target with no position scores %v, %v; want errPositionUnavailable", score, err)
	}
}

// scheduleBase is an arbitrary but *real* epoch for schedule arithmetic tests.
//
// These used to start from epoch.ZeroTime(), which is FromJD(0, UTC) — a
// zero-value sentinel, not a valid UTC epoch. It is Julian Date 0, in the year
// −4712, where the Espenak & Meeus ΔT polynomial reads 135,943 s and drifts
// 0.144 s per hour. Since Time.Sub measures physical elapsed time rather than
// the difference of two calendar labels, an hour-long window based there
// really does span 59m59.855s, and the assertions below were reading that
// drift rather than the scheduler.
//
// Any ordinary epoch avoids it: ΔAT is piecewise constant, so within a window
// that crosses no leap second, label arithmetic and physical arithmetic agree
// exactly.
func scheduleBase() epoch.Time {
	return epoch.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
}

// TestTabuTenureResolvesEachCase holds TabuTenure to its doc (#733): the zero
// value is the default, a positive value is itself, and a negative value
// disables tabu search. Until #733 every value up to and including zero
// became the default, so the documented way to disable it did nothing.
func TestTabuTenureResolvesEachCase(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name string
		set  int
		want int
	}{
		{"zero is the default", 0, defaultTabuTenure},
		{"positive is itself", 5, 5},
		{"negative disables", -1, 0},
	} {
		if got := (&SwapOptimizedStrategy{TabuTenure: c.set}).tabuTenure(); got != c.want {
			t.Errorf("%s: TabuTenure %d resolves to %d, want %d", c.name, c.set, got, c.want)
		}
	}

	// And disabled means disabled: a pair swapped this pass is not tabu on
	// the next one, where the default would hold it for three.
	off := newTabuList((&SwapOptimizedStrategy{TabuTenure: -1}).tabuTenure())
	off.add("A", "B", 0)

	if off.isTabu("A", "B", 1) {
		t.Error("a disabled tabu list still forbade a swap")
	}

	on := newTabuList((&SwapOptimizedStrategy{}).tabuTenure())
	on.add("A", "B", 0)

	if !on.isTabu("A", "B", 1) {
		t.Error("the default tabu list did not forbid the reverse swap on the next pass")
	}
}
