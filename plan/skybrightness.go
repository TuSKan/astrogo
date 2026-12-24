package plan

import (
	"errors"
	"fmt"
	"math"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/epoch"
)

// defaultLimMagRamp is the soft-ramp half-width, in magnitudes, that
// [LimitingMagnitudeConstraint.ScoreMultiplier] uses when Ramp is zero.
//
// Half a magnitude: wide enough that a target sitting exactly at the limit
// scores near the middle rather than snapping between 0 and 1 on a hundredth
// of a magnitude of sky, and narrow enough that a target two magnitudes clear
// of the limit is not still being penalized for it.
const defaultLimMagRamp = 0.5

// SkyDepth reports how faint a source can be at a pointing and an instant and
// still be detected.
//
// It is the whole of what a constraint needs, declared here so that plan
// depends on no sky-brightness code: not the engine, not its datasets, not a
// photometric system.
//
// It also leaves the hard part where it belongs. A limiting magnitude is not
// a property of the sky: it is a threshold against the sky, and it depends on
// the detector or the eye, the exposure, the aperture and the observer. An
// implementation has to decide all of that, and different observers
// legitimately decide differently.
// [github.com/TuSKan/astrogo/skybrightness/skyplan] supplies one for an imaging
// system; a visual observer's is a different model and is not written yet.
type SkyDepth interface {
	// LimitingMagnitudeAt returns the faintest detectable magnitude looking
	// at (alt, az) at time t. A brighter sky gives a smaller number.
	//
	// The magnitude is the one above the atmosphere, which is what a catalog
	// and an ephemeris quote and what the constraint compares it against, so
	// an implementation dims the source by the air toward (alt, az) itself.
	//
	// +Inf is a sky with no limit and -Inf one that shows nothing. NaN is no
	// answer, and the constraint makes it an error.
	//
	// A model asked about a sky it does not cover returns an error wrapping
	// [ErrSkyDomainLimit]. Any other error ends the check, and the
	// [ObservableWindows] search or the schedule it is part of. [VisibleDuring]
	// goes on without the object it was checking, and reports it with
	// [ErrIncomplete].
	LimitingMagnitudeAt(t epoch.Time, alt, az angle.Angle) (float64, error)
}

// LimitingMagnitudeConstraint scores or gates targets by comparing how deep
// the sky is at the target's pointing against the magnitude that target needs
// in order to be detected.
//
// # Soft by default
//
// [LimitingMagnitudeConstraint.Check] never rejects unless Boolean is set.
// Sky brightness is a matter of degree in a way an altitude limit is not —
// half a magnitude of moonlight makes a target harder rather than impossible
// — so the merit is delivered through
// [LimitingMagnitudeConstraint.ScoreMultiplier] as a smooth monotonic ramp
// over the margin, and a hard cutoff is available for a caller who genuinely
// wants one.
//
// # What it knows, and what it does not
//
// A target below the horizon, or a satellite in Earth's shadow, cannot be
// detected however dark the sky is. That is a finding: a hard cutoff rejects
// it, and its score is zero.
//
// A target whose magnitude is not known, or a sky the depth model does not
// cover ([ErrSkyDomainLimit]), leaves nothing to compare. The [Result] then
// has Unknown set. It passes, unless both Boolean is set and Missing is
// [MissingFailClosed].
//
// A magnitude the target has but could not compute, as when its ephemeris
// fails, is neither of these. It is an error, as a failed SkyDepth is.
//
// # What it will not do
//
// Construct a sky. Sky, the instrument behind it and the detection threshold
// it assumes are all assembled by the application and injected, because every
// one of them is a decision this package cannot make on a caller's behalf.
type LimitingMagnitudeConstraint struct {
	// Sky is how deep the sky is. Required.
	Sky SkyDepth

	// Required reports the magnitude a target must reach to count as
	// detected, and whether it has one at all.
	//
	// Nil means the target's own magnitude: the one it computes for the
	// instant as a [MagnitudeComputer], or else its catalog one as a
	// [StaticMagnitude]. A target with neither has an unknown magnitude.
	//
	// What a MagnitudeComputer's error means depends on what it wraps. For
	// [ErrNoMagnitude] the catalog magnitude is used, or the magnitude is
	// unknown without one. For [ErrSatelliteEclipsed] the target sends no
	// light. Any other error is returned.
	//
	// From any source, NaN and -Inf are unknown magnitudes too, and +Inf is a
	// target that sends no light.
	//
	// Required is not asked about a target below the horizon, nor about a
	// [Satellite], or a type that embeds one, in Earth's shadow: no magnitude
	// would make either detectable. A target of another type that is dark says
	// so through ErrSatelliteEclipsed from its ApparentMagnitudeCtx, which a
	// Required replaces.
	Required func(obj Observable) (float64, bool)

	// Ramp is the soft-ramp half-width in magnitudes. Zero means 0.5.
	Ramp float64

	// Boolean makes Check a hard cutoff that fails when the target is
	// fainter than the sky allows.
	Boolean bool

	// Missing says whether a hard cutoff passes a target it has nothing to
	// compare for. [MissingDefault] passes it, which is deliberate: a
	// constraint that rejected everything it could not measure would
	// silently empty a target list. Without Boolean nothing is rejected, and
	// Missing has no effect.
	Missing MissingDataPolicy
}

