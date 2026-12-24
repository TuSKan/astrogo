package plan

import (
	"fmt"
	"math"
	"slices"
	"sort"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/atmosphere"
	"github.com/TuSKan/astrogo/coord"
	eph "github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/internal/gofaext"
	"github.com/TuSKan/astrogo/unit"
)

// EventFamily classifies the broad category of an astronomical event.
type EventFamily int

const (
	// EventFamilyVisibility encompasses events related to an observer's local horizon (e.g. rise, set, transit).
	EventFamilyVisibility EventFamily = iota
	// EventFamilyRelativeGeometry encompasses events dependent on the angular relationship
	// between bodies (e.g. conjunction, opposition, greatest elongation).
	EventFamilyRelativeGeometry
	// EventFamilyOverlap encompasses events where physical bodies obscure one another (e.g. eclipses, occultations).
	EventFamilyOverlap
	// EventFamilyIllumination encompasses events related to phase and illumination (e.g. moon phases).
	EventFamilyIllumination
)

func (f EventFamily) String() string {
	switch f {
	case EventFamilyVisibility:
		return "Visibility"
	case EventFamilyRelativeGeometry:
		return "Relative Geometry"
	case EventFamilyOverlap:
		return "Overlap"
	case EventFamilyIllumination:
		return "Illumination"
	default:
		return "Unknown"
	}
}

// EventKind identifies the specific astronomical event within a family.
type EventKind int

const (
	// -- FamilyVisibility --

	// EventRise represents the target crossing upward through the threshold altitude.
	EventRise EventKind = iota
	// EventSet represents the target crossing downward through the threshold altitude.
	EventSet
	// EventTransit represents the target reaching its local maximum altitude.
	EventTransit

	// -- FamilyRelativeGeometry --

	// EventConjunction represents two targets having the same geocentric
	// apparent right ascension of date (ΔRA = 0 on the true equator of date).
	EventConjunction
	// EventConjunctionEcliptic represents two targets having the same ecliptic longitude (Δλ = 0).
	EventConjunctionEcliptic
	// EventAppulse represents the moment of minimum angular separation between two targets.
	EventAppulse
	// EventOpposition represents two targets whose geocentric ecliptic
	// longitudes differ by 180°: the definition of the Astronomical Almanac,
	// Meeus (Astronomical Algorithms, ch. 36) and JPL Horizons. It is not the
	// instant their right ascensions differ by 180°, which a body with ecliptic
	// latitude reaches at a different time: up to 51 hours apart for Mars over
	// 2000–2040, and 3 hours for the Full Moon.
	EventOpposition
	// EventGreatestElongationEast represents the maximum angular separation of an inner planet east of the Sun.
	EventGreatestElongationEast
	// EventGreatestElongationWest represents the maximum angular separation of an inner planet west of the Sun.
	EventGreatestElongationWest
	// EventQuadratureEast represents a target being 90 degrees east of the Sun.
	EventQuadratureEast
	// EventQuadratureWest represents a target being 90 degrees west of the Sun.
	EventQuadratureWest

	// -- FamilyOverlap (Phase 2/3) --

	// EventOccultationStart represents the start of an occultation.
	EventOccultationStart
	// EventOccultationEnd represents the end of an occultation.
	EventOccultationEnd
	// EventEclipseStart represents the start of an eclipse.
	EventEclipseStart
	// EventEclipseEnd represents the end of an eclipse.
	EventEclipseEnd
	// EventIngress represents the ingress of a transit or eclipse.
	EventIngress
	// EventEgress represents the egress of a transit or eclipse.
	EventEgress

	// -- FamilyIllumination (Phase 3) --

	// EventNewMoon is when the Sun-Moon elongation is 0°.
	EventNewMoon
	// EventFirstQuarter is when the Sun-Moon elongation is 90°.
	EventFirstQuarter
	// EventFullMoon is when the Sun-Moon elongation is 180°.
	EventFullMoon
	// EventLastQuarter is when the Sun-Moon elongation is 270°.
	EventLastQuarter
	// EventMaxIllumination is when the illumination is maximal.
	EventMaxIllumination
	// EventMinIllumination is when the illumination is minimal.
	EventMinIllumination
)

const (
	// EventAnyVisibility is a wildcard to find Rise, Set, and Transit in a single pass.
	EventAnyVisibility EventKind = -1
)

func (k EventKind) String() string {
	switch k { //nolint:exhaustive // only named kinds have string representation
	case EventRise:
		return "Rise"
	case EventSet:
		return "Set"
	case EventTransit:
		return "Transit"
	case EventConjunction:
		return "Conjunction"
	case EventConjunctionEcliptic:
		return "Conjunction (Ecl. Lon.)"
	case EventAppulse:
		return "Appulse"
	case EventOpposition:
		return "Opposition"
	case EventGreatestElongationEast:
		return "Greatest Elongation East"
	case EventGreatestElongationWest:
		return "Greatest Elongation West"
	case EventQuadratureEast:
		return "Quadrature East"
	case EventQuadratureWest:
		return "Quadrature West"
	case EventOccultationStart:
		return "Occultation Start"
	case EventOccultationEnd:
		return "Occultation End"
	case EventEclipseStart:
		return "Eclipse Start"
	case EventEclipseEnd:
		return "Eclipse End"
	case EventIngress:
		return "Ingress"
	case EventEgress:
		return "Egress"
	case EventNewMoon:
		return "New Moon"
	case EventFirstQuarter:
		return "First Quarter"
	case EventFullMoon:
		return "Full Moon"
	case EventLastQuarter:
		return "Last Quarter"
	case EventMaxIllumination:
		return "Max Illumination"
	case EventMinIllumination:
		return "Min Illumination"
	default:
		return "Unknown"
	}
}

// EventSpec formally defines what type of astronomical event is being solved for.
type EventSpec struct {
	Target    Observable
	Other     Observable
	Observer  *Site
	Family    EventFamily
	Kind      EventKind
	Threshold angle.Angle

	// UpperLimb applies Threshold to the target's upper limb rather than its
	// center, for a visibility event: at every instant the solver raises the
	// target's geometric altitude by its semi-diameter then, half its
	// [AngularDiameter], so a target whose distance varies is held to the
	// size it has at that moment. The target must be a [MovingBody] with a
	// known radius.
	//
	// [MoonEvents] sets it against [Site.RiseSetThreshold], which is the
	// almanac's moonrise: the upper limb on the horizon, with the Moon's
	// semi-diameter as it is at each instant, from 14.7′ to 16.8′.
	UpperLimb bool
}

// Validate checks if the Spec configuration is fully provided for its type.
func (s EventSpec) Validate() error {
	if s.Target == nil {
		return ErrNoPrimaryTarget
	}

	switch s.Family {
	case EventFamilyVisibility:
		if s.Observer == nil {
			return ErrNoObserverLocation
		}

		if _, ok := s.Target.(MovingBody); s.UpperLimb && !ok {
			return ErrUpperLimbNeedsBody
		}
	case EventFamilyRelativeGeometry, EventFamilyOverlap:
		if s.Other == nil && !isPhaseEvent(s.Kind) {
			return fmt.Errorf("%w: %v", ErrNoSecondaryTarget, s.Kind)
		}
	case EventFamilyIllumination:
		// Illumination events need only a Target; the Sun is implicit.
	}

	return nil
}

