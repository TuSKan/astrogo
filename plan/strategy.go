package plan

import (
	"fmt"
	"sort"

	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/unit"
)

// SwapOptimizedStrategy wraps a base Strategy with local search post-optimization.
//
// After the base strategy produces an initial schedule, iterative passes try
// to improve it:
//  1. Adjacent swap: swap consecutive blocks and accept if total score improves.
//  2. Gap insertion: fit unscheduled blocks into gaps between scheduled blocks.
//
// Each pass is O(n²) where n is the number of scheduled blocks.
// Optimization is monotonic: the total schedule score never decreases.
//
// IMPORTANT: This is a local search heuristic, not a global optimizer.
// It does not guarantee the globally optimal schedule. This is the same
// trade-off made by production observatory schedulers (ESO/VLT, SCHED, STARS)
// where tractability and monotonic improvement are preferred over the
// NP-hard combinatorial global optimum. Users requiring global optimization
// (e.g., integer programming, branch-and-bound) should implement the
// Strategy interface directly.
type SwapOptimizedStrategy struct {
	// Base is the seed strategy that produces the initial schedule.
	// Defaults to PriorityStrategy if nil.
	Base Strategy

	// MaxPasses limits the number of optimization passes. Default: 20.
	// Optimization stops early if two consecutive passes produce no change.
	MaxPasses int

	// Step is the time increment for constraint validation during
	// swap and insertion feasibility checks. Default: 1 minute.
	Step unit.Duration

	// TabuTenure is the number of passes a swap pair stays tabu. Zero, the
	// zero value, means the default of 3; a negative value disables tabu
	// search.
	TabuTenure int
}

// Schedule produces an optimized schedule by seeding from the base strategy
// and iteratively improving via local search.
func (s *SwapOptimizedStrategy) Schedule(
	planner *Planner,
	window Window,
	blocks []*Block,
	transition TransitionModel,
) (*Schedule, error) {
	ctxAt, err := siteContexts(window.Start, window.End, planner.Site)
	if err != nil {
		return nil, err
	}

	return s.schedule(planner, window, blocks, transition, ctxAt, newRunSky(true))
}

// schedule is Schedule with the Context for each instant of the swap and
// insert passes supplied by ctxAt, and the sky at each instant they check or
// score held in sky for the whole run (nil computes it each time; see runSky).
// The base strategy builds its own.
func (s *SwapOptimizedStrategy) schedule(
	planner *Planner,
	window Window,
	blocks []*Block,
	transition TransitionModel,
	ctxAt func(epoch.Time) *coord.Context,
	sky *runSky,
) (*Schedule, error) {
	// Checked here as well as in the greedy base, since a caller's own Base
	// need not check it.
	if err := checkInterval(window.Start, window.End); err != nil {
		return nil, fmt.Errorf("strategy: window: %w", err)
	}

	if err := checkScheduleSetup(planner, blocks); err != nil {
		return nil, fmt.Errorf("strategy: %w", err)
	}

	base := s.Base
	if base == nil {
		base = &PriorityStrategy{Step: s.Step}
	}

	sched, err := base.Schedule(planner, window, blocks, transition)
	if err != nil {
		return nil, fmt.Errorf("strategy: schedule: %w", err)
	}

	maxPasses := s.MaxPasses
	if maxPasses <= 0 {
		maxPasses = 20
	}

	if err := checkFinite("Step", s.Step); err != nil {
		return nil, fmt.Errorf("scheduler: %w", err)
	}

	step := s.Step
	if step <= 0 {
		step = defaultStep
	}

	// Initialize tabu list for swap-cycle prevention.
	tabu := newTabuList(s.tabuTenure())

	// Iterate until convergence: two consecutive passes with no improvement,
	// or maxPasses reached as a safety cap.
	idlePasses := 0

	for pass := range maxPasses {
		swapped, err := s.swapPass(sched, planner, transition, step, ctxAt, sky, tabu, pass)
		if err != nil {
			return nil, err
		}

		inserted, err := s.insertPass(sched, planner, window, transition, step, ctxAt, sky)
		if err != nil {
			return nil, err
		}

		if swapped || inserted {
			idlePasses = 0
		} else {
			idlePasses++
			if idlePasses >= 2 {
				break // converged: two passes with zero improvement
			}
		}
	}

	return sched, nil
}

