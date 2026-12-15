// Package transit fits an exposure-averaged model of a circular transit to
// barycentric photometry, and measures individual transit midpoints with it.
//
// The model is the flux a planet blocks as it crosses a limb-darkened star,
// the quantity Mandel & Agol (2002, ApJ 580, L171) give in closed form,
// integrated here numerically over the occulted annuli. It is averaged over
// each exposure's integration time, which Kipping (2010, MNRAS 408, 1758)
// shows a transit sampled at long cadence requires. Contact times follow Winn
// (2010, "Transits and Occultations", Eq. 14) for a circular orbit.
//
// [Template.Fit] fits one event at a time, with its own midpoint, depth and
// local linear baseline, so a sequence of fits measures transit-timing
// variations rather than assuming a linear ephemeris. The geometry and limb
// darkening are held fixed, and every error Fit reports is conditional on
// them. [FitGeometry] fits that geometry to every transit of a light curve
// at once, from the period, midpoint and duration a box search finds.
package transit

import (
	"fmt"
	"math"

	"github.com/TuSKan/astrogo/unit"
)

// Geometry is a circular, non-grazing transit with quadratic limb darkening.
// Lengths are in stellar radii.
type Geometry struct {
	// Period is the orbital period, positive.
	Period unit.Duration

	// RadiusRatio is the planet's radius over the star's, in (0, 1).
	RadiusRatio float64

	// ScaledSemimajorAxis is the orbital radius, greater than 1 + RadiusRatio.
	ScaledSemimajorAxis float64

	// Impact is the sky-projected separation of the two centers at
	// conjunction, ScaledSemimajorAxis times the cosine of the inclination,
	// in [0, 1 − RadiusRatio): the planet's disk lies wholly inside the
	// star's at mid-transit.
	Impact float64

	// U1 and U2 are the quadratic limb-darkening coefficients: the surface
	// brightness relative to the disk center is 1 − U1·(1 − μ) − U2·(1 − μ)²,
	// where μ is the cosine of the angle from disk center. They must keep it
	// positive and non-increasing toward the limb, the conditions Kipping
	// (2013, MNRAS 435, 2152) states as U1 ≥ 0, U1 + 2·U2 ≥ 0 and
	// U1 + U2 ≤ 1. Zero for both is a uniform disk.
	U1, U2 float64
}

// Template is a transit shape tabulated from a [Geometry] and normalized to
// one at mid-transit. It is immutable and safe for concurrent use. Only
// [NewTemplate] makes a usable one.
type Template struct {
	period, outer, inner, step, depth float64
	value, area                       []float64
}

func finite(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }

// NewTemplate tabulates g's instantaneous transit shape at 4097 instants from
// mid-transit to fourth contact, with its running integral, from which
// [Template.Fit] averages the shape over any exposure. It returns an error
// wrapping [ErrInvalidInput] for a geometry outside the ranges [Geometry]
// documents, or one whose ingress that table cannot resolve.
func NewTemplate(g Geometry) (*Template, error) {
	p, k, a, b := g.Period.Seconds(), g.RadiusRatio, g.ScaledSemimajorAxis, g.Impact
	if !finite(p) || !finite(k) || !finite(a) || !finite(b) || !finite(g.U1) || !finite(g.U2) ||
		p <= 0 || k <= 0 || k >= 1 || b < 0 || b >= 1-k || a <= 1+k || g.U1 < 0 || g.U1+2*g.U2 < 0 || g.U1+g.U2 > 1 {
		return nil, fmt.Errorf("%w: invalid circular non-grazing transit geometry or limb darkening", ErrInvalidInput)
	}

	// Winn (2010) Eq. 14, halved: the time from conjunction to the contact at
	// which the centers are r apart, with b = a·cos i.
	contact := func(r float64) float64 { return p / (2 * math.Pi) * math.Asin(math.Sqrt((r-b)*(r+b)/((a-b)*(a+b)))) }
	outer, inner := contact(1+k), contact(1-k)

	const intervals = 4096

	step := outer / intervals
	if !(inner > 0 && outer-inner > 4*step) {
		return nil, fmt.Errorf("%w: unresolved transit contacts", ErrInvalidInput)
	}

	m := &Template{period: p, outer: outer, inner: inner, step: step, value: make([]float64, intervals+1), area: make([]float64, intervals+1)}
	for i := range intervals {
		phase := 2 * math.Pi * (float64(i) * step / p)
		z := math.Hypot(a*math.Sin(phase), b*math.Cos(phase))
		m.value[i] = blocked(z, g)
	}

	// Positive: the geometry puts the planet inside the star at conjunction,
	// and the limb-darkening limits keep the brightness positive there. The
	// star's whole flux, in the same units, is π(1 − U1/3 − U2/6).
	peak := m.value[0]
	m.depth = peak / (math.Pi * (1 - g.U1/3 - g.U2/6))

	for i := range m.value {
		m.value[i] /= peak
		if i > 0 {
			m.area[i] = m.area[i-1] + step*(m.value[i]+m.value[i-1])/2
		}
	}

	return m, nil
}

