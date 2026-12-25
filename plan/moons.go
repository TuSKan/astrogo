package plan

import (
	"context"
	"fmt"
	"maps"
	"slices"

	eph "github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/internal/parallel"

	"github.com/TuSKan/astrogo/catalog/resolve"
)

// PlanetaryMoon is a natural satellite of a planet other than Earth,
// observed via the same heliocentric H-G reflectance model plan.Asteroid
// already implements — see moonSpecs' doc comment for the per-moon H
// sourcing. It is distinct from Earth's own Moon (see NewMoon, which
// returns a *Planet): Earth's Moon uses a real lunar-phase magnitude model
// instead, completely different physics, so it deliberately keeps its own
// type rather than becoming a PlanetaryMoon.
type PlanetaryMoon struct {
	*Asteroid

	parent eph.ID
}

// NewPlanetaryMoon looks up name (matched against every moonSpecs entry's
// name, case- and space-insensitive) and builds a *PlanetaryMoon using
// provider for its ephemeris, or returns ErrUnknownPlanetaryMoon. The
// table's own H value (and the shared moonDefaultG slope) are used unless
// opts overrides them.
func NewPlanetaryMoon(name string, provider eph.Provider, opts ...AsteroidOption) (*PlanetaryMoon, error) {
	spec, ok := moonSpecs[normalizeSiteName(name)]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownPlanetaryMoon, name)
	}

	base := make([]AsteroidOption, 1, 1+len(opts))
	base[0] = WithHG(spec.h, moonDefaultG)

	return &PlanetaryMoon{
		Asteroid: NewAsteroid(spec.name, eph.ID(spec.naifID), provider, append(base, opts...)...),
		parent:   spec.parent,
	}, nil
}

// Parent returns the NAIF ID of the planet this moon orbits (e.g.
// eph.Jupiter for Io).
func (m *PlanetaryMoon) Parent() eph.ID { return m.parent }

// moonDefaultG is the phase-law slope parameter used for every planetary
// moon below — none of the sources this data was sourced from (Horizons'
// own OBJ_DATA physical-properties text, or Jewitt (2008) for Charon)
// publish a per-moon G, so this falls back to the same IAU default
// plan.NewAsteroid itself uses when a caller doesn't supply one.
const moonDefaultG = 0.15

// moonSpec describes one major, IAU-named natural satellite this library
// can compute apparent magnitude/position for — via the identical
// heliocentric H-G phase-law reflectance model plan.Asteroid already
// implements (a moon's brightness is sunlight reflected off an airless or
// icy body, the same physics, just with H sourced from lunar/planetary
// physical-parameter data instead of an SBDB query — there is no bulk
// "moon browse" API analogous to SBDB's asteroid/comet one).
//
// H is Horizons' own published V(1,0) absolute magnitude
// (https://ssd.jpl.nasa.gov/api/horizons.api, OBJ_DATA=YES against each
// NAIF ID below — confirmed live, not copied from a secondary source),
// with two documented exceptions:
//   - The four Galilean moons (Io/Europa/Ganymede/Callisto): Horizons
//     doesn't publish V(1,0) for these, so H is derived from their
//     well-documented, cross-checked mean opposition apparent magnitudes
//     (5.02/5.29/4.61/5.65 — matching both live Horizons ephemeris
//     photometry and independent secondary references) via
//     H = V_opposition - 5*log10(r*delta) at Jupiter's mean opposition
//     geometry (r=5.2044 AU, delta=r-1 AU), the same relation
//     magnitude.AsteroidHG reduces to at phase angle zero.
//   - Charon: Horizons doesn't publish V(1,0) for the Pluto system either;
//     H=1.0 is Jewitt (2008), "The 1000 km Scale KBOs" — cross-checked by
//     confirming it reproduces Charon's well-known real apparent magnitude
//     (~16.8) at Pluto's mean distance.
type moonSpec struct {
	name string
	// kernel is the SPK file stem under NAIF's
	// generic_kernels/spk/satellites/ directory (no base planetary kernel
	// is needed alongside it — unlike Asteroids/Comets/SmallBody, these
	// kernels already include the Sun, Earth, and the relevant planet
	// barycenter directly relative to the Solar System Barycenter,
	// confirmed against NAIF's own published segment summaries). Several
	// moons below share one kernel (e.g. all eight of Saturn's) —
	// gatherPlanetaryMoons fetches each distinct kernel only once.
	kernel string
	// parent is the NAIF ID of the planet this moon orbits (e.g.
	// eph.Jupiter for Io) — carried through to the constructed
	// *PlanetaryMoon's Parent() method.
	parent eph.ID
	naifID int32
	h      float64
}