// isPhaseEvent returns true for EventKinds in the Illumination family.
func isPhaseEvent(k EventKind) bool {
	switch k { //nolint:exhaustive // only phase events checked
	case EventNewMoon, EventFirstQuarter, EventFullMoon, EventLastQuarter,
		EventMaxIllumination, EventMinIllumination:
		return true
	}

	return false
}

// evaluator is a function that returns the metric to be solved (e.g. altitude diff, separation angle).
type evaluator func(t epoch.Time) (float64, error)

// EventSolver searches for astronomical events based on an EventSpec over a time interval.
type EventSolver struct {
	Step   unit.Duration
	Solver Solver
}

// NewEventSolver creates a numerical solver for finding events.
//
// Both arguments are search intervals over an ephemeris rather than wall-clock
// quantities, so they are [unit.Duration] — the same type [Solver.Tolerance]
// takes, which is where tol ends up.
func NewEventSolver(step, tol unit.Duration) EventSolver {
	if !(step > 0) || !finite(float64(step)) {
		step = unit.Minutes(15)
	}

	if !(tol > 0) || !finite(float64(tol)) {
		tol = unit.Seconds(1)
	}

	return EventSolver{
		Step: step,
		Solver: Solver{
			Tolerance: tol,
			MaxIter:   64,
		},
	}
}

// Find searches for events matching the given specification within the interval.
func (s EventSolver) Find(spec EventSpec, w Window) ([]Event, error) {
	return s.findUntil(neverEnds, spec, w)
}

// neverEnds is the ended of a search nobody can stop.
func neverEnds() error { return nil }

// findUntil is Find, and stops looking for rises, transits and sets once ended,
// a context's Err, gives an error.
func (s EventSolver) findUntil(ended func() error, spec EventSpec, w Window) ([]Event, error) {
	start, end := w.Start, w.End

	if err := spec.Validate(); err != nil {
		return nil, err
	}

	if err := checkInterval(start, end); err != nil {
		return nil, err
	}

	// A solver built as a literal skips NewEventSolver's defaults, and its
	// samples are counted as int(span / Step), which Go leaves undefined for
	// a NaN.
	if err := checkFinite("Step", s.Step); err != nil {
		return nil, err
	}

	if s.Step <= 0 {
		return nil, fmt.Errorf("%w: %v", ErrStepNotPositive, s.Step)
	}

	var (
		events []Event
		err    error
	)

	switch spec.Family { //nolint:exhaustive // families handled; default returns error
	case EventFamilyVisibility:
		events, err = s.solveVisibility(ended, spec, start, end)
	case EventFamilyRelativeGeometry:
		events, err = s.solveGeometry(spec, start, end)
	case EventFamilyIllumination:
		events, err = s.solveIllumination(spec, start, end)
	default:
		return nil, fmt.Errorf("%w: %v", ErrFamilyNotImpl, spec.Family)
	}

	if err != nil {
		return nil, err
	}

	// Sort events by time
	sort.Slice(events, func(i, j int) bool {
		return events[i].Time.Before(events[j].Time)
	})

	return events, nil
}

// refineRoot refines the crossing a sweep found between t1 and t2, from the
// values f1 and f2 it sampled there — see [Solver.findRootFrom] for why they
// are not evaluated again.
func (s EventSolver) refineRoot(eval evaluator, t1, t2 epoch.Time, f1, f2 float64) (epoch.Time, float64, error) {
	return s.Solver.findRootFrom(Evaluator(eval), t1, t2, f1, f2)
}

// refineExtremum delegates to the unified Solver.FindExtremum.
func (s EventSolver) refineExtremum(eval evaluator, t1, t3 epoch.Time, isMax bool) (epoch.Time, float64, error) {
	return s.Solver.FindExtremum(Evaluator(eval), Window{Start: t1, End: t3}, isMax)
}

// bracketedExtremum reports whether val, the extremum refined between two
// samples whose values were lo and hi, lies inside them: a maximum at least
// as high as both, a minimum at least as low.
//
// The samples only suggest an extremum, by their middle one beating its left
// neighbor and at least matching its right. Where the quantity is still
// rising, or still falling, at the window's end, two samples can match there
// by rounding alone: the sweep steps by addition, so its last regular sample
// can fall nanoseconds before the end, which is then sampled again. The
// refinement then closes on the bracket's edge, and that edge was reported as
// a greatest elongation, or an appulse, seconds before the window closed
// (#1140). Measured from 2026-11-13 11:18 UTC over 365 days, eight of fifteen
// planet and Moon pairs had such an appulse, one of them 167° wide. An
// extremum on the edge lies past the window, and the window does not hold it.
func bracketedExtremum(val, lo, hi float64, isMax bool) bool {
	if isMax {
		return val >= lo && val >= hi
	}

	return val <= lo && val <= hi
}