// errDepthNaN marks a [SkyDepth] that answered NaN. It is a defect in the
// model and not missing data, which a SkyDepth reports as an error.
var errDepthNaN = errors.New("the sky depth is not a number")

// Compile-time assertion that this implements ConstraintCtx. See the
// identical block in constraint.go for why it matters: a CheckCtx signature
// drift drops the type out of the interface with no compiler error, and the
// only symptom is a missed scheduler fast path at runtime.
var _ ConstraintCtx = LimitingMagnitudeConstraint{}

// Check evaluates the constraint, building a coord.Context for (t, site).
func (c LimitingMagnitudeConstraint) Check(obj Observable, site *Site, t epoch.Time) (Result, error) {
	ctx, err := siteContext(t, site)
	if err != nil {
		return Result{}, err
	}

	return c.CheckCtx(obj, site, t, ctx)
}

// CheckCtx evaluates the constraint using a pre-built coord.Context.
func (c LimitingMagnitudeConstraint) CheckCtx(
	obj Observable, _ *Site, _ epoch.Time, ctx *coord.Context,
) (Result, error) {
	if obj == nil {
		return Result{}, ErrNilTarget
	}

	d, err := c.evaluate(obj, ctx)
	if err != nil {
		return Result{}, err
	}

	if d.undetectable != "" {
		return Result{Pass: !c.Boolean, Reason: d.undetectable}, nil
	}

	if why, undecided := d.undecided(); undecided {
		// Only a hard cutoff told to fail closed rejects what it cannot judge.
		return Result{Pass: !c.Boolean || c.Missing != MissingFailClosed, Unknown: true, Reason: why}, nil
	}

	margin := d.margin()
	if math.IsInf(margin, 1) {
		return Result{Pass: true, Reason: "the sky there has no limit"}, nil
	}

	res := Result{Pass: !c.Boolean || margin >= 0, Value: margin}

	if !res.Pass {
		res.Reason = fmt.Sprintf("the sky reaches %.2f and the target needs %.2f, short by %.2f mag",
			d.limMag, d.required, -margin)
	}

	return res, nil
}

// ScoreMultiplier returns the sky-brightness merit in [0,1]: a logistic ramp
// over the margin between what the sky reaches and what the target needs.
//
// Monotonic by construction — a deeper sky never lowers the merit — and
// intended to multiply a base observability score rather than replace one.
//
// A target whose magnitude is not known scores 1, since that is not evidence
// of a bad sky. One no sky would show, below the horizon or in Earth's shadow,
// scores 0. A sky the depth model does not cover is an error wrapping
// [ErrSkyDomainLimit], for there is no score to give; Missing has no effect
// here.
func (c LimitingMagnitudeConstraint) ScoreMultiplier(
	obj Observable, ctx *coord.Context,
) (float64, error) {
	d, err := c.evaluate(obj, ctx)

	switch {
	case err != nil:
		return 0, err
	case d.undetectable != "":
		return 0, nil
	case d.unmeasured:
		return 1, nil
	case d.uncovered != nil:
		return 0, fmt.Errorf("constraint: limiting magnitude: %w", d.uncovered)
	}

	return 1 / (1 + math.Exp(-d.margin()/c.ramp())), nil
}

// ramp is the configured half-width, or the default.
func (c LimitingMagnitudeConstraint) ramp() float64 {
	if c.Ramp > 0 && !math.IsInf(c.Ramp, 0) {
		return c.Ramp
	}

	return defaultLimMagRamp
}

// detection is what evaluate found about a target: the two magnitudes to
// compare, or why there is nothing to compare.
type detection struct {
	// undetectable says why no sky would show the target, and is empty when
	// one could.
	undetectable string

	// uncovered is Sky's refusal of a sky its model does not cover.
	uncovered error

	// limMag is the faintest magnitude the sky shows and required the one
	// the target needs. Both are zero when any other field is set.
	limMag, required float64

	// unmeasured reports that the target's magnitude is not known.
	unmeasured bool
}