// swapPass tries swapping each pair of adjacent blocks. Accepts a swap if:
//   - Both blocks satisfy constraints at their new times
//   - The swapped block i+1 doesn't collide with block i+2
//   - The combined score improves
//
// Returns true if any swap was accepted.
func (s *SwapOptimizedStrategy) swapPass(
	sched *Schedule,
	planner *Planner,
	transition TransitionModel,
	step unit.Duration,
	ctxAt func(epoch.Time) *coord.Context,
	sky *runSky,
	tabu *tabuList,
	passNum int,
) (bool, error) {
	improved := false
	n := len(sched.Blocks)

	// Pre-compute merged constraints per block to avoid re-allocating on every candidate.
	mergedC := make(map[string][]Constraint, n)
	for _, sb := range sched.Blocks {
		if _, ok := mergedC[sb.Block.ID]; !ok {
			mergedC[sb.Block.ID] = mergeConstraints(planner.Constraints, sb.Block.Constraints)
		}
	}

	for i := range n - 1 {
		bi := sched.Blocks[i]
		bj := sched.Blocks[i+1]

		// bj moves into bi's place, after whatever preceded bi, so the
		// setup it needs is the transition from that block, not the one bi
		// needed. Until #547 it took bi's start and bi's SetupTime as they
		// were, and could begin before the slew to it had finished.
		var prev *Block

		prevEnd := sched.Window.Start
		if i > 0 {
			prev = sched.Blocks[i-1].Block
			prevEnd = sched.Blocks[i-1].Window.End
		}

		setupJ, err := transitionOverhead(transition, prev, bj.Block, prevEnd, bi.Window.Start, planner.Site, ctxAt)
		if err != nil {
			return false, fmt.Errorf("plan: swap: %w", err)
		}

		newJStart := bi.Window.Start
		if earliest := prevEnd.Add(setupJ); earliest.After(newJStart) {
			newJStart = earliest
		}

		newJEnd := newJStart.Add(bj.Block.Duration)

		// Validate bj's constraints at the new time.
		okJ, err := checkConstraintsInterval(bj.Block.Target, newJStart, newJEnd, step, planner.Site, ctxAt, sky, mergedC[bj.Block.ID]...)
		if err != nil {
			return false, fmt.Errorf("plan: swap: block %s: %w", bj.Block.ID, err)
		}

		if !okJ {
			continue
		}

		overhead, err := transitionOverhead(transition, bj.Block, bi.Block, newJEnd, newJEnd, planner.Site, ctxAt)
		if err != nil {
			return false, fmt.Errorf("plan: swap: %w", err)
		}

		newIStart := newJEnd.Add(overhead)
		newIEnd := newIStart.Add(bi.Block.Duration)

		// Check window boundary.
		if newIEnd.After(sched.Window.End) {
			continue
		}

		// The block after the pair now follows bi rather than bj, and must
		// still have time for that slew. Ending before it starts is not
		// enough: until #547 that was the whole check, and the block was left
		// starting before the telescope could reach it.
		var setupNext unit.Duration

		if i+2 < n {
			next := sched.Blocks[i+2]

			setupNext, err = transitionOverhead(transition, bi.Block, next.Block, newIEnd, next.Window.Start, planner.Site, ctxAt)
			if err != nil {
				return false, fmt.Errorf("plan: swap: %w", err)
			}

			if newIEnd.Add(setupNext).After(next.Window.Start) {
				continue
			}
		}

		// Validate bi's constraints at the new time.
		okI, err := checkConstraintsInterval(bi.Block.Target, newIStart, newIEnd, step, planner.Site, ctxAt, sky, mergedC[bi.Block.ID]...)
		if err != nil {
			return false, fmt.Errorf("plan: swap: block %s: %w", bi.Block.ID, err)
		}

		if !okI {
			continue
		}

		// Score comparison: accept if total score improves or equals (plateau move).
		// Plateau moves (>=) allow escape from local maxima; oscillation is bounded
		// by the convergence check in Schedule() which stops after two idle passes.
		oldScore := bi.Score + bj.Score

		newJScore, err := scoreBlockPlacement(bj.Block, newJStart, newJEnd, planner, ctxAt, sky)
		if err != nil {
			return false, fmt.Errorf("plan: swap: block %s: %w", bj.Block.ID, err)
		}

		newIScore, err := scoreBlockPlacement(bi.Block, newIStart, newIEnd, planner, ctxAt, sky)
		if err != nil {
			return false, fmt.Errorf("plan: swap: block %s: %w", bi.Block.ID, err)
		}

		newScore := newJScore + newIScore

		if newScore >= oldScore {
			// Check tabu status: skip if this pair was recently swapped.
			if tabu.isTabu(bi.Block.ID, bj.Block.ID, passNum) {
				continue
			}

			sched.Blocks[i] = ScheduledBlock{
				Block:     bj.Block,
				Window:    Window{Start: newJStart, End: newJEnd},
				Score:     newJScore,
				SetupTime: setupJ,
			}
			sched.Blocks[i+1] = ScheduledBlock{
				Block:     bi.Block,
				Window:    Window{Start: newIStart, End: newIEnd},
				Score:     newIScore,
				SetupTime: overhead,
			}

			if i+2 < n {
				sched.Blocks[i+2].SetupTime = setupNext
			}

			improved = true

			// Record the reverse swap as tabu.
			tabu.add(bi.Block.ID, bj.Block.ID, passNum)
		}
	}

	return improved, nil
}

