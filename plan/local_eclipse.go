package plan

import (
	"errors"
	"fmt"
	"math"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/atmosphere"
	"github.com/TuSKan/astrogo/coord"
	eph "github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/unit"
	"github.com/TuSKan/astrogo/vector"
)

// LocalSolarEclipse is a solar eclipse as one site sees it.
type LocalSolarEclipse struct {
	// Eclipse is the eclipse as SolarEclipses reports it for the whole Earth.
	Eclipse EclipseEvent

	// Kind is what the site sees: EclipsePartial, EclipseAnnular or
	// EclipseTotal.
	Kind EclipseKind

	// C1 and C4 are the first and last contacts, when the Moon's disc first
	// and last touches the Sun's: the eclipse begins and ends.
	C1, C4 EclipseContact

	// C2 and C3 are the second and third contacts, when totality or
	// annularity begins and ends; nil for a partial eclipse.
	C2, C3 *EclipseContact

	// Maximum is the instant the Moon's center passes closest to the Sun's.
	Maximum EclipseContact

	// Magnitude is the fraction of the Sun's diameter the Moon covers at
	// Maximum: 1 or more at a total eclipse, less at a partial or annular one.
	Magnitude float64

	// Obscuration is the fraction of the Sun's disc the Moon covers at
	// Maximum: 1 at a total eclipse.
	Obscuration float64
}

// EclipseContact is one instant of a solar eclipse at a site, with where the
// Sun stands and where on its limb the Moon is.
type EclipseContact struct {
	Time epoch.Time

	// Altitude and Azimuth are the Sun's: the altitude geometric, without
	// refraction, the altitude sunrise and sunset compare with
	// [Site.SunRiseSetThreshold], and the azimuth from north through east.
	// At a contact the site does not see, the Sun is below that threshold.
	Altitude, Azimuth angle.Angle

	// PositionAngle is the point of the Sun's limb the Moon's limb touches,
	// from the disc's north point, toward Earth's true pole of date, through
	// east, in [0°, 360°): toward the Moon's center at the first and last
	// contacts and at an annular eclipse's second and third, opposite it at a
	// total eclipse's. At Maximum, which is not a contact, it is the
	// direction of the Moon's center from the Sun's: the middle of the part of
	// the limb the Moon covers. VertexAngle is the same point counted from the
	// disc's vertex, the point of its limb nearest the zenith, through east:
	// PositionAngle less the Sun's parallactic angle.
	PositionAngle, VertexAngle angle.Angle
}

// errNoContact is a contact the search could not bracket.
var errNoContact = errors.New("plan: local solar eclipse: contact not bracketed")

const (
	// localEclipseReach is how far, in hours, a site's maximum can fall from
	// greatest eclipse, and its contacts from its maximum. The Moon's penumbra
	// takes at most about six and a half hours to cross the Earth.
	localEclipseReach = 4

	// localEclipseStep is the step, in minutes, of the scan for a site's
	// maximum. The Sun and Moon close at 0.25°–0.75° an hour as a site sees
	// them, so their separation has one minimum in many steps either side.
	localEclipseStep = 10
)

// localEclipseSolver finds contacts and maxima to well under USNO's tenth of
// a second.
var localEclipseSolver = Solver{Tolerance: unit.Seconds(0.001), MaxIter: 100}

