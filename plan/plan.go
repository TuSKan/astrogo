package plan

import (
	"cmp"
	"container/list"
	"errors"
	"fmt"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/coord"
	eph "github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/internal/parallel"
	"github.com/TuSKan/astrogo/vector"

	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/unit"
)

// Planner evaluates coord.Objects against a set of Constraints at a given Site.
type Planner struct {
	Site        *Site
	Constraints []Constraint
}

// NewPlanner creates a new Planner for the given site and constraints.
func NewPlanner(site *Site, constraints []Constraint) (*Planner, error) {
	return &Planner{
		Site:        site,
		Constraints: constraints,
	}, nil
}

// Observable returns true if all constraints are satisfied for obj at time t.
func (p *Planner) Observable(obj Observable, t epoch.Time) (bool, error) {
	eval, err := IsObservable(obj, p.Site, t, p.Constraints...)
	if err != nil {
		return false, err
	}

	return eval.Observable, nil
}

// FilterObservable returns the subset of objects that satisfy all constraints
// at the given time. Objects are evaluated concurrently.
func (p *Planner) FilterObservable(objects []Observable, t epoch.Time) ([]Observable, error) {
	results, err := parallel.Map(objects, 0, func(_ int, obj Observable) (bool, error) {
		return p.Observable(obj, t)
	})
	if err != nil {
		return nil, fmt.Errorf("plan: filter visibility: %w", err)
	}

	var filtered []Observable

	for i, ok := range results {
		if ok {
			filtered = append(filtered, objects[i])
		}
	}

	return filtered, nil
}

// RankedObject pairs an object with its observability score.
type RankedObject struct {
	Object Observable
	Score  float64 // e.g., peak altitude in degrees
}

// RankObservable ranks objects by their maximum altitude within the given
// time window. Only objects that satisfy constraints at least once in the
// window are included. Objects are evaluated concurrently.
//
// The maximum comes from [TransitEstimate], whose coarse scan steps ten
// minutes. That finds a star's or a planet's culmination, but can step over a
// satellite pass, which lasts a few minutes; rank satellites by
// [SatellitePasses] instead.
func (p *Planner) RankObservable(objects []Observable, w Window) ([]RankedObject, error) {
	start, end := w.Start, w.End

	// A window or a site that no target can be ranked in is not the fault of
	// the first target to meet it, so its error names none.
	if len(objects) > 0 {
		if _, err := siteContexts(start, end, p.Site); err != nil {
			return nil, fmt.Errorf("plan: rank: %w", err)
		}
	}

	type scored struct {
		obj   Observable
		score float64
		ok    bool
	}

	results, err := parallel.Map(objects, 0, func(_ int, obj Observable) (scored, error) {
		if obj == nil {
			return scored{}, ErrNilTarget
		}

		// TransitEstimate only needs coord.Object's ICRS(t). No concrete
		// Observable in this package (Star, Planet, Asteroid, Satellite, ...)
		// implements coord.Object directly, so asObject wraps it, keeping
		// MovingBody: the peak altitude is the score, and for the Moon or a
		// satellite it is only right from the observer's position (#483).
		transitTime, peakAlt, err := TransitEstimate(asObject(obj), p.Site, Window{Start: start, End: end})
		if err != nil {
			return scored{}, targetError(obj, "peak altitude", err)
		}

		observable, err := p.Observable(obj, transitTime)
		if err != nil {
			return scored{}, err
		}

		return scored{obj: obj, score: peakAlt.Degrees(), ok: observable}, nil
	})
	if err != nil {
		return nil, fmt.Errorf("plan: rank: %w", err)
	}

	ranked := make([]RankedObject, 0, len(results))

	for _, r := range results {
		if r.ok {
			ranked = append(ranked, RankedObject{
				Object: r.obj,
				Score:  r.score,
			})
		}
	}

	// Sort by score descending. No NaN reaches the sort: a target with no
	// finite altitude has already ended the ranking with TransitEstimate's
	// error.
	slices.SortFunc(ranked, func(a, b RankedObject) int {
		return cmp.Compare(b.Score, a.Score)
	})

	return ranked, nil
}

// Evaluation represents the aggregated result of multiple constraint checks.
//
// Only Results and Observable survive JSON: Position and AltAz have no JSON
// form, and come out as empty objects.
type Evaluation struct {
	Results    []Result
	Position   coord.ICRS
	AltAz      coord.AltAz
	Observable bool
}

