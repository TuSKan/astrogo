package plan

import (
	"errors"
	"fmt"
	"math"
	"reflect"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/atmosphere"
	"github.com/TuSKan/astrogo/coord"
	eph "github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/vector"

	"github.com/TuSKan/astrogo/epoch"
)

// Result represents the outcome of a constraint check.
//
// It marshals to JSON, which has no NaN and no infinity, because Value is
// always finite. A [Constraint] written elsewhere must keep to that too.
type Result struct {
	// Reason says why the check failed, or why its outcome is unknown. A
	// check that passed may have one too, as for a sky with no limit.
	Reason string

	// Value is the quantity the constraint compares, in the constraint's own
	// unit: an altitude in degrees, an airmass, a margin in magnitudes. It is
	// 0 when Unknown is true, and when the check has no finite number to
	// give, such as the airmass of a target below the horizon. A 0 given with
	// a Reason is not a margin and must not be ranked as one:
	// [LimitingMagnitudeConstraint.ScoreMultiplier] is what ranks.
	Value float64

	// Pass reports whether the target may be observed as far as this
	// constraint is concerned.
	Pass bool

	// Unknown reports that the data to decide on was missing, so that Pass is
	// a policy and not a finding: an unknown pass is unverified, and an
	// unknown failure is not evidence against the target. A constraint that
	// leaves the policy to its caller takes a [MissingDataPolicy].
	Unknown bool
}

// String formats the result for a log line. An unknown one is marked, as
// "PASS (unverified)" or "FAIL (unknown)", and shows no value.
func (r Result) String() string {
	status := "FAIL"
	if r.Pass {
		status = "PASS"
	}

	if r.Unknown {
		if r.Pass {
			status += " (unverified)"
		} else {
			status += " (unknown)"
		}

		if r.Reason != "" {
			status += ": " + r.Reason
		}

		return status
	}

	if r.Reason != "" {
		return fmt.Sprintf("%s: %s (value=%.2f)", status, r.Reason, r.Value)
	}

	return fmt.Sprintf("%s (value=%.2f)", status, r.Value)
}

// checkMeasured refuses a measurement that is NaN or infinite, as a target with
// no real position gives, or a caller's own ephemeris. It is an error wrapping
// [coord.ErrNotFinite], so that a constraint neither puts it in a
// [Result.Value] nor rejects the target for it.
func checkMeasured(what string, v float64) error {
	if !finite(v) {
		return fmt.Errorf("constraint: %s: %w", what, coord.ErrNotFinite)
	}

	return nil
}

// checkThreshold refuses a constraint's threshold that is NaN, with an error
// wrapping [ErrInvalidThreshold]: every comparison with one is false, so it
// would reject every target. A constraint calls this first, so that a target
// which passes automatically does not hide a bad threshold.
func checkThreshold(what string, v float64) error {
	if math.IsNaN(v) {
		return fmt.Errorf("constraint: %s: %w: it is not a number", what, ErrInvalidThreshold)
	}

	return nil
}

// selfChecked is a constraint that can be set up wrong, whatever it is then
// asked about.
type selfChecked interface {
	// setupErr is the error every check gives when the constraint is set up
	// wrong.
	setupErr() error
}

// checkSetup returns the error of the first of constraints that is nil or, for
// one of this package's, set up wrong. A search and a schedule call it once at
// the start. They are done with an instant at the first constraint that fails,
// so one that never passes would hide the mistake in the next.
func checkSetup(constraints []Constraint) error {
	for _, c := range constraints {
		if isNil(c) {
			return ErrNilConstraint
		}

		if own, ok := c.(selfChecked); ok && isBuiltin(c) {
			if err := own.setupErr(); err != nil {
				return err
			}
		}
	}

	return nil
}

// isNil reports whether calling c would dereference a nil pointer: c is nil
// itself, or a nil pointer to a type whose methods take its value.
func isNil(c Constraint) bool {
	if c == nil {
		return true
	}

	v := reflect.ValueOf(c)

	return v.Kind() == reflect.Pointer && v.IsNil() && v.Type().Elem().Implements(reflect.TypeFor[Constraint]())
}