// blocked is the flux the planet blocks with the centers z apart, in units of
// the disk-center brightness times the stellar radius squared: the brightness
// integrated over the stellar annuli the planet covers wholly, in closed form,
// and over those it covers partly, by Simpson's rule.
func blocked(z float64, g Geometry) float64 {
	k := g.RadiusRatio
	if z >= 1+k {
		return 0
	}

	if g.U1 == 0 && g.U2 == 0 {
		if z <= 1-k {
			return math.Pi * k * k
		}

		clip := func(x float64) float64 { return math.Acos(max(-1., min(1., x))) }
		chord := math.Sqrt(max(0., (1+k-z)*(z+k-1)*(z-k+1)*(z+k+1)))

		return k*k*clip((z*z+k*k-1)/(2*z*k)) + clip((z*z+1-k*k)/(2*z)) - .5*chord
	}

	r0 := max(0, k-z)
	mu := math.Sqrt(1 - r0*r0)

	full := math.Pi * ((1-g.U1-g.U2)*r0*r0 + 2*(g.U1+2*g.U2)*(1-mu*mu*mu)/3 - g.U2*(1-mu*mu*mu*mu)/2)
	if z == 0 {
		return full
	}

	lo, hi := math.Abs(z-k), min(1., z+k)

	partial := 0.
	// Composite Simpson integration after the cosine substitution. Both
	// endpoint integrands vanish, including the fully covered inner boundary.
	for j := range simpsonNodes - 1 {
		i := j + 1
		s, c := simpsonSin[i], simpsonCos[i]
		r := lo + (hi-lo)*(1-c)/2
		mu := math.Sqrt(max(0., 1-r*r))
		intensity := 1 - g.U1*(1-mu) - g.U2*(1-mu)*(1-mu)
		angle := math.Acos(max(-1., min(1., (r*r+z*z-k*k)/(2*r*z))))
		weight := float64(2 + 2*(i%2))
		partial += weight * r * intensity * angle * s
	}

	return full + partial*(hi-lo)*math.Pi/(3*simpsonNodes)
}

// simpsonNodes is the number of intervals blocked integrates the partly
// covered annuli over, and simpsonSin and simpsonCos the sine and cosine of
// its nodes' angles, i·π/simpsonNodes, the same at every call.
const simpsonNodes = 64

var simpsonSin, simpsonCos = simpsonTrig()

func simpsonTrig() (sines, cosines [simpsonNodes + 1]float64) {
	for i := range sines {
		sines[i], cosines[i] = math.Sincos(float64(i) * math.Pi / simpsonNodes)
	}

	return sines, cosines
}

// Duration is the time from first to fourth contact.
func (m *Template) Duration() unit.Duration { return unit.Seconds(2 * m.outer) }

// Shape is the fraction of the mid-transit depth that an exposure records
// when it is width long and centered offset from mid-transit: the shape
// averaged over the exposure, the s(t − c) of [Template.Fit]'s model. A zero
// width gives the instantaneous shape, interpolated linearly in the table. A
// negative or non-finite argument returns NaN.
func (m *Template) Shape(offset, width unit.Duration) float64 {
	t, w := offset.Seconds(), width.Seconds()
	if !finite(t) || !finite(w) || w < 0 {
		return math.NaN()
	}

	if w > 0 {
		return m.average(t, w)
	}

	a := math.Abs(t)
	if a >= m.outer {
		return 0
	}

	i := min(int(a/m.step), len(m.value)-2)

	return m.value[i] + (m.value[i+1]-m.value[i])*(a/m.step-float64(i))
}

func (m *Template) primitive(t float64) float64 {
	a := math.Abs(t)
	if a >= m.outer {
		return math.Copysign(m.area[len(m.area)-1], t)
	}

	i := min(int(a/m.step), len(m.value)-2)
	d := a - float64(i)*m.step
	area := m.area[i] + d*(m.value[i]+.5*(m.value[i+1]-m.value[i])*d/m.step)

	return math.Copysign(area, t)
}

func (m *Template) average(t, width float64) float64 {
	if math.Abs(t) >= m.outer+.5*width {
		return 0
	}

	return (m.primitive(t+width/2) - m.primitive(t-width/2)) / width
}
