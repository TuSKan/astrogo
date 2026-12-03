package coord

import (
	"fmt"
	"math"

	"github.com/TuSKan/astrogo/constants"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/internal/gofaext"
	"github.com/TuSKan/astrogo/unit"
	"github.com/TuSKan/astrogo/vector"
)

// BarycentricRVCorrection returns the correction to ADD to a measured
// (topocentric) radial velocity of target in order to refer it
// to the solar system barycenter — i.e. it removes the component of the
// observer's own barycentric motion (Earth's orbit plus the site's
// diurnal rotation) along the line of sight to target.
//
// Sign convention, stated explicitly since getting this backwards is
// the single most common defect in any RV-correction implementation:
// this is BarycentricVelocity() dotted with the unit vector FROM the
// observer TO target. If the observer is moving toward target, that dot
// product is positive, the observer's own motion blueshifts the
// measured line (makes RV_measured read too low), and this correction
// brings it back up to the true barycentric value.
//
// # Do not add this to a radial velocity
//
// Use [Context.BarycentricRadialVelocity], which composes the two
// correctly. Adding the correction to a measured radial velocity is first
// order only: redshifts multiply, so the exact form
// carries a third term rvMeasured·corr/c. Dropping it costs 4.66 m/s at
// a target velocity of 46.6 km/s and 30 m/s at 300 — larger, for such a
// target, than every relativistic term listed below put together.
//
// This function remains exported because the raw projection is a real
// quantity with real uses (its annual sinusoid, its diurnal amplitude,
// comparing against another implementation's correction).
//
// This is the projection alone and is deliberately still classical: no
// relativity enters here, and target is the fixed direction it gives, at its
// catalog epoch for a star with kinematics. [Context.ObserverFrameShift]
// carries the observer's own clock, and [Context.BarycentricRadialVelocity]
// composes the two with what the target's motion adds, which is the function
// to reach for unless the raw projection is what is wanted.
func (ctx *Context) BarycentricRVCorrection(target ICRS) unit.Velocity {
	return unit.KmPerSec(ctx.BarycentricVelocity().Dot(target.ToUnitVector()))
}

// lightSpeedKmPerSec is c in the units every radial velocity here is
// expressed in.
var lightSpeedKmPerSec = constants.SI2019.SpeedOfLight.Value / 1000.0

// BarycentricRadialVelocity refers a measured (topocentric) radial
// velocity of target to the solar system barycenter.
//
// # Why this is not rvObserved plus the correction
//
// Because a radial velocity is a redshift, and redshifts compose by
// multiplication rather than addition. Two successive Doppler shifts
// give (1+z) = (1+z₁)(1+z₂), so in velocities:
//
//	rvBarycentric = rvObserved + corr + rvObserved·corr/c
//
// The third term is what adding drops. It is not a refinement: at a
// correction of 30 km/s it reaches 4.66 m/s — the size of the observer's
// three relativistic terms combined — once the target's own velocity passes
// 46.6 km/s, and 30 m/s for a halo star at 300 km/s. For the Sun-like
// targets most catalogs hold it is well under a meter per second, which is
// why it can sit unnoticed.
//
// It sat unnoticed here. [Context.BarycentricRVCorrection]'s own doc
// comment gave the additive form as the way to use it, and the 175-case
// fixture that validated this file then could not see the error, because
// every target in it had no radial velocity at all — the term vanishes
// identically when rvObserved is zero. The check against JPL Horizons now
// composes the shifts at ±300 km/s as well. Astropy documents the same
// three-term formula for the same reason.
//
// # What the correction contains
//
// It is Wright & Eastman's (2014) Eq. 28, the correction their algorithm
// computes to 1 cm/s, with every term the target's data allows:
//
//   - The observer's velocity on the line of sight, as
//     [Context.BarycentricRVCorrection] projects it.
//   - The observer's clock, [Context.ObserverFrameShift].
//   - The Shapiro delay: the Sun's gravity slows the light by an amount that
//     changes as Earth moves around it. Under 4 mm/s for a target more than
//     18° from the Sun, so for anything observed at night, and growing as a
//     target nears the Sun.
//
// A target with kinematics ([NewICRSWithKinematics]) adds what depends on
// where the star is and how it moves:
//
//   - The line of sight is to where the star is now, moved by its proper
//     motion since the catalog epoch, and seen from the observer rather than
//     the barycenter, so its parallax turns it too. The time since the epoch
//     is taken when the light reaches the barycenter, up to 499 s from when
//     it reaches the observer. For Barnard's star with a J2000.0 entry,
//     observed in 2026, the proper motion alone moves the projection by up
//     to 19 m/s.
//   - The radial velocity is referred to the star's direction at its catalog
//     epoch, which is the convention of Wright & Eastman, barycorrpy and
//     TEMPO. Over time, a star's constant space velocity turns toward the
//     line of sight, or away from it. This secular acceleration is taken
//     out, so a star moving uniformly reads constant over decades. It
//     reaches 4.5 m/s per year for Barnard's star.
//   - Their light-travel term, Eq. 18, which comes with the secular
//     acceleration: 4.5 cm/s for Barnard's star over those 27 years, and
//     under half a millimeter per second for τ Ceti over the same span.
//
// The star's distance comes from its parallax. A star with no positive
// parallax has no distance, so its proper motion turns the line of sight
// and nothing else is applied: its secular acceleration and light-travel
// term are left out.
//
// A star's own orbital motion, a planet's reflex or a binary's, cannot be
// corrected for, since it is what a radial velocity measures. It enters
// Wright & Eastman's formula only through terms under 1 cm/s.
func (ctx *Context) BarycentricRadialVelocity(target ICRS, rvObserved unit.Velocity) (unit.Velocity, error) {
	zB, err := ctx.barycentricShift(target)
	if err != nil {
		return 0, err
	}

	// The measured shift and the correction compose, (1+z) = (1+z_meas)(1+z_B),
	// written out so the bracket never cancels against 1.
	observed := rvObserved.KmPerSec()

	return unit.KmPerSec(observed + zB*(lightSpeedKmPerSec+observed)), nil
}