// isBuiltin reports whether c is one of this package's constraints, and not a
// caller's type that embeds one. That has setupErr too, promoted, and is free to
// do something else with the fields it reads.
func isBuiltin(c Constraint) bool {
	t := reflect.TypeOf(c)
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	return t.PkgPath() == reflect.TypeFor[Altitude]().PkgPath()
}

// MissingDataPolicy says what a constraint does when the data it decides on is
// missing. The [Result] has Unknown set either way.
//
// The zero value is [MissingDefault], and a value that is none of the three
// constants means the same.
type MissingDataPolicy int

const (
	// MissingDefault leaves the choice to the constraint, whose documentation
	// says which it makes: a constraint that keeps equipment safe fails, and
	// one about the quality of an observation passes.
	MissingDefault MissingDataPolicy = iota

	// MissingFailClosed fails a check whose data is missing.
	MissingFailClosed

	// MissingPassUnverified passes a check whose data is missing.
	MissingPassUnverified
)

// String returns "default", "fail-closed" or "pass-unverified".
func (p MissingDataPolicy) String() string {
	switch p {
	case MissingFailClosed:
		return "fail-closed"
	case MissingPassUnverified:
		return "pass-unverified"
	case MissingDefault:
	}

	return "default"
}

// Constraint defines the interface for an observing requirement.
//
// An error from a constraint is not a target that failed it: it ends the
// search, the schedule or the ranking the check is part of. [VisibleDuring] and
// [VisibleTonight] go on without the target, and report it with
// [ErrIncomplete]. The constraints of this package that measure from the
// target's position give an error, wrapping [coord.ErrNotFinite], for a target
// whose position is not finite.
//
// A constraint of this package that is set up wrong, as with a Threshold of NaN,
// gives an error for every target, such as [ErrInvalidThreshold]. A search or a
// schedule, those two included, returns it before it begins.
type Constraint interface {
	// Check evaluates the constraint for a given target, time, and site.
	Check(obj Observable, site *Site, t epoch.Time) (Result, error)
}

// ConstraintCtx is an optional extension of Constraint that accepts a
// pre-built coord.Context. When evaluating multiple constraints at the
// same (time, site), sharing a single Context avoids redundant SOFA
// matrix computations (~91 µs per NewContext call).
//
// Constraints that implement this interface will receive cached Contexts
// in the scheduling hot path. Those that don't will fall back to Constraint.Check.
//
// A type that embeds one of this package's constraints has its CheckCtx as well.
// If it has a Check of its own it needs a CheckCtx of its own too, or the
// embedded one answers in its place.
type ConstraintCtx interface {
	Constraint
	// CheckCtx is like Check but uses a pre-built coord.Context.
	//
	// ctx is shared: with the constraints checked after this one, with the
	// scoring that follows them, and, in [RankObservables], with every other
	// target being ranked on another goroutine. CheckCtx must only read it. A
	// constraint that needs another instant takes a copy (c := *ctx) and moves
	// that; calling ctx.SetTime on the one it was given corrupts what everything
	// else sees, and is a data race under RankObservables.
	CheckCtx(obj Observable, site *Site, t epoch.Time, ctx *coord.Context) (Result, error)
}

// Compile-time assertions that every built-in constraint actually
// implements ConstraintCtx. This is not automatic: CheckCtx's signature
// must match exactly, and a drift (e.g. MoonSep.CheckCtx once had the wrong
// parameter list) silently drops a type out of the interface with no
// compiler error — only a missed scheduler fast path at runtime. These
// turn that class of regression into a build failure instead.
var (
	_ ConstraintCtx = Altitude{}
	_ ConstraintCtx = Airmass{}
	_ ConstraintCtx = Sun{}
	_ ConstraintCtx = MoonSep{}
	_ ConstraintCtx = MoonIllum{}
)

// Altitude passes if the target's altitude is >= a threshold and, for one
// [AltitudeBand] made, not above the band's top.
type Altitude struct {
	// Threshold is the lowest altitude that passes.
	Threshold angle.Angle

	// max is the highest, when hasMax is set. An altitude of zero is a real
	// limit, so its presence is not read from its value.
	max    angle.Angle
	hasMax bool
}