// undecided says why the target could not be judged, and whether that is so.
func (d detection) undecided() (string, bool) {
	switch {
	case d.unmeasured:
		return "the target's magnitude is not known", true
	case d.uncovered != nil:
		return d.uncovered.Error(), true
	}

	return "", false
}

// margin is how much deeper the sky is than the target needs, in magnitudes.
func (d detection) margin() float64 { return d.limMag - d.required }

func (c LimitingMagnitudeConstraint) setupErr() error {
	if c.Sky == nil {
		return fmt.Errorf("constraint: limiting magnitude: %w", ErrNoSkyDepth)
	}

	return nil
}

// evaluate resolves how deep the sky is where the target is, and how deep it
// needs to be.
//
// The order is the contract. A target no sky would show is reported as that
// whether or not its magnitude is known, and Sky is asked only when there is a
// magnitude to hold its answer against.
func (c LimitingMagnitudeConstraint) evaluate(obj Observable, ctx *coord.Context) (detection, error) {
	if err := c.setupErr(); err != nil {
		return detection{}, err
	}

	altaz, err := skyAltAzCtx(obj, ctx.Time(), ctx)
	if err != nil {
		return detection{}, err
	}

	if altaz.Alt() <= 0 {
		return detection{undetectable: "target is below the horizon"}, nil
	}

	required, known, err := c.requiredFor(obj, ctx)

	switch {
	case err != nil:
		return detection{}, err
	case known && math.IsInf(required, 1):
		return detection{undetectable: "the target sends no light to detect"}, nil
	case !known || math.IsNaN(required) || math.IsInf(required, -1):
		return detection{unmeasured: true}, nil
	}

	limMag, err := c.Sky.LimitingMagnitudeAt(ctx.Time(), altaz.Alt(), altaz.Az())

	switch {
	case errors.Is(err, ErrSkyDomainLimit):
		return detection{uncovered: err}, nil
	case err != nil:
		return detection{}, fmt.Errorf("constraint: limiting magnitude: %w", err)
	case math.IsNaN(limMag):
		return detection{}, fmt.Errorf("constraint: limiting magnitude: %w", errDepthNaN)
	case math.IsInf(limMag-required, -1):
		return detection{undetectable: "the sky there shows nothing"}, nil
	}

	return detection{limMag: limMag, required: required}, nil
}

// shadowed is a target that can say it is in Earth's shadow: a [Satellite], and
// a type that embeds one.
type shadowed interface {
	inShadow(ctx *coord.Context) (bool, error)
}

// requiredFor is the magnitude a target must reach, and whether it is known.
// It is +Inf for a target that sends no light at all.
func (c LimitingMagnitudeConstraint) requiredFor(obj Observable, ctx *coord.Context) (float64, bool, error) {
	// A Satellite's own ApparentMagnitudeCtx looks for the shadow. When it is
	// what answers below, asking here too would compute the Sun and the
	// satellite twice, a quarter of the whole check.
	sat, isSatellite := obj.(*Satellite)
	looksItself := isSatellite && sat.hasStdMag && c.Required == nil

	// Otherwise the shadow first, because a satellite there is dark whatever is
	// known of its magnitude: one with no standard magnitude, with a Required to
	// go by, or with a type around it that has a magnitude of its own.
	if s, ok := obj.(shadowed); ok && !looksItself {
		dark, err := s.inShadow(ctx)
		if err != nil {
			return 0, false, fmt.Errorf("constraint: limiting magnitude: %w", err)
		}

		if dark {
			return math.Inf(1), true, nil
		}
	}

	if c.Required != nil {
		m, ok := c.Required(obj)

		return m, ok, nil
	}

	// The time-varying magnitude before the catalog one, since a planet's
	// brightness is not a catalog constant and using one would be wrong by
	// magnitudes. For the same reason a failure to compute it is an error, and
	// only a target that has none falls through to the catalog.
	if mc, ok := obj.(MagnitudeComputer); ok {
		m, err := mc.ApparentMagnitudeCtx(ctx.Time(), ctx)

		switch {
		case err == nil:
			return m, true, nil
		case errors.Is(err, ErrSatelliteEclipsed):
			return math.Inf(1), true, nil
		case !errors.Is(err, ErrNoMagnitude):
			return 0, false, fmt.Errorf("constraint: limiting magnitude: %w", err)
		}
	}

	if sm, ok := obj.(StaticMagnitude); ok {
		m, has := sm.StaticMagnitude()

		return m, has, nil
	}

	return 0, false, nil
}