func (s EventSolver) solveVisibility(ended func() error, spec EventSpec, start, end epoch.Time) ([]Event, error) {
	var events []Event

	// Build a no-refraction atmosphere for geometric altitude evaluation.
	// Standard atmospheric refraction (34') is already baked into the rise/set
	// threshold (e.g. SunRiseSetThreshold = −50' at sea level), following
	// the USNO/Explanatory Supplement convention. Using geometric altitude
	// avoids the discontinuity at alt=0° that SOFA's tan(z) refraction
	// series would introduce in the root-finder.
	geomAtm := atmosphere.Refraction{Pressure: 0} // zero pressure → no refraction

	// evalCtx backs observe, declared here so a single cache persists across
	// every sample and bisection iteration within this solveVisibility call.
	evalCtx, err := movingContext(start, spec.Observer.Location(), geomAtm)
	if err != nil {
		return nil, err
	}

	// limb is what spec.UpperLimb adds to the geometric altitude, in degrees:
	// the target's semi-diameter at t, or nothing for its center.
	limb := func(epoch.Time, *coord.Context) (float64, error) { return 0, nil }

	if spec.UpperLimb {
		mb, _ := spec.Target.(MovingBody) // Validate has checked it is one

		limb = func(t epoch.Time, ctx *coord.Context) (float64, error) {
			d, err := AngularDiameter(mb, t, ctx)
			if err != nil {
				return 0, fmt.Errorf("events: upper limb: %w", err)
			}

			return d.Degrees() / 2, nil
		}
	}

	// observeCenter is the target's center, geometric and observed.
	observeCenter := func(t epoch.Time) (coord.AltAz, error) {
		if err := ended(); err != nil {
			return coord.AltAz{}, fmt.Errorf("events: search stopped: %w", err)
		}

		ctx := evalCtx(t)

		// A solar-system body is observed from the site itself, which is
		// where its diurnal parallax comes from (the Moon's ~1°).
		if mb, ok := spec.Target.(MovingBody); ok {
			aa, err := observedPlace(mb, t, ctx)
			if err != nil {
				return coord.AltAz{}, fmt.Errorf("events: observed place: %w", err)
			}

			return aa, nil
		}

		// For deep-space / stellar targets, use the astrometric pipeline.
		pos, err := spec.Target.Position(t)
		if err != nil {
			return coord.AltAz{}, fmt.Errorf("events: target position: %w", err)
		}

		aa, err := observedAltAz(spec.Target, t, ctx, pos)
		if err != nil {
			return coord.AltAz{}, fmt.Errorf("events: ICRS to AltAz: %w", err)
		}

		return aa, nil
	}

	// observe is the target's geometric observed position, and the altitude
	// the threshold is measured against there: its center's, or its upper
	// limb's with spec.UpperLimb, less the threshold.
	observe := func(t epoch.Time) (coord.AltAz, float64, error) {
		aa, err := observeCenter(t)
		if err != nil {
			return coord.AltAz{}, 0, err
		}

		sd, err := limb(t, evalCtx(t))
		if err != nil {
			return coord.AltAz{}, 0, err
		}

		return aa, aa.Alt().Degrees() + sd - spec.Threshold.Degrees(), nil
	}

	// hourAngle is the hour angle of an observed position in degrees,
	// [-180, 180]. Its upward zero crossing is the upper meridian transit, and
	// it crosses zero sharply there, giving sub-second convergence even for a
	// near-zenith transit, where the altitude is flat. It is zero exactly
	// where the azimuth is 0° or 180°, whatever the latitude, so neither
	// refraction, which moves a body along its vertical, nor diurnal
	// parallax, which moves it in the plane of the site's meridian when it is
	// on the meridian, moves the instant it crosses.
	lat := spec.Observer.Location().Lat().Radians()
	hourAngle := func(aa coord.AltAz) float64 {
		ha, _ := gofaext.Ae2hd(aa.Az().Radians(), aa.Alt().Radians(), lat)

		return ha * 180 / math.Pi
	}

	evalVal := func(t epoch.Time) (float64, error) {
		_, h, err := observe(t)

		return h, err
	}

	evalHA := func(t epoch.Time) (float64, error) {
		aa, err := observeCenter(t)

		return hourAngle(aa), err
	}

	wantTransit := spec.Kind == EventTransit || spec.Kind == EventAnyVisibility

	n := int(end.Sub(start)/s.Step) + 2
	times := make([]epoch.Time, 0, n)
	alts := make([]float64, 0, n)

	var has []float64
	if wantTransit {
		has = make([]float64, 0, n)
	}

	// One observation per sample serves the rise/set and the transit search.
	sample := func(t epoch.Time) error {
		aa, h, err := observe(t)
		if err != nil {
			return err
		}

		times = append(times, t)
		alts = append(alts, h)

		if wantTransit {
			has = append(has, hourAngle(aa))
		}

		return nil
	}

	for t := start; !t.After(end); t = t.Add(s.Step) {
		if err := sample(t); err != nil {
			return nil, err
		}
	}

	if last := times[len(times)-1]; last.Before(end) {
		if err := sample(end); err != nil {
			return nil, err
		}
	}

	// crossing refines the rise or set between t1 and t2, where the threshold
	// is crossed once, from h1 to h2, and records it if spec asks for it.
	crossing := func(t1, t2 epoch.Time, h1, h2 float64) error {
		kind := EventRise
		if h1 > 0 {
			kind = EventSet
		}

		if spec.Kind != kind && spec.Kind != EventAnyVisibility {
			return nil
		}

		resTime, _, err := s.refineRoot(evalVal, t1, t2, h1, h2)
		if err != nil {
			return err
		}

		// Both altitudes, so the two fields mean what they are named.
		// The solver works geometrically here — refraction is already
		// baked into the threshold, per the USNO convention — so the
		// geometric one is what Value is measured against, while
		// Altitude reports what an observer would actually see.
		geom, refr, err := altitudesAt(spec, resTime, geomAtm)
		if err != nil {
			return err
		}

		sd, err := limb(resTime, evalCtx(resTime))
		if err != nil {
			return err
		}

		events = append(events, Event{
			Kind:              kind,
			Time:              resTime,
			Altitude:          refr.Alt(),
			GeometricAltitude: geom.Alt(),
			Azimuth:           geom.Az(),
			Value:             geom.Alt().Degrees() + sd - spec.Threshold.Degrees(),
		})

		return nil
	}

	for i := range len(times) - 1 {
		t1, t2 := times[i], times[i+1]
		h1, h2 := alts[i], alts[i+1]

		// Crossings (Rise/Set)
		if (h1 <= 0 && h2 > 0) || (h1 > 0 && h2 <= 0) {
			if err := crossing(t1, t2, h1, h2); err != nil {
				return nil, err
			}
		}

		// Transit: the hour angle rising through zero within this step. Not
		// the altitude maximum, which leaves the meridian when the declination
		// changes fast against the diurnal swing — the Moon at high latitude,
		// the Sun near the pole — and which needs a sample on each side, so a
		// transit in the window's first step went unreported (#417). The
		// wrap from +180° to −180° is the lower culmination, excluded by the
		// size of the jump.
		if wantTransit {
			ha1, ha2 := has[i], has[i+1]
			if ha1 <= 0 && ha2 > 0 && ha2-ha1 < 180 {
				resTime, _, err := s.refineRoot(evalHA, t1, t2, ha1, ha2)
				if err != nil {
					return nil, err
				}

				geom, refr, err := altitudesAt(spec, resTime, geomAtm)
				if err != nil {
					return nil, err
				}

				events = append(events, Event{
					Kind:              EventTransit,
					Time:              resTime,
					Altitude:          refr.Alt(),
					GeometricAltitude: geom.Alt(),
					Azimuth:           refr.Az(),
					Value:             refr.Alt().Degrees(),
				})
			}
		}
	}

	if spec.Kind == EventRise || spec.Kind == EventSet || spec.Kind == EventAnyVisibility {
		if err := s.hiddenCrossings(evalVal, times, alts, crossing); err != nil {
			return nil, err
		}
	}

	return events, nil
}

