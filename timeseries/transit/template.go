// Package transit measures individual transit midpoints on barycentric
// photometry using a fixed, exposure-averaged circular transit model.
package transit

import (
	"fmt"
	"math"

	"github.com/TuSKan/astrogo/unit"
)

// Geometry specifies a non-grazing circular transit and quadratic limb darkening.
// Radii and the projected impact parameter are in stellar radii.
type Geometry struct {
	Period                                           unit.Duration
	RadiusRatio, ScaledSemimajorAxis, Impact, U1, U2 float64
}

// Template is immutable and can be used concurrently. A zero Template is invalid.
type Template struct {
	period, outer, inner, step float64
	value, area                []float64
}

func finite(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }

// NewTemplate builds an integral of the instantaneous normalized transit shape.
// It supports positive, radially non-increasing quadratic surface brightness.
func NewTemplate(g Geometry) (*Template, error) {
	p, k, a, b := g.Period.Seconds(), g.RadiusRatio, g.ScaledSemimajorAxis, g.Impact
	if !finite(p) || !finite(k) || !finite(a) || !finite(b) || !finite(g.U1) || !finite(g.U2) ||
		p <= 0 || k <= 0 || k >= 1 || b < 0 || b >= 1-k || a <= 1+k || g.U1 < 0 || g.U1+2*g.U2 < 0 || g.U1+g.U2 > 1 {
		return nil, fmt.Errorf("%w: invalid circular non-grazing transit geometry or limb darkening", ErrInput)
	}

	contact := func(r float64) float64 { return p / (2 * math.Pi) * math.Asin(math.Sqrt((r-b)*(r+b)/((a-b)*(a+b)))) }
	outer, inner := contact(1+k), contact(1-k)

	const intervals = 4096

	step := outer / intervals
	if !finite(outer) || step <= 0 || !(inner > 0 && outer-inner > 4*step) {
		return nil, fmt.Errorf("%w: unresolved transit contacts", ErrInput)
	}

	m := &Template{period: p, outer: outer, inner: inner, step: step, value: make([]float64, intervals+1), area: make([]float64, intervals+1)}
	for i := range intervals {
		phase := 2 * math.Pi * (float64(i) * step / p)
		z := math.Hypot(a*math.Sin(phase), b*math.Cos(phase))
		m.value[i] = blocked(z, g)
	}

	peak := m.value[0]
	if !(peak > 0) || !finite(peak) {
		return nil, fmt.Errorf("%w: unrepresentable transit depth", ErrInput)
	}

	for i := range m.value {
		m.value[i] /= peak
		if i > 0 {
			m.area[i] = m.area[i-1] + step*(m.value[i]+m.value[i-1])/2
		}
	}

	return m, nil
}

// Integrate intensity over full and partial stellar annuli occulted by the planet.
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

	const n = 64

	partial := 0.
	// Composite Simpson integration after the cosine substitution. Both
	// endpoint integrands vanish, including the fully covered inner boundary.
	for j := range n - 1 {
		i := j + 1
		theta := float64(i) * math.Pi / n
		s, c := math.Sincos(theta)
		r := lo + (hi-lo)*(1-c)/2
		mu := math.Sqrt(max(0., 1-r*r))
		intensity := 1 - g.U1*(1-mu) - g.U2*(1-mu)*(1-mu)
		angle := math.Acos(max(-1., min(1., (r*r+z*z-k*k)/(2*r*z))))
		weight := float64(2 + 2*(i%2))
		partial += weight * r * intensity * angle * s
	}

	return full + partial*(hi-lo)*math.Pi/(3*n)
}

// Duration is the interval between first and fourth contact.
func (m *Template) Duration() unit.Duration { return unit.Seconds(2 * m.outer) }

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