// IsObservable evaluates all provided constraints against a target at a specific
// time and site. It returns an Evaluation containing the outcome and individual
// constraint results.
//
// When a constraint implements ConstraintCtx, the pre-built coord.Context is
// shared, avoiding redundant SOFA matrix computations (~91 µs each). This
// reduces cost from O(N) Context allocations to O(1) for N constraints.
//
// It returns an error when the target cannot be placed in the sky, for lack of a
// position or of a finite altitude ([coord.ErrNotFinite]), or when a constraint
// cannot be evaluated, and not when a constraint is simply not satisfied.
func IsObservable(
	obj Observable,
	site *Site,
	t epoch.Time,
	constraints ...Constraint,
) (Evaluation, error) {
	eval, err := isObservableCtx(obj, t, site, nil, nil, constraints...)
	return eval, err
}

// namedError is an error whose text gives the name of the target it is about,
// as the Position errors of this package's own bodies do, so that targetError
// does not give it again. The text alone does not say so: "status 503: " is
// not about a target called 3, nor one called 503.
type namedError struct {
	error

	target string
}

func (e namedError) Unwrap() error { return e.error }

// targetError wraps err, met doing what for obj, with obj's name, unless err is
// a namedError that gives it already. obj must not be nil.
func targetError(obj Observable, what string, err error) error {
	name := obj.Name()

	var named namedError
	if errors.As(err, &named) && named.target == name {
		return fmt.Errorf("plan: %s: %w", what, err)
	}

	return fmt.Errorf("plan: %s: %s: %w", name, what, err)
}

// isObservableCtx is the internal implementation of IsObservable that also
// returns the coord.Context, allowing callers to reuse it for subsequent
// coordinate work at the same epoch.
//
// If ctx is non-nil it is reused; otherwise a new Context is created.
func isObservableCtx(
	obj Observable,
	t epoch.Time,
	site *Site,
	ctx *coord.Context,
	sky *runSky,
	constraints ...Constraint,
) (Evaluation, error) {
	switch {
	case obj == nil:
		return Evaluation{}, ErrNilTarget
	case site == nil:
		return Evaluation{}, ErrNilSite
	}

	pos, err := obj.Position(t)
	if err != nil {
		return Evaluation{}, targetError(obj, "evaluate position", err)
	}

	if ctx == nil {
		if ctx, err = siteContext(t, site); err != nil {
			return Evaluation{}, fmt.Errorf("plan: evaluate: %w", err)
		}
	}

	altAz, err := observedAltAz(obj, t, ctx, pos)
	if err != nil {
		return Evaluation{}, targetError(obj, "evaluate AltAz", err)
	}

	eval := Evaluation{
		Observable: true,
		Results:    make([]Result, 0, len(constraints)),
		Position:   pos,
		AltAz:      altAz,
	}

	for _, c := range constraints {
		res, err := checkConstraint(c, obj, t, site, ctx, sky)
		if err != nil {
			return Evaluation{}, targetError(obj, "constraint check", err)
		}

		eval.Results = append(eval.Results, res)
		if !res.Pass {
			eval.Observable = false
		}
	}

	return eval, nil
}

// ── Scoring ──────────────────────────────────────────────────────────────────

// ScoredTarget pairs an Observable with its calculated desirability score.
type ScoredTarget struct {
	Object Observable
	Score  float64
}

// Prioritized is an optional interface that targets can implement to provide
// a base priority for scoring.
type Prioritized interface {
	Priority() float64
}

// ScoreConfig controls the weights of the composite merit function used by
// Scorer. All weights are normalized internally; they do not need
// to sum to 1.0.
type ScoreConfig struct {
	// AltitudeWeight controls the contribution of the target's current
	// altitude (normalized to 0–1 via alt/90°). Higher altitude means
	// lower airmass and better photometric conditions.
	// Default: 0.5
	AltitudeWeight float64

	// UrgencyWeight controls the contribution of time pressure.
	// Targets that are about to set receive a higher urgency score.
	// The urgency term is 1/max(hours_until_set, 0.5), capped at 1.0.
	// Default: 0.3
	UrgencyWeight float64

	// MoonWeight controls the contribution of lunar separation.
	// Targets far from the Moon score higher. The term ramps linearly
	// from 0 at 0° separation to 1.0 at MoonFullPenalty.
	// Default: 0.2
	MoonWeight float64

	// MoonFullPenalty is the separation at which the Moon penalty reaches
	// zero. Below this angle, the penalty is proportional. Zero or less
	// means the default.
	// Default: 30°
	MoonFullPenalty angle.Angle
}