// ObservedRadialVelocity returns the topocentric radial velocity an
// observer at ctx would measure right now for a target whose
// barycentric RV is rvBarycentric — the exact inverse of
// [Context.BarycentricRadialVelocity], and the direction almost every
// real use needs: published catalog RVs (SIMBAD's rvz_radvel, for one)
// are already barycentric, so applying BarycentricRVCorrection to one
// directly double-corrects by up to ~60 km/s peak-to-peak.
//
// With z_B the correction BarycentricRadialVelocity applies, inverting
// (1 + rvBarycentric/c) = (1 + rvObserved/c)(1 + z_B):
//
//	rvObserved = (rvBarycentric - c·z_B) / (1 + z_B)
//
// which is exact rather than a series, so the round trip closes to
// floating-point precision at any radial velocity.
//
// For a target with kinematics, rvBarycentric is referred to the star's
// direction at its catalog epoch, as a catalog's radial velocity is. The
// result therefore includes the secular acceleration since that epoch: the
// change a constant space velocity makes in the radial velocity as the star
// moves across the sky.
func (ctx *Context) ObservedRadialVelocity(target ICRS, rvBarycentric unit.Velocity) (unit.Velocity, error) {
	zB, err := ctx.barycentricShift(target)
	if err != nil {
		return 0, err
	}

	return unit.KmPerSec((rvBarycentric.KmPerSec() - zB*lightSpeedKmPerSec) / (1 + zB)), nil
}

// barycentricShift is z_B, the redshift that refers a measured one to the
// solar system barycenter, (1+z_true) = (1+z_meas)(1+z_B): Wright & Eastman's
// (2014) Eq. 28,
//
//	1+z_B = (1+shift)(1+β⊕·ρ̂)(1+β_s·r̂₀)/(1+β_s·ρ̂) − z_LT − z_SD
//
// with shift the observer's clock, [Context.ObserverFrameShift], β⊕ the
// observer's barycentric velocity and β_s the star's, in units of c.
func (ctx *Context) barycentricShift(target ICRS) (float64, error) {
	shift, err := ctx.ObserverFrameShift()
	if err != nil {
		return 0, err
	}

	rho, q, zLT := ctx.lineOfSight(target)

	beta := vector.V3(ctx.astrom.V[0], ctx.astrom.V[1], ctx.astrom.V[2])
	a := beta.Dot(rho)

	// (1+a)(1+shift)(1+q) − 1 multiplied out: a is ~1e-4 and the others
	// smaller, and the product written as such would cancel against the 1.
	return a + shift + q + a*shift + a*q + shift*q + a*shift*q - zLT - ctx.shapiroShift(rho), nil
}