// AltitudeBand returns an [Altitude] that passes from bottom to top, both
// included: a target low in the sky, for a photograph over the skyline, or one
// clear of the zenith an altazimuth mount cannot track through.
//
// A bottom above top, or an edge that is not a finite angle, is
// [ErrInvalidAltitudeBand].
//
// A search samples at its step, so a target that crosses the whole band
// between two samples is missed. Choose a step shorter than the crossing: a
// star climbs at most 2.5° in ten minutes. One that is over the top for less
// than a step, as a star that passes near the zenith can be, is missed by
// [ObservableWindows] in the same way. [VisibleDuring] checks the highest point
// of each window too, and ends it at the top.
func AltitudeBand(bottom, top angle.Angle) (Altitude, error) {
	lo, hi := bottom.Degrees(), top.Degrees()
	if !finite(lo) || !finite(hi) || lo > hi {
		return Altitude{}, fmt.Errorf("%w: [%v°, %v°]", ErrInvalidAltitudeBand, lo, hi)
	}

	return Altitude{Threshold: bottom, max: top, hasMax: true}, nil
}

// Check evaluates whether the target's altitude meets the threshold.
func (c Altitude) Check(obj Observable, site *Site, t epoch.Time) (Result, error) {
	ctx, err := siteContext(t, site)
	if err != nil {
		return Result{}, err
	}

	return c.CheckCtx(obj, site, t, ctx)
}

// CheckCtx evaluates altitude using a pre-built coord.Context.
func (c Altitude) CheckCtx(obj Observable, _ *Site, t epoch.Time, ctx *coord.Context) (Result, error) {
	if err := c.setupErr(); err != nil {
		return Result{}, err
	}

	aa, err := skyAltAzCtx(obj, t, ctx)
	if err != nil {
		return Result{}, err
	}

	val := aa.Alt().Degrees()
	thresh, top := c.Threshold.Degrees(), c.max.Degrees()
	above := val >= thresh
	pass := above && (!c.hasMax || val <= top)

	reason := ""

	switch {
	case !above:
		reason = fmt.Sprintf("altitude %.2f is below threshold %.2f", val, thresh)
	case !pass:
		reason = fmt.Sprintf("altitude %.2f is above maximum %.2f", val, top)
	}

	return Result{
		Pass:   pass,
		Value:  val,
		Reason: reason,
	}, nil
}

func (c Altitude) setupErr() error { return checkThreshold("altitude", c.Threshold.Degrees()) }

// Airmass passes if the target's airmass is <= a threshold.
type Airmass struct {
	Threshold float64
}

// Check evaluates whether the target's airmass is within the threshold.
func (c Airmass) Check(obj Observable, site *Site, t epoch.Time) (Result, error) {
	ctx, err := siteContext(t, site)
	if err != nil {
		return Result{}, err
	}

	return c.CheckCtx(obj, site, t, ctx)
}

// CheckCtx evaluates airmass using a pre-built coord.Context.
func (c Airmass) CheckCtx(obj Observable, _ *Site, t epoch.Time, ctx *coord.Context) (Result, error) {
	if err := c.setupErr(); err != nil {
		return Result{}, err
	}

	am, err := skyAirmassCtx(obj, t, ctx)
	if err != nil {
		if errors.Is(err, atmosphere.ErrBelowHorizon) {
			return Result{
				Pass:   false,
				Reason: "target is below the horizon",
			}, nil
		}

		return Result{}, err
	}

	pass := am <= c.Threshold

	reason := ""
	if !pass {
		reason = fmt.Sprintf("airmass %.2f exceeds threshold %.2f", am, c.Threshold)
	}

	return Result{
		Pass:   pass,
		Value:  am,
		Reason: reason,
	}, nil
}

func (c Airmass) setupErr() error { return checkThreshold("airmass", c.Threshold) }

// Sun passes if the Sun's altitude is <= a threshold (e.g., twilight).
type Sun struct {
	Threshold angle.Angle
}

// Check evaluates whether the Sun's altitude meets the threshold.
func (c Sun) Check(_ Observable, site *Site, t epoch.Time) (Result, error) {
	ctx, err := siteContext(t, site)
	if err != nil {
		return Result{}, err
	}

	return c.CheckCtx(nil, site, t, ctx)
}