// moonSpecs is the fixed table of natural satellites VisibleTonight
// evaluates, keyed by lowercase name, one real per-planet SPK kernel per
// group. Kernel sizes vary enormously — from ~64 MB (Mars, mar099s.bsp's
// 1995-2050 short span) to ~1.1 GB (Jupiter, jup365.bsp) — since NAIF's
// smaller per-planet kernels only cover obscure irregular moonlets, not
// these bright, named ones. Each download asks the same download policy,
// set with remote.SetPolicy, as every other kernel in this library, and is
// logged. See NewPlanetaryMoon for name-based lookup.
var moonSpecs = map[string]moonSpec{
	"phobos": {name: "Phobos", kernel: "mar099s", parent: eph.Mars, naifID: 401, h: 11.8},
	"deimos": {name: "Deimos", kernel: "mar099s", parent: eph.Mars, naifID: 402, h: 12.89},

	"io":       {name: "Io", kernel: "jup365", parent: eph.Jupiter, naifID: 501, h: -1.68},
	"europa":   {name: "Europa", kernel: "jup365", parent: eph.Jupiter, naifID: 502, h: -1.41},
	"ganymede": {name: "Ganymede", kernel: "jup365", parent: eph.Jupiter, naifID: 503, h: -2.09},
	"callisto": {name: "Callisto", kernel: "jup365", parent: eph.Jupiter, naifID: 504, h: -1.05},

	"mimas":     {name: "Mimas", kernel: "sat441", parent: eph.Saturn, naifID: 601, h: 3.3},
	"enceladus": {name: "Enceladus", kernel: "sat441", parent: eph.Saturn, naifID: 602, h: 2.1},
	"tethys":    {name: "Tethys", kernel: "sat441", parent: eph.Saturn, naifID: 603, h: 0.6},
	"dione":     {name: "Dione", kernel: "sat441", parent: eph.Saturn, naifID: 604, h: 0.8},
	"rhea":      {name: "Rhea", kernel: "sat441", parent: eph.Saturn, naifID: 605, h: 0.1},
	"titan":     {name: "Titan", kernel: "sat441", parent: eph.Saturn, naifID: 606, h: -1.28},
	"hyperion":  {name: "Hyperion", kernel: "sat441", parent: eph.Saturn, naifID: 607, h: 4.63},
	"iapetus":   {name: "Iapetus", kernel: "sat441", parent: eph.Saturn, naifID: 608, h: 1.5},

	"ariel":   {name: "Ariel", kernel: "ura184_part-3", parent: eph.Uranus, naifID: 701, h: 1.45},
	"umbriel": {name: "Umbriel", kernel: "ura184_part-3", parent: eph.Uranus, naifID: 702, h: 2.10},
	"titania": {name: "Titania", kernel: "ura184_part-3", parent: eph.Uranus, naifID: 703, h: 1.02},
	"oberon":  {name: "Oberon", kernel: "ura184_part-3", parent: eph.Uranus, naifID: 704, h: 1.23},
	"miranda": {name: "Miranda", kernel: "ura184_part-3", parent: eph.Uranus, naifID: 705, h: 3.6},

	"triton": {name: "Triton", kernel: "nep097", parent: eph.Neptune, naifID: 801, h: -1.24},

	"charon": {name: "Charon", kernel: "plu060", parent: eph.Pluto, naifID: 901, h: 1.0},
}

// moonCandidate names a planetary moon worth looking for and the kernel that
// places it. It holds no provider, so it outlives the kernel it was found with.
type moonCandidate struct {
	kernel string
	target resolve.Target
}

