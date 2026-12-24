package plan

import (
	"fmt"

	"github.com/TuSKan/astrogo/constants"
	"github.com/TuSKan/astrogo/coord"
	eph "github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/vector"
)

// apparentVec returns where a solar-system body is *seen* from the geocenter
// at t — the apparent place, with light time and annual aberration both in it.
//
// # Why this exists rather than the geometric state
//
// Every ephemeris-backed target in this package used to answer with the
// geometric vector: where the body is at t, not where it looks to be. Measured
// from Paranal across 2026, sampled every six hours with the target above 10°,
// that is the whole difference between the two through this package's own
// alt/az path:
//
//	body      samples   mean error   max error
//	Moon          632       0.71"       0.77"
//	Sun           637      20.51"      20.83"
//	Venus         605      20.88"      44.75"
//	Mars          617      28.91"      38.70"
//	Jupiter       566      15.85"      29.00"
//	Saturn        633      14.47"      27.20"
//	Neptune       643      13.45"      24.33"
//
// Both halves were missing, which is why it reaches forty arcseconds rather
// than the twenty of aberration alone. [coord.Context.GeocentricToObserved] —
// the consumer at the end of this path — adds diurnal parallax, the rotation
// into the horizon and refraction, and deliberately does not touch aberration,
// because its input is supposed to arrive apparent already. It was arriving
// geometric.
//
// # Why not the other consumer
//
// [coord.Context.ICRSToAltAz] does apply aberration, and it is what a fixed
// target goes through. Feeding an apparent place to that one would double the
// aberration and put a planet at opposition some twenty arcseconds off in the
// other direction. Which routine a target reaches is decided by whether it
// implements [MovingBody] (see observedAltAz), so the two must not be mixed:
// everything in this file is on the MovingBody side.
func apparentVec(p eph.Provider, id eph.ID, t epoch.Time) (vector.Vec3, error) {
	st, err := eph.At(p, t).Apparent(id, eph.Geocenter())
	if err != nil {
		return vector.Vec3{}, fmt.Errorf("plan: apparent state: %w", err)
	}

	return st.Pos, nil
}

// apparentICRS is apparentVec as a direction on the sky, for the Position half
// of the same targets.
//
// Position and GeocentricVec must agree about which place they mean. They feed
// different consumers — separations and details read one, alt/az reads the
// other — and a target whose altitude is apparent while its Moon separation is
// geometric is wrong in a way no single test would catch, because each answer
// is defensible on its own.
func apparentICRS(p eph.Provider, id eph.ID, t epoch.Time) (coord.ICRS, error) {
	vec, err := apparentVec(p, id, t)
	if err != nil {
		return coord.ICRS{}, err
	}

	icrs, err := eph.ToICRS(vec)
	if err != nil {
		return coord.ICRS{}, fmt.Errorf("plan: apparent direction: %w", err)
	}

	return icrs, nil
}

// seenFromTheSite reports whether mb is one of this package's own ephemeris
// targets, *Planet, *Comet, *Asteroid or *GenericBody, whose place is taken
// from the site itself through its Provider and EphID. Any other MovingBody
// is placed through its GeocentricVec: a Satellite, whose geometric place is
// the convention its passes are validated in against Skyfield, and any
// MovingBody a caller writes, whose GeocentricVec is the place it offers.
//
// The choice is by concrete type, not by an interface: a caller's type that
// embeds *Planet to answer GeocentricVec itself would inherit an interface
// method, and have its own place silently replaced by the ephemeris's.
func seenFromTheSite(mb MovingBody) bool {
	switch mb.(type) {
	case *Planet, *Comet, *Asteroid, *GenericBody:
		return true
	}

	return false
}