// CheckCtx evaluates Sun altitude using a pre-built coord.Context.
// The obj parameter is ignored — the Sun position is always computed internally.
func (c Sun) CheckCtx(obj Observable, _ *Site, t epoch.Time, ctx *coord.Context) (Result, error) {
	return c.checkSky(obj, t, ctx, nil)
}

func (c Sun) setupErr() error { return checkThreshold("sun altitude", c.Threshold.Degrees()) }

// checkSky is CheckCtx with the Sun's altitude taken from a scheduling run's
// record, which every target at t shares (#913). A nil sky computes it.
func (c Sun) checkSky(obj Observable, t epoch.Time, ctx *coord.Context, sky *runSky) (Result, error) {
	if err := c.setupErr(); err != nil {
		return Result{}, err
	}

	// If we are checking the Sun itself against a Sun constraint, don't penalize.
	if p, ok := obj.(*Planet); ok && p.IsSun() {
		return Result{Pass: true, Value: 0}, nil
	}

	alt, err := sky.sunAltitude(t, ctx)
	if err != nil {
		return Result{}, err
	}

	val := alt.Degrees()
	thresh := c.Threshold.Degrees()
	pass := val <= thresh

	reason := ""
	if !pass {
		reason = fmt.Sprintf("sun altitude %.2f is above threshold %.2f", val, thresh)
	}

	return Result{
		Pass:   pass,
		Value:  val,
		Reason: reason,
	}, nil
}

// MoonSep passes if the angular separation between the target and
// the Moon is >= a threshold.
type MoonSep struct {
	Threshold angle.Angle
}

// Check evaluates Moon separation for a given target and time.
func (c MoonSep) Check(obj Observable, site *Site, t epoch.Time) (Result, error) {
	ctx, err := siteContext(t, site)
	if err != nil {
		return Result{}, err
	}

	return c.CheckCtx(obj, site, t, ctx)
}

// CheckCtx evaluates Moon separation using a pre-built coord.Context. The
// separation is the one the site sees, from both positions as the observer
// has them (see topocentricPosition).
func (c MoonSep) CheckCtx(obj Observable, _ *Site, t epoch.Time, ctx *coord.Context) (Result, error) {
	return c.checkSky(obj, t, ctx, nil)
}

func (c MoonSep) setupErr() error {
	return checkThreshold("moon separation", c.Threshold.Degrees())
}

// checkSky is CheckCtx with the Moon's place taken from a scheduling run's
// record, which every target at the instant shares (#913). A nil sky computes
// it.
func (c MoonSep) checkSky(obj Observable, _ epoch.Time, ctx *coord.Context, sky *runSky) (Result, error) {
	if err := c.setupErr(); err != nil {
		return Result{}, err
	}

	if obj == nil {
		return Result{}, ErrNilTarget
	}

	if p, ok := obj.(*Planet); ok && p.IsMoon() {
		return Result{Pass: true, Value: 180}, nil
	}

	pos, err := topocentricPosition(obj, ctx.Time(), ctx)
	if err != nil {
		return Result{}, fmt.Errorf("constraint: moon separation position: %w", err)
	}

	moonPos, err := sky.moonTopocentric(ctx.Time(), ctx)
	if err != nil {
		return Result{}, fmt.Errorf("constraint: moon separation: %w", err)
	}

	val := coord.Separation(pos, moonPos).Degrees()
	if err := checkMeasured("moon separation", val); err != nil {
		return Result{}, err
	}

	thresh := c.Threshold.Degrees()
	pass := val >= thresh

	reason := ""
	if !pass {
		reason = fmt.Sprintf("moon separation %.2f is below threshold %.2f", val, thresh)
	}

	return Result{
		Pass:   pass,
		Value:  val,
		Reason: reason,
	}, nil
}