// DefaultScoreConfig returns the default scoring weights.
func DefaultScoreConfig() ScoreConfig {
	return ScoreConfig{
		AltitudeWeight:  0.5,
		UrgencyWeight:   0.3,
		MoonWeight:      0.2,
		MoonFullPenalty: angle.Deg(30),
	}
}

// normalize ensures all weights are non-negative and computes the total
// for normalization. Returns (wAlt, wUrg, wMoon) normalized to sum to 1.0.
func (sc ScoreConfig) normalize() (wAlt, wUrg, wMoon float64) {
	a := math.Max(sc.AltitudeWeight, 0)
	u := math.Max(sc.UrgencyWeight, 0)
	m := math.Max(sc.MoonWeight, 0)

	total := a + u + m
	if total == 0 {
		// All zero — fall back to altitude-only
		return 1, 0, 0
	}

	return a / total, u / total, m / total
}

// moonPosCacheSize bounds the number of distinct epochs moonSepCache holds
// at once. Rank and Scorer evaluate many targets concurrently
// (errgroup), each potentially at its own epoch (e.g. a per-object peak-time
// search) — a single-entry cache thrashes to a ~0% hit rate under that
// access pattern, since every concurrent lookup at a different epoch evicts
// the last one before it can be reused. A small bounded LRU lets the common
// case (several targets, or several constraint checks for one target,
// sharing the same epoch) actually hit.
const moonPosCacheSize = 32

// moonPosEntry is the cached Moon position for one epoch: its apparent
// geocentric vector, which each site turns into its own direction.
type moonPosEntry struct {
	t   epoch.Time
	vec vector.Vec3
}

// moonSepCache caches the Moon's geocentric vector per epoch to avoid
// redundant ephemeris lookups when scoring many targets at or near the same
// time.
var moonSepCache = struct {
	mu      sync.Mutex
	entries map[epoch.Time]*list.Element // epoch.Time is a comparable value type
	order   *list.List                   // front = most recently used
}{
	entries: make(map[epoch.Time]*list.Element, moonPosCacheSize),
	order:   list.New(),
}

// getMoonGeocentricVec returns the Moon's apparent geocentric vector,
// caching per-epoch. It is a vector rather than a direction because the
// direction depends on the site (see topocentricPosition).
func getMoonGeocentricVec(t epoch.Time) (vector.Vec3, error) {
	moonSepCache.mu.Lock()

	if el, ok := moonSepCache.entries[t]; ok {
		moonSepCache.order.MoveToFront(el)

		vec := el.Value.(moonPosEntry).vec //nolint:forcetypeassert // only this cache ever inserts list elements

		moonSepCache.mu.Unlock()

		return vec, nil
	}

	moonSepCache.mu.Unlock()

	moon := NewMoon(eph.Default())

	vec, err := moon.GeocentricVec(t)
	if err != nil {
		return vector.Vec3{}, fmt.Errorf("plan: moon: %w", err)
	}

	moonSepCache.mu.Lock()
	defer moonSepCache.mu.Unlock()

	// Another goroutine may have populated this epoch while we computed it;
	// re-check to avoid a duplicate list entry.
	if el, ok := moonSepCache.entries[t]; ok {
		moonSepCache.order.MoveToFront(el)

		return el.Value.(moonPosEntry).vec, nil //nolint:forcetypeassert // only this cache ever inserts list elements
	}

	el := moonSepCache.order.PushFront(moonPosEntry{t: t, vec: vec})
	moonSepCache.entries[t] = el

	if moonSepCache.order.Len() > moonPosCacheSize {
		oldest := moonSepCache.order.Back()
		if oldest != nil {
			moonSepCache.order.Remove(oldest)
			delete(moonSepCache.entries, oldest.Value.(moonPosEntry).t) //nolint:forcetypeassert // only this cache ever inserts list elements
		}
	}

	return vec, nil
}

// urgencyProbes are the offsets from the scoring instant at which
// estimateHoursUntilSet evaluates a target's altitude, nearest first.
var urgencyProbes = [...]unit.Duration{
	30 * 60,
	1 * 3600,
	2 * 3600,
	4 * 3600,
	8 * 3600,
}