// insertPass tries to insert each unscheduled block into a gap in the schedule.
// Blocks are tried in priority order. Each block is placed in the first gap
// where it fits and satisfies constraints.
// Gaps are computed once per pass (not per candidate) and the schedule is
// re-sorted after all insertions.
//
// Returns true if any block was inserted.
func (s *SwapOptimizedStrategy) insertPass(
	sched *Schedule,
	planner *Planner,
	window Window,
	transition TransitionModel,
	step unit.Duration,
	ctxAt func(epoch.Time) *coord.Context,
	sky *runSky,
) (bool, error) {
	if len(sched.Unscheduled) == 0 {
		return false, nil
	}

	improved := false
	remaining := make([]UnscheduledBlock, 0, len(sched.Unscheduled))

	// Sort unscheduled by priority (highest first) for best gap allocation.
	sortedUnsched := make([]UnscheduledBlock, len(sched.Unscheduled))
	copy(sortedUnsched, sched.Unscheduled)
	sort.SliceStable(sortedUnsched, func(i, j int) bool {
		return sortedUnsched[i].Block.Priority > sortedUnsched[j].Block.Priority
	})

	// Pre-compute merged constraints per unscheduled block.
	mergedC := make(map[string][]Constraint, len(sortedUnsched))
	for _, ub := range sortedUnsched {
		if _, ok := mergedC[ub.Block.ID]; !ok {
			mergedC[ub.Block.ID] = mergeConstraints(planner.Constraints, ub.Block.Constraints)
		}
	}

	// Compute gaps once before iterating over unscheduled blocks.
	gaps := scheduleGaps(sched.Blocks, window)

	for _, ub := range sortedUnsched {
		inserted := false

		for _, gap := range gaps {
			if gap.window.Duration() < ub.Block.Duration {
				continue
			}

			overhead, err := transitionOverhead(transition, gap.prevBlock, ub.Block,
				gap.window.Start, gap.window.Start, planner.Site, ctxAt)
			if err != nil {
				return false, fmt.Errorf("plan: insert: %w", err)
			}

			startTime := gap.window.Start.Add(overhead)
			endTime := startTime.Add(ub.Block.Duration)

			if endTime.After(gap.window.End) {
				continue
			}

			// The block after the gap now follows the inserted one, so the
			// slew to it has to fit too. Until #547 the insertion only had to
			// end by the time that block started, which left it starting
			// before the telescope could reach it.
			var setupNext unit.Duration

			if gap.next >= 0 {
				next := sched.Blocks[gap.next]

				setupNext, err = transitionOverhead(transition, ub.Block, next.Block, endTime, next.Window.Start, planner.Site, ctxAt)
				if err != nil {
					return false, fmt.Errorf("plan: insert: %w", err)
				}

				if endTime.Add(setupNext).After(next.Window.Start) {
					continue
				}
			}

			ok, err := checkConstraintsInterval(ub.Block.Target, startTime, endTime, step, planner.Site, ctxAt, sky, mergedC[ub.Block.ID]...)
			if err != nil {
				return false, fmt.Errorf("plan: insert: block %s: %w", ub.Block.ID, err)
			}

			if ok {
				score, err := scoreBlockPlacement(ub.Block, startTime, endTime, planner, ctxAt, sky)
				if err != nil {
					return false, fmt.Errorf("plan: insert: block %s: %w", ub.Block.ID, err)
				}

				if gap.next >= 0 {
					sched.Blocks[gap.next].SetupTime = setupNext
				}

				sched.Blocks = append(sched.Blocks, ScheduledBlock{
					Block:     ub.Block,
					Window:    Window{Start: startTime, End: endTime},
					Score:     score,
					SetupTime: overhead,
				})
				inserted = true
				improved = true

				// Rebuild gaps to account for the insertion.
				sort.Slice(sched.Blocks, func(i, j int) bool {
					return sched.Blocks[i].Window.Start.Before(sched.Blocks[j].Window.Start)
				})
				gaps = scheduleGaps(sched.Blocks, window)

				break
			}
		}

		if !inserted {
			remaining = append(remaining, ub)
		}
	}

	sched.Unscheduled = remaining

	// Final chronological sort.
	sort.Slice(sched.Blocks, func(i, j int) bool {
		return sched.Blocks[i].Window.Start.Before(sched.Blocks[j].Window.Start)
	})

	return improved, nil
}

