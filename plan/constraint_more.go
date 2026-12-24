package plan

import (
	"fmt"
	"math"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/coord"
	eph "github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/vector"
)

// Four more constraints, each a few lines against the existing interface and
// each answering a question somebody actually asks a scheduler. See #129 for
// the inventory they come from, and for the two that are not here.
//
// PhaseConstraint is absent because [Observable] carries no ephemeris — an
// epoch and a period — so a periodic target cannot be expressed at all yet;
// that is a type change rather than a constraint. LocalTime is absent because
// [TimeWindow] answers the same question in the scale the rest of this package
// works in, and a local-clock window is a display convention rather than a
// physical one.

var (
	_ ConstraintCtx = SunSep{}
	_ ConstraintCtx = GalacticLatitude{}
	_ ConstraintCtx = TimeWindow{}
	_ ConstraintCtx = Horizon{}
)

// SunSep passes if the angular separation between the target and the Sun is
// at or above a threshold.
//
// The companion to [MoonSep] for the other bright source, and the one that
// decides whether a daytime or twilight observation is possible at all: scattered
// sunlight near the Sun defeats any exposure, and a solar-adjacent pointing is
// an instrument-safety question before it is a photometric one.
//
// A target that *is* the Sun passes automatically, on the same reasoning
// [MoonSep] applies to the Moon: its separation from itself is not a
// constraint on observing it.
type SunSep struct {
	// Threshold is the minimum acceptable separation.
	Threshold angle.Angle

	// Provider supplies the Sun's position. Nil means [eph.Default], the
	// convention [MoonIllum] documents and this package has settled on.
	Provider eph.Provider
}

// Check evaluates Sun separation for a given target and time.
func (c SunSep) Check(obj Observable, site *Site, t epoch.Time) (Result, error) {
	ctx, err := siteContext(t, site)
	if err != nil {
		return Result{}, err
	}

	return c.CheckCtx(obj, site, t, ctx)
}

// CheckCtx evaluates Sun separation using a pre-built coord.Context.
func (c SunSep) CheckCtx(obj Observable, _ *Site, _ epoch.Time, ctx *coord.Context) (Result, error) {
	if err := c.setupErr(); err != nil {
		return Result{}, err
	}

	if obj == nil {
		return Result{}, ErrNilTarget
	}

	if p, ok := obj.(*Planet); ok && p.EphID() == eph.Sun {
		return Result{Pass: true, Value: 180}, nil
	}

	pos, err := obj.Position(ctx.Time())
	if err != nil {
		return Result{}, fmt.Errorf("constraint: sun separation position: %w", err)
	}

	sunPos, err := NewSun(c.Provider).Position(ctx.Time())
	if err != nil {
		return Result{}, fmt.Errorf("constraint: sun position: %w", err)
	}

	val := coord.Separation(pos, sunPos).Degrees()
	if err := checkMeasured("sun separation", val); err != nil {
		return Result{}, err
	}

	thresh := c.Threshold.Degrees()
	pass := val >= thresh

	reason := ""
	if !pass {
		reason = fmt.Sprintf("sun separation %.2f is below threshold %.2f", val, thresh)
	}

	return Result{Pass: pass, Value: val, Reason: reason}, nil
}

func (c SunSep) setupErr() error {
	return checkThreshold("sun separation", c.Threshold.Degrees())
}

// GalacticLatitude passes if the target lies at least Threshold from the
// Galactic plane.
//
// Which way this cuts depends on the program, and that is why it is stated
// as a distance from the plane rather than as a latitude range. An
// extragalactic survey avoids the plane because stellar crowding and dust
// extinction there are severe; a Galactic-structure program wants exactly
// that region and expresses it by inverting the sense of the constraint in
// its own scoring rather than by a second type here.
//
// The value reported is |b| in degrees, so it is comparable across both uses.
type GalacticLatitude struct {
	// Threshold is the minimum acceptable |b|.
	Threshold angle.Angle
}

