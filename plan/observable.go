package plan

import (
	"github.com/TuSKan/astrogo/coord"
	eph "github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/unit"
	"github.com/TuSKan/astrogo/vector"
)

// Observable represents anything that can appear on the sky at a given time.
type Observable interface {
	// Name returns the display name.
	Name() string
	// Position returns the ICRS coordinates at the given time.
	Position(t epoch.Time) (coord.ICRS, error)
	// GetDetails retrieves comprehensive properties at the given context. A
	// site with a horizon of its own goes in [DetailOverrides.Site]. A target
	// that cannot be placed in the sky there is an error.
	GetDetails(ctx *coord.Context, over DetailOverrides) (*TargetDetails, error)
}

// MovingBody is implemented by targets with ephemeris providers
// (planets, asteroids, comets, satellites).
type MovingBody interface {
	Observable
	// Provider returns the ephemeris provider.
	Provider() eph.Provider
	// EphID returns the NAIF integer identifier.
	EphID() eph.ID
	// GeocentricVec returns the geocentric position vector (in AU).
	GeocentricVec(t epoch.Time) (vector.Vec3, error)
}

// MagnitudeComputer is optionally implemented by targets with photometry.
//
// Both magnitudes are above the atmosphere, with no extinction. An
// implementation with no photometry for its target returns an error wrapping
// [ErrNoMagnitude], which says that it computes none:
// [LimitingMagnitudeConstraint] then goes by the target's [StaticMagnitude] if
// it has one, and otherwise takes the magnitude as not known. One whose target
// is in Earth's shadow returns an error wrapping [ErrSatelliteEclipsed]. Any
// other error is a magnitude that could not be computed.
type MagnitudeComputer interface {
	// ApparentMagnitude returns the apparent magnitude at t.
	ApparentMagnitude(t epoch.Time) (float64, error)
	// ApparentMagnitudeCtx returns the apparent magnitude at t for the observer
	// ctx describes, on whom a satellite's range and phase depend.
	ApparentMagnitudeCtx(t epoch.Time, ctx *coord.Context) (float64, error)
}

// StaticMagnitude is implemented by targets with a catalog magnitude
// that does not vary with time or observer geometry.
type StaticMagnitude interface {
	StaticMagnitude() (float64, bool)
}

// MeasuredRadialVelocity is implemented by a fixed target carrying a catalog
// (barycentric) radial velocity: *Star via WithRadialVelocity, and
// *DeepSkyObject via WithDSORadialVelocity. ok is false when no RV was ever
// set, distinct from a genuine measured RV of exactly zero.
//
// A solar-system body implements none of this. Its radial velocity is not a
// catalog value but a consequence of the geometry at the moment of asking,
// computed from the ephemeris — see [RadialVelocity].
type MeasuredRadialVelocity interface {
	MeasuredRadialVelocity() (unit.Velocity, bool)
}

// PhysicalRadius is implemented by targets with a known or estimated
// physical radius that isn't one of the fixed Sun/Moon/planets set
// BodyEquatorialRadius covers — currently *Asteroid, via WithDiameter
// (measured) or WithAlbedo (H+albedo estimate). AngularDiameter uses this
// as its fallback when BodyEquatorialRadius has no entry for the target's
// EphID. ok is false when there is neither, or an albedo and no H.
type PhysicalRadius interface {
	PhysicalRadius() (unit.Length, bool)
}

// Compile-time assertions that every concrete target type implements the
// interfaces it's documented (README/CHANGELOG) to implement. Interface
// satisfaction in Go is structural and silent — a method signature drift
// drops a type out of an interface with no compiler error, only a missing
// code path discovered at runtime (this already happened once: MoonSep's
// CheckCtx had the wrong parameter list and silently fell out of
// ConstraintCtx — see the assertions in constraint.go). These turn that
// class of regression into a build failure instead.
var (
	_ Observable = (*Star)(nil)
	_ Observable = (*DeepSkyObject)(nil)
	_ Observable = (*Planet)(nil)
	_ Observable = (*Asteroid)(nil)
	_ Observable = (*Comet)(nil)
	_ Observable = (*Satellite)(nil)
	_ Observable = (*GenericBody)(nil)
	_ Observable = (*PlanetaryMoon)(nil)
	_ Observable = (*Constellation)(nil)

	_ MovingBody = (*Planet)(nil)
	_ MovingBody = (*Asteroid)(nil)
	_ MovingBody = (*Comet)(nil)
	_ MovingBody = (*Satellite)(nil)
	_ MovingBody = (*GenericBody)(nil)
	_ MovingBody = (*PlanetaryMoon)(nil)

	_ MagnitudeComputer = (*Planet)(nil)
	_ MagnitudeComputer = (*Asteroid)(nil)
	_ MagnitudeComputer = (*Comet)(nil)
	_ MagnitudeComputer = (*Satellite)(nil)
	_ MagnitudeComputer = (*PlanetaryMoon)(nil)

	_ StaticMagnitude = (*Star)(nil)
	_ StaticMagnitude = (*DeepSkyObject)(nil)
	_ StaticMagnitude = (*Satellite)(nil)

	_ MeasuredRadialVelocity = (*Star)(nil)
	_ MeasuredRadialVelocity = (*DeepSkyObject)(nil)

	_ PhysicalRadius = (*Asteroid)(nil)
)