// estimateHoursUntilSet computes a lightweight estimate of how many hours
// remain before the target sets below minAlt. It evaluates altitude at a
// small set of future offsets to avoid the cost of a full EventSolver call.
//
// Returns math.Inf(1) if the target is still above threshold at all probe
// points (circumpolar or very long visibility window).
//
// The probes move a copy of ctx, the scoring instant's, with SetTime, and
// leave ctx where the caller has it. They were five full Contexts per score
// (#481); SetTime holds every probe to ≲0.007″ of a full Context, against an
// interpolation whose own error is degrees.
func estimateHoursUntilSet(obj Observable, t epoch.Time, ctx *coord.Context, currentAlt float64) float64 {
	// If already below horizon, urgency is maximum.
	if currentAlt <= 0 {
		return 0
	}

	// The last instant known to be above the horizon, starting from now.
	prevHours, prevAlt := 0.0, currentAlt

	probe := *ctx

	for _, offset := range urgencyProbes {
		ft := t.Add(offset)

		pos, err := obj.Position(ft)
		if err != nil {
			continue
		}

		probe.SetTime(ft)

		aa, err := observedAltAz(obj, ft, &probe, pos)
		if err != nil {
			continue
		}

		alt := aa.Alt().Degrees()
		if alt <= 0 {
			// The target sets between the last probe it was up at and this
			// one, so interpolate across that interval. Until #554 this
			// interpolated from now instead, ignoring every probe the target
			// was still up at: one that had just risen came out about to set,
			// 1.6 h against a true 7.1 h.
			hours := offset.Hours()

			return prevHours + (hours-prevHours)*prevAlt/(prevAlt-alt)
		}

		prevHours, prevAlt = offset.Hours(), alt
	}

	// Still up at +8h — not urgent at all.
	return math.Inf(1)
}

// Scorer ranks targets by a configurable merit function.
//
// Site is required. A zero Config uses DefaultScoreConfig(), and Context and
// Constraints may be left unset.
//
// A Scorer is safe to reuse across targets and times; Score holds no state.
type Scorer struct {
	// Site is where the observing happens. Required.
	Site *Site

	// Config is the merit weighting. The zero value means
	// DefaultScoreConfig().
	Config ScoreConfig

	// Context, when set, is reused instead of building one per call — the
	// ~91 µs Apco13 solve. It fixes the epoch, so a Scorer carrying one is
	// only valid for scoring at that instant; leave it nil to score across
	// times.
	Context *coord.Context

	// Constraints are the requirements a target must satisfy to score above
	// zero.
	Constraints []Constraint

	// sky, when set, is the scheduling run's record of the sky at each
	// instant it has asked about: the constraints' Sun and Moon, and the
	// Moon's place the score uses when the run keeps one. nil computes them,
	// with the score's Moon from the process-wide cache. See runSky.
	sky *runSky
}

// moonPlaces is the Moon's apparent geocentric vector at each instant one
// scheduling run has scored, held for the whole run and dropped with it.
//
// A run's instants are its placements' midpoints, and its swap pass returns to
// every one of them on every pass. The process-wide cache keeps the last
// moonPosCacheSize, so once a schedule has more placements than that each
// return was a miss: a 100-block schedule needed the Moon at 100 instants and
// computed it 2,100 times (#959). The run knows its own instants, so it keeps
// them; a failure is returned and never kept.
type moonPlaces map[epoch.Time]vector.Vec3

// at is the Moon's vector at t, computed once per run.
func (m moonPlaces) at(t epoch.Time) (vector.Vec3, error) {
	if v, ok := m[t]; ok {
		return v, nil
	}

	v, err := getMoonGeocentricVec(t)
	if err != nil {
		return vector.Vec3{}, err
	}

	m[t] = v

	return v, nil
}