// observedPlace is a moving body's observed place from ctx's site at t. ctx
// is at t. A place with no finite altitude is an error: see finiteAltAz.
//
// A body seenFromTheSite takes the apparent place from the site itself, in
// SOFA's order (light time to the site, deflection, aberration with the
// Earth's and the site's velocity together), rotated into the horizon and
// refracted. Any other goes through its geocentric vector, parallax and
// diurnal aberration.
//
// # Why not the geocentric place and parallax
//
// The geocentric apparent place carries annual aberration as a displacement
// along the geocentric line of sight, 20.5″ at the Moon's distance. Taking
// the site off it afterward, as [coord.Context.GeocentricToObserved] does,
// leaves that displacement pointing along a line of sight the parallax has
// turned by up to 0.95°: the Moon was misplaced by up to 0.33″ near the
// horizon, against SOFA's Atciq from the site (#840). For a planet the same
// misprojection is under a milliarcsecond.
func observedPlace(mb MovingBody, t epoch.Time, ctx *coord.Context) (coord.AltAz, error) {
	if !seenFromTheSite(mb) {
		vec, err := mb.GeocentricVec(t)
		if err != nil {
			return coord.AltAz{}, fmt.Errorf("plan: geocentric vector: %w", err)
		}

		return finiteAltAz(ctx.GeocentricToObserved(vec))
	}

	st, err := eph.At(mb.Provider(), t).Apparent(mb.EphID(), eph.Site(ctx))
	if err != nil {
		return coord.AltAz{}, namedError{fmt.Errorf("plan: %s: apparent state from the site: %w", mb.Name(), err), mb.Name()}
	}

	return finiteAltAz(ctx.TopocentricToObserved(st.Pos))
}

// geocentric is the geometric position of id about the Earth at t, with no
// light time: where the body is, not where it is seen.
func geocentric(p eph.Provider, id eph.ID, t epoch.Time) (vector.Vec3, error) {
	st, err := eph.At(p, t).Geometric(id, eph.Earth)
	if err != nil {
		return vector.Vec3{}, fmt.Errorf("plan: geocentric state: %w", err)
	}

	return st.Pos, nil
}

// lightAUPerDay is the speed of light in AU per day, the unit of a State's
// velocity.
var lightAUPerDay = constants.SI2019.SpeedOfLight.Value *
	constants.Derived.JulianDaySeconds.Value / constants.IAU.AstronomicalUnit.Value

// firstOrderApparentICRS is apparentICRS from one geometric state, for a
// caller that evaluates many instants: the geocentric position less the
// geocentric velocity times the light time, which is the light time's
// displacement and the annual aberration together, to first order. What it
// leaves out is the body's geocentric acceleration over the light time — for
// the Sun, the Earth's 6 mm/s² over 8.3 minutes, 750 m — and the Sun's
// deflection of the light (TestFirstOrderApparentPlaceAgrees measures both).
//
// It exists for speed. The apparent place locates the target again at each
// pass of the light time, and the Sun and the Earth besides, and for the Sun
// on the analytical ephemeris each is an Epv00, 34 µs: the lunar elongation
// built on it cost 2.8 times the geometric one, and a year of MoonPhases 3.3
// times, which put plan's race-detector run past CI's ten minutes (#430).
func firstOrderApparentICRS(p eph.Provider, id eph.ID, t epoch.Time) (coord.ICRS, error) {
	vec, err := firstOrderApparentVec(p, id, t)
	if err != nil {
		return coord.ICRS{}, err
	}

	icrs, err := eph.ToICRS(vec)
	if err != nil {
		return coord.ICRS{}, fmt.Errorf("plan: apparent direction: %w", err)
	}

	return icrs, nil
}

// firstOrderApparentVec is the retarded geocentric vector
// firstOrderApparentICRS takes the direction of, for a caller that wants the
// vector: apparentVec to the same first order, from one State call.
func firstOrderApparentVec(p eph.Provider, id eph.ID, t epoch.Time) (vector.Vec3, error) {
	st, err := eph.At(p, t).Geometric(id, eph.Earth)
	if err != nil {
		return vector.Vec3{}, fmt.Errorf("plan: state: %w", err)
	}

	return firstOrderPosition(st), nil
}

// firstOrderPosition is firstOrderApparentVec of a geocentric state already
// read: its position less its velocity times the light time.
func firstOrderPosition(st eph.State) vector.Vec3 {
	tau := st.Pos.Norm() / lightAUPerDay

	return st.Pos.Sub(st.Vel.MulScalar(tau))
}