// lineOfSight returns ρ̂, the unit vector from the observer to where target
// is now, and the two terms of Wright & Eastman's (2014) Eq. 28 that the
// star's own motion contributes: q = (1+β_s·r̂₀)/(1+β_s·ρ̂) − 1, the ratio that
// refers its radial velocity to its catalog direction r̂₀, and z_LT, their
// Eq. 18.
//
// A target without kinematics is a fixed direction: ρ̂ is r̂₀ and both terms
// are zero.
func (ctx *Context) lineOfSight(target ICRS) (rho vector.Vec3, q, zLT float64) {
	r0hat := target.ToUnitVector()
	if !target.hasKinematics {
		return r0hat, 0, 0
	}

	// The proper motion on the east and north unit vectors at r̂₀ (their Eqs.
	// 14 to 17), in radians per Julian year. Written from the right ascension
	// directly, which is ẑ×r̂₀/|ẑ×r̂₀| everywhere that is defined and stays
	// defined at a pole.
	ra, dec := target.ra.Radians(), target.dec.Radians()
	sinRA, cosRA := math.Sincos(ra)
	sinDec, cosDec := math.Sincos(dec)
	east := vector.V3(-sinRA, cosRA, 0)
	north := vector.V3(-sinDec*cosRA, -sinDec*sinRA, cosDec)
	mu := east.MulScalar(target.pmRA.Radians()).Add(north.MulScalar(target.pmDec.Radians()))

	from := target.epoch
	if from.IsZero() {
		from = epoch.J2000()
	}

	now1, now2 := ctx.t.TT().JDParts()
	ep1, ep2 := from.TT().JDParts()

	// The star's motion is propagated in astronomical units and Julian years.
	auMeters := constants.IAU.AstronomicalUnit.Value
	cAUPerYear := constants.SI2019.SpeedOfLight.Value * julianYearSeconds / auMeters
	observer := vector.V3(ctx.astrom.Eb[0], ctx.astrom.Eb[1], ctx.astrom.Eb[2])

	// Years since the epoch, when this light reaches the barycenter: later than
	// it reaches the observer by the observer's offset toward the star, at
	// most 499 s.
	dt := ((now1-ep1)+(now2-ep2))/365.25 + observer.Dot(r0hat)/cAUPerYear

	parallax := target.parallax.Radians()
	if parallax <= 0 {
		if mu.Norm() == 0 {
			return r0hat, 0, 0
		}

		// No distance: the proper motion turns the direction, and the terms
		// that need the star's distance or its velocity cannot be had.
		return r0hat.Add(mu.MulScalar(dt)).Unit(), 0, 0
	}

	// Their Eqs. 12 and 13: the star's space velocity, in AU per Julian year,
	// and where it is now.
	r0 := 1 / parallax
	vr := target.rv.KmPerSec() * 1000 * julianYearSeconds / auMeters
	velocity := mu.MulScalar(r0).Add(r0hat.MulScalar(vr))
	star := r0hat.MulScalar(r0).Add(velocity.MulScalar(dt))

	rho = star.Sub(observer).Unit()

	// β_s·r̂₀ − β_s·ρ̂ as one projection onto r̂₀ − ρ̂, which is small, so the
	// difference is not left to cancel.
	betaS := velocity.MulScalar(1 / cAUPerYear)
	q = betaS.Dot(r0hat.Sub(rho)) / (1 + betaS.Dot(rho))

	zLT = vr * r0 * mu.Dot(mu) * dt / (cAUPerYear * cAUPerYear)

	return rho, q, zLT
}