// MoonIllum passes if the Moon's illuminated fraction at the evaluated
// time is at or below a threshold — the companion to MoonSep for the
// "too much moonlight" case a pure separation check can't catch on its
// own: a bright, near-full Moon can wash out a faint target even well
// outside MoonSep's separation threshold, and conversely a target close
// to a thin crescent Moon may still be perfectly observable.
//
// Unlike MoonSep, illumination doesn't depend on obj's own position, so
// a target passes automatically when it IS the Moon (its own illumination
// isn't a meaningful constraint on observing it).
type MoonIllum struct {
	// Threshold is the illuminated fraction, [0, 1], at or below which the
	// constraint passes.
	Threshold float64
	// Provider supplies the Moon's position/phase geometry. A nil
	// Provider defaults to eph.Default(), matching this package's
	// established nil-provider convention (see plan.NewPlanet and
	// friends) — MoonSep's own hardcoded eph.Default() predates that
	// convention and is not what this mirrors.
	Provider eph.Provider
}

// Check evaluates Moon illumination for a given target and time.
func (c MoonIllum) Check(obj Observable, site *Site, t epoch.Time) (Result, error) {
	ctx, err := siteContext(t, site)
	if err != nil {
		return Result{}, err
	}

	return c.CheckCtx(obj, site, t, ctx)
}

// CheckCtx evaluates Moon illumination using a pre-built coord.Context.
func (c MoonIllum) CheckCtx(obj Observable, _ *Site, t epoch.Time, ctx *coord.Context) (Result, error) {
	return c.checkSky(obj, t, ctx, nil)
}

func (c MoonIllum) setupErr() error { return checkThreshold("moon illumination", c.Threshold) }

// checkSky is CheckCtx with the illuminated fraction taken from a scheduling
// run's record, which every target at the instant shares (#913). A nil sky
// computes it. So does a caller's own Provider, since the record holds the
// default ephemeris's answer.
func (c MoonIllum) checkSky(obj Observable, _ epoch.Time, ctx *coord.Context, sky *runSky) (Result, error) {
	if err := c.setupErr(); err != nil {
		return Result{}, err
	}

	if p, ok := obj.(*Planet); ok && p.IsMoon() {
		return Result{Pass: true, Value: 0}, nil
	}

	var (
		frac float64
		err  error
	)

	if c.Provider != nil {
		frac, _, err = MoonIllumination(ctx.Time(), c.Provider)
	} else {
		frac, err = sky.moonIllumination(ctx.Time())
	}

	if err != nil {
		return Result{}, fmt.Errorf("constraint: moon illumination: %w", err)
	}

	if err := checkMeasured("moon illumination", frac); err != nil {
		return Result{}, err
	}

	pass := frac <= c.Threshold

	reason := ""
	if !pass {
		reason = fmt.Sprintf("moon illumination %.2f exceeds threshold %.2f", frac, c.Threshold)
	}

	return Result{
		Pass:   pass,
		Value:  frac,
		Reason: reason,
	}, nil
}

// ── Private Sky Helpers ──────────────────────────────────────────────────────

// observedAltAz converts a target to observed alt/az, taking the topocentric
// path for anything with an ephemeris and the stellar path for everything else.
//
// # Why the two paths are not interchangeable
//
// [coord.Context.ICRSToAltAz] treats its argument as a direction — a catalog
// star, infinitely far away — so the observer's offset from the geocenter
// cannot matter. That is right for a star and wrong for anything nearby: the
// Moon is 60 Earth radii away, and an observer on the surface sees it up to
// about **0.95°** from where the geocenter does.
//
// Every constraint, score and visibility check in this package used to call
// ICRSToAltAz on a geocentric position, so the scheduler reasoned about the
// Moon as though it were a star. Only the events solver and the details
// builder subtracted the observer vector. Measured before this change, at one
// site and instant:
//
//	Moon 12h  IsObservable.Alt= 18.2958  GetDetails.Alt= 17.3482  delta=+0.9476
//	Moon 21h  IsObservable.Alt= 16.2017  GetDetails.Alt= 15.2514  delta=+0.9503
//	Mars 15h  IsObservable.Alt= 70.7487  GetDetails.Alt= 70.7492  delta=-0.0004
//
// 0.95° is the Moon's horizontal parallax. An Altitude{Threshold: 0}
// constraint therefore reported the Moon up about four minutes before
// MoonEvents said it rose — two public APIs, one library, a degree apart.
//
// # Why pos is passed in rather than fetched
//
// Every call site already holds it, and the stellar path is what it was
// computed for. Taking it as an argument keeps this a one-line change at each
// site and avoids a second ephemeris lookup on the path this exists to keep
// fast.
//
// # Cost
//
// None worth measuring. [coord.Context.GeocentricToObserved] reuses the same
// cached rotation matrix and observer vector the Context already holds, so
// this is the ~325 ns transform either way — the 91 µs Apco13 computation
// happens once per epoch and is untouched.
//
// # An altitude that is not finite
//
// It is an error on both paths: see finiteAltAz.
func observedAltAz(obj any, t epoch.Time, ctx *coord.Context, pos coord.ICRS) (coord.AltAz, error) {
	mb, ok := obj.(MovingBody)
	if !ok {
		aa, err := ctx.ICRSToAltAz(pos)
		if err != nil {
			return coord.AltAz{}, fmt.Errorf("plan: ICRS to AltAz: %w", err)
		}

		return finiteAltAz(aa)
	}

	return observedPlace(mb, t, ctx)
}