// hiddenCrossings finds the rise and set, or set and rise, that both fall
// between samples, which the sign test between neighbors cannot see.
//
// When a body's daily extreme only just passes the threshold, it can cross
// and cross back within one step, and no sample lands on the far side: the
// Sun at Mawson in midwinter, 14 minutes up and a hundredth of a degree above
// the horizon; astronomical night at Paris in June, 10 minutes long; the Moon
// at high latitude. Every helper samples at 15 minutes, and they returned
// nothing (#426). A finer step only shrinks the gap.
//
// So wherever a sample is the highest of its neighbors and they are all below
// the threshold, or the lowest and all above it, the extremum between them is
// refined; if it lies past the threshold, there is one crossing on each side
// of it. A sample at either end of the sweep counts against its one neighbor,
// since the extremum may lie in the first or last step. An extremum that does
// not pass the threshold costs one refinement and adds nothing — once a day
// for a body that never rises or never sets, and not at all on an ordinary day,
// whose extremes are far past it.
func (s EventSolver) hiddenCrossings(evalVal evaluator, times []epoch.Time, alts []float64,
	crossing func(t1, t2 epoch.Time, h1, h2 float64) error,
) error {
	for i := range alts {
		lo, hi := max(i-1, 0), min(i+1, len(alts)-1)
		if lo == hi {
			continue
		}

		// Strict on the left so a plateau of equal samples is one extremum.
		peak := (i == lo || alts[i] > alts[lo]) && alts[i] >= alts[hi]
		trough := (i == lo || alts[i] < alts[lo]) && alts[i] <= alts[hi]
		below := alts[lo] <= 0 && alts[i] <= 0 && alts[hi] <= 0
		above := alts[lo] > 0 && alts[i] > 0 && alts[hi] > 0

		if (!peak || !below) && (!trough || !above) {
			continue
		}

		tm, hm, err := s.refineExtremum(evalVal, times[lo], times[hi], peak)
		if err != nil {
			return err
		}

		// Past the threshold the way the samples were not: a crossing into it
		// and one back out.
		if (hm > 0) != (alts[lo] > 0) {
			if err := crossing(times[lo], tm, alts[lo], hm); err != nil {
				return err
			}

			if err := crossing(tm, times[hi], hm, alts[hi]); err != nil {
				return err
			}
		}
	}

	return nil
}

func (s EventSolver) solveGeometry(spec EventSpec, start, end epoch.Time) ([]Event, error) {
	var events []Event

	// Geometry solver handles Conjunction, Opposition, and Greatest Elongation.
	evalVal := func(t epoch.Time) (float64, error) {
		pos1, err := spec.Target.Position(t)
		if err != nil {
			return 0, fmt.Errorf("events: target position: %w", err)
		}

		pos2, err := spec.Other.Position(t)
		if err != nil {
			return 0, fmt.Errorf("events: other position: %w", err)
		}

		switch spec.Kind { //nolint:exhaustive // only geometry kinds relevant
		case EventConjunction:
			return raOfDateDifference(pos1, pos2, t), nil
		case EventConjunctionEcliptic, EventOpposition:
			return eclipticDifference(spec.Kind, pos1, pos2, t), nil
		case EventAppulse:
			// Angular separation (for minimum-finding)
			sep := coord.Separation(pos1, pos2).Degrees()
			return sep, nil
		case EventGreatestElongationEast, EventGreatestElongationWest:
			sep := coord.Separation(pos1, pos2).Degrees()
			return sep, nil
		default:
			return 0, fmt.Errorf("%w: %v", ErrUnsupportedGeom, spec.Kind)
		}
	}

	n := int(end.Sub(start)/s.Step) + 2
	times := make([]epoch.Time, 0, n)
	vals := make([]float64, 0, n)

	for t := start; !t.After(end); t = t.Add(s.Step) {
		times = append(times, t)

		v, err := evalVal(t)
		if err != nil {
			return nil, err
		}

		vals = append(vals, v)
	}

	if last := times[len(times)-1]; last.Before(end) {
		times = append(times, end)

		v, err := evalVal(end)
		if err != nil {
			return nil, err
		}

		vals = append(vals, v)
	}

	for i := range len(times) - 1 {
		t1, t2 := times[i], times[i+1]
		v1, v2 := vals[i], vals[i+1]

		if spec.Kind == EventConjunction || spec.Kind == EventConjunctionEcliptic || spec.Kind == EventOpposition {
			// Find root (crosses 0)
			if (v1 <= 0 && v2 > 0) || (v1 > 0 && v2 <= 0) {
				// Handle 180/-180 wrap-around false crossings if they jump significantly > 180
				if math.Abs(v1-v2) < 180 {
					resTime, val, err := s.refineRoot(evalVal, t1, t2, v1, v2)
					if err != nil {
						return nil, err
					}

					// A step longer than the value takes to run from a
					// crossing to its wrap can hold both, and pass the test
					// above with the wrap's sign change. The solver then
					// closes on the wrap, where the value is near ±180, not
					// on a crossing, where it is near zero; 90 lies between
					// (#787).
					if math.Abs(val) < 90 {
						events = append(events, Event{
							Kind:  spec.Kind,
							Time:  resTime,
							Value: val,
						})
					}
				}
			}
		}

		if (spec.Kind == EventGreatestElongationEast || spec.Kind == EventGreatestElongationWest) && i > 0 {
			// Find local maximum
			v0 := vals[i-1]
			if v1 > v0 && v1 >= v2 {
				resTime, val, err := s.refineExtremum(evalVal, times[i-1], times[i+1], true)
				if err != nil {
					return nil, err
				}

				if !bracketedExtremum(val, v0, v2, true) {
					continue
				}

				// Validate if it is East or West based on RA difference. A
				// position that fails here used to be read as the zero one,
				// and the side decided from it (#437).
				pos1, err := spec.Target.Position(resTime)
				if err != nil {
					return nil, fmt.Errorf("events: target position: %w", err)
				}

				pos2, err := spec.Other.Position(resTime)
				if err != nil {
					return nil, fmt.Errorf("events: other position: %w", err)
				}

				raDiff := pos1.RA().Degrees() - pos2.RA().Degrees()
				for raDiff > 180 {
					raDiff -= 360
				}

				for raDiff <= -180 {
					raDiff += 360
				}

				isEast := raDiff > 0

				if (spec.Kind == EventGreatestElongationEast && isEast) || (spec.Kind == EventGreatestElongationWest && !isEast) {
					events = append(events, Event{
						Kind:  spec.Kind,
						Time:  resTime,
						Value: val, // peak separation in degrees
					})
				}
			}
		}

		if spec.Kind == EventAppulse && i > 0 {
			// Find local minimum of angular separation
			v0 := vals[i-1]
			if v1 < v0 && v1 <= v2 {
				resTime, val, err := s.refineExtremum(evalVal, times[i-1], times[i+1], false)
				if err != nil {
					return nil, err
				}

				if !bracketedExtremum(val, v0, v2, false) {
					continue
				}

				events = append(events, Event{
					Kind:  EventAppulse,
					Time:  resTime,
					Value: val, // minimum separation in degrees
				})
			}
		}
	}

	return events, nil
}

// Event represents a specific occurrence of a celestial target in the coord.
type Event struct {
	Time epoch.Time
	Kind EventKind

	// Altitude is the refracted altitude — what an observer would see — at
	// every event kind. It agrees with [IsObservable] and
	// [Observable.GetDetails] for the same instant, so altitudes may be
	// compared across event kinds.
	Altitude angle.Angle

	// GeometricAltitude is the unrefracted altitude, at every event kind.
	//
	// This is the quantity rise and set are solved against: their thresholds
	// already fold in a constant horizon allowance for refraction, the USNO
	// convention, so applying refraction again would double-count it. Value
	// carries the residual against that threshold and is geometric for the
	// same reason.
	GeometricAltitude angle.Angle

	// Azimuth is the same under both conventions — refraction changes an
	// object's altitude, not its bearing.
	Azimuth angle.Angle

	// Value is the quantity the solver drove to zero: the geometric altitude
	// less the threshold for rise, set and twilight; the refracted altitude
	// for a transit; a separation in degrees for geometry events. A lunar
	// phase is the exception: its Value is the Moon's illuminated fraction
	// then, from [MoonIllumination].
	Value float64

	Observable bool
}

