package plan

import (
	"fmt"

	"github.com/TuSKan/astrogo/constants"
	"github.com/TuSKan/astrogo/coord"
	eph "github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/unit"
)

// BarycentricDelay returns how much later a wavefront from target reaches the
// solar system barycenter than it reaches an observer at site, at t: the
// observer's barycentric position projected on the direction of target, over
// the speed of light (the Rømer delay). It is positive when the observer is
// on target's side of the barycenter, and never more than about 8.3 minutes.
//
// An arrival the observer times at t reaches the barycenter at t plus the
// delay, both in TDB, which is the BJD_TDB a transit ephemeris states:
// barycentric = t.TDB().Add(delay). [ArrivalAtObserver] is the inverse.
//
// target is the direction of the source at t, proper motion applied by the
// caller. The source is taken to be infinitely far away, and the Shapiro
// delay is left out: each is below a millisecond for any star.
//
// The observer's barycentric position is the Earth's from prov, at t, plus
// the site's geocentric position ([coord.Context.ObsVec]). A nil prov is
// [eph.Default], whose Earth is SOFA's series fitted to JPL's DE405. That
// barycenter lies about 120 km from DE440's and DE441's, the ephemerides a
// current BJD_TDB is computed with, so the delay then differs from theirs by
// up to about 0.4 ms. With a JPL kernel the Earth is the kernel's, and the
// delay agrees with JPL Horizons to within the site's own error, under
// 1.5 µs even with no Earth orientation data loaded.
//
// The errors are [ErrNilSite], what [coord.NewContext] refuses, and prov's
// own, such as an instant its kernel does not cover.
func BarycentricDelay(site *Site, target coord.ICRS, t epoch.Time, prov eph.Provider) (unit.Duration, error) {
	ctx, err := siteContext(t, site)
	if err != nil {
		return 0, err
	}

	return barycentricDelay(ctx, target, defaultProvider(prov))
}

// ArrivalAtObserver returns the instant at which a wavefront from target
// that reaches the solar system barycenter at barycentric arrives at an
// observer at site: the inverse of [BarycentricDelay]. It turns a barycentric
// (BJD_TDB) prediction into the instant to watch for it, which .UTC() renders
// as the site's clock does.
//
// The delay depends on where the Earth is when the light arrives, so the
// instant is found by iteration: each step shrinks the error by the ratio of
// the Earth's speed to light's, about 1e-4, and three take it below a
// nanosecond. target and prov are as BarycentricDelay takes them, and so are
// the errors.
func ArrivalAtObserver(site *Site, target coord.ICRS, barycentric epoch.Time, prov eph.Provider) (epoch.Time, error) {
	ctx, err := siteContext(barycentric, site)
	if err != nil {
		return epoch.Time{}, err
	}

	return arrivalAtObserver(ctx, target, barycentric, defaultProvider(prov))
}

// barycentricDelay is [BarycentricDelay] at ctx's instant, for a caller that
// already holds a Context at the site.
//
// The Earth is evaluated at ctx's instant exactly, and the site's position is
// the one ctx places there; ctx's other state, which serves directions
// between its evaluations, is never read as a position.
func barycentricDelay(ctx *coord.Context, target coord.ICRS, prov eph.Provider) (unit.Duration, error) {
	earth, err := eph.At(prov, ctx.Time()).Geometric(eph.Earth, eph.SolarSystemBarycenter)
	if err != nil {
		return 0, fmt.Errorf("plan: barycentric delay at %v: %w", ctx.Time(), err)
	}

	observer := earth.Pos.Add(ctx.ObsVec())

	return unit.Seconds(observer.Dot(target.ToUnitVector()) * lightSecondsPerAU), nil
}

// arrivalAtObserver is [ArrivalAtObserver] with a Context at the site, which
// it moves to the arrival.
func arrivalAtObserver(ctx *coord.Context, target coord.ICRS, barycentric epoch.Time, prov eph.Provider) (epoch.Time, error) {
	bary := barycentric.TDB()
	t := bary

	for range 3 {
		ctx.SetTime(t)

		delay, err := barycentricDelay(ctx, target, prov)
		if err != nil {
			return epoch.Time{}, err
		}

		t = bary.Add(-delay)
	}

	ctx.SetTime(t)

	return t, nil
}

// defaultProvider is prov, or [eph.Default] when it is nil.
func defaultProvider(prov eph.Provider) eph.Provider {
	if prov == nil {
		return eph.Default()
	}

	return prov
}

// lightSecondsPerAU is how long light takes to cross one astronomical unit,
// about 499.005 seconds.
//
// var, not const: constants.IAU.AstronomicalUnit is a struct.
var lightSecondsPerAU = constants.IAU.AstronomicalUnit.Value / constants.SI2019.SpeedOfLight.Value