// Score calculates a composite desirability score for a target at a given time.
//
// The composite score combines three factors:
//
//  1. Altitude merit:  alt / 90° (0–1), rewarding lower airmass.
//  2. Urgency merit:   1 / max(hours_until_set, 0.5), capped at 1.0.
//     Targets about to set are prioritized over those with hours of visibility.
//  3. Moon separation: min(separation / threshold, 1.0).
//     Targets far from the Moon score higher.
//
// The weighted composite is multiplied by the target's priority if it
// implements the Prioritized interface. A target failing any constraint scores
// zero.
func (s Scorer) Score(obj Observable, t epoch.Time) (float64, error) {
	ctx := s.Context
	if ctx == nil {
		var err error
		if ctx, err = siteContext(t, s.Site); err != nil {
			return 0, err
		}
	}

	eval, err := isObservableCtx(obj, t, s.Site, ctx, s.sky, s.Constraints...)
	if err != nil {
		return 0, err
	}

	if !eval.Observable {
		return 0, nil
	}

	sc := s.Config
	if sc == (ScoreConfig{}) {
		sc = DefaultScoreConfig()
	}

	wAlt, wUrg, wMoon := sc.normalize()

	// ── Altitude merit (0–1) ────────────────────────────────────────────
	altDeg := eval.AltAz.Alt().Degrees()
	altMerit := math.Max(altDeg/90.0, 0)

	// ── Urgency merit (0–1) ─────────────────────────────────────────────
	var urgMerit float64

	if wUrg > 0 {
		hoursLeft := estimateHoursUntilSet(obj, t, ctx, altDeg)
		urgMerit = math.Min(1.0/(math.Max(hoursLeft, 0.5)), 1.0)
	}

	// ── Moon separation merit (0–1) ──────────────────────────────────────
	moonMerit := 1.0 // default: no penalty if Moon lookup fails

	if wMoon > 0 {
		// Both as the site sees them: the Moon's parallax moves it up to
		// 0.95° from where the Earth's center has it (#634).
		moonVec, err := s.moonAt(t)
		if err == nil {
			pos, posErr := topocentricPosition(obj, t, ctx)
			if posErr != nil {
				pos = eval.Position
			}

			sep := coord.Separation(pos, topocentricDirection(moonVec, ctx))

			threshold := sc.MoonFullPenalty
			if threshold <= 0 {
				threshold = angle.Deg(30)
			}

			moonMerit = math.Min(sep.Radians()/threshold.Radians(), 1.0)
		}
	}

	// ── Composite ────────────────────────────────────────────────────────
	score := wAlt*altMerit + wUrg*urgMerit + wMoon*moonMerit

	// Scale to a familiar 0–90 range (like the old altitude-based score)
	// so that priority multipliers remain interpretable.
	score *= 90.0

	// Apply priority if available.
	if p, ok := obj.(Prioritized); ok {
		score *= p.Priority()
	}

	return score, nil
}

// moonAt is the Moon's vector at t: from the scheduling run's own record when
// the Scorer carries one, from the process-wide cache otherwise.
func (s Scorer) moonAt(t epoch.Time) (vector.Vec3, error) {
	if s.sky != nil && s.sky.moon != nil {
		return s.sky.moon.at(t)
	}

	return getMoonGeocentricVec(t)
}

// RankObservables evaluates and ranks a list of targets based on their
// composite observability score at a specific time and site.
// Objects are evaluated concurrently.
//
// They share one [coord.Context], built for the instant, since the ~100 µs
// Apco13 solve is the same for every target, and one bracket to estimate each
// target's urgency across. A [ConstraintCtx] is handed the Context from every
// goroutine at once, so it must only read it; see that interface.
func RankObservables(
	objs []Observable,
	site *Site,
	t epoch.Time,
	constraints ...Constraint,
) ([]ScoredTarget, error) {
	// Nothing to score needs no Context, and no site.
	if len(objs) == 0 {
		return nil, nil
	}

	ctx, err := siteContext(t, site)
	if err != nil {
		return nil, err
	}

	// Each target's urgency moves a copy of ctx as far as the farthest probe.
	// A new Context holds the series at t alone, so every copy evaluated them
	// again for the instant a day on, the same one for every target: 90% of a
	// ranking (#951). Moved there and back, ctx is at t exactly as NewContext
	// placed it and keeps what the move evaluated, so the copies interpolate.
	ctx.SetTime(t.Add(urgencyProbes[len(urgencyProbes)-1]))
	ctx.SetTime(t)

	scores, err := parallel.Map(objs, 0, func(_ int, obj Observable) (float64, error) {
		return Scorer{Site: site, Context: ctx, Constraints: constraints}.Score(obj, t)
	})
	if err != nil {
		return nil, fmt.Errorf("plan: score: %w", err)
	}

	var scored []ScoredTarget

	for i, s := range scores {
		if s > 0 {
			scored = append(scored, ScoredTarget{
				Object: objs[i],
				Score:  s,
			})
		}
	}

	// Sort by score descending.
	//
	// No NaN reaches the sort: the `s > 0` filter above already drops one,
	// since every comparison against a NaN is false. slices.SortFunc rather
	// than sort.Slice is for the 1.7x it measures, not for a behavior change.
	//
	// That filter is worth a second look on its own account — it discards an
	// unscoreable target silently, indistinguishably from one that scored
	// zero — but that is a question about the filter, not about the sort.
	slices.SortFunc(scored, func(a, b ScoredTarget) int {
		return cmp.Compare(b.Score, a.Score)
	})

	return scored, nil
}