// Check evaluates Galactic latitude for a given target and time.
func (c GalacticLatitude) Check(obj Observable, site *Site, t epoch.Time) (Result, error) {
	ctx, err := siteContext(t, site)
	if err != nil {
		return Result{}, err
	}

	return c.CheckCtx(obj, site, t, ctx)
}

// CheckCtx evaluates Galactic latitude using a pre-built coord.Context.
//
// The Context supplies the epoch and nothing else: the rotation from ICRS to
// Galactic is a fixed frame rotation with no observer and no time in it. A
// moving target still moves, which is why the position is taken at the
// Context's own instant rather than once.
func (c GalacticLatitude) CheckCtx(
	obj Observable, _ *Site, _ epoch.Time, ctx *coord.Context,
) (Result, error) {
	if err := c.setupErr(); err != nil {
		return Result{}, err
	}

	if obj == nil {
		return Result{}, ErrNilTarget
	}

	pos, err := obj.Position(ctx.Time())
	if err != nil {
		return Result{}, fmt.Errorf("constraint: galactic latitude position: %w", err)
	}

	b := coord.ICRSToGalactic(pos).B().Degrees()

	val := math.Abs(b)
	if err := checkMeasured("galactic latitude", val); err != nil {
		return Result{}, err
	}

	thresh := c.Threshold.Degrees()
	pass := val >= thresh

	reason := ""
	if !pass {
		reason = fmt.Sprintf("galactic latitude |b| %.2f is below threshold %.2f", val, thresh)
	}

	return Result{Pass: pass, Value: val, Reason: reason}, nil
}

func (c GalacticLatitude) setupErr() error {
	return checkThreshold("galactic latitude", c.Threshold.Degrees())
}

// TimeWindow passes while the evaluated instant lies within [Start, End],
// inclusive at both ends.
//
// The constraint that has nothing to do with the sky: a target of opportunity
// with a coordination window, an instrument available for part of the night, a
// program whose allocation ends at a stated time. Without it those have to be
// expressed by slicing the schedule's own span, which conflates "this target
// cannot be observed then" with "nobody observes then".
//
// It is a [Window], whose zero Start or End means unbounded on that side, so a
// one-sided deadline needs only the field it is about.
type TimeWindow Window

// Check evaluates the window for a given time.
func (c TimeWindow) Check(obj Observable, site *Site, t epoch.Time) (Result, error) {
	ctx, err := siteContext(t, site)
	if err != nil {
		return Result{}, err
	}

	return c.CheckCtx(obj, site, t, ctx)
}

// CheckCtx evaluates the window using the Context's instant.
//
// Value is hours from the nearer edge: positive inside the window, negative
// outside, so a scorer can rank "well inside" above "about to close" without a
// second call. A window unbounded on both sides reports zero, since there is no
// edge to measure from. An edge that is a NaN or infinite time, or is too far
// off to give the hours to, is an error wrapping [ErrNonFiniteInterval]: a side
// is left open with the zero Time.
func (c TimeWindow) CheckCtx(_ Observable, _ *Site, _ epoch.Time, ctx *coord.Context) (Result, error) {
	t := ctx.Time()

	for _, edge := range [...]epoch.Time{c.Start, c.End} {
		if edge.IsZero() {
			continue
		}

		if !finite(t.Sub(edge).Hours()) {
			return Result{}, c.edgeErr()
		}
	}

	beforeStart := !c.Start.IsZero() && t.Before(c.Start)
	afterEnd := !c.End.IsZero() && t.After(c.End)

	switch {
	case beforeStart:
		return Result{
			Value:  -c.Start.Sub(t).Hours(),
			Reason: fmt.Sprintf("%.2f h before the window opens", c.Start.Sub(t).Hours()),
		}, nil

	case afterEnd:
		return Result{
			Value:  -t.Sub(c.End).Hours(),
			Reason: fmt.Sprintf("%.2f h after the window closed", t.Sub(c.End).Hours()),
		}, nil
	}

	return Result{Pass: true, Value: hoursToNearerEdge(t, c.Start, c.End)}, nil
}