// ── Scheduling Helpers ───────────────────────────────────────────────────────

// mergeConstraints combines two constraint slices into a new slice
// without modifying the originals.
func mergeConstraints(a, b []Constraint) []Constraint {
	merged := make([]Constraint, 0, len(a)+len(b))
	merged = append(merged, a...)
	merged = append(merged, b...)

	return merged
}

// scoreBlockPlacement evaluates how desirable a block placement is by
// scoring the target at the observation midpoint, through the Context ctxAt
// gives for that instant.
//
// It was handed the Context of the constraint step nearest the midpoint, and
// a Context fixes the Earth's rotation: for a 15-minute block at the default
// 1-minute step that is 30 s away, up to 7.5′ of altitude, and the swap pass
// compares these scores to decide (#481).
//
// The sky there comes from sky, the run's own record of the instants it has
// asked about, so a swap pass returning to a placement does not compute the
// Moon again (#959), nor the Sun and Moon its constraints read (#913). nil
// computes them, with the score's Moon from the process-wide cache.
//
// A placement that cannot be scored is an error, which ends the schedule as an
// error from a constraint does. The midpoint need not be one of the instants
// the constraints were checked at, so it can be the first to fail.
func scoreBlockPlacement(
	block *Block, start, end epoch.Time, planner *Planner, ctxAt func(epoch.Time) *coord.Context, sky *runSky,
) (float64, error) {
	mid := start.Add(end.Sub(start) / 2)

	return Scorer{
		Site:        planner.Site,
		Context:     ctxAt(mid),
		Constraints: planner.Constraints,
		sky:         sky,
	}.Score(block.Target, mid)
}

// gapInfo describes a gap in the schedule.
type gapInfo struct {
	window    Window
	prevBlock *Block // nil if this is the gap before the first block
	// next is the index in the scheduled blocks of the block the gap ends
	// at, or -1 for the gap after the last block.
	next int
}