func (e Event) String() string {
	return fmt.Sprintf("%-7s at %s (Alt: %s, Az: %s)", e.Kind, e.Time.ToGo().Format("2006-01-02 15:04:05"), e.Altitude, e.Azimuth)
}

// ── Twilight ──────────────────────────────────────────────────────────────────

// TwilightKind is the solar altitude a twilight or a day/night boundary is
// defined by: civil, nautical and astronomical twilight, and the geometric
// and apparent horizons.
type TwilightKind int

const (
	// CivilTwilight is Sun at -6° altitude.
	CivilTwilight TwilightKind = iota
	// NauticalTwilight is Sun at -12° altitude.
	NauticalTwilight
	// AstronomicalTwilight is Sun at -18° altitude.
	AstronomicalTwilight
	// GeometricTwilight is the Sun's geometric center at 0° altitude —
	// the true geometric day/night boundary, no refraction or
	// semidiameter correction. Used by Terminator (plan/terminator.go)
	// for "the terminator" in the strict geometric sense.
	GeometricTwilight
	// ApparentTwilight is the visually apparent horizon: the Sun's
	// geometric center at -50′ altitude, combining standard atmospheric
	// refraction (~34′) and the Sun's own angular semidiameter (~16′) —
	// the same correction Site.SunRiseSetThreshold documents for rise/set
	// altitude. Used by Terminator for the visually apparent terminator.
	ApparentTwilight
)

func (k TwilightKind) String() string {
	switch k {
	case CivilTwilight:
		return "Civil"
	case NauticalTwilight:
		return "Nautical"
	case AstronomicalTwilight:
		return "Astronomical"
	case GeometricTwilight:
		return "Geometric"
	case ApparentTwilight:
		return "Apparent"
	default:
		return "Unknown"
	}
}

// TwilightThreshold returns the solar altitude threshold in degrees for a
// twilight kind, and whether the kind is one this package defines.
//
// The table behind it is unexported, for the reason [KnownSiteNames] gives:
// a caller able to assign to it would redefine what "astronomical twilight"
// means for every other caller in the binary.
func TwilightThreshold(kind TwilightKind) (float64, bool) {
	v, ok := twilightThresholds[kind]

	return v, ok
}

// twilightThresholds maps each twilight kind to its solar altitude threshold (in degrees).
var twilightThresholds = map[TwilightKind]float64{
	CivilTwilight:        -6.0,
	NauticalTwilight:     -12.0,
	AstronomicalTwilight: -18.0,
	GeometricTwilight:    0.0,
	ApparentTwilight:     -50.0 / 60.0, // -50′
}

// TwilightEvent pairs one night's dusk (Sun descending through the
// threshold) with the Dawn that ends it (Sun ascending back through it) —
// the twilight/darkness span between them. Either pointer is nil at an
// interval edge where the paired event fell outside [start, end]: a
// leading TwilightEvent with only Dawn set (dusk was before start), or a
// trailing one with only Dusk set (dawn is after end). See TwilightEvents'
// doc comment for how consecutive same-kind events (a real possibility at
// high latitude, where the Sun can graze back below a deep threshold
// without a full cycle) are handled.
type TwilightEvent struct {
	Dawn *Event
	Dusk *Event
	Kind TwilightKind
}

// ── Event Finder API ──────────────────────────────────────────────────────────

// ── Sun/Moon/Twilight Helpers ──────────────────────────────────────────────────

// Rise and set thresholds come from the Site: SunRiseSetThreshold,
// MoonRiseSetThreshold and RiseSetThreshold.
//
// SunRiseSetThreshold and MoonRiseSetThreshold are each the conventional sum
// of a standard refraction of 34', the body's semi-diameter, and the horizon
// dip for the site's elevation, 1.76'√h, which includes terrestrial
// refraction. RiseSetThreshold, for any other target, is the same without a
// semi-diameter. The Sun's is the almanac's fixed 16'. The Moon's varies by
// two arcminutes with its distance, so MoonEvents measures RiseSetThreshold
// against its upper limb instead, and MoonRiseSetThreshold's mean is for a
// single-instant check. The 34' is a fixed convention, not a SOFA computation -- USNO and the Astronomical
// Almanac define rise and set the same way, so that two implementations agree on
// an instant that is otherwise sensitive to the air on the night. SOFA's
// rigorous refraction is used where refraction is being modeled rather than
// conventionally defined: coord.Context's apparent-place transform, and
// atmosphere's refraction models.

// SunEvents returns all rise, set, and transit events for the Sun in the given interval.
// The threshold accounts for atmospheric refraction (34'), solar semi-diameter (16'),
// and the horizon dip from the site's elevation.
func SunEvents(site *Site, w Window, provider eph.Provider) ([]Event, error) {
	start, end := w.Start, w.End

	return NewEventSolver(unit.Minutes(15), unit.Seconds(1)).Find(riseSetSpec(NewSun(provider), site), Window{Start: start, End: end})
}

// riseSetSpec is the almanac's rise and set for target as seen from site:
// the Sun's center against SunRiseSetThreshold, the Moon's upper limb against
// RiseSetThreshold, and any other target's center against RiseSetThreshold.
// SunEvents, MoonEvents and the rise and set GetDetails reports all come from
// it, so for one site they are the same instants. GetDetails used to search a
// geometric 0° horizon of its own instead, minutes from all three (#704).
func riseSetSpec(target Observable, site *Site) EventSpec {
	spec := EventSpec{
		Family:    EventFamilyVisibility,
		Kind:      EventAnyVisibility,
		Target:    target,
		Observer:  site,
		Threshold: site.RiseSetThreshold(),
	}

	if p, ok := target.(*Planet); ok {
		switch {
		case p.IsSun():
			spec.Threshold = site.SunRiseSetThreshold()
		case p.IsMoon():
			spec.UpperLimb = true
		}
	}

	return spec
}

// SunriseSunset returns the first sunrise and first sunset found in the given interval.
// If an event is not found, the corresponding pointer will be nil.
func SunriseSunset(site *Site, w Window, prov eph.Provider) (rise, set *Event, err error) {
	start, end := w.Start, w.End

	events, err := SunEvents(site, Window{Start: start, End: end}, prov)
	if err != nil {
		return nil, nil, err
	}

	for _, e := range events {
		if e.Kind == EventRise && rise == nil {
			ec := e
			rise = &ec
		}

		if e.Kind == EventSet && set == nil {
			ec := e
			set = &ec
		}
	}

	return rise, set, nil
}

// MoonEvents returns all rise, set, and transit events for the Moon in the given interval.
// Rise and set are the almanac's: the Moon's upper limb on the horizon of
// [Site.RiseSetThreshold], standard refraction plus the dip from the site's
// elevation, with the Moon's topocentric position, so its parallax, and its
// semi-diameter at each instant; see [EventSpec.UpperLimb].
func MoonEvents(site *Site, w Window, provider eph.Provider) ([]Event, error) {
	start, end := w.Start, w.End

	return NewEventSolver(unit.Minutes(15), unit.Seconds(1)).Find(riseSetSpec(NewMoon(provider), site), Window{Start: start, End: end})
}