func (c TimeWindow) setupErr() error {
	for _, edge := range [...]epoch.Time{c.Start, c.End} {
		if !edge.IsZero() && !finiteTime(edge) {
			return c.edgeErr()
		}
	}

	return nil
}

func (c TimeWindow) edgeErr() error {
	return fmt.Errorf("constraint: time window: %w: [%v, %v]", ErrNonFiniteInterval, c.Start, c.End)
}

// hoursToNearerEdge is how much of the window is left on the tighter side.
func hoursToNearerEdge(t, from, to epoch.Time) float64 {
	switch {
	case from.IsZero() && to.IsZero():
		return 0
	case from.IsZero():
		return to.Sub(t).Hours()
	case to.IsZero():
		return t.Sub(from).Hours()
	}

	return math.Min(t.Sub(from).Hours(), to.Sub(t).Hours())
}

// Horizon passes if the target stands above the local terrain at its own
// azimuth.
//
// The constraint [Altitude] cannot express. A single threshold describes a site
// with a clean horizon in every direction, and almost no real site has one: a
// ridge to the east delays every rise, a dome or a building blocks a sector
// outright, and a target at 15 degrees is observable in one azimuth and behind
// rock in another.
//
// The profile comes from the [Site], through [Site.HorizonAt], which is where
// it belongs — a horizon is a property of the place, not of the question being
// asked about it. [WithHorizonProfile] sets one; a site without one answers
// with its scalar [Site.Horizon] at every azimuth, so this constraint is
// meaningful either way and degrades to [Altitude] rather than to nothing.
//
// Where the profile comes from is the caller's problem and there are several
// answers — a surveyed table, a digital elevation model, a fisheye photograph.
// [HorizonProfile] is one function, so any of them fits behind it.
type Horizon struct {
	// Margin is added to the horizon before comparing, for the clearance a
	// caller wants above the ridge line rather than exactly on it. Zero means
	// the ridge itself. NaN or an infinite angle is [ErrInvalidThreshold].
	Margin angle.Angle

	// maxMargin is the most clearance that passes, when hasMax is set.
	maxMargin angle.Angle
	hasMax    bool
}

// HorizonBand returns a [Horizon] that passes a target standing between
// minMargin and maxMargin above the local terrain at its azimuth, both
// included: a Moon just clear of the skyline, wherever the skyline is. Its
// Margin is minMargin, so a [Result]'s Value is the clearance above that, as
// for any Horizon.
//
// A minMargin above maxMargin, or a margin that is not a finite angle, is
// [ErrInvalidHorizonBand]. A search can step over the band, or over a short
// time above it; see [AltitudeBand].
func HorizonBand(minMargin, maxMargin angle.Angle) (Horizon, error) {
	lo, hi := minMargin.Degrees(), maxMargin.Degrees()
	if !finite(lo) || !finite(hi) || lo > hi {
		return Horizon{}, fmt.Errorf("%w: [%v°, %v°]", ErrInvalidHorizonBand, lo, hi)
	}

	return Horizon{Margin: minMargin, maxMargin: maxMargin, hasMax: true}, nil
}

// Check evaluates the terrain horizon for a given target and time.
func (c Horizon) Check(obj Observable, site *Site, t epoch.Time) (Result, error) {
	ctx, err := siteContext(t, site)
	if err != nil {
		return Result{}, err
	}

	return c.CheckCtx(obj, site, t, ctx)
}