// LocalSolarEclipses returns the solar eclipses seen from site in w: each
// whose maximum at the site falls in w, while the Sun is up there at some
// instant between its first and last contacts, up being above
// [Site.SunRiseSetThreshold]. They are in time order. prov supplies the
// positions; nil is [eph.Default]. A nil site is [ErrNilSite].
//
// Every contact is reported as the geometry has it, a contact the site cannot
// see too, because the Sun has not yet risen or has set: its Altitude tells
// which.
//
// The Sun and the Moon are their apparent places seen from the site, and the
// eclipse is the overlap of their discs, sized as [SolarEclipses] sizes the
// shadow after NASA's Five Millennium Canon: the Sun 959.63″ in semi-diameter
// at one astronomical unit, and the Moon 0.2725076 Earth radii in radius for
// the first and last contacts, the magnitude and the obscuration, and
// 0.2722810, its mean radius less the depth of its limb valleys, for
// totality and annularity. The Moon's limb is taken as smooth, which its
// mountains and valleys make real contacts differ from by a second or two.
func LocalSolarEclipses(site *Site, w Window, prov eph.Provider) ([]LocalSolarEclipse, error) {
	if site == nil {
		return nil, ErrNilSite
	}

	if err := checkInterval(w.Start, w.End); err != nil {
		return nil, err
	}

	if prov == nil {
		prov = eph.Default()
	}

	reach := unit.Hours(localEclipseReach)

	global, err := SolarEclipses(Window{Start: w.Start.Add(-reach), End: w.End.Add(reach)}, prov)
	if err != nil {
		return nil, fmt.Errorf("plan: local solar eclipses: %w", err)
	}

	var seen []LocalSolarEclipse

	for _, e := range global {
		local, ok, err := localSolarEclipse(e, site, prov)
		if err != nil {
			return nil, fmt.Errorf("plan: local solar eclipses: the eclipse of %v: %w", e.Time, err)
		}

		if ok && !local.Maximum.Time.Before(w.Start) && !local.Maximum.Time.After(w.End) {
			seen = append(seen, local)
		}
	}

	return seen, nil
}

// localDiscs is the Sun and the Moon as a site sees them at one instant:
// their apparent places from it, in astronomical units, the angle between
// their centers, and their angular radii, the Moon's both ways, all in
// radians.
type localDiscs struct {
	sun, moon                    vector.Vec3
	sep, sunRadius, outer, inner float64
}

// localSky evaluates localDiscs at a site, moving one airless Context from
// instant to instant.
type localSky struct {
	ctx  *coord.Context
	prov eph.Provider
}

func (l localSky) at(t epoch.Time) (localDiscs, error) {
	l.ctx.SetTime(t)

	in := eph.At(l.prov, t)
	obs := eph.Site(l.ctx)

	sun, err := in.Apparent(eph.Sun, obs)
	if err != nil {
		return localDiscs{}, fmt.Errorf("the Sun: %w", err)
	}

	moon, err := in.Apparent(eph.Moon, obs)
	if err != nil {
		return localDiscs{}, fmt.Errorf("the Moon: %w", err)
	}

	moonKm := moon.Pos.Norm() * auKm

	return localDiscs{
		sun:       sun.Pos,
		moon:      moon.Pos,
		sep:       angleBetweenVectors(sun.Pos, moon.Pos),
		sunRadius: math.Asin(math.Sin(sunSemiDiameterAt1AU) / sun.Pos.Norm()),
		outer:     math.Asin(moonRadiusRatio * earthEquatorialRadiusKm / moonKm),
		inner:     math.Asin(moonRadiusRatioUmbral * earthEquatorialRadiusKm / moonKm),
	}, nil
}

// contact is the instant t described as an EclipseContact. opposite puts the
// point on the Sun's limb opposite the Moon's center, where a Moon larger
// than the Sun touches it from inside, at a total eclipse's second and third
// contacts.
func (l localSky) contact(t epoch.Time, opposite bool) (EclipseContact, localDiscs, error) {
	d, err := l.at(t)
	if err != nil {
		return EclipseContact{}, localDiscs{}, err
	}

	sun := l.ctx.TopocentricToObserved(d.sun)

	pa := positionAngleOnSky(d.moon.Unit().Sub(d.sun.Unit()), d.sun, truePole(t))
	if opposite {
		pa = (pa + math.Pi).Wrap360()
	}

	return EclipseContact{
		Time:          t,
		Altitude:      sun.Alt(),
		Azimuth:       sun.Az(),
		PositionAngle: pa,
		VertexAngle:   (pa - l.ctx.ParallacticAngle(sun)).Wrap360(),
	}, d, nil
}

