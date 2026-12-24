package plan

import (
	"fmt"
	"math"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/coord"
	eph "github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/epoch"
	mag "github.com/TuSKan/astrogo/magnitude"
	"github.com/TuSKan/astrogo/unit"
	"github.com/TuSKan/astrogo/vector"
)

// spinAxis is the pole of an asteroid's spin axis, J2000.
type spinAxis struct {
	ra, dec angle.Angle
}

// Asteroid represents a minor planet with phase-curve photometry parameters.
type Asteroid struct {
	provider eph.Provider
	spin     *spinAxis
	name     string
	// H is the absolute magnitude [WithHG] or [WithHG1G2] gave. An asteroid
	// built with neither has none, whatever is in this field: its magnitude is
	// [ErrNoMagnitude], and its size is not estimated.
	H           float64
	G           float64
	G1          float64
	G2          float64
	oblat       float64
	diameter    unit.Length
	albedo      float64
	id          eph.ID
	hasH        bool
	hasG1G2     bool
	hasDiameter bool
	hasAlbedo   bool
}

// AsteroidOption configures optional Asteroid fields.
type AsteroidOption func(*Asteroid)

// WithHG sets the classic H,G parameters.
func WithHG(absH, slopeG float64) AsteroidOption {
	return func(a *Asteroid) { a.H = absH; a.G = slopeG; a.hasH = true }
}

// WithDiameter sets a measured physical diameter (e.g. SBDB's "diameter"
// phys_par entry — a real occultation/thermal/radar measurement).
// PhysicalRadius prefers this over the H+albedo estimate WithAlbedo
// enables, when both are set.
//
// SBDB publishes it in kilometers, so a value taken from there is
// [unit.Km](d).
func WithDiameter(d unit.Length) AsteroidOption {
	return func(a *Asteroid) { a.diameter = d; a.hasDiameter = true }
}

// WithAlbedo sets the geometric albedo (SBDB's "albedo" phys_par entry),
// enabling PhysicalRadius to estimate a diameter from H via
// D = 1329/√p_V · 10^(-0.2H) km when no measured WithDiameter is set. It
// needs the H of WithHG or WithHG1G2, and without one estimates nothing.
func WithAlbedo(pV float64) AsteroidOption {
	return func(a *Asteroid) { a.albedo = pV; a.hasAlbedo = true }
}

// WithHG1G2 sets the three-parameter HG1G2 phase curve.
func WithHG1G2(absH, g1, g2 float64) AsteroidOption {
	return func(a *Asteroid) {
		a.H = absH
		a.G1 = g1
		a.G2 = g2
		a.hasH = true
		a.hasG1G2 = true
	}
}

// WithSpin sets the spin-axis pole, its J2000 right ascension and
// declination, and the oblateness for sHG1G2.
func WithSpin(ra, dec angle.Angle, oblateness float64) AsteroidOption {
	return func(a *Asteroid) {
		a.spin = &spinAxis{ra: ra, dec: dec}
		a.oblat = oblateness
	}
}

// NewAsteroid creates an asteroid target.
func NewAsteroid(name string, id eph.ID, provider eph.Provider, opts ...AsteroidOption) *Asteroid {
	a := &Asteroid{
		name:     name,
		id:       id,
		provider: provider,
		G:        0.15, // IAU default
	}
	for _, opt := range opts {
		opt(a)
	}

	return a
}

// keplerSyntheticID is the eph.ID FromCatalog falls back to when building
// a Kepler-propagated Observable (see fromElements) for a target whose
// real SPK/NAIF ID can't be parsed. There is no real NAIF ID for an
// arbitrary elements-only body in that case, and none is needed: the
// provider FromCatalog builds is dedicated to that one Observable and
// only ever compares this ID against itself, so a fixed sentinel —
// chosen above every planet and planetary satellite NAIF numbers (≤ 999)
// and below the first comet SPK-ID Horizons issues (1000001), so it can
// never be mistaken for a real body — is safe regardless of how many
// such bodies exist side by side.
const keplerSyntheticID eph.ID = 1_000_000

// Name returns the asteroid's display name.
func (a *Asteroid) Name() string { return a.name }

// Provider returns the ephemeris provider for this asteroid.
func (a *Asteroid) Provider() eph.Provider { return a.provider }

// EphID returns the NAIF ID for ephemeris lookups.
func (a *Asteroid) EphID() eph.ID { return a.id }