// CheckCtx evaluates the terrain horizon using a pre-built coord.Context.
//
// The site is read here rather than captured in the struct, which is why this
// is the one constraint in the file that uses its site parameter: two sites can
// share a constraint set and must not share a horizon.
//
// A profile that returns NaN at the target's azimuth has no horizon there, as a
// survey with a gap in it. The target fails, with Unknown set. An infinite one
// is a direction shut in, or open, at every altitude: the target fails or
// passes with no clearance to give, and Reason says so. A [HorizonBand] fails
// it in the open direction too, where nothing is a bounded way above the
// horizon.
func (c Horizon) CheckCtx(
	obj Observable, site *Site, t epoch.Time, ctx *coord.Context,
) (Result, error) {
	if site == nil {
		return Result{}, ErrNilSite
	}

	if err := c.setupErr(); err != nil {
		return Result{}, err
	}

	aa, err := skyAltAzCtx(obj, t, ctx)
	if err != nil {
		return Result{}, err
	}

	az := aa.Az().Degrees()
	margin := c.Margin.Degrees()
	terrain := site.HorizonAt(aa.Az()).Degrees() + margin

	switch {
	case math.IsNaN(terrain):
		return Result{Unknown: true, Reason: fmt.Sprintf("no horizon is known at azimuth %.1f", az)}, nil
	case math.IsInf(terrain, 1):
		return Result{Reason: fmt.Sprintf("the horizon is blocked at every altitude at azimuth %.1f", az)}, nil
	case math.IsInf(terrain, -1) && c.hasMax:
		return Result{Reason: fmt.Sprintf("nothing bounds the horizon at azimuth %.1f to be close above", az)}, nil
	case math.IsInf(terrain, -1):
		return Result{Pass: true, Reason: fmt.Sprintf("nothing bounds the horizon at azimuth %.1f", az)}, nil
	}

	alt := aa.Alt().Degrees()

	// Clearance rather than altitude, so the value means the same thing in
	// every azimuth — which is the whole reason this is not Altitude.
	val := alt - terrain
	room := c.maxMargin.Degrees() - margin
	cleared := val >= 0
	pass := cleared && (!c.hasMax || val <= room)

	reason := ""

	switch {
	case !cleared:
		reason = fmt.Sprintf("altitude %.2f is %.2f below the horizon at azimuth %.1f",
			alt, -val, az)
	case !pass:
		reason = fmt.Sprintf("altitude %.2f is %.2f above the band over the horizon at azimuth %.1f",
			alt, val-room, az)
	}

	return Result{Pass: pass, Value: val, Reason: reason}, nil
}

func (c Horizon) setupErr() error {
	if !finite(c.Margin.Degrees()) {
		return fmt.Errorf("constraint: horizon: %w: the margin is not a finite angle", ErrInvalidThreshold)
	}

	return nil
}

// TargetIllumination passes while the sunlit fraction of the target's own disk,
// as the site sees it, is inside a range: a Moon close to full, a Venus that
// still shows a crescent. [MoonIllum] is the other question, how bright the
// Moon makes the sky for some other target.
//
// The fraction is k = (1 + cos i)/2 (Meeus, Astronomical Algorithms, 2nd ed.,
// eq. 48.1), with i the angle at the target between the Sun and the observer,
// and the target where the site sees it, light time applied. It is a [Result]'s
// Value, in [0, 1]. For the Moon it differs from [MoonIllumination], which is
// seen from the center of the Earth, by up to 0.009 at the quarters, where the
// site's parallax turns the line of sight by up to a degree.
//
// It is a phase and not a brightness: a Moon in eclipse is still full by it. A
// [Satellite] in Earth's shadow is the one exception, at 0.
//
// A target that reflects no sunlight, the Sun itself or anything fixed among
// the stars, fails with a Value of 0. Build one with [NewTargetIllumination];
// the zero value's range is [0, 0], which nothing but a target in shadow meets.
type TargetIllumination struct {
	provider eph.Provider
	min, max float64
}

// IlluminationOption configures [NewTargetIllumination].
type IlluminationOption func(*TargetIllumination)

// WithIlluminationProvider names the ephemeris the Sun is read from. The
// default, and what nil restores, is [github.com/TuSKan/astrogo/ephemeris.Default].
//
// The target itself is read from its own provider, which for a satellite or a
// small body is the only one that has it, and from this one if it has none.
func WithIlluminationProvider(p eph.Provider) IlluminationOption {
	return func(c *TargetIllumination) { c.provider = p }
}