// localSolarEclipse is e as site sees it, and whether the site sees it at all.
func localSolarEclipse(e EclipseEvent, site *Site, prov eph.Provider) (LocalSolarEclipse, bool, error) {
	ctx, err := coord.NewContext(e.Time, site.Location(), atmosphere.Refraction{})
	if err != nil {
		return LocalSolarEclipse{}, false, fmt.Errorf("the site's context: %w", err)
	}

	sky := localSky{ctx: ctx, prov: prov}

	evaluate := func(f func(localDiscs) float64) Evaluator {
		return func(t epoch.Time) (float64, error) {
			d, err := sky.at(t)
			if err != nil {
				return 0, err
			}

			return f(d), nil
		}
	}

	separation := evaluate(func(d localDiscs) float64 { return d.sep })
	outer := evaluate(func(d localDiscs) float64 { return d.sep - d.sunRadius - d.outer })
	inner := evaluate(func(d localDiscs) float64 { return d.sep - math.Abs(d.sunRadius-d.inner) })

	maxTime, err := closestApproach(separation, e.Time)
	if err != nil {
		return LocalSolarEclipse{}, false, err
	}

	maximum, d, err := sky.contact(maxTime, false)
	if err != nil {
		return LocalSolarEclipse{}, false, err
	}

	if d.sep >= d.sunRadius+d.outer {
		return LocalSolarEclipse{}, false, nil
	}

	reach := unit.Hours(localEclipseReach)

	c1, err := contactAt(sky, outer, Window{Start: maxTime.Add(-reach), End: maxTime}, false)
	if err != nil {
		return LocalSolarEclipse{}, false, fmt.Errorf("first contact: %w", err)
	}

	c4, err := contactAt(sky, outer, Window{Start: maxTime, End: maxTime.Add(reach)}, false)
	if err != nil {
		return LocalSolarEclipse{}, false, fmt.Errorf("last contact: %w", err)
	}

	local := LocalSolarEclipse{
		Eclipse:     e,
		Kind:        EclipsePartial,
		C1:          c1,
		C4:          c4,
		Maximum:     maximum,
		Magnitude:   (d.sunRadius + d.outer - d.sep) / (2 * d.sunRadius),
		Obscuration: obscuration(d.sunRadius, d.outer, d.sep),
	}

	if d.sep < math.Abs(d.sunRadius-d.inner) {
		total := d.inner > d.sunRadius

		local.Kind = EclipseAnnular
		if total {
			local.Kind = EclipseTotal
			local.Obscuration = 1
		}

		c2, err := contactAt(sky, inner, Window{Start: c1.Time, End: maxTime}, total)
		if err != nil {
			return LocalSolarEclipse{}, false, fmt.Errorf("second contact: %w", err)
		}

		c3, err := contactAt(sky, inner, Window{Start: maxTime, End: c4.Time}, total)
		if err != nil {
			return LocalSolarEclipse{}, false, fmt.Errorf("third contact: %w", err)
		}

		local.C2, local.C3 = &c2, &c3
	}

	up, err := sunUpDuring(sky, local, site.SunRiseSetThreshold())
	if err != nil {
		return LocalSolarEclipse{}, false, err
	}

	return local, up, nil
}