// finiteAltAz returns aa, or an error wrapping [coord.ErrNotFinite] when its
// altitude is not finite. A comparison reads a NaN altitude as below every
// horizon, and a caller that compares nothing takes the target for one it can
// observe. Either the target has no real position or the Context's refraction
// model gave no angle, and nothing here can tell which.
func finiteAltAz(aa coord.AltAz) (coord.AltAz, error) {
	if !finite(aa.Alt().Degrees()) {
		return coord.AltAz{}, fmt.Errorf("plan: no altitude, from the target's position or the refraction model: %w", coord.ErrNotFinite)
	}

	return aa, nil
}

// topocentricPosition returns the direction in which the site sees obj at t:
// for a body with an ephemeris, its apparent geocentric vector less the
// observer's; for anything else, its catalog position, which no offset on
// the Earth can move.
//
// The Moon is close enough for that offset to move it by up to its
// horizontal parallax, about 0.95°. Separations from it used to be measured
// from the Earth's center, which put a star the observer sees 30.005° from
// the Moon at 30.76° (#634). Unlike observedAltAz this leaves out
// refraction, which would bend two directions near the horizon by different
// amounts, so the result is comparable with any topocentric separation.
func topocentricPosition(obj Observable, t epoch.Time, ctx *coord.Context) (coord.ICRS, error) {
	mb, ok := obj.(MovingBody)
	if !ok {
		pos, err := obj.Position(t)
		if err != nil {
			return coord.ICRS{}, fmt.Errorf("plan: position: %w", err)
		}

		return pos, nil
	}

	vec, err := mb.GeocentricVec(t)
	if err != nil {
		return coord.ICRS{}, fmt.Errorf("plan: geocentric vector: %w", err)
	}

	return topocentricDirection(vec, ctx), nil
}

// topocentricDirection is the direction of geocentric vector v, in AU, from
// ctx's observer.
func topocentricDirection(v vector.Vec3, ctx *coord.Context) coord.ICRS {
	return coord.ICRSFromUnitVector(v.Sub(ctx.ObsVec()).Unit())
}

// skyAltAzCtx computes alt/az using a pre-built coord.Context.
func skyAltAzCtx(obj Observable, t epoch.Time, ctx *coord.Context) (coord.AltAz, error) {
	if obj == nil {
		return coord.AltAz{}, ErrNilTarget
	}

	pos, err := obj.Position(t)
	if err != nil {
		return coord.AltAz{}, fmt.Errorf("constraint: position: %w", err)
	}

	aa, err := observedAltAz(obj, t, ctx, pos)
	if err != nil {
		return coord.AltAz{}, fmt.Errorf("constraint: %w", err)
	}

	return aa, nil
}

// skyAirmassCtx computes airmass using a pre-built coord.Context.
func skyAirmassCtx(obj Observable, t epoch.Time, ctx *coord.Context) (float64, error) {
	aa, err := skyAltAzCtx(obj, t, ctx)
	if err != nil {
		return 0, err
	}

	am, err := atmosphere.Airmass(aa.Alt())
	if err != nil {
		return 0, fmt.Errorf("constraint: airmass: %w", err)
	}

	return am, nil
}