// shapiroShift is z_SD, the Shapiro delay's redshift: the Sun's gravity
// delays light passing it by −(2GM☉/c³)·ln(1 − r̂☉·ρ̂), r̂☉ the direction from
// the observer to the Sun, and the delay changes as the observer moves.
//
// This is the derivative Wright & Eastman (2014) write as their Eq. 26,
// evaluated with the Sun where it is rather than at the barycenter, as their
// Eq. 27 approximates it.
func (ctx *Context) shapiroShift(rho vector.Vec3) float64 {
	fromSun := vector.V3(ctx.astrom.Eh[0], ctx.astrom.Eh[1], ctx.astrom.Eh[2])

	cosine := fromSun.Dot(rho)
	if 1+cosine == 0 {
		// The line of sight through the Sun's center, where the derivative's
		// numerator vanishes with its denominator.
		return 0
	}

	c := constants.SI2019.SpeedOfLight.Value
	schwarzschild := 2 * constants.Ephemeris.SunGravitationalParameter.Value / (c * c)

	beta := vector.V3(ctx.astrom.V[0], ctx.astrom.V[1], ctx.astrom.V[2])
	across := rho.Sub(fromSun.MulScalar(cosine))

	return -schwarzschild / (ctx.astrom.Em * constants.IAU.AstronomicalUnit.Value) * beta.Dot(across) / (1 + cosine)
}

// HeliocentricRVCorrection is [Context.BarycentricRVCorrection], but
// relative to the Sun's own barycentric motion rather than the solar
// system barycenter itself — the correction to ADD to a measured RV to
// refer it to the Sun's rest frame:
//
//	rvHeliocentric = rvMeasured + corr  // corr, err := ctx.HeliocentricRVCorrection(target)
//
// This calls gofaext.Epv00 fresh on every invocation (not cached on
// Context) — deliberately: Context.SetTime moves a Context to new instants
// without rebuilding it, and a cached heliocentric-velocity field would go
// silently stale across them. Epv00 is microseconds;
// this is not a hot path. Returns ErrSofaEpv00Failed if the underlying
// SOFA computation reports a failure status.
func (ctx *Context) HeliocentricRVCorrection(target ICRS) (unit.Velocity, error) {
	tdb := ctx.t.TDB()
	d1, d2 := tdb.JDParts()

	// Epv00 gives Earth's own heliocentric and barycentric state; the
	// Sun's barycentric velocity follows from
	// Sun_bary = Earth_bary - Earth_helio (both AU/day, ICRS-aligned) —
	// there is no direct "Sun's barycentric velocity" SOFA routine.
	pvh, pvb, status := gofaext.Epv00(d1, d2)
	if status < 0 {
		return 0, fmt.Errorf("%w: status %d", ErrSofaEpv00Failed, status)
	}

	auPerDayToKmPerSec := constants.IAU.AstronomicalUnit.Value / 1000.0 / constants.Derived.JulianDaySeconds.Value

	sunBarycentricVel := vector.V3(
		pvb[1][0]-pvh[1][0],
		pvb[1][1]-pvh[1][1],
		pvb[1][2]-pvh[1][2],
	).MulScalar(auPerDayToKmPerSec)

	heliocentricObserverVel := ctx.BarycentricVelocity().Sub(sunBarycentricVel)

	return unit.KmPerSec(heliocentricObserverVel.Dot(target.ToUnitVector())), nil
}

// TopocentricRadialVelocity returns the radial velocity an observer at ctx
// measures for a body whose geocentric state is posAU and velAUPerDay
// — the line-of-sight component of the body's motion relative to the
// observer, positive when the two are separating.
//
// # Why a solar-system body needs its own function
//
// [Context.BarycentricRVCorrection] and the conversions built on it exist for
// a target whose radial velocity somebody measured and wrote down: a star, a
// galaxy, anything far enough away to be a fixed direction with a catalog
// number beside it. A planet has no such number. Its radial velocity is not a
// property to be looked up but a consequence of where it and the observer are
// now, and it changes by tens of km/s over a night — which is exactly why it
// is worth computing rather than tabulating.
//
// # What is subtracted, and why it is not the barycentric velocity
//
// The state is geocentric, so the velocity to remove is the observer's own
// geocentric velocity: the site turning about Earth's axis. Earth's orbital
// motion is already absent from both sides and must not be subtracted twice.
//
// That diurnal term is omega x r for the observer's geocentric position,
// reaching 0.465 km/s at the equator and falling as the cosine of latitude.
// Small against a planet's tens of km/s, and not against the Moon's, whose
// own geocentric radial velocity stays inside about 0.06 km/s — for the Moon
// the site's rotation is the dominant term, not a correction to it.
//
// The line of sight is topocentric, from the observer rather than from the
// geocenter. For the Moon those differ by up to a degree.
func (ctx *Context) TopocentricRadialVelocity(posAU, velAUPerDay vector.Vec3) unit.Velocity {
	auKM := constants.IAU.AstronomicalUnit.Value / 1000.0
	dayS := constants.Derived.JulianDaySeconds.Value

	// Observer's geocentric position, and the velocity that position has by
	// virtue of Earth turning under it. The rotation axis is the celestial
	// pole; polar motion is tens of milliarcseconds and cannot matter to a
	// half-kilometer-per-second term.
	obsKM := ctx.ObsVec().MulScalar(auKM)
	omega := vector.V3(0, 0, constants.WGS84.AngularVelocity.Value)
	siteVel := omega.Cross(obsKM)

	bodyVel := velAUPerDay.MulScalar(auKM / dayS)

	// Topocentric line of sight, from the observer to the body.
	los := posAU.Sub(ctx.ObsVec())
	if los.Norm() == 0 {
		return 0
	}

	return unit.KmPerSec(bodyVel.Sub(siteVel).Dot(los.Unit()))
}