// transitionOverhead is the model's overhead from one block to the next: zero
// with no model, and an error naming the transition when the model has no
// answer, or the strategy cannot observe one of the two targets for it.
func transitionOverhead(
	transition TransitionModel,
	from, to *Block,
	fromTime, toTime epoch.Time,
	site *Site,
	ctxAt func(epoch.Time) *coord.Context,
) (unit.Duration, error) {
	if transition == nil {
		return 0, nil
	}

	tr, err := newTransition(from, to, fromTime, toTime, site, ctxAt)
	if err != nil {
		return 0, overheadError(from, to, err)
	}

	oh, err := transition.Overhead(tr)
	if err != nil {
		return 0, overheadError(from, to, err)
	}

	return oh, nil
}

// scheduleGaps computes the gaps between scheduled blocks within a window.
// The returned gaps are ordered chronologically.
func scheduleGaps(blocks []ScheduledBlock, window Window) []gapInfo {
	if len(blocks) == 0 {
		return []gapInfo{{window: window, prevBlock: nil, next: -1}}
	}

	gaps := make([]gapInfo, 0, len(blocks)+1)

	// Gap before first block.
	if window.Start.Before(blocks[0].Window.Start) {
		gaps = append(gaps, gapInfo{
			window:    Window{Start: window.Start, End: blocks[0].Window.Start},
			prevBlock: nil,
			next:      0,
		})
	}

	// Gaps between blocks.
	for i := range len(blocks) - 1 {
		gapStart := blocks[i].Window.End

		gapEnd := blocks[i+1].Window.Start
		if gapStart.Before(gapEnd) {
			gaps = append(gaps, gapInfo{
				window:    Window{Start: gapStart, End: gapEnd},
				prevBlock: blocks[i].Block,
				next:      i + 1,
			})
		}
	}

	// Gap after last block.
	lastEnd := blocks[len(blocks)-1].Window.End
	if lastEnd.Before(window.End) {
		gaps = append(gaps, gapInfo{
			window:    Window{Start: lastEnd, End: window.End},
			prevBlock: blocks[len(blocks)-1].Block,
			next:      -1,
		})
	}

	return gaps
}

// ── Tabu Search ──────────────────────────────────────────────────────────────

// defaultTabuTenure is the tenure a zero TabuTenure stands for.
const defaultTabuTenure = 3

// tabuTenure resolves TabuTenure to the tenure the tabu list is built with:
// the default for zero, nothing for a negative value — newTabuList's zero,
// which isTabu reads as disabled — and the value itself otherwise.
func (s *SwapOptimizedStrategy) tabuTenure() int {
	switch {
	case s.TabuTenure == 0:
		return defaultTabuTenure
	case s.TabuTenure < 0:
		return 0
	default:
		return s.TabuTenure
	}
}

// tabuKey identifies a pair of blocks that were recently swapped.
type tabuKey struct{ a, b string }

// tabuList prevents swap oscillation by tracking recently swapped block pairs.
// A swap pair remains tabu for `tenure` passes after being recorded.
type tabuList struct {
	set    map[tabuKey]int // value = pass number when added
	tenure int
}

func newTabuList(tenure int) *tabuList {
	return &tabuList{
		set:    make(map[tabuKey]int),
		tenure: tenure,
	}
}

// isTabu returns true if swapping (a, b) is currently forbidden.
func (t *tabuList) isTabu(a, b string, currentPass int) bool {
	if t.tenure == 0 {
		return false
	}
	// Check both orderings
	if pass, ok := t.set[tabuKey{a, b}]; ok && currentPass-pass < t.tenure {
		return true
	}

	if pass, ok := t.set[tabuKey{b, a}]; ok && currentPass-pass < t.tenure {
		return true
	}

	return false
}

// add records that blocks (a, b) were swapped at passNum.
func (t *tabuList) add(a, b string, passNum int) {
	t.set[tabuKey{a, b}] = passNum
}