// MoonriseMoonset returns the first moonrise and first moonset found in the given interval.
// If an event is not found, the corresponding pointer will be nil.
func MoonriseMoonset(site *Site, w Window, prov eph.Provider) (rise, set *Event, err error) {
	start, end := w.Start, w.End

	events, err := MoonEvents(site, Window{Start: start, End: end}, prov)
	if err != nil {
		return nil, nil, err
	}

	for _, e := range events {
		if e.Kind == EventRise && rise == nil {
			ec := e
			rise = &ec
		}

		if e.Kind == EventSet && set == nil {
			ec := e
			set = &ec
		}
	}

	return rise, set, nil
}

// TwilightEvents returns grouped dawn/dusk pairs for the given twilight
// kind and interval: each result pairs a dusk (EventSet, Sun descending
// through the threshold) with the chronologically next dawn (EventRise,
// Sun ascending back through it) — the twilight/darkness span between
// them, as [Night] frames one night.
//
// An event with no partner within w is still returned, with the missing
// side left nil rather than dropped: a leading Dawn-only result means its
// dusk fell before w.Start, a trailing Dusk-only result means its dawn falls
// after w.End. Two dusks in a row with no intervening
// dawn — reachable at high latitude, where the Sun can graze back below a
// deep threshold (e.g. astronomical, -18°) without completing a full
// rise — flush the earlier one as its own Dusk-only result rather than
// silently discarding it; the same happens symmetrically for two dawns in
// a row.
func TwilightEvents(site *Site, w Window, prov eph.Provider, kind TwilightKind) ([]TwilightEvent, error) {
	start, end := w.Start, w.End

	threshold, ok := TwilightThreshold(kind)
	if !ok {
		return nil, nil
	}

	events, err := twilightCrossings(start, end, site, prov, threshold)
	if err != nil {
		return nil, err
	}

	return groupTwilightEvents(events, kind), nil
}

// twilightCrossings returns every instant in [start, end] the Sun crosses
// threshold, in degrees, at site: an EventSet descending, an EventRise
// climbing.
func twilightCrossings(start, end epoch.Time, site *Site, prov eph.Provider, threshold float64) ([]Event, error) {
	solver := NewEventSolver(unit.Minutes(15), unit.Seconds(1))

	return solver.Find(EventSpec{
		Family:    EventFamilyVisibility,
		Kind:      EventAnyVisibility,
		Target:    NewSun(prov),
		Observer:  site,
		Threshold: angle.Deg(threshold),
	}, Window{Start: start, End: end})
}

// Night is one night at a site for a kind of twilight: from its dusk, the
// Sun descending through the kind's threshold, to the dawn that ends it, the
// Sun climbing back through it. Dusk is before Dawn, and both belong to the
// same night.
type Night struct {
	Dusk, Dawn epoch.Time
	Kind       TwilightKind
}

// NightOf returns the night of kind at site that t falls in, or the night
// that follows t when t is not in one: at 02:00, the night under way; at
// noon, the coming one. For the night of a calendar date, pass a daytime
// instant of that date, such as local noon, since local midnight is in the
// night before.
//
// A night is in progress at t when the Sun's first crossing of the threshold
// after t is a dawn; its dusk is then the last crossing in the day before t.
// Otherwise that first crossing is the dusk, and the night ends at the next
// dawn within a day of it. Where the Sun does not cross the threshold for a
// day, NightOf returns [ErrNoTwilight]: astronomical twilight never ends on a
// summer night at 51°N, and a polar day or night lasts weeks. A kind
// [TwilightThreshold] does not know is [ErrUnknownTwilightKind].
func NightOf(site *Site, t epoch.Time, prov eph.Provider, kind TwilightKind) (Night, error) {
	threshold, ok := TwilightThreshold(kind)
	if !ok {
		return Night{}, fmt.Errorf("%w: %d", ErrUnknownTwilightKind, int(kind))
	}

	dusk, dawn, err := nightAcross(t, site, prov, threshold, kind.String()+" twilight")
	if err != nil {
		return Night{}, err
	}

	return Night{Dusk: dusk, Dawn: dawn, Kind: kind}, nil
}

// nightAcross is NightOf for any solar altitude threshold, in degrees: the
// Sun's descent through it that begins the night t is in, or the one after t,
// and the ascent that ends it. what names the threshold in an error.
func nightAcross(t epoch.Time, site *Site, prov eph.Provider, threshold float64, what string) (dusk, dawn epoch.Time, err error) {
	day := unit.Days(1)

	ahead, err := twilightCrossings(t, t.Add(day), site, prov, threshold)
	if err != nil {
		return dusk, dawn, err
	}

	first := firstCrossing(ahead, EventRise, EventSet)
	if first == nil {
		return dusk, dawn, fmt.Errorf("%w: %s, within a day after %v", ErrNoTwilight, what, t)
	}

	if first.Kind == EventRise {
		// t is in the night that this dawn ends.
		behind, err := twilightCrossings(t.Add(-day), t, site, prov, threshold)
		if err != nil {
			return dusk, dawn, err
		}

		for _, e := range slices.Backward(behind) {
			if e.Kind == EventSet {
				return e.Time, first.Time, nil
			}
		}

		return dusk, dawn, fmt.Errorf("%w: %s, within a day before %v", ErrNoTwilight, what, t)
	}

	// t is before the night this dusk begins.
	rise := firstCrossing(ahead, EventRise)
	if rise == nil || !rise.Time.After(first.Time) {
		later, err := twilightCrossings(t.Add(day), first.Time.Add(day), site, prov, threshold)
		if err != nil {
			return dusk, dawn, err
		}

		if rise = firstCrossing(later, EventRise); rise == nil {
			return dusk, dawn, fmt.Errorf("%w: %s, within a day after the dusk at %v", ErrNoTwilight, what, first.Time)
		}
	}

	return first.Time, rise.Time, nil
}

// firstCrossing returns the first of events whose kind is one of kinds, or
// nil.
func firstCrossing(events []Event, kinds ...EventKind) *Event {
	for i := range events {
		if slices.Contains(kinds, events[i].Kind) {
			return &events[i]
		}
	}

	return nil
}

