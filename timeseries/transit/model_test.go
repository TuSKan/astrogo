package transit

import (
	"errors"
	"fmt"
	"math"
	"testing"

	"github.com/TuSKan/astrogo/internal/metrology"
	"github.com/TuSKan/astrogo/unit"
)

// The template integrates the occulted brightness over annuli centered on the
// star. The reference below integrates the same definition another way: along
// chords parallel to the line of centers' normal, where the brightness of a
// quadratic limb-darkening law has a closed-form integral, and across those
// chords by Gauss-Legendre quadrature. The two share no code, so a wrong
// annulus weight, limb-darkening term or interpolation shows as a difference.
// Every number is computed here, so none needs a tool to reproduce.
//
// Outside the repository, the template was also compared with exoplanet-core
// 0.4.0's analytic model (Agol, Luger & Foreman-Mackey 2020, AJ 159, 123) for
// WASP-4 b's geometry: the instantaneous shape agreed to 1.8e-6 of the
// central depth and the 120 s exposure average to 3e-7.

// gaussLegendre returns the n-point Gauss-Legendre nodes and weights on
// [-1, 1], by Newton's method on the Legendre polynomial.
func gaussLegendre(n int) (nodes, weights []float64) {
	nodes, weights = make([]float64, n), make([]float64, n)

	for i := range n {
		x := math.Cos(math.Pi * (float64(i) + .75) / (float64(n) + .5))

		var dp float64

		for range 100 {
			p0, p1 := 1., x
			for j := 2; j <= n; j++ {
				p0, p1 = p1, ((2*float64(j)-1)*x*p1-(float64(j)-1)*p0)/float64(j)
			}

			dp = float64(n) * (x*p1 - p0) / (x*x - 1)

			next := x - p1/dp
			if math.Abs(next-x) < 1e-16 {
				x = next
				break
			}

			x = next
		}

		nodes[i], weights[i] = x, 2/((1-x*x)*dp*dp)
	}

	return nodes, weights
}

var glNodes, glWeights = gaussLegendre(96)

// integrate is ∫f over [a, b] after the substitution x = a + (b−a)(1−cos θ)/2,
// which removes the square-root behavior every integrand here has at both
// ends of each piece.
func integrate(f func(float64) float64, a, b float64) float64 {
	if b <= a {
		return 0
	}

	sum := 0.

	for i, u := range glNodes {
		theta := math.Pi * (u + 1) / 2
		s, c := math.Sincos(theta)
		sum += glWeights[i] * f(a+(b-a)*(1-c)/2) * (b - a) * s / 2
	}

	return sum * math.Pi / 2
}

// chordBlocked is the flux the planet blocks with the centers z apart, in the
// units of [blocked]. With the planet centered at (z, 0), the chord at x runs
// over |y| < Y, the lesser of the planet's and the star's half-chords, and
// the brightness (1−u1−u2) + (u1+2u2)·μ − u2·μ², with μ² = 1 − x² − y²,
// integrates along it in closed form.
func chordBlocked(z, k, u1, u2 float64) float64 {
	chord := func(x float64) float64 {
		a2 := 1 - x*x
		if a2 <= 0 {
			return 0
		}

		y := math.Sqrt(max(0, min(k*k-(x-z)*(x-z), a2)))
		a := math.Sqrt(a2)
		mu := y*math.Sqrt(max(0, a2-y*y)) + a2*math.Asin(min(1, y/a))
		mu2 := 2*a2*y - 2*y*y*y/3

		return (1-u1-u2)*2*y + (u1+2*u2)*mu - u2*mu2
	}

	lo, hi := max(-1, z-k), min(1, z+k)
	if lo >= hi {
		return 0
	}

	// The half-chords cross where the two limbs intersect.
	if z > 0 {
		if cross := (1 + z*z - k*k) / (2 * z); cross > lo && cross < hi {
			return integrate(chord, lo, cross) + integrate(chord, cross, hi)
		}
	}

	return integrate(chord, lo, hi)
}

type modelCase struct {
	name string
	g    Geometry
}

func modelCases() []modelCase {
	return []modelCase{
		// Bouma et al. (2019) Table 1's WASP-4 b, the geometry the example uses.
		{"WASP-4 b", Geometry{Period: unit.Days(1.3382312041933788), RadiusRatio: .15201, ScaledSemimajorAxis: 5.451,
			Impact: 5.451 * math.Cos(89.06*math.Pi/180), U1: .382, U2: .21}},
		{"small planet, high impact", Geometry{Period: unit.Days(12.5), RadiusRatio: .02, ScaledSemimajorAxis: 22, Impact: .7, U1: .45, U2: .2}},
		{"near-grazing", Geometry{Period: unit.Days(3), RadiusRatio: .1, ScaledSemimajorAxis: 8, Impact: .88, U1: .6, U2: .1}},
		{"large planet, central", Geometry{Period: unit.Days(2), RadiusRatio: .3, ScaledSemimajorAxis: 6, Impact: 0, U1: .3, U2: .3}},
		{"uniform disk", Geometry{Period: unit.Days(4), RadiusRatio: .12, ScaledSemimajorAxis: 10, Impact: .4}},
		// Brightness μ², at the corner U1 + 2·U2 = 0, U1 + U2 = 1.
		{"brightness μ squared", Geometry{Period: unit.Days(5), RadiusRatio: .08, ScaledSemimajorAxis: 12, Impact: .3, U1: 2, U2: -1}},
	}
}