// closestApproach is the instant the Sun's and Moon's centers pass closest
// as the site sees them, within localEclipseReach of greatest eclipse: the
// smallest separation on a scan, refined between its neighbors.
//
// The scan's instants lie on a fixed grid, not at offsets from greatest,
// whose last digits differ with the window SolarEclipses searched: from the
// same scan the refinement starts the same, and an eclipse's circumstances do
// not depend on the window they were asked for in.
func closestApproach(separation Evaluator, greatest epoch.Time) (epoch.Time, error) {
	step := unit.Minutes(localEclipseStep)
	reach := unit.Hours(localEclipseReach)
	start := onGrid(greatest.Add(-reach), step)

	best, bestSep := start, math.Inf(1)

	for i := range 2*localEclipseReach*60/localEclipseStep + 1 {
		t := start.Add(unit.Minutes(float64(i * localEclipseStep)))

		sep, err := separation(t)
		if err != nil {
			return epoch.Time{}, err
		}

		if sep < bestSep {
			best, bestSep = t, sep
		}
	}

	t, _, err := localEclipseSolver.FindExtremum(separation, Window{Start: best.Add(-step), End: best.Add(step)}, false)
	if err != nil {
		return epoch.Time{}, fmt.Errorf("maximum: %w", err)
	}

	return t, nil
}

// onGrid is t moved back to a whole number of steps from J2000, counted in
// t's own scale, keeping its display location.
func onGrid(t epoch.Time, step unit.Duration) epoch.Time {
	const j2000 = 2451545.0

	jd1, jd2 := t.JDParts()
	days := (jd1 - j2000) + jd2

	return epoch.FromJDParts(j2000, math.Floor(days/step.Days())*step.Days(), t.Scale()).In(t.Location())
}

// contactAt finds the contact where f crosses zero in bracket, which must
// hold one crossing, and describes it.
func contactAt(sky localSky, f Evaluator, bracket Window, opposite bool) (EclipseContact, error) {
	a, err := f(bracket.Start)
	if err != nil {
		return EclipseContact{}, err
	}

	b, err := f(bracket.End)
	if err != nil {
		return EclipseContact{}, err
	}

	if sameSign(a, b) {
		return EclipseContact{}, fmt.Errorf("%w in [%v, %v]", errNoContact, bracket.Start, bracket.End)
	}

	t, _, err := localEclipseSolver.FindRoot(f, bracket)
	if err != nil {
		return EclipseContact{}, err
	}

	c, _, err := sky.contact(t, opposite)

	return c, err
}

// sunUpDuring reports whether the Sun stands above threshold at some instant
// between the eclipse's first and last contacts. Those are at most hours
// apart, and the Sun's altitude has at most one extremum in that time, so its
// highest is at a contact or at the maximum Brent's method finds between
// them.
func sunUpDuring(sky localSky, e LocalSolarEclipse, threshold angle.Angle) (bool, error) {
	if e.C1.Altitude > threshold || e.C4.Altitude > threshold || e.Maximum.Altitude > threshold {
		return true, nil
	}

	_, alt, err := localEclipseSolver.FindExtremum(func(t epoch.Time) (float64, error) {
		d, err := sky.at(t)
		if err != nil {
			return 0, err
		}

		return sky.ctx.TopocentricToObserved(d.sun).Alt().Radians(), nil
	}, Window{Start: e.C1.Time, End: e.C4.Time}, true)
	if err != nil {
		return false, fmt.Errorf("the Sun's highest: %w", err)
	}

	return alt > threshold.Radians(), nil
}

// obscuration is the fraction of a disc of radius sun that one of radius moon
// covers, their centers sep apart, all in the same angular units.
func obscuration(sun, moon, sep float64) float64 {
	switch {
	case sep >= sun+moon:
		return 0
	case sep <= moon-sun:
		return 1
	case sep <= sun-moon:
		return moon * moon / (sun * sun)
	}

	// The lens the two discs share: a segment of each.
	clamp := func(x float64) float64 { return math.Max(-1, math.Min(1, x)) }

	a := sun * sun * math.Acos(clamp((sep*sep+sun*sun-moon*moon)/(2*sep*sun)))
	b := moon * moon * math.Acos(clamp((sep*sep+moon*moon-sun*sun)/(2*sep*moon)))
	c := 0.5 * math.Sqrt(math.Max(0, (-sep+sun+moon)*(sep+sun-moon)*(sep-sun+moon)*(sep+sun+moon)))

	return (a + b - c) / (math.Pi * sun * sun)
}