// groupTwilightEvents pairs a flat, chronologically-sorted event sequence
// into TwilightEvents: each dusk (EventSet) is paired with the next dawn
// (EventRise) that follows it. Extracted from TwilightEvents as its own
// pure function so the edge cases described on TwilightEvent's and
// TwilightEvents' doc comments (interval-boundary half-nil results,
// back-to-back same-kind events) can be tested directly against hand-built
// event sequences, rather than needing real Sun/solver geometry to
// reproduce a rare high-latitude pattern.
func groupTwilightEvents(events []Event, kind TwilightKind) []TwilightEvent {
	var (
		twilightEvents []TwilightEvent
		pendingDusk    *Event // a dusk seen but not yet paired with its dawn
	)

	for i := range events {
		e := events[i]

		switch e.Kind { //nolint:exhaustive // only rise/set create twilight pairs
		case EventSet: // dusk
			if pendingDusk != nil {
				twilightEvents = append(twilightEvents, TwilightEvent{Kind: kind, Dusk: pendingDusk})
			}

			pendingDusk = &e
		case EventRise: // dawn
			if pendingDusk != nil {
				twilightEvents = append(twilightEvents, TwilightEvent{Kind: kind, Dusk: pendingDusk, Dawn: &e})
				pendingDusk = nil
			} else {
				twilightEvents = append(twilightEvents, TwilightEvent{Kind: kind, Dawn: &e})
			}
		}
	}

	if pendingDusk != nil {
		twilightEvents = append(twilightEvents, TwilightEvent{Kind: kind, Dusk: pendingDusk})
	}

	return twilightEvents
}

// ── Geometry Helpers ──────────────────────────────────────────────────────────

// Conjunctions returns all conjunction events in right ascension between
// target and other: the instants their geocentric apparent right ascensions
// of date are equal, the definition the almanacs use. Against Skyfield on
// DE440s these fall within a second.
func Conjunctions(target, other Observable, w Window) ([]Event, error) {
	start, end := w.Start, w.End

	solver := NewEventSolver(unit.Hours(6), unit.Seconds(1))
	spec := EventSpec{
		Family: EventFamilyRelativeGeometry,
		Kind:   EventConjunction,
		Target: target,
		Other:  other,
	}

	return solver.Find(spec, Window{Start: start, End: end})
}

// ConjunctionsEcliptic returns all ecliptic longitude conjunction events (Δλ = 0).
// This is the classical definition used in most historical astronomical literature.
func ConjunctionsEcliptic(target, other Observable, w Window) ([]Event, error) {
	start, end := w.Start, w.End

	solver := NewEventSolver(unit.Hours(6), unit.Seconds(1))
	spec := EventSpec{
		Family: EventFamilyRelativeGeometry,
		Kind:   EventConjunctionEcliptic,
		Target: target,
		Other:  other,
	}

	return solver.Find(spec, Window{Start: start, End: end})
}

// Appulses returns all moments of minimum angular separation between target and other.
// The returned Event.Value contains the minimum separation in degrees.
func Appulses(target, other Observable, w Window) ([]Event, error) {
	start, end := w.Start, w.End

	solver := NewEventSolver(unit.Hours(6), unit.Seconds(1))
	spec := EventSpec{
		Family: EventFamilyRelativeGeometry,
		Kind:   EventAppulse,
		Target: target,
		Other:  other,
	}

	return solver.Find(spec, Window{Start: start, End: end})
}

// GreatestElongations returns all Greatest Elongation events (both East and West) for a planet relative to the Sun.
func GreatestElongations(target, sun Observable, w Window) ([]Event, error) {
	start, end := w.Start, w.End

	solver := NewEventSolver(unit.Hours(6), unit.Seconds(1))

	specEast := EventSpec{
		Family: EventFamilyRelativeGeometry,
		Kind:   EventGreatestElongationEast,
		Target: target,
		Other:  sun,
	}

	specWest := EventSpec{
		Family: EventFamilyRelativeGeometry,
		Kind:   EventGreatestElongationWest,
		Target: target,
		Other:  sun,
	}

	var allEvents []Event

	eastEvents, err := solver.Find(specEast, Window{Start: start, End: end})
	if err != nil {
		return nil, err
	}

	allEvents = append(allEvents, eastEvents...)

	westEvents, err := solver.Find(specWest, Window{Start: start, End: end})
	if err != nil {
		return nil, err
	}

	allEvents = append(allEvents, westEvents...)

	sort.Slice(allEvents, func(i, j int) bool {
		return allEvents[i].Time.Before(allEvents[j].Time)
	})

	return allEvents, nil
}

// VisibilityEvents returns all rise, transit, and set events for a target at the given site.
// The rise/set threshold is the almanac horizon for a point source: 34' of standard
// refraction plus the dip from the site's elevation. See [Site.RiseSetThreshold].
// A target with no finite altitude is an error wrapping [coord.ErrNotFinite].
func VisibilityEvents(target Observable, site *Site, w Window) ([]Event, error) {
	return visibilityEventsUntil(neverEnds, target, site, w)
}

// visibilityEventsUntil is VisibilityEvents, and stops once ended gives an
// error.
func visibilityEventsUntil(ended func() error, target Observable, site *Site, w Window) ([]Event, error) {
	solver := NewEventSolver(unit.Minutes(15), unit.Seconds(1))
	spec := EventSpec{
		Family:    EventFamilyVisibility,
		Kind:      EventAnyVisibility,
		Target:    target,
		Observer:  site,
		Threshold: site.RiseSetThreshold(),
	}

	return solver.findUntil(ended, spec, w)
}

// ── Illumination Solver ──────────────────────────────────────────────────────

// EventAnyPhase is a wildcard to find all four lunar phases in a single pass.
const EventAnyPhase EventKind = -2

// solveIllumination finds lunar phase events (New Moon, First Quarter, Full Moon,
// Last Quarter) by tracking the geocentric elongation angle between the target
// (Moon) and the Sun using proper ecliptic longitude differences.
//
// This method delegates to moonElongation (phases.go) for rigorous ecliptic
// coordinate computation and wraps the results as Event types for the
// unified EventSolver framework.
func (s EventSolver) solveIllumination(spec EventSpec, start, end epoch.Time) ([]Event, error) {
	var prov eph.Provider
	if p, ok := spec.Target.(*Planet); ok && p.IsMoon() {
		prov = p.Provider()
	} else {
		return nil, ErrMoonRequired
	}

	type phaseTarget struct {
		kind     EventKind
		elongDeg float64
	}

	var targets []phaseTarget

	switch spec.Kind { //nolint:exhaustive // only phase event kinds dispatched
	case EventNewMoon:
		targets = []phaseTarget{{EventNewMoon, 0}}
	case EventFirstQuarter:
		targets = []phaseTarget{{EventFirstQuarter, 90}}
	case EventFullMoon:
		targets = []phaseTarget{{EventFullMoon, 180}}
	case EventLastQuarter:
		targets = []phaseTarget{{EventLastQuarter, 270}}
	default:
		targets = []phaseTarget{
			{EventNewMoon, 0},
			{EventFirstQuarter, 90},
			{EventFullMoon, 180},
			{EventLastQuarter, 270},
		}
	}

	n := int(end.Sub(start)/s.Step) + 2
	times := make([]epoch.Time, 0, n)
	elongs := make([]float64, 0, n)

	for t := start; !t.After(end); t = t.Add(s.Step) {
		times = append(times, t)

		e, err := moonElongation(t, prov)
		if err != nil {
			return nil, err
		}

		elongs = append(elongs, e)
	}

	if last := times[len(times)-1]; last.Before(end) {
		times = append(times, end)

		e, err := moonElongation(end, prov)
		if err != nil {
			return nil, err
		}

		elongs = append(elongs, e)
	}

	var events []Event

	for _, pt := range targets {
		targetDeg := pt.elongDeg

		signedDist := func(elong float64) float64 {
			d := elong - targetDeg
			for d > 180 {
				d -= 360
			}

			for d <= -180 {
				d += 360
			}

			return d
		}

		evalDist := func(t epoch.Time) (float64, error) {
			e, err := moonElongation(t, prov)
			if err != nil {
				return 0, err
			}

			return signedDist(e), nil
		}

		for i := range len(times) - 1 {
			d1 := signedDist(elongs[i])
			d2 := signedDist(elongs[i+1])

			if (d1 <= 0 && d2 > 0) || (d1 > 0 && d2 <= 0) {
				if math.Abs(d1-d2) > 180 {
					continue
				}

				// The samples bracket the crossing, so a refinement that fails
				// is an ephemeris failure, returned rather than skipped: a
				// skipped phase is a missing phase with a nil error (#437).
				resTime, _, err := s.refineRoot(evalDist, times[i], times[i+1], d1, d2)
				if err != nil {
					return nil, fmt.Errorf("events: %v near %v: %w", pt.kind, times[i], err)
				}

				illumination, _, err := MoonIllumination(resTime, prov)
				if err != nil {
					return nil, err
				}

				events = append(events, Event{
					Kind:  pt.kind,
					Time:  resTime,
					Value: illumination,
				})
			}
		}
	}

	return events, nil
}