// separation is the sky-projected distance of the centers t seconds from
// conjunction, for a circular orbit.
func separation(g Geometry, t float64) float64 {
	phase := 2 * math.Pi * t / g.Period.Seconds()
	return math.Hypot(g.ScaledSemimajorAxis*math.Sin(phase), g.Impact*math.Cos(phase))
}

// referenceAverage averages the chord reference's normalized shape over
// [t − width/2, t + width/2], split at the contacts so each piece is smooth.
func referenceAverage(g Geometry, outer, inner, peak, t, width float64) float64 {
	shape := func(s float64) float64 {
		return chordBlocked(separation(g, s), g.RadiusRatio, g.U1, g.U2) / peak
	}

	edges := []float64{t - width/2}
	for _, c := range []float64{-outer, -inner, inner, outer} {
		if c > edges[len(edges)-1] && c < t+width/2 {
			edges = append(edges, c)
		}
	}

	edges = append(edges, t+width/2)

	sum := 0.
	for i := 1; i < len(edges); i++ {
		sum += integrate(shape, edges[i-1], edges[i])
	}

	return sum / width
}

func TestTemplateAgreesWithChordIntegration(t *testing.T) {
	t.Parallel()

	ref := metrology.Reference{
		Kind: metrology.KindInvariant,
		Name: "the occulted-flux integral, along Cartesian chords",
		Source: "Mandel & Agol (2002), ApJ 580, L171; chord integrals in closed form, " +
			"96-point Gauss-Legendre across chords and in time",
		// Independent: the template integrates over stellar annuli by
		// Simpson's rule and interpolates a table; the reference shares
		// neither.
	}

	suite := metrology.NewSuite("timeseries.transit.model", ref, metrology.MustContract(1e-5, "of the central depth",
		"the template is symmetric about mid-transit by construction, so its error cannot move a fitted "+
			"midpoint; it enters depth and χ² only, where 1e-5 of the depth is a hundredth of the depth's own "+
			"error at a signal-to-noise ratio of 1000",
		"Kipping (2010), MNRAS 408, 1758, for the exposure average"))

	for _, c := range modelCases() {
		m, err := NewTemplate(c.g)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}

		k := c.g.RadiusRatio
		peak := chordBlocked(c.g.Impact, k, c.g.U1, c.g.U2)

		// The annular integral itself, at separations from conjunction to
		// beyond fourth contact.
		for i := range 41 {
			z := c.g.Impact + (1+k+.01-c.g.Impact)*float64(i)/40
			got := blocked(z, c.g) / blocked(c.g.Impact, c.g)
			want := chordBlocked(z, k, c.g.U1, c.g.U2) / peak
			suite.Add(metrology.Sample{Error: got - want, Label: c.name + ", instantaneous",
				Context: fmt.Sprintf("separation %.6f stellar radii", z)})
		}

		// The template as Fit evaluates it, through Shape: tabulated and
		// interpolated at an instant, and averaged over an exposure at every
		// TESS and Kepler cadence.
		for i := range 65 {
			off := (m.outer + 60) * float64(i) / 64
			got := m.Shape(unit.Seconds(off), 0)
			want := chordBlocked(separation(c.g, off), k, c.g.U1, c.g.U2) / peak
			suite.Add(metrology.Sample{Error: got - want, Label: c.name + ", interpolated",
				Context: fmt.Sprintf("%.1f s from mid-transit", off)})
		}

		for _, width := range []float64{20, 120, 600, 1800} {
			for i := range 33 {
				off := (m.outer + width) * float64(i) / 32
				got := m.Shape(unit.Seconds(-off), unit.Seconds(width))
				want := referenceAverage(c.g, m.outer, m.inner, peak, off, width)
				suite.Add(metrology.Sample{Error: got - want, Label: fmt.Sprintf("%s, %g s exposure", c.name, width),
					Context: fmt.Sprintf("%.1f s from mid-transit", off)})
			}
		}
	}

	suite.Report(t)
}

