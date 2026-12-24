package plan

import (
	"errors"
	"fmt"

	"github.com/TuSKan/astrogo/coord"
	eph "github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/epoch"
	mag "github.com/TuSKan/astrogo/magnitude"
	"github.com/TuSKan/astrogo/vector"
)

// Planet represents a solar system body with an ephemeris provider
// (Sun, Moon, Mercury–Pluto).
//
// A planet is its system barycenter, NAIF 1 to 9, for every planet: the one
// point every planetary kernel and [eph.Default] hold. Seen from the Earth it
// is within 0.05″ of the planet's center, and Mercury's and Venus's are their
// centers. A caller who wants a planet's own center, which needs its
// satellite kernel, passes that ID to [NewPlanet].
type Planet struct {
	provider eph.Provider
	name     string
	id       eph.ID
}

// NewPlanet creates a planet target. A nil provider defaults to
// ephemeris.Default() — every named body NewPlanet can represent (Sun,
// Moon, Mercury-Pluto) is one ephemeris.Default() already answers, so
// there's no reason a caller who didn't supply one should end up with a
// *Planet whose Position()/ApparentMagnitude() silently fails at first
// use. Every convenience constructor below (NewSun, NewMoon, NewMercury
// ... NewPluto) delegates through here, so this one guard covers all of
// them, plus every plan/events.go function that builds a Sun/Moon via
// NewSun/NewMoon (SunEvents, MoonEvents, TwilightEvents, NightOf,
// FullMoonOppositions, NextNewMoon, NextFullMoon, ...).
func NewPlanet(name string, id eph.ID, provider eph.Provider) *Planet {
	if provider == nil {
		provider = eph.Default()
	}

	return &Planet{name: name, id: id, provider: provider}
}

// Convenience constructors for the major bodies.

// NewSun creates a Sun target.
func NewSun(provider eph.Provider) *Planet {
	return NewPlanet("Sun", eph.Sun, provider)
}

// NewMoon creates a Moon target.
func NewMoon(provider eph.Provider) *Planet {
	return NewPlanet("Moon", eph.Moon, provider)
}

// NewMercury creates a Mercury target: the Mercury barycenter, NAIF 1, which
// is Mercury.
func NewMercury(provider eph.Provider) *Planet {
	return NewPlanet("Mercury", eph.MercuryBarycenter, provider)
}

// NewVenus creates a Venus target: the Venus barycenter, NAIF 2, which is
// Venus.
func NewVenus(provider eph.Provider) *Planet {
	return NewPlanet("Venus", eph.VenusBarycenter, provider)
}

// NewMars creates a Mars target: the Mars system barycenter, NAIF 4,
// centimeters from the planet, which every planetary kernel holds.
func NewMars(provider eph.Provider) *Planet {
	return NewPlanet("Mars", eph.MarsBarycenter, provider)
}

// NewJupiter creates a Jupiter target: the Jupiter system barycenter, NAIF
// 5, about 0.03″ from the planet's center as seen from Earth. A planetary
// kernel holds the barycenter and not the planet; see [eph.ID].
func NewJupiter(provider eph.Provider) *Planet {
	return NewPlanet("Jupiter", eph.JupiterBarycenter, provider)
}

// NewSaturn creates a Saturn target: the Saturn system barycenter, NAIF 6,
// about 0.03″ from the planet. See [NewJupiter].
func NewSaturn(provider eph.Provider) *Planet {
	return NewPlanet("Saturn", eph.SaturnBarycenter, provider)
}

// NewUranus creates an Uranus target: the Uranus system barycenter, NAIF 7,
// about 0.05″ from the planet. See [NewJupiter].
func NewUranus(provider eph.Provider) *Planet {
	return NewPlanet("Uranus", eph.UranusBarycenter, provider)
}

// NewNeptune creates a Neptune target: the Neptune system barycenter, NAIF
// 8, about 0.01″ from the planet. See [NewJupiter].
func NewNeptune(provider eph.Provider) *Planet {
	return NewPlanet("Neptune", eph.NeptuneBarycenter, provider)
}

// NewPluto creates a Pluto target: the Pluto–Charon barycenter, NAIF 9,
// which a planetary kernel holds and eph.Default propagates from JPL's
// approximate elements. Pluto's own center, 999, needs NAIF's plu kernel.
func NewPluto(provider eph.Provider) *Planet {
	return NewPlanet("Pluto", eph.PlutoBarycenter, provider)
}

// Name returns the planet's name.
func (p *Planet) Name() string {
	return p.name
}

// Provider returns the planet's ephemeris provider.
func (p *Planet) Provider() eph.Provider {
	return p.provider
}

// EphID returns the planet's ephemeris ID.
func (p *Planet) EphID() eph.ID {
	return p.id
}

// Position returns where the planet is seen on the sky at t — the apparent
// place, with light time and aberration in it. See [apparentVec] for how far
// that is from the geometric direction and why it is the one this package
// wants.
func (p *Planet) Position(t epoch.Time) (coord.ICRS, error) {
	icrs, err := apparentICRS(p.provider, p.id, t)
	if err != nil {
		return coord.ICRS{}, namedError{fmt.Errorf("planet %s: %w", p.name, err), p.name}
	}

	return icrs, nil
}

// GeocentricVec returns the planet's apparent geocentric position vector,
// which is what [coord.Context.GeocentricToObserved] expects — see
// [apparentVec].
func (p *Planet) GeocentricVec(t epoch.Time) (vector.Vec3, error) {
	v, err := apparentVec(p.provider, p.id, t)
	if err != nil {
		return vector.Vec3{}, namedError{fmt.Errorf("planet %s: %w", p.name, err), p.name}
	}

	return v, nil
}

// GetDetails returns the target details.
func (p *Planet) GetDetails(ctx *coord.Context, over DetailOverrides) (*TargetDetails, error) {
	return computeDetails(p, ctx, over)
}

// ApparentMagnitude returns the Mallama & Hilton (2018) apparent magnitude. A
// body that model does not cover, such as the Earth, is an error wrapping both
// [ErrNoMagnitude] and [github.com/TuSKan/astrogo/magnitude.ErrUnsupportedBody].
func (p *Planet) ApparentMagnitude(t epoch.Time) (float64, error) {
	m, err := mag.PlanetApparent(p.provider, p.id, t)
	if errors.Is(err, mag.ErrUnsupportedBody) {
		return 0, fmt.Errorf("planet: apparent magnitude: %w: %w", ErrNoMagnitude, err)
	}

	if err != nil {
		return 0, fmt.Errorf("planet: apparent magnitude: %w", err)
	}

	return m, nil
}

// ApparentMagnitudeCtx returns apparent magnitude (planets don't need atmospheric context).
func (p *Planet) ApparentMagnitudeCtx(t epoch.Time, _ *coord.Context) (float64, error) {
	return p.ApparentMagnitude(t)
}

// IsSun returns true if this planet is the Sun.
func (p *Planet) IsSun() bool { return p.id == eph.Sun }

// IsMoon returns true if this planet is the Moon.
func (p *Planet) IsMoon() bool { return p.id == eph.Moon }