// NextNewMoon returns the first New Moon event after the given start time.
// Searches up to 35 days ahead (slightly more than one synodic month).
func NextNewMoon(start epoch.Time, provider eph.Provider) (*Event, error) {
	end := start.Add(unit.Days(35))
	moon := NewMoon(provider)
	solver := NewEventSolver(unit.Hours(6), unit.Seconds(1))
	spec := EventSpec{
		Family: EventFamilyIllumination,
		Kind:   EventNewMoon,
		Target: moon,
	}

	events, err := solver.Find(spec, Window{Start: start, End: end})
	if err != nil {
		return nil, err
	}

	if len(events) == 0 {
		return nil, ErrEventNotFound
	}

	return &events[0], nil
}

// NextFullMoon returns the first Full Moon event after the given start time.
// Searches up to 35 days ahead (slightly more than one synodic month).
func NextFullMoon(start epoch.Time, provider eph.Provider) (*Event, error) {
	end := start.Add(unit.Days(35))
	moon := NewMoon(provider)
	solver := NewEventSolver(unit.Hours(6), unit.Seconds(1))
	spec := EventSpec{
		Family: EventFamilyIllumination,
		Kind:   EventFullMoon,
		Target: moon,
	}

	events, err := solver.Find(spec, Window{Start: start, End: end})
	if err != nil {
		return nil, err
	}

	if len(events) == 0 {
		return nil, ErrEventNotFound
	}

	return &events[0], nil
}

// altitudesAt evaluates a target at t under both atmospheres, returning the
// geometric altitude and the refracted one.
//
// # Why an Event carries both
//
// Event.Altitude and Event.GeometricAltitude used to be assigned the same
// value at both construction sites, so one told a caller nothing the other
// did. Worse, which quantity that shared value held depended on the event
// kind: rise and set were evaluated under a no-refraction atmosphere, because
// the solver works against a geometric threshold with refraction already baked
// in per the USNO convention, while transit used the observer's real
// refraction. Measured for the Moon, that made Event.Altitude 0.167 degrees
// lower than IsObservable and GetDetails reported at rise and set, and exactly
// equal at transit — so comparing a rise altitude against a transit altitude
// was comparing two different quantities, with nothing in the type saying so.
//
// Computing both here costs a second coord.NewContext per event. Events are
// refined candidates rather than samples — a handful per target per day, well
// outside the solver loop — so the Apco13 solve is paid a few times, not per
// bisection step.
//
// An error evaluating the target is returned, and fails the solve. It used to
// be an ok of false that the callers took as "skip this event", so an
// ephemeris failure at a refined instant left a rise, set or transit missing
// with a nil error, indistinguishable from a quiet sky (#437).
func altitudesAt(spec EventSpec, t epoch.Time, geomAtm atmosphere.Refraction) (geom, refr coord.AltAz, err error) {
	at := func(atm atmosphere.Refraction) (coord.AltAz, error) {
		ctx, err := coord.NewContext(t, spec.Observer.Location(), atm)
		if err != nil {
			return coord.AltAz{}, fmt.Errorf("events: context: %w", err)
		}

		if mb, isMoving := spec.Target.(MovingBody); isMoving {
			aa, err := observedPlace(mb, t, ctx)
			if err != nil {
				return coord.AltAz{}, fmt.Errorf("events: observed place: %w", err)
			}

			return aa, nil
		}

		pos, err := spec.Target.Position(t)
		if err != nil {
			return coord.AltAz{}, fmt.Errorf("events: target position: %w", err)
		}

		aa, err := observedAltAz(spec.Target, t, ctx, pos)
		if err != nil {
			return coord.AltAz{}, fmt.Errorf("events: ICRS to AltAz: %w", err)
		}

		return aa, nil
	}

	if geom, err = at(geomAtm); err != nil {
		return coord.AltAz{}, coord.AltAz{}, err
	}

	if refr, err = at(spec.Observer.Refraction()); err != nil {
		return coord.AltAz{}, coord.AltAz{}, err
	}

	return geom, refr, nil
}

// raOfDateDifference returns pos1's right ascension minus pos2's, in degrees
// wrapped to (−180°, 180°], both measured on the true equator of date — the
// right ascension an almanac means by a conjunction in right ascension.
//
// pos1 and pos2 are apparent places on ICRS axes, so their own RA is measured
// along the J2000 equator. Precession and nutation move RA by an amount that
// depends on declination, so two bodies at different declinations reach the
// same J2000 RA at a different instant from the same RA of date: measured
// against Skyfield, 21 s apart for Venus and Jupiter in 2023 and 2.5 min for
// the Jupiter–Saturn conjunction of 2020 (#545).
//
// The rotation is to CIRS. Its RA differs from equinox-based apparent RA by
// the equation of the origins, one angle for every body at a given instant,
// so the difference — and the instant it crosses zero — is the same.
func raOfDateDifference(pos1, pos2 coord.ICRS, t epoch.Time) float64 {
	tt1, tt2 := t.TT().JDParts()
	rc2i := gofaext.C2i06a(tt1, tt2)

	ra := func(p coord.ICRS) float64 {
		v := p.ToUnitVector()
		x := rc2i[0][0]*v.X + rc2i[0][1]*v.Y + rc2i[0][2]*v.Z
		y := rc2i[1][0]*v.X + rc2i[1][1]*v.Y + rc2i[1][2]*v.Z

		return math.Atan2(y, x) * 180 / math.Pi
	}

	return wrap180(ra(pos1) - ra(pos2))
}

// wrap180 is an angle in degrees brought into (−180°, 180°].
func wrap180(deg float64) float64 {
	for deg > 180 {
		deg -= 360
	}

	for deg <= -180 {
		deg += 360
	}

	return deg
}
