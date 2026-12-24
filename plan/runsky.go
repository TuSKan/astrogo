package plan

import (
	"context"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/coord"
	eph "github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/unit"
)

// runSky is what one scheduling run has worked out about the sky at each
// instant it has asked about, held for the whole run and dropped with it.
//
// # Why a run keeps it
//
// None of it depends on the target, and a run tests target after target
// against the same instants. Greedy tries every candidate block at each step
// of the night, and the swap passes return to every placement on every pass.
// So the Sun and the Moon were computed again for each target, and they were
// most of what a schedule cost: with the Sun and Moon constraints, Epv00 alone
// was 53% of the CPU of twenty targets tested against one night (#913). The
// run knows its own instants, so it keeps them, as #959 already did for the
// score's Moon. A failure is returned and never kept.
//
// # What makes one record right for every target
//
// A run checks its constraints through one Context, the run's, so the place
// the site sees is the same whichever target asks. A scheduling run is also
// one goroutine, and its maps are never shared between goroutines.
//
// [VisibleDuring] is a run whose targets are evaluated on many. It works out
// the instants they all share first, with warm, and then freezes the record:
// from there it is only read, and an instant it does not hold, such as one a
// boundary is refined through, is computed afresh each time.
//
// A nil *runSky keeps nothing, and every method computes its answer afresh.
// That is how a constraint checked outside a run answers.
type runSky struct {
	// moon is the Moon's apparent geocentric vector at each instant the run
	// scored. A greedy run leaves it nil, and its score uses the process-wide
	// cache, since it scores each placement once (#959).
	moon moonPlaces

	sunAlt    map[epoch.Time]angle.Angle
	moonTopo  map[epoch.Time]coord.ICRS
	moonIllum map[epoch.Time]float64

	// frozen says that nothing is added to the last three maps any more, which
	// is what makes a record safe to share between goroutines. The first is a
	// score's, and no record that is shared keeps one.
	frozen bool
}

// newRunSky starts a run's record. With moon, it keeps the score's Moon as
// well as the constraints' sky.
func newRunSky(moon bool) *runSky {
	s := &runSky{
		sunAlt:    map[epoch.Time]angle.Angle{},
		moonTopo:  map[epoch.Time]coord.ICRS{},
		moonIllum: map[epoch.Time]float64{},
	}

	if moon {
		s.moon = moonPlaces{}
	}

	return s
}

// maxWarmInstants bounds what warm keeps, at some tens of megabytes. It is a
// year sampled every ten minutes. A longer search computes the rest as it
// meets it.
const maxWarmInstants = 52_704

// warm works out what cs ask of the sky at the instants a search from start to
// end samples, moving ctxAt's Context through them, and freezes the record.
//
// What fails here is left out, not reported: the target that asks for it then
// gets the error, as it would without a record. ctx ends it early.
func (s *runSky) warm(
	ctx context.Context, start, end epoch.Time, step unit.Duration,
	ctxAt func(epoch.Time) *coord.Context, cs []Constraint,
) {
	defer s.freeze()

	var sun, moonSep, moonIllum bool

	for _, c := range cs {
		switch c := c.(type) {
		case Sun, *Sun:
			sun = true
		case MoonSep, *MoonSep:
			moonSep = true
		case MoonIllum:
			moonIllum = moonIllum || c.Provider == nil
		case *MoonIllum:
			moonIllum = moonIllum || c.Provider == nil
		}
	}

	if !sun && !moonSep && !moonIllum {
		return
	}

	n := 0
	for t, more := start, true; more && n < maxWarmInstants && ctx.Err() == nil; t, more = nextSample(t, end, step) {
		at := ctxAt(t)
		n++

		if sun {
			_, _ = s.sunAltitude(t, at)
		}

		// The Moon is asked for at the Context's own time, which is t in UTC.
		if moonSep {
			_, _ = s.moonTopocentric(at.Time(), at)
		}

		if moonIllum {
			_, _ = s.moonIllumination(at.Time())
		}
	}
}

// freeze stops the record from growing, so that goroutines can share it.
func (s *runSky) freeze() { s.frozen = true }

// skyConstraint is a constraint whose sky term is the same for every target
// at an instant, and so can be answered from a run's record. It is the
// built-in Sun, MoonSep and MoonIllum. Their CheckCtx is checkSky with no
// record.
//
// A caller's type that embeds one of them has checkSky too, promoted, and its
// own Check besides, so having the method does not make a constraint one: see
// checkConstraint.
type skyConstraint interface {
	checkSky(obj Observable, t epoch.Time, ctx *coord.Context, sky *runSky) (Result, error)
}

// checkConstraint evaluates c for obj at t. It takes c's sky term from the
// run's record when c has one, gives c the Context when c takes one, and
// otherwise lets c build what it needs.
func checkConstraint(c Constraint, obj Observable, t epoch.Time, site *Site, ctx *coord.Context, sky *runSky) (Result, error) {
	if own, ok := c.(skyConstraint); ok {
		switch c.(type) {
		case Sun, *Sun, MoonSep, *MoonSep, MoonIllum, *MoonIllum:
			return own.checkSky(obj, t, ctx, sky)
		}
	}

	switch c := c.(type) {
	case ConstraintCtx:
		return c.CheckCtx(obj, site, t, ctx) //nolint:wrapcheck // both callers wrap it, with the instant or as a constraint check
	default:
		return c.Check(obj, site, t) //nolint:wrapcheck // both callers wrap it, with the instant or as a constraint check
	}
}

// sunAltitude is the Sun's observed altitude at t, as ctx places it.
func (s *runSky) sunAltitude(t epoch.Time, ctx *coord.Context) (angle.Angle, error) {
	if s != nil {
		if alt, ok := s.sunAlt[t]; ok {
			return alt, nil
		}
	}

	aa, err := skyAltAzCtx(NewSun(eph.Default()), t, ctx)
	if err != nil {
		return angle.Zero(), err
	}

	alt := aa.Alt()

	if s != nil && !s.frozen {
		s.sunAlt[t] = alt
	}

	return alt, nil
}

// moonTopocentric is the Moon at t as the site ctx describes sees it.
func (s *runSky) moonTopocentric(t epoch.Time, ctx *coord.Context) (coord.ICRS, error) {
	if s != nil {
		if pos, ok := s.moonTopo[t]; ok {
			return pos, nil
		}
	}

	pos, err := topocentricPosition(NewMoon(eph.Default()), t, ctx)
	if err != nil {
		return coord.ICRS{}, err
	}

	if s != nil && !s.frozen {
		s.moonTopo[t] = pos
	}

	return pos, nil
}

// moonIllumination is the Moon's illuminated fraction at t, from the default
// ephemeris.
func (s *runSky) moonIllumination(t epoch.Time) (float64, error) {
	if s != nil {
		if frac, ok := s.moonIllum[t]; ok {
			return frac, nil
		}
	}

	frac, _, err := MoonIllumination(t, eph.Default())
	if err != nil {
		return 0, err
	}

	if s != nil && !s.frozen {
		s.moonIllum[t] = frac
	}

	return frac, nil
}