// maxObservableStep is the maximum step size allowed for sampled observability
// searches. Steps larger than this risk silently missing short visibility
// windows and produce unreliable results.
var maxObservableStep = unit.Minutes(15)

// ObservableWindows computes the time intervals where the target satisfies all
// provided constraints by sampling w at the given cadence.
//
// Transition boundaries are refined using binary search (sub-second precision),
// eliminating the ±step quantization error of pure grid search.
//
// The step must be positive and at most 15 minutes. Larger steps risk missing
// short visibility windows entirely and will return an error. A window that
// ends before it starts is ErrReversedInterval, and one whose Start or End is
// not a finite time is ErrNonFiniteInterval.
func ObservableWindows(
	obj Observable,
	site *Site,
	w Window,
	step unit.Duration,
	constraints ...Constraint,
) ([]Window, error) {
	start, end := w.Start, w.End

	ctxAt, err := siteContexts(start, end, site)
	if err != nil {
		return nil, err
	}

	return observableWindows(obj, start, end, step, site, ctxAt, constraints...)
}

// observableWindows is ObservableWindows with the Context for each instant
// supplied by ctxAt, for the reason visibleIntervals gives.
func observableWindows(
	obj Observable,
	start, end epoch.Time,
	step unit.Duration,
	site *Site,
	ctxAt func(epoch.Time) *coord.Context,
	constraints ...Constraint,
) ([]Window, error) {
	// For the reason visibleIntervals checks it (#996).
	if err := checkInterval(start, end); err != nil {
		return nil, err
	}

	if err := checkFinite("step", step); err != nil {
		return nil, err
	}

	if step <= 0 {
		return nil, fmt.Errorf("%w: %v", ErrStepNotPositive, step)
	}

	if step > maxObservableStep {
		return nil, fmt.Errorf("%w: %v exceeds maximum %v", ErrStepTooLarge, step, maxObservableStep)
	}

	// Observability check function for bisection refinement.
	// The sampling loop below propagates IsObservable's error directly. This
	// closure exists for refineBisect, and used to swallow it — so a check
	// that failed mid-bisection did not drop the window, it moved the refined
	// boundary, and the caller got a rise or set time that was quietly wrong
	// rather than absent.
	checkObs := func(t epoch.Time) (bool, error) {
		eval, err := isObservableCtx(obj, t, site, ctxAt(t), nil, constraints...)
		if err != nil {
			return false, fmt.Errorf("plan: observability at %s: %w",
				t.Format(time.RFC3339), err)
		}

		return eval.Observable, nil
	}

	var windows []Window

	inWindow := false

	var (
		windowStart epoch.Time
		prevT       epoch.Time
	)

	hasPrev := false
	prevOK := false

	for t, more := start, !start.After(end); more; t, more = nextSample(t, end, step) {
		eval, err := isObservableCtx(obj, t, site, ctxAt(t), nil, constraints...)
		if err != nil {
			return nil, err
		}

		if eval.Observable && !inWindow {
			if hasPrev {
				windowStart, err = refineBisect(prevT, t, prevOK, checkObs)
				if err != nil {
					return nil, err
				}
			} else {
				windowStart = t
			}

			inWindow = true
		} else if !eval.Observable && inWindow {
			windowEnd, err := refineBisect(prevT, t, prevOK, checkObs)
			if err != nil {
				return nil, err
			}

			windows = append(windows, Window{
				Start: windowStart,
				End:   windowEnd,
			})
			inWindow = false
		}

		prevT = t
		prevOK = eval.Observable
		hasPrev = true
	}

	// Close the final window if the target was observable at the end of the range.
	if inWindow {
		windows = append(windows, Window{
			Start: windowStart,
			End:   end,
		})
	}

	return windows, nil
}