// gatherPlanetaryMoons finds every moon in moonSpecs that passes s, like every
// other Solar System candidate (gatherSolarSystemCandidates). Moons sharing one SPK kernel (e.g. Saturn's
// eight) are read from it together, so it is opened once, and each is closed
// again before this returns. Distinct kernels are fetched concurrently.
func gatherPlanetaryMoons(ctx context.Context, s screen, dropped *skips) []moonCandidate {
	byKernel := make(map[string][]moonSpec)

	for _, name := range slices.Sorted(maps.Keys(moonSpecs)) {
		m := moonSpecs[name]
		byKernel[m.kernel] = append(byKernel[m.kernel], m)
	}

	// parallel.Map's own error return is never non-nil here: a failed
	// kernel fetch is a recorded skip rather than a hard error, matching
	// gatherCandidates' own skip-on-fetch-failure convention -- this
	// kernel's moons are simply unavailable, not fatal to the others. The
	// reason goes to the caller's collector, so a night missing all eight
	// Saturnian moons says why. It cannot travel as parallel.Map's error,
	// which is errgroup's -- first one wins, rest canceled -- exactly the
	// wrong shape for a per-item skip.
	found, _ := parallel.Map(slices.Sorted(maps.Keys(byKernel)), 0, func(_ int, kernel string) ([]moonCandidate, error) {
		p, err := eph.NewProvider(ctx, eph.Moons, kernel)
		if err != nil {
			dropped.add("moon kernel", kernel, err)

			return nil, nil
		}

		defer func() { _ = p.Close() }()

		return moonCandidates(p, byKernel[kernel], s, dropped), nil
	})

	return slices.Concat(found...)
}

// openMoons opens the kernels the moons need, each once however many of them
// share it, and returns the moons ready to evaluate.
//
// The opened providers are returned separately rather than through
// visibleCandidate.closer: several candidates can share one of these
// providers, and VisibleDuring's per-candidate evaluation runs
// concurrently, so closing a shared provider the moment just one of its
// moons finishes evaluating would break the others still using it. The
// caller must Close every returned provider once ALL candidates (not just
// these) have finished evaluating.
func openMoons(ctx context.Context, moons []moonCandidate, dropped *skips) ([]visibleCandidate, []eph.Provider) {
	var kernels []string

	for _, m := range moons {
		if !slices.Contains(kernels, m.kernel) {
			kernels = append(kernels, m.kernel)
		}
	}

	providers, _ := parallel.Map(kernels, 0, func(_ int, kernel string) (eph.Provider, error) {
		p, err := eph.NewProvider(ctx, eph.Moons, kernel)
		if err != nil {
			dropped.add("moon kernel", kernel, err)

			return nil, nil //nolint:nilnil // a failed kernel fetch is a recorded skip, as in gatherPlanetaryMoons
		}

		return p, nil
	})

	var candidates []visibleCandidate

	for _, m := range moons {
		p := providers[slices.Index(kernels, m.kernel)]
		if p == nil {
			continue
		}

		moon, err := NewPlanetaryMoon(m.target.Name, p)
		if err != nil {
			dropped.add("planetary moon", m.target.Name, err)

			continue
		}

		candidates = append(candidates, visibleCandidate{obj: moon, target: m.target})
	}

	return candidates, slices.DeleteFunc(providers, func(p eph.Provider) bool { return p == nil })
}

// moonCandidates evaluates the moons one kernel's provider covers: each one
// that passes s is a candidate, and each one whose magnitude cannot be computed
// is recorded in dropped rather than left out as though it were too faint
// (#407).
func moonCandidates(p eph.Provider, specs []moonSpec, s screen, dropped *skips) []moonCandidate {
	var out []moonCandidate

	for _, m := range specs {
		moon, err := NewPlanetaryMoon(m.name, p)
		if err != nil {
			// m.name always resolves against moonSpecs, so this is defense
			// in depth — but a skip all the same, and recorded.
			dropped.add("planetary moon", m.name, err)

			continue
		}

		bright, err := s.passes(moon)
		dropped.add("planetary moon", m.name, err)

		if bright {
			out = append(out, moonCandidate{
				kernel: m.kernel,
				target: resolve.Target{Name: m.name, Kind: resolve.KindPlanetaryMoon, Catalog: "ephemeris"},
			})
		}
	}

	return out
}