// PhysicalRadius implements the PhysicalRadius optional capability (see
// plan/observable.go): a measured WithDiameter always wins over the
// WithAlbedo-enabled H+albedo estimate when both are set, since a real
// occultation/thermal/radar measurement is strictly better than a
// magnitude-derived one. ok is false when neither was ever set, and when
// there is an albedo but no H to go with it.
func (a *Asteroid) PhysicalRadius() (unit.Length, bool) {
	if a.hasDiameter {
		return a.diameter / 2, true
	}

	if a.hasAlbedo && a.hasH {
		// D = 1329/sqrt(p_V) * 10^(-0.2H) km -- the standard absolute-
		// magnitude/albedo diameter relation (Fowler & Chillemi 1992,
		// as adopted by the Minor Planet Center).
		diameterKm := 1329 / math.Sqrt(a.albedo) * math.Pow(10, -0.2*a.H)

		return unit.Km(diameterKm) / 2, true
	}

	return 0, false
}

// Position returns the apparent ICRS sky position at time t — see
// [apparentVec].
func (a *Asteroid) Position(t epoch.Time) (coord.ICRS, error) {
	icrs, err := apparentICRS(a.provider, a.id, t)
	if err != nil {
		return coord.ICRS{}, namedError{fmt.Errorf("asteroid %s: %w", a.name, err), a.name}
	}

	return icrs, nil
}

// GeocentricVec returns the apparent geocentric position vector at time t —
// see [apparentVec].
func (a *Asteroid) GeocentricVec(t epoch.Time) (vector.Vec3, error) {
	v, err := apparentVec(a.provider, a.id, t)
	if err != nil {
		return vector.Vec3{}, namedError{fmt.Errorf("asteroid %s: %w", a.name, err), a.name}
	}

	return v, nil
}

// GetDetails computes observational details using the given coordinate context.
func (a *Asteroid) GetDetails(ctx *coord.Context, over DetailOverrides) (*TargetDetails, error) {
	return computeDetails(a, ctx, over)
}

// ApparentMagnitude computes the apparent magnitude using the best available
// model: sHG1G2 → HG1G2 → HG. It returns [ErrNoMagnitude] for an asteroid
// built with neither [WithHG] nor [WithHG1G2].
func (a *Asteroid) ApparentMagnitude(t epoch.Time) (float64, error) {
	if !a.hasH {
		return 0, fmt.Errorf("asteroid %s: %w: no absolute magnitude H", a.name, ErrNoMagnitude)
	}

	r, delta, alpha, st, err := a.helioGeometry(t)
	if err != nil {
		return 0, err
	}

	switch {
	case a.hasG1G2 && a.spin != nil && a.oblat > 0:
		ra := angle.Rad(math.Atan2(st.Pos.Y, st.Pos.X))
		dec := angle.Rad(math.Asin(st.Pos.Z / delta))
		cosL := mag.CosAspectAngle(ra, dec, a.spin.ra, a.spin.dec)

		return mag.AsteroidSHG1G2(a.H, a.G1, a.G2, r, delta, alpha, a.oblat, cosL), nil
	case a.hasG1G2:
		return mag.AsteroidHG1G2(a.H, a.G1, a.G2, r, delta, alpha), nil
	default:
		return mag.AsteroidHG(a.H, a.G, r, delta, alpha), nil
	}
}

// ApparentMagnitudeCtx computes apparent magnitude (context variant).
func (a *Asteroid) ApparentMagnitudeCtx(t epoch.Time, _ *coord.Context) (float64, error) {
	return a.ApparentMagnitude(t)
}

// helioGeometry computes heliocentric distance r, geocentric distance Δ,
// and phase angle α.
func (a *Asteroid) helioGeometry(t epoch.Time) (r, delta float64, alpha angle.Angle, st eph.State, err error) {
	in := eph.At(a.provider, t)

	st, err = in.Geometric(a.id, eph.Earth)
	if err != nil {
		return r, delta, alpha, st, fmt.Errorf("asteroid: state: %w", err)
	}

	sunSt, err := in.Geometric(eph.Sun, eph.Earth)
	if err != nil {
		return r, delta, alpha, st, fmt.Errorf("asteroid: sun state: %w", err)
	}

	delta = st.Distance()
	hx := st.Pos.X - sunSt.Pos.X
	hy := st.Pos.Y - sunSt.Pos.Y
	hz := st.Pos.Z - sunSt.Pos.Z
	r = math.Sqrt(hx*hx + hy*hy + hz*hz)
	sunDist := sunSt.Distance()

	cosA := (r*r + delta*delta - sunDist*sunDist) / (2 * r * delta)
	cosA = clamp(cosA, -1, 1)
	alpha = angle.Rad(math.Acos(cosA))

	return r, delta, alpha, st, nil
}