// The uniform disk has Mandel & Agol (2002)'s closed form, Eq. (1), which the
// template uses directly, and the chord reference reaches by quadrature.
func TestUniformDiskOverlap(t *testing.T) {
	t.Parallel()

	g := Geometry{Period: unit.Days(1.34), RadiusRatio: .15, ScaledSemimajorAxis: 5.45}

	m, err := NewTemplate(g)
	if err != nil {
		t.Fatal(err)
	}

	if v := m.Shape(0, unit.Seconds(120)); math.Abs(v-1) > 1e-12 {
		t.Errorf("flat-bottomed central depth %g, want 1", v)
	}

	if v := m.Shape(unit.Seconds(m.outer+61), unit.Seconds(120)); v != 0 {
		t.Errorf("an exposure ending after fourth contact averaged %g, want 0", v)
	}

	if v := m.Shape(unit.Seconds(-m.outer), 0); v != 0 {
		t.Errorf("the instantaneous shape at first contact is %g, want 0", v)
	}

	for _, args := range [][2]unit.Duration{{0, unit.Seconds(-1)}, {unit.Seconds(math.NaN()), 0}, {0, unit.Seconds(math.Inf(1))}} {
		if v := m.Shape(args[0], args[1]); !math.IsNaN(v) {
			t.Errorf("Shape(%v, %v) = %g, want NaN", args[0], args[1], v)
		}
	}

	k := g.RadiusRatio
	for _, z := range []float64{.4, .91, 1, 1.13} {
		if diff := math.Abs(blocked(z, g) - chordBlocked(z, k, 0, 0)); diff > 1e-13 {
			t.Errorf("separation %g: closed form and chord quadrature differ by %g", z, diff)
		}
	}
}

// Winn (2010), Eq. (14): T14 = (P/π)·asin(√((1+k)² − b²)/(a·sin i)) for a
// circular orbit, with b = a·cos i.
func TestDurationIsWinnT14(t *testing.T) {
	t.Parallel()

	for _, c := range modelCases() {
		m, err := NewTemplate(c.g)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}

		a, b, k := c.g.ScaledSemimajorAxis, c.g.Impact, c.g.RadiusRatio
		sinI := math.Sqrt(1 - (b/a)*(b/a))
		want := c.g.Period.Seconds() / math.Pi * math.Asin(math.Sqrt((1+k)*(1+k)-b*b)/(a*sinI))

		if got := m.Duration().Seconds(); math.Abs(got-want) > 1e-9*want {
			t.Errorf("%s: T14 %.9f s, want %.9f s", c.name, got, want)
		}

		// The shape reaches zero at fourth contact.
		if v := blocked(separation(c.g, want/2)*(1+1e-12), c.g); v != 0 {
			t.Errorf("%s: %g blocked at fourth contact", c.name, v)
		}
	}
}

func TestNewTemplateRejectsUnsupportedGeometry(t *testing.T) {
	t.Parallel()

	valid := Geometry{Period: unit.Days(2), RadiusRatio: .1, ScaledSemimajorAxis: 8, Impact: .3, U1: .4, U2: .2}
	if _, err := NewTemplate(valid); err != nil {
		t.Fatalf("valid geometry: %v", err)
	}

	for name, change := range map[string]func(*Geometry){
		"zero":                func(g *Geometry) { *g = Geometry{} },
		"negative period":     func(g *Geometry) { g.Period = unit.Days(-1) },
		"infinite period":     func(g *Geometry) { g.Period = unit.Days(math.Inf(1)) },
		"radius ratio one":    func(g *Geometry) { g.RadiusRatio = 1 },
		"NaN radius ratio":    func(g *Geometry) { g.RadiusRatio = math.NaN() },
		"grazing":             func(g *Geometry) { g.Impact = .9 },
		"negative impact":     func(g *Geometry) { g.Impact = -.1 },
		"orbit inside star":   func(g *Geometry) { g.ScaledSemimajorAxis = 1.05 },
		"negative U1":         func(g *Geometry) { g.U1 = -.01 },
		"limb brightening":    func(g *Geometry) { g.U1, g.U2 = .2, -.11 },
		"negative brightness": func(g *Geometry) { g.U1, g.U2 = .7, .31 },
		"infinite U2":         func(g *Geometry) { g.U2 = math.Inf(1) },
		// An ingress shorter than four table intervals.
		"unresolved ingress": func(g *Geometry) { g.RadiusRatio, g.Impact = 1e-5, 0 },
		// The orbit so wide its contact times vanish.
		"unrepresentable orbit": func(g *Geometry) { g.ScaledSemimajorAxis = 1e300 },
	} {
		g := valid
		change(&g)

		if m, err := NewTemplate(g); !errors.Is(err, ErrInvalidInput) || m != nil {
			t.Errorf("%s: got %v, %v; want ErrInvalidInput", name, m, err)
		}
	}
}