// ObserverFrameShift returns the fractional frequency shift between the
// observer's own clock and one at rest at the solar system barycenter,
// positive because the observer's clock runs slow.
//
// # The three terms Wright & Eastman name
//
// A radial velocity is read from a spectral line, so anything that changes
// the observer's clock rate changes the answer. Three things do, and the
// classical projection accounts for none of them:
//
//   - Second-order Doppler, v²/2c². The observer is moving at about 29.8 km/s
//     and time dilation slows their clock. Worth 1.48 m/s.
//   - The Sun's gravitational potential at the observer, GM☉/rc². Worth
//     2.96 m/s, and the largest of the three.
//   - Earth's own potential at the observing site, GM⊕/Rc². Worth 0.21 m/s.
//
// Together about 4.65 m/s — which this package measured as its disagreement
// with Astropy's relativistic branch long before implementing them, and
// documented as the price of staying classical. They are checked against the
// same three terms evaluated from JPL Horizons' speed, solar distance and
// geocentric radius in coord/radialvelocity_fixture_test.go.
//
// # Why it matters less than its size suggests
//
// These are very nearly constant. A program measuring how a star's velocity
// *changes* — which is what precision radial velocity is — sees them cancel,
// which is why a classical projection served for so long. They matter for an
// absolute velocity, and for agreeing with anyone else's absolute velocity.
//
// The terms that depend on the target rather than the observer, its proper
// motion and parallax turning the line of sight, its own velocity and the
// Shapiro delay, are [Context.BarycentricRadialVelocity]'s.
func (ctx *Context) ObserverFrameShift() (float64, error) {
	c := constants.SI2019.SpeedOfLight.Value // m/s

	// The observer's barycentric speed, which BarycentricVelocity already
	// holds in km/s from Apco13's own astrometry.
	v := ctx.BarycentricVelocity().Norm() * 1000.0

	tdb := ctx.t.TDB()
	d1, d2 := tdb.JDParts()

	pvh, _, status := gofaext.Epv00(d1, d2)
	if status < 0 {
		return 0, fmt.Errorf("%w: status %d", ErrSofaEpv00Failed, status)
	}

	auMeters := constants.IAU.AstronomicalUnit.Value

	// Heliocentric distance of the observer: Earth's, plus the observer's own
	// offset from the geocenter. The offset is four parts in 100,000 of the
	// distance and changes the solar term by a tenth of a millimeter per
	// second, but it costs one addition.
	helio := vector.V3(pvh[0][0], pvh[0][1], pvh[0][2]).Add(ctx.ObsVec()).Norm() * auMeters

	geo := ctx.ObsVec().Norm() * auMeters
	if geo == 0 || helio == 0 {
		return 0, nil
	}

	secondOrderDoppler := v * v / (2 * c * c)
	solarPotential := constants.Ephemeris.SunGravitationalParameter.Value / (helio * c * c)
	earthPotential := constants.Ephemeris.EarthGravitationalParameter.Value / (geo * c * c)

	return secondOrderDoppler + solarPotential + earthPotential, nil
}