// NewTargetIllumination returns a [TargetIllumination] that passes while the
// target's illuminated fraction is from least to most, both included. A range
// that is not 0 <= least <= most <= 1 is [ErrInvalidIlluminationRange].
func NewTargetIllumination(least, most float64, opts ...IlluminationOption) (TargetIllumination, error) {
	// A NaN fails every comparison, so it is refused here too.
	if valid := 0 <= least && least <= most && most <= 1; !valid {
		return TargetIllumination{}, fmt.Errorf("%w: [%v, %v]", ErrInvalidIlluminationRange, least, most)
	}

	c := TargetIllumination{min: least, max: most}
	for _, opt := range opts {
		opt(&c)
	}

	return c, nil
}

var _ ConstraintCtx = TargetIllumination{}

// Check evaluates the target's illuminated fraction at a given time.
func (c TargetIllumination) Check(obj Observable, site *Site, t epoch.Time) (Result, error) {
	ctx, err := siteContext(t, site)
	if err != nil {
		return Result{}, err
	}

	return c.CheckCtx(obj, site, t, ctx)
}

// CheckCtx evaluates the target's illuminated fraction using a pre-built
// coord.Context.
func (c TargetIllumination) CheckCtx(obj Observable, _ *Site, _ epoch.Time, ctx *coord.Context) (Result, error) {
	if obj == nil {
		return Result{}, ErrNilTarget
	}

	mb, ok := obj.(MovingBody)
	if !ok || mb.EphID() == eph.Sun {
		return Result{Reason: "target has no reflected phase"}, nil
	}

	frac, err := c.fraction(mb, ctx)
	if err != nil {
		return Result{}, fmt.Errorf("constraint: target illumination: %w", err)
	}

	if err := checkMeasured("target illumination", frac); err != nil {
		return Result{}, err
	}

	switch {
	case frac < c.min:
		return Result{Value: frac, Reason: fmt.Sprintf("illuminated fraction %.3f is below %.3f", frac, c.min)}, nil
	case frac > c.max:
		return Result{Value: frac, Reason: fmt.Sprintf("illuminated fraction %.3f is above %.3f", frac, c.max)}, nil
	}

	return Result{Pass: true, Value: frac}, nil
}

// fraction is the sunlit fraction of mb's disk as ctx's site sees it.
func (c TargetIllumination) fraction(mb MovingBody, ctx *coord.Context) (float64, error) {
	if s, ok := mb.(shadowed); ok {
		dark, err := s.inShadow(ctx)
		if err != nil || dark {
			return 0, err
		}
	}

	ref := c.provider
	if ref == nil {
		ref = eph.Default()
	}

	t := ctx.Time()

	// Never from the target's own provider: a satellite's tracks one body and
	// answers every ID with it.
	sun, err := eph.At(ref, t).Geometric(eph.Sun, eph.Earth)
	if err != nil {
		return 0, fmt.Errorf("sun position: %w", err)
	}

	target, err := seenAt(mb, ref, t, ctx)
	if err != nil {
		return 0, fmt.Errorf("target position: %w", err)
	}

	// The Sun moves some 13 m/s about the barycenter, so where it is now
	// serves for where it was when it lit the target.
	toSun := sun.Pos.Sub(ctx.ObsVec()).Sub(target)
	i := angleBetweenVectors(toSun, target.MulScalar(-1))

	return (1 + math.Cos(i)) / 2, nil
}

// seenAt is the vector from ctx's site to mb with light time applied, in AU.
// ctx is at t. As in observedPlace, a body that is not one of this package's
// own is where its GeocentricVec puts it. One of them without a provider is
// read from fallback.
func seenAt(mb MovingBody, fallback eph.Provider, t epoch.Time, ctx *coord.Context) (vector.Vec3, error) {
	if !seenFromTheSite(mb) {
		vec, err := mb.GeocentricVec(t)
		if err != nil {
			return vector.Vec3{}, fmt.Errorf("geocentric vector: %w", err)
		}

		return vec.Sub(ctx.ObsVec()), nil
	}

	p := mb.Provider()
	if p == nil {
		p = fallback
	}

	st, err := eph.At(p, t).Astrometric(mb.EphID(), eph.Site(ctx))
	if err != nil {
		return vector.Vec3{}, fmt.Errorf("astrometric state: %w", err)
	}

	return st.Pos, nil
}
