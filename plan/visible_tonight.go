package plan

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/atmosphere"
	"github.com/TuSKan/astrogo/catalog"
	"github.com/TuSKan/astrogo/catalog/resolve"
	"github.com/TuSKan/astrogo/constellation"
	"github.com/TuSKan/astrogo/coord"
	eph "github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/internal/parallel"
	"github.com/TuSKan/astrogo/logging"
	"github.com/TuSKan/astrogo/unit"
)

// VisibleObject is one object a search found visible, fully described: what it
// is, and each interval it can be seen in.
type VisibleObject struct {
	// Target is the catalog's record of the object (ID, Name, Kind, Catalog,
	// Coord, VMag, H/G/M1/K1 for minor bodies, Aliases, Provenance).
	Target resolve.Target

	// Windows are the intervals the object can be seen in, in time order, each
	// with its own peak, magnitude and rise and set. There is usually one a
	// night, and never none in a result. [VisibleObject.BestWindow] is the one
	// to look in.
	Windows []VisibleWindow

	// Members are the stars this row stands for when it is an observing
	// group: stars closer together than the observer resolves (see
	// WithResolution), which the observer sees as one point of light, alf Cen
	// A and B and their system's record to the naked eye. Each member keeps
	// its own row, brightest first, and Target and Windows are the brightest
	// counted member's, with each window's ApparentMag the group's.
	//
	// Members is nil for an object seen on its own.
	Members []VisibleObject
}

// BestWindow returns the window the object is brightest in, and false for an
// object with none. Of two as bright it is the one the object stands higher
// in, and then the earlier.
func (vo VisibleObject) BestWindow() (VisibleWindow, bool) {
	if len(vo.Windows) == 0 {
		return VisibleWindow{}, false
	}

	return slices.MinFunc(vo.Windows, compareWindows), true
}

// VisibleWindow is one interval an object can be seen in, and what it looks
// like then.
type VisibleWindow struct {
	// Window is the interval, over which every constraint holds wherever the
	// search looked. A break shorter than the step can be missed (see WithStep).
	Window

	// PeakTime is when the object is highest within the window, the best
	// moment of it to look: the top of its path, or an edge of the window for an
	// object still rising or already setting. In a window of several days it is
	// the highest of the tops, and a star's differ by less than an arcsecond from
	// one day to the next, so the day means nothing there. For a star that crosses
	// the meridian inside the window it is TransitTime to about a second. A body
	// whose declination is changing, the Moon above all, is highest some minutes
	// before or after it, and near a pole it can be hours.
	//
	// PeakAltitude and PeakAzimuth are where it is seen then, and Direction is
	// PeakAzimuth as a 16-point compass label such as "SSW" (see
	// coord.CompassDirection).
	PeakTime     epoch.Time
	PeakAltitude angle.Angle
	PeakAzimuth  angle.Angle
	Direction    string

	// ApparentMag is the object's V magnitude at PeakTime, dimmed by the air
	// along the line of sight there (see WithAtmosphere). The physics doesn't
	// care whether the photons came from a star, planet, asteroid, or comet. A
	// peak below 0°, above an elevated site's dipped horizon but not the
	// astronomical one, takes the horizon's airmass, so its extinction there
	// is a lower bound.
	//
	// For an observing group (see VisibleObject.Members) it is the group's
	// combined magnitude, m = -2.5 log10(sum of 10^(-0.4 m_i)), over the
	// members up in this window whose light is not already in another
	// member's: a star system's record holds its components' light, so the two
	// are never added.
	ApparentMag float64

	// Constellation and ConstellationAbbr are the one the object is in at
	// PeakTime.
	Constellation     string
	ConstellationAbbr string

	// RiseTime, TransitTime and SetTime are the events of the pass over the
	// site this window is part of, whether or not they fall inside the window.
	// They are geometric, on a level horizon lowered by [Site.HorizonDip],
	// whatever horizon the site was given and whatever constraints the search
	// had. Each is zero (epoch.Time{}) when that event of the pass is
	// not inside the interval searched: a circumpolar object never sets, and
	// one already up at the start has no rise. An object that crosses the
	// meridian more than once in a pass, as a circumpolar one does, has the
	// crossing nearest PeakTime. One that is under that horizon at PeakTime, as
	// a [WithMinAltitude] below it allows, is in no pass and has none of them.
	RiseTime    epoch.Time
	TransitTime epoch.Time
	SetTime     epoch.Time

	// SkyNote is a Moon-proximity advisory (e.g. "Moon 87% illuminated,
	// 12° away — may be washed out"), empty otherwise.
	//
	// A heuristic on Moon separation and illumination, not a sky-brightness
	// model: it does not know the observer's air, where the Milky Way is, or
	// whether there is a city over the hill. A caller who wants the sky to
	// decide gives the search a [LimitingMagnitudeConstraint].
	SkyNote string

	// Unverified reports that some constraint had no data to decide with
	// somewhere in the window and passed the object anyway, which its
	// [Result] says with Unknown: twilight, for a sky model of the night.
	Unverified bool
}

// compareWindows orders windows best first; see VisibleObject.BestWindow.
func compareWindows(a, b VisibleWindow) int {
	return cmp.Or(
		cmp.Compare(a.ApparentMag, b.ApparentMag),
		cmp.Compare(b.PeakAltitude, a.PeakAltitude),
		compareTimes(a.PeakTime, b.PeakTime),
	)
}

// compareObjects orders objects by their best windows, and then by name.
func compareObjects(a, b VisibleObject) int {
	wa, _ := a.BestWindow()
	wb, _ := b.BestWindow()

	return cmp.Or(compareWindows(wa, wb), cmp.Compare(a.Target.Name, b.Target.Name))
}

type visibleConfig struct {
	air                   *atmosphere.Atmosphere
	candidates            *VisibleCandidates
	constraints           []Constraint
	minAltitude           angle.Angle
	step                  unit.Duration
	resolution            angle.Angle
	includeMoons          bool
	forceSmallBodyKernels bool
}

// newVisibleConfig is the defaults with opts applied. The lowest altitude is
// a level horizon seen from site; a nil site has none.
func newVisibleConfig(site *Site, opts []VisibleOption) visibleConfig {
	cfg := visibleConfig{step: unit.Minutes(10), resolution: eyeResolution}

	if site != nil {
		cfg.minAltitude = angle.Deg(-site.HorizonDip().Degrees())
	}

	for _, opt := range opts {
		opt(&cfg)
	}

	return cfg
}

// searched is every constraint the search holds an object to: the caller's,
// and the lowest altitude unless one of the caller's sets where the horizon is.
//
// The ones that ask nothing of the object come first. A daytime instant is
// then rejected on the Sun, which every object shares, before anyone works out
// where the object is.
func (c visibleConfig) searched() []Constraint {
	shared := make([]Constraint, 0, len(c.constraints)+1)
	own := make([]Constraint, 0, len(c.constraints))
	floor := true

	for _, con := range c.constraints {
		switch con.(type) {
		case Sun, *Sun, MoonIllum, *MoonIllum, TimeWindow, *TimeWindow:
			shared = append(shared, con)

			continue
		case Altitude, *Altitude, Horizon, *Horizon:
			floor = false
		}

		own = append(own, con)
	}

	if floor {
		shared = append(shared, Altitude{Threshold: c.minAltitude})
	}

	return append(shared, own...)
}

// The wavelength VisibleDuring's V magnitudes are dimmed at. The ozone column
// its default air carries is [atmosphere.SubtropicalOzoneDU], shared with
// skybrightness/dataset's default scene so the two cannot drift (#906).
const (
	// vPivotNM is the pivot wavelength of Bessell's V passband, the band
	// catalog V magnitudes are in: 547.77 nm for SVO's Generic/Bessell.V, an
	// energy-counting profile. One wavelength stands in for the band because
	// extinction is close to linear across V; measured against the band
	// average for a flat spectrum, the difference is at most 0.0007 mag per
	// airmass (TestVExtinctionAtThePivotIsTheBandAverage).
	vPivotNM = 547.8
)

// VisibleOption configures [VisibleDuring], [VisibleTonight] and
// [GatherVisibleCandidates].
type VisibleOption func(*visibleConfig)

// VisibleTonightOption is [VisibleOption], under the name it had when
// VisibleTonight was the only search that took one.
type VisibleTonightOption = VisibleOption

// WithMinAltitude overrides the minimum altitude an object must clear to
// count as visible. The altitude is the observed one, refraction
// included, so the default is the visible horizon, minus the site's dip.
// That is the bar VisibilityEvents uses for rise and set, seen from the
// other side: its threshold, site.RiseSetThreshold(), is the same horizon
// on the geometric altitude, 34′ of refraction lower. NaN is
// [ErrInvalidThreshold], and fails the call before any catalog is asked.
//
// Any other value has no effect when [WithConstraints] gives an [Altitude] or a
// [Horizon], which then says where the horizon is.
func WithMinAltitude(alt angle.Angle) VisibleOption {
	return func(c *visibleConfig) { c.minAltitude = alt }
}

// WithConstraints holds every object to cs as well, for as long as a window
// lasts: a [Sun] ceiling for a dark sky, a [HorizonBand] over a surveyed
// skyline, a [LimitingMagnitudeConstraint]. More than one use adds up.
//
// An [Altitude] or a [Horizon] among them replaces the lowest altitude the
// search starts from, the level horizon or [WithMinAltitude]'s. A Horizon is
// the one that holds an object to the skyline the site was given.
//
// Objects are evaluated on several goroutines at once, and share these values:
// a constraint of the caller's own must be safe to check from all of them. One
// that returns an error costs the object it was checking, which is reported as
// skipped. One of this package's that is set up wrong, with a threshold of NaN
// say, fails the call before any catalog is asked.
func WithConstraints(cs ...Constraint) VisibleOption {
	return func(c *visibleConfig) { c.constraints = append(c.constraints, cs...) }
}

// WithCandidates searches among candidates that [GatherVisibleCandidates]
// found earlier, instead of asking the catalogs again.
//
// The search ignores its bright sources. It can have any window inside the one
// the candidates were gathered for, with an hour to spare on either side, and any
// magnitude limit no fainter. Beyond either is [ErrCandidateEnvelope].
//
// So one gathering over the night [NightOf] gives serves [VisibleTonight] for
// that night, whichever instant of it each call is given. The edges found from
// two instants differ, by a fraction of a second.
//
// The candidates carry the choice of [WithPlanetaryMoons] and
// [WithSmallBodyKernels] they were gathered with. Asking for either in a search
// among candidates gathered without it is ErrCandidateEnvelope too. A magnitude
// that changes with the date is the brightest one gathered: see
// [GatherVisibleCandidates].
func WithCandidates(candidates VisibleCandidates) VisibleOption {
	return func(c *visibleConfig) { c.candidates = &candidates }
}

// WithStep overrides how often each object is looked at to find the intervals
// it can be seen in. Default: 10 minutes, and 15 at most. What is shorter than the
// step can fall between two looks and be missed: an interval, or a break in one.
func WithStep(d unit.Duration) VisibleOption {
	return func(c *visibleConfig) { c.step = d }
}

// WithPlanetaryMoons enables the 21 major, IAU-named natural satellites
// (Io, Titan, Triton, ...) as candidates, off by default.
// This is an explicit opt-in, not a size-based default, because the SPK
// kernels these moons need are far larger than everything else
// VisibleDuring downloads — from ~64 MB (Mars) to ~1.1 GB (Jupiter's
// Galilean moons), since NAIF's only kernels covering these bright, named
// moons also carry very long high-precision integration spans; there is no
// smaller official alternative. Each kernel asks the same download policy
// as any other — this option only controls whether the search asks for
// them at all.
func WithPlanetaryMoons() VisibleOption {
	return func(c *visibleConfig) { c.includeMoons = true }
}

// WithAtmosphere names the air every object's light is dimmed
// by before magLimit applies to it: its surface pressure, its ozone column and
// its aerosol. ApparentMag is the catalog V magnitude plus this air's
// [atmosphere.Atmosphere.ExtinctionToward] the object's peak at 547.8 nm, V's
// pivot wavelength: each of the air's terms through its own airmass.
//
// Without it, the search assumes a clean night at the site's height: the
// standard atmosphere's pressure there, 258 DU of ozone, and Paranal's median
// aerosol, [atmosphere.CleanMountainAOD550] under OPAC's continental clean
// type. That is a clear night at a good site, which gives 0.161 mag per
// airmass in V at sea level and 0.131 at Paranal, where Patat et al. (2011)
// measured 0.129 to 0.131. A low or hazy site has more aerosol than that. A
// caller who knows the air should name it, for instance from
// [github.com/TuSKan/astrogo/atmosphere/dataset/cams.AOD550], which reads the
// Copernicus analysis for a site and an hour. A nil air restores the default.
func WithAtmosphere(air *atmosphere.Atmosphere) VisibleOption {
	return func(c *visibleConfig) { c.air = air }
}

// WithSmallBodyKernels forces every asteroid/comet/dwarf-planet/
// interstellar candidate to use a real JPL-Horizons-generated SPK
// kernel, instead of the default: two-body Keplerian propagation
// (ephemeris/kepler) from the candidate's own published elements when
// SBDB provided them (resolve.Target.HasElements).
//
// The default is Kepler because it is free — no network round trip, no
// kernel download, no file handle — and, for a visibility-window search, accurate
// well beyond what that search itself resolves (under a milliarcsecond at
// the elements' own epoch and ~0.58″ at 30 days out, for 433 Eros against
// Horizons). An open orbit — every KindInterstellar
// object, and the near-parabolic comets with e >= 1 — is propagated from
// the perihelion form SBDB publishes beside the semi-major axis, since it
// has no usable semi-major axis. A candidate with no published elements
// still takes the kernel path regardless of this option.
//
// Use this when real, perturbed, kernel-backed positions matter more
// than the network and download cost: astrometry, occultation prediction,
// close-approach work, or any epoch far from the elements' own.
func WithSmallBodyKernels() VisibleOption {
	return func(c *visibleConfig) { c.forceSmallBodyKernels = true }
}

// visibleCandidate pairs a constructed Observable with the resolve.Target
// describing it — Observable alone loses the catalog fields (Coord, VMag,
// H/G/M1/K1, Aliases, Provenance) VisibleObject.Target is supposed to
// carry, so this keeps both wired together through the pipeline instead of
// trying to recover the Target from the Observable afterward.
type visibleCandidate struct {
	obj    Observable
	target resolve.Target
	// closer is non-nil only for asteroid/comet candidates — each owns a
	// real per-body JPL Horizons SPK kernel (opened by candidateFromTarget)
	// that must be released once this candidate has been evaluated, rather
	// than held open (and, on Windows, locked on disk) for the rest of the
	// process's lifetime.
	closer eph.Provider
}

// naked-eye planets, Mercury through Neptune, plus Pluto — Uranus/Neptune/
// Pluto are included on the same footing as everything else (never
// hardcoded out): at typical magLimit values they're excluded by their own
// faintness (~5.7/7.8/~14-16), not by a special case here. (Until #407
// Pluto was excluded by an error instead, at every limit: its magnitude was
// not implemented and the error was dropped.) Pluto's Kind is reported as
// resolve.KindDwarfPlanet, not resolve.KindPlanet — see
// gatherSolarSystemCandidates.
var planetConstructors = []func(eph.Provider) *Planet{
	NewMercury, NewVenus, NewMars, NewJupiter, NewSaturn, NewUranus, NewNeptune, NewPluto,
}

// bodyCandidate names a solar-system body worth looking for. It holds no
// provider: the search that evaluates it brings its own.
type bodyCandidate struct {
	target resolve.Target
	id     eph.ID
}

// VisibleCandidates are the objects a search could find in a window, down to a
// magnitude, before anyone asks where they stand from a site. Gather them once
// with [GatherVisibleCandidates], which is the part that needs the network, and
// search among them as often as the questions change with [WithCandidates].
//
// It is a value: nothing changes it once gathered, it holds no open file and no
// provider, and any number of searches can share it, on any goroutine. The
// zero value holds nothing, and a search refuses it with
// [ErrCandidateEnvelope].
type VisibleCandidates struct {
	window           Window // what they were asked for: the caller's, widened by gatherMargin
	targets          []resolve.Target
	bodies           []bodyCandidate
	moons            []moonCandidate
	skipped          []skip
	magLimit         float64
	planetaryMoons   bool
	smallBodyKernels bool
	valid            bool
}

// gatherMargin is how much further than the caller's window candidates are
// gathered, at either end. A night's edges are found from the instant the caller
// gives, and come out up to half a second apart from one instant of the night to
// the next. A caller who gathers over a night has no other window to ask for.
var gatherMargin = unit.Hours(1)

// covers returns an error unless everything a search over w down to magLimit
// with cfg could find was asked for when vc was gathered.
func (vc VisibleCandidates) covers(w Window, magLimit float64, cfg visibleConfig) error {
	at := func(t epoch.Time) string { return t.Format(time.RFC3339) }

	switch {
	case !vc.valid:
		return fmt.Errorf("%w: none were gathered", ErrCandidateEnvelope)
	case w.Start.Before(vc.window.Start) || w.End.After(vc.window.End):
		// The two can be the same to the second.
		beyond := max(vc.window.Start.Sub(w.Start), w.End.Sub(vc.window.End))

		return fmt.Errorf("%w: it is from %s to %s, %v beyond the %s to %s they are good for", ErrCandidateEnvelope,
			at(w.Start), at(w.End), beyond, at(vc.window.Start), at(vc.window.End))
	case cfg.includeMoons && !vc.planetaryMoons:
		return fmt.Errorf("%w: they were gathered without WithPlanetaryMoons", ErrCandidateEnvelope)
	case cfg.forceSmallBodyKernels && !vc.smallBodyKernels:
		return fmt.Errorf("%w: they were gathered without WithSmallBodyKernels", ErrCandidateEnvelope)
	case magLimit <= vc.magLimit:
		return nil
	}

	return fmt.Errorf("%w: they go down to magnitude %v, not %v", ErrCandidateEnvelope, vc.magLimit, magLimit)
}

// GatherVisibleCandidates asks the catalogs, once, for everything a
// [VisibleDuring] over w down to magLimit could find, from any site. It asks for
// an hour more at either end, so that the night [NightOf] gives can be searched
// again from another instant of it. Pass the result to it with [WithCandidates]:
//
//	week, err := plan.GatherVisibleCandidates(ctx, w, sources, planets, 6)
//	if err != nil && !errors.Is(err, plan.ErrIncomplete) {
//		return err
//	}
//
//	tonight, err := plan.VisibleDuring(ctx, site, evening, nil, planets, 6, plan.WithCandidates(week))
//
// The kernels the candidates need, a small body's from JPL Horizons and, with
// [WithPlanetaryMoons], a planet's moons', are downloaded into the cache here
// and closed again. A search opens them from there, so it needs no network for
// as long as the cache keeps them.
//
// A source that gives an object another magnitude on another day, a nova say, is
// taken at the brightest of all of w, and every search among the candidates has
// the object at that. Gather over less when it matters. The Moon, the planets,
// their moons and a small body with an absolute magnitude are as bright as they
// are at the time.
//
// Of the options only WithPlanetaryMoons and [WithSmallBodyKernels] choose
// candidates. The others are about the search, and have no effect here.
//
// What could not be fetched is left out, and the error wraps [ErrIncomplete]
// and says what it was. The candidates returned with it are good, and every
// search among them reports the same again. Any other error comes with none.
func GatherVisibleCandidates(
	ctx context.Context,
	w Window,
	brightSources []resolve.BrightObjectSearcher,
	planetProvider eph.Provider,
	magLimit float64,
	opts ...VisibleOption,
) (VisibleCandidates, error) {
	if err := checkInterval(w.Start, w.End); err != nil {
		return VisibleCandidates{}, fmt.Errorf("plan: gather candidates: %w", err)
	}

	cfg := newVisibleConfig(nil, opts)
	wide := Window{Start: w.Start.Add(-gatherMargin), End: w.End.Add(gatherMargin)}

	var dropped skips

	// A search inside wide asks about its own middle, which can be any instant of
	// it, so the sources are asked about both ends of a day too, with the margin.
	//
	// The Moon and the planets are judged over w. The hour more is within what
	// screenMargin allows for, and a provider whose data end with w has none there.
	vc := gatherVisible(ctx, w, brightSources, planetProvider, magLimit, screenOf(wide, magLimit), cfg, &dropped)
	vc.window = wide
	vc.targets = stageSmallBodies(ctx, vc.targets, wide, cfg, &dropped)
	vc.skipped = dropped.recorded()

	// Whatever an ended ctx cut off was recorded as a skip, and it is not one.
	if err := ctx.Err(); err != nil {
		return VisibleCandidates{}, fmt.Errorf("plan: gather candidates: %w", err)
	}

	return vc, dropped.err()
}

// gatherVisible asks every source for its candidates, at the dates and the
// magnitude of ask. It leaves the small bodies' kernels to whoever opens them.
func gatherVisible(
	ctx context.Context, w Window, brightSources []resolve.BrightObjectSearcher, planetProvider eph.Provider,
	magLimit float64, ask screen, cfg visibleConfig, dropped *skips,
) VisibleCandidates {
	if planetProvider == nil {
		planetProvider = eph.Default()
	}

	bodies := screenOf(w, magLimit)

	vc := VisibleCandidates{
		window:           w,
		magLimit:         magLimit,
		planetaryMoons:   cfg.includeMoons,
		smallBodyKernels: cfg.forceSmallBodyKernels,
		valid:            true,
		targets:          gatherBrightTargets(ctx, brightSources, magLimit, ask, dropped),
		bodies:           gatherSolarSystemCandidates(planetProvider, bodies, dropped),
	}

	if cfg.includeMoons {
		vc.moons = gatherPlanetaryMoons(ctx, bodies, dropped)
	}

	return vc
}

// screen is how a body's brightness is judged before anyone looks for it: it
// must be brighter than limit at one of the instants at.
type screen struct {
	at    []epoch.Time
	limit float64
}

// screenMargin is how much fainter than the limit a body can be at every
// instant screenOf samples and still be looked for. It covers what a body
// brightens by between two of them a day apart.
const screenMargin = 1.0

// screenOf passes every body that is brighter than magLimit at any instant of
// w. The Moon waxes, an inner planet comes round and a comet brightens, so it
// is every day of w and its end, with a margin.
func screenOf(w Window, magLimit float64) screen {
	var at []epoch.Time

	for t := w.Start; t.Before(w.End); t = t.Add(unit.Days(1)) {
		at = append(at, t)
	}

	return screen{at: append(at, w.End), limit: magLimit + screenMargin}
}

// screenSources is screenOf for the sources of one search, each of whose
// requests may be a download: over a day at most it is one, about the middle of
// w and for the limit itself. A small body hardly changes in the hours between
// that and the ends, and its source allows for more than that.
func screenSources(w Window, magLimit float64) screen {
	if w.Duration() <= unit.Days(1) {
		return screen{at: []epoch.Time{middle(w.Start, w.End)}, limit: magLimit}
	}

	return screenOf(w, magLimit)
}

// passes reports whether body is brighter than the limit at one of the
// instants. If it is not, but could not be evaluated at one of them, the
// answer is not known, and that is the error.
func (s screen) passes(body MagnitudeComputer) (bool, error) {
	var failed error

	for _, t := range s.at {
		m, err := body.ApparentMagnitude(t)
		if err == nil && math.IsNaN(m) {
			err = coord.ErrNotFinite
		}

		switch {
		case err != nil && failed == nil:
			failed = fmt.Errorf("apparent magnitude at %s: %w", t.Format(time.RFC3339), err)
		case err == nil && m < s.limit:
			return true, nil
		}
	}

	return false, failed
}

// VisibleDuring finds every known object brighter than magLimit that can be
// seen from site at some point in w: twilight, a night, an afternoon, a week.
// Each object comes with the intervals it can be seen in, and the peak,
// magnitude and rise and set of each. It is looked at every [WithStep], and an
// interval between two looks, or a break in one, can be missed.
//
// The objects are sorted by their best window ([VisibleObject.BestWindow]),
// brightest first, then highest, then earliest, then by name.
//
// # What counts as visible
//
// An object is visible while it is above a level horizon, lowered by what the
// site sees below it ([Site.HorizonDip]), holds to every constraint
// [WithConstraints] adds, and is brighter than magLimit at its highest point of
// that interval once the air has dimmed it. A horizon the site was given, with
// [WithHorizon] or [WithHorizonProfile], counts when a [Horizon] is among the
// constraints, and not otherwise. Nothing here
// knows how bright the sky is: over a window that takes in the day, every
// bright star that is up at noon is in the result. Ask for a dark sky with a
// [Sun] ceiling, or for what the sky's own light lets through with a
// [LimitingMagnitudeConstraint]. The Sun is never listed.
//
// # Where the objects come from
//
// Stars and deep-sky objects come from brightSources — any
// resolve.BrightObjectSearcher (catalog/simbad, catalog/openngc, and
// catalog/sbdb's Provider all implement it structurally; pass whichever
// combination you want included). The Moon and naked-eye planets come from
// planetProvider — a nil planetProvider falls back to ephemeris.Default()
// (SOFA-analytic, offline, covers Sun/Moon/Mercury-Neptune/Pluto). For
// higher-fidelity, perturbation-aware planet positions over longer spans,
// pass a real kernel-backed provider instead — ephemeris.NewProvider(ctx,
// ephemeris.Planets, "de440s") or similar.
//
// magLimit governs every category uniformly, including asteroids/comets
// surfaced by an SBDB-backed brightSources entry: at a tight limit (e.g. 2)
// essentially none qualify (no known asteroid has ever been observed
// brighter than ~mag 5.1), but at a looser one (e.g. 5) real candidates
// near a favorable opposition legitimately appear — a property of the
// physics, not a special case in this function. Each such candidate is
// resolved via two-body Keplerian propagation of its own published
// elements by default (ephemeris/kepler) — free, no network round trip,
// no download — falling back to a real JPL-Horizons-generated SPK kernel
// (a download, asked of the download policy like any other)
// only when the candidate has no published elements or an orbit two-body
// propagation can't represent; see WithSmallBodyKernels to force the
// kernel path unconditionally. A candidate whose ephemeris (either path)
// can't be obtained is skipped, not treated as fatal.
//
// A source is asked for what is bright enough in the middle of w. Over a window
// longer than a day it is asked about every day of it instead, but for a source
// of fixed objects alone ([resolve.CapFixedObjects]), which is asked once. A
// source that gives an object another magnitude on another day is taken at the
// brightest, for all of w. To ask more than one question of the same nights,
// gather the candidates once with [GatherVisibleCandidates].
//
// # One row for each point of light
//
// Stars closer together than the observer resolves, one minute of arc by
// default (see [WithResolution]), are one row, an observing group, with each
// star among its [VisibleObject.Members]: alf Cen A and B and their system's
// record are one naked-eye row, at their combined magnitude, with each star's
// light counted once. The members are separate objects, as their
// catalogs keep them; only the listing joins them. A group is made of stars
// that each pass magLimit, so two stars each fainter than it, whose light
// together would pass, are not listed.
//
// # The result can be incomplete, and says so
//
// A skipped candidate may be a network failure as well as a missing orbit: a
// kernel fetch that times out, or JPL being unreachable, removes that body's
// moons or that small body from the result. So both values are returned
// together: the candidates that did qualify, and an error wrapping
// [ErrIncomplete] naming everything that could not be evaluated and why.
//
//	objects, err := plan.VisibleDuring(...)
//	if errors.Is(err, plan.ErrIncomplete) {
//		// objects is usable but not exhaustive; err says what is missing.
//	} else if err != nil {
//		return err
//	}
//
// Every other error return is fatal and comes with no results, so a caller
// may treat [ErrIncomplete] as a warning or as fatal. That a ctx ended before
// the search did is one of them, and it stops the search within a few samples.
//
// To avoid the situation rather than detect it, pre-seed the kernels the query
// depends on; remote.SetOffline(true) makes the degradation deterministic
// rather than dependent on the network.
func VisibleDuring(
	ctx context.Context,
	site *Site,
	w Window,
	brightSources []resolve.BrightObjectSearcher,
	planetProvider eph.Provider,
	magLimit float64,
	opts ...VisibleOption,
) ([]VisibleObject, error) {
	started := time.Now()

	if planetProvider == nil {
		planetProvider = eph.Default()
	}

	cfg := newVisibleConfig(site, opts)

	search, err := newVisibleSearch(site, w, planetProvider, magLimit, cfg)
	if err != nil {
		return nil, fmt.Errorf("plan: visible objects: %w", err)
	}

	// Everything dropped because it could not be evaluated, rather than because
	// it was evaluated and rejected. See ErrIncomplete.
	var dropped skips

	var found VisibleCandidates

	if cfg.candidates != nil {
		found = *cfg.candidates
		if err := found.covers(w, magLimit, cfg); err != nil {
			return nil, fmt.Errorf("plan: visible objects: %w", err)
		}

		cfg.forceSmallBodyKernels = found.smallBodyKernels

		dropped.merge(found.skipped)
	} else {
		found = gatherVisible(ctx, w, brightSources, planetProvider, magLimit, screenSources(w, magLimit), cfg, &dropped)
	}

	candidates, closeKernels := openCandidates(ctx, found, planetProvider, cfg, &dropped)
	defer closeKernels()

	visible := search.run(ctx, candidates, &dropped)

	// Whatever an ended ctx cut off was recorded as a skip, and it is not one:
	// a caller who gave up is not told that the sky came up short.
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("plan: visible objects: %w", err)
	}

	results := observingGroups(visible, cfg.resolution)
	slices.SortFunc(results, compareObjects)

	logSearch(ctx, site, time.Since(started), len(candidates), results, &dropped)

	return results, dropped.err()
}

// VisibleTonight finds every known object brighter than magLimit that
// clears the horizon at some point tonight (astronomical dusk to the
// following astronomical dawn) from site. It is [VisibleDuring] over that
// night, and everything said there holds here.
//
// The night searched is the one [NightOf] returns for the instant night and
// astronomical twilight: the night under way at that instant, or the coming
// one when it falls in daylight. Local noon names that date's evening; local
// midnight is in the night before it. Where the Sun never gets that far down
// there is no such night, and the error is [ErrNoTwilight]; VisibleDuring
// takes whatever window there is.
func VisibleTonight(
	ctx context.Context,
	site *Site,
	night epoch.Time,
	brightSources []resolve.BrightObjectSearcher,
	planetProvider eph.Provider,
	magLimit float64,
	opts ...VisibleOption,
) ([]VisibleObject, error) {
	if site == nil {
		return nil, fmt.Errorf("plan: visible tonight: %w", ErrNilSite)
	}

	if planetProvider == nil {
		planetProvider = eph.Default()
	}

	span, err := NightOf(site, night, planetProvider, AstronomicalTwilight)
	if err != nil {
		return nil, fmt.Errorf("plan: visible tonight: %w", err)
	}

	return VisibleDuring(ctx, site, Window{Start: span.Dusk, End: span.Dawn}, brightSources, planetProvider, magLimit, opts...)
}

// logSearch writes the one line a search leaves behind: a warning when the
// result is quietly less complete than it looks, and progress otherwise. It
// used to be a warning for each candidate that could not be evaluated, which
// for a source that is down is one for every object it would have named.
func logSearch(
	ctx context.Context, site *Site, took time.Duration, candidates int, results []VisibleObject, dropped *skips,
) {
	unverified := 0

	for _, vo := range results {
		if slices.ContainsFunc(vo.Windows, func(w VisibleWindow) bool { return w.Unverified }) {
			unverified++
		}
	}

	log, msg := logging.InfoContext, "searched for visible objects"

	skipped, reasons := dropped.summary()
	if skipped > 0 {
		log, msg = logging.WarnContext, "visible objects are incomplete: some could not be evaluated"
	}

	log(ctx, msg, "op", "visible", "site", site.Name(), "duration_ms", took.Milliseconds(),
		"candidates", candidates, "visible", len(results), "unverified", unverified,
		"skipped", skipped, "reasons", reasons)
}

// gatherBrightTargets calls SearchBright on every source concurrently and
// flattens the results — a source whose query errors is skipped, not
// treated as fatal, since the other sources' results don't depend on it.
// SIMBAD/OpenNGC/SBDB (or however many resolve.BrightObjectSearcher a
// caller registers) are otherwise independent network round trips with no
// reason to wait on each other; each source writes into its own slice
// index, so no mutex is needed to combine them afterward.
//
// The instants of ask go out as the requests' dates, and its limit as their
// magnitude, so a source that can tell where a body is
// then leaves out what cannot be bright then: SBDB's comets that are nowhere
// near perihelion (#779). A source of fixed objects ([resolve.CapFixedObjects])
// has one answer for every date and nothing that brightens, so it is asked once
// and for no more than magLimit: a magnitude fainter would have SIMBAD cut a
// list that is whole.
//
// A source is asked about one date after another, never at once, so one that
// keeps its answers can use them. What an earlier date already gave is kept
// once, at its brightest, and what an earlier date already complained of is
// reported once. A source with nothing to give but an error is not asked about
// the dates left: a service that is down is not helped by thirty more requests.
// Nor is one asked for a caller who has given up.
//
// The sources' records then go through [catalog.Consolidate], so an object
// two sources both carry is one target, SIMBAD's Alnilam with OpenNGC's
// NGC 1990, which OpenNGC catalogs as the star (#1136). That is identity
// only: a star system and its components are separate objects with
// identifiers of their own, and stay separate here. They are listed as one
// point of light later, by observingGroups, which keeps each of them.
func gatherBrightTargets(
	ctx context.Context, sources []resolve.BrightObjectSearcher, magLimit float64, ask screen, dropped *skips,
) []resolve.Target {
	// A source's own query error is handled per-item below (skipped, not
	// propagated), so parallel.Map's own error return is never non-nil.
	perSource, _ := parallel.Map(sources, 0, func(_ int, src resolve.BrightObjectSearcher) ([]catalog.Record, error) {
		var records []catalog.Record

		name := brightSourceName(src)
		known, reported := map[string]int{}, map[string]bool{}

		at, limit := ask.at, ask.limit
		if slices.Contains(src.Capabilities(), resolve.CapFixedObjects) {
			at, limit = at[:1], magLimit
		}

		for day := 0; day < len(at) && ctx.Err() == nil; day++ {
			var failures []error

			before, answered := len(records), false

			iter := src.SearchBright(ctx, resolve.BrightRequest{MaxVMag: limit, At: at[day]})
			iter(func(tgt resolve.Target, err error) bool {
				if err != nil {
					// One bad row does not end the source, but the caller is told
					// their list is short by however many of these there were.
					failures = append(failures, err)

					return true
				}

				answered = true

				// A copy, since the record is the source's, which may keep it.
				i, seen := known[sourceKey(tgt)]

				switch {
				case !seen:
					records = append(records, catalog.Record{Provider: name, Target: cloneTarget(tgt)})
				case tgt.HasVMag && (!records[i].Target.HasVMag || tgt.VMag < records[i].Target.VMag):
					records[i].Target = cloneTarget(tgt)
				}

				return true
			})

			// The first of two with one key in one answer is the one a later
			// answer can better, since it is the one Consolidate keeps.
			for i, r := range slices.Backward(records[before:]) {
				if key := sourceKey(r.Target); key != "" {
					known[key] = before + i
				}
			}

			for _, err := range failures {
				if !reported[err.Error()] {
					dropped.add("bright source", name, err)
				}
			}

			for _, err := range failures {
				reported[err.Error()] = true
			}

			if len(failures) > 0 && !answered {
				break
			}
		}

		return records, nil
	})

	return catalog.Consolidate(slices.Concat(perSource...))
}

// sourceKey tells one source's record of an object from its records of others:
// the source's own ID for it. Without one it is the name, and for an object that
// stays put also the place, since two stars may both have no name. A moving body
// with neither has no key, "".
func sourceKey(t resolve.Target) string {
	switch {
	case t.ID != "":
		return t.ID
	case needsSmallBodyEphemeris(t.Kind):
		return t.Name
	default:
		return fmt.Sprintf("%s at %v, %v", t.Name, t.Coord.RA(), t.Coord.Dec())
	}
}

// brightSourceName names a bright-object source in a skip reason: its
// provider name when it has one, as every catalog provider does, and its Go
// type only when it has none. The reason used to give the type alone, so a
// SIMBAD outage read `bright source "*simbad.Provider"` (#1138).
func brightSourceName(src resolve.BrightObjectSearcher) string {
	if named, ok := src.(interface{ Name() string }); ok {
		if name := named.Name(); name != "" {
			return name
		}
	}

	return fmt.Sprintf("%T", src)
}

// openCandidates makes the candidates of found ready to evaluate: the fixed
// ones built from their records, the solar system's bound to planets, and the
// kernels of the others opened. A small body's kernel is its candidate's to
// close, and closeKernels closes the rest, once every candidate is done with.
func openCandidates(
	ctx context.Context, found VisibleCandidates, planets eph.Provider, cfg visibleConfig, dropped *skips,
) (candidates []visibleCandidate, closeKernels func()) {
	candidates = gatherCandidates(ctx, found.targets, found.window.Start, found.window.End, cfg, dropped)

	for _, b := range found.bodies {
		candidates = append(candidates, visibleCandidate{
			obj:    NewPlanet(b.target.Name, b.id, planets),
			target: b.target,
		})
	}

	moons, kernels := openMoons(ctx, found.moons, dropped)

	return append(candidates, moons...), func() {
		for _, k := range kernels {
			_ = k.Close()
		}
	}
}

// stageSmallBodies opens the kernel of every small body that needs one and
// closes it again, which leaves it in the cache for the searches to come. It
// returns targets without the ones whose kernel could not be had, so that no
// search goes looking for it again.
func stageSmallBodies(ctx context.Context, targets []resolve.Target, w Window, cfg visibleConfig, dropped *skips) []resolve.Target {
	keep, _ := parallel.Map(targets, maxConcurrentEphemerisFetches, func(_ int, tgt resolve.Target) (bool, error) {
		if !needsSmallBodyEphemeris(tgt.Kind) {
			return true, nil
		}

		obj, kernel, err := candidateFromTarget(ctx, tgt, w.Start, w.End, cfg)
		dropped.add("small body", tgt.Name, err)

		if kernel != nil {
			_ = kernel.Close()
		}

		return obj != nil, nil
	})

	var staged []resolve.Target

	for i, tgt := range targets {
		if keep[i] {
			staged = append(staged, tgt)
		}
	}

	return staged
}

// maxConcurrentEphemerisFetches bounds how many asteroid/comet Stage-2
// SPK-kernel fetches (candidateFromTarget's network call) run at once.
// Stage 1 can legitimately surface on the order of 100 candidates (see
// catalog/sbdb.SearchBright's default Limit) — fetching those strictly
// sequentially made a search impractically slow end-to-end (confirmed
// via live testing); firing all of them at once instead would hammer JPL
// Horizons with that many simultaneous requests, which is neither
// considerate nor reliable. 8 is a modest, bounded middle ground.
const maxConcurrentEphemerisFetches = 8

// coverageMargin pads the Horizons SPK coverage window
// (candidateFromTarget's eph.WithTimeInterval) beyond [start, end] — the
// event solver's bisection refinement can evaluate an instant just outside
// the nominal window while converging on a boundary rise/set, and this
// keeps that from tripping "no coverage for target at requested epoch".
var coverageMargin = unit.Hours(24)

// gatherCandidates converts every bright-search target into a
// visibleCandidate. Star/deep-sky targets need no I/O and are converted
// inline; asteroid/comet targets each need a real network fetch
// (candidateFromTarget's Stage 2), so those run concurrently, bounded by
// maxConcurrentEphemerisFetches — the dominant cost of a magLimit=2-style
// query is this fetch, not the CPU-bound evaluation that follows, so this
// is where concurrency actually pays off. Result order matches the input
// target order (each goroutine writes to its own slice index), independent
// of which fetch happens to finish first.
//
// start/end bound the Horizons SPK coverage window each asteroid/comet's
// Stage-2 provider is fetched for (see candidateFromTarget) — without
// this, eph.NewProvider defaults to a zero epoch.Time interval, which
// Horizons interprets literally (formats to a year-1 date) and so never
// covers the actual query night, a real bug confirmed via live testing:
// every asteroid/comet candidate's Stage 2 silently failed
// ("no coverage for target at requested epoch"), making the entire
// category permanently absent from every result regardless of real
// brightness.
func gatherCandidates(ctx context.Context, targets []resolve.Target, start, end epoch.Time, cfg visibleConfig, dropped *skips) []visibleCandidate {
	slots := make([]visibleCandidate, len(targets))

	var smallBodyIdx []int

	for i, tgt := range targets {
		if !needsSmallBodyEphemeris(tgt.Kind) {
			obj, closer, err := candidateFromTarget(ctx, tgt, start, end, cfg)
			dropped.add("target", tgt.Name, err)

			if obj != nil {
				slots[i] = visibleCandidate{obj: obj, target: tgt, closer: closer}
			}

			continue
		}

		smallBodyIdx = append(smallBodyIdx, i)
	}

	// Only the small-body subset goes through parallel.Map, bounded by
	// maxConcurrentEphemerisFetches — the fast local candidates above need
	// no such cap and stay fully synchronous, avoiding goroutine dispatch
	// overhead for the common case. A candidate's own fetch failure is a
	// skip, not a group-wide failure, so it goes to dropped rather than out
	// through Map's error return — that is an errgroup's, which would cancel
	// the other seven fetches over one unreachable body.
	results, _ := parallel.Map(smallBodyIdx, maxConcurrentEphemerisFetches, func(_ int, idx int) (visibleCandidate, error) {
		tgt := targets[idx]
		obj, closer, err := candidateFromTarget(ctx, tgt, start, end, cfg)
		dropped.add("small body", tgt.Name, err)

		if obj != nil {
			return visibleCandidate{obj: obj, target: tgt, closer: closer}, nil
		}

		return visibleCandidate{}, nil
	})

	for j, idx := range smallBodyIdx {
		slots[idx] = results[j]
	}

	candidates := make([]visibleCandidate, 0, len(slots))

	for _, c := range slots {
		if c.obj != nil {
			candidates = append(candidates, c)
		}
	}

	return candidates
}

// needsSmallBodyEphemeris reports whether kind requires a real per-body
// Horizons-generated SPK ephemeris fetch (Stage 2) rather than the plain
// FromCatalog(tgt, nil) path — asteroids, comets, dwarf planets, and
// interstellar objects are all resolved by name/designation through SBDB
// with no coordinate of their own, so all four need this. Kept as one
// function rather than repeating the Kind list at both call sites below.
func needsSmallBodyEphemeris(kind resolve.Kind) bool {
	switch kind { //nolint:exhaustive // every other Kind takes the FromCatalog(tgt, nil) path via default
	case resolve.KindAsteroid, resolve.KindComet, resolve.KindDwarfPlanet, resolve.KindInterstellar:
		return true
	default:
		return false
	}
}

// isFixedTarget reports whether obs is one of the two types
// FromCatalog's fixed-target fall-through can produce (*Star,
// *DeepSkyObject) — the signal that a preceding elements-based
// construction attempt inside FromCatalog fell through rather than
// succeeding, since a real small-body Observable is always
// *Asteroid/*Comet/*GenericBody, never one of these two.
func isFixedTarget(obs Observable) bool {
	switch obs.(type) {
	case *Star, *DeepSkyObject:
		return true
	default:
		return false
	}
}

// candidateFromTarget converts one bright-search result into an Observable.
// Stars/deep-sky objects (FromCatalog's fixed-target path) need no
// ephemeris and are always converted, with a nil closer. Asteroids/comets
// need a real per-body SPK kernel fetched first — Stage 2 of the
// two-stage minor-body design (see catalog/sbdb.SearchBright's doc
// comment for Stage 1) — covering [start-coverageMargin, end+coverageMargin]
// so the fetched kernel actually spans the night being evaluated; a
// candidate whose kernel can't be fetched here returns a nil Observable,
// skipped rather than failing the whole night's query. The returned
// eph.Provider is the caller's to Close once this candidate has been
// evaluated — FromCatalog's Comet/Asteroid wrapper holds it for the
// lifetime of the evaluation, but the underlying SPK/LSK file handles must
// not outlive that.
//
// The error says why no candidate came back, so a caller can tell a target
// that could not be fetched from one that simply has no ephemeris to fetch.
// A nil Observable with a nil error is the latter: FromCatalog produced a
// fixed target where a small body was expected, which is a property of the
// catalog row, not a failure.
func candidateFromTarget(ctx context.Context, tgt resolve.Target, start, end epoch.Time, cfg visibleConfig) (Observable, eph.Provider, error) {
	if !needsSmallBodyEphemeris(tgt.Kind) {
		// A target the resolver returned with no position at all is
		// dropped rather than placed at RA 0, Dec 0. Both callers already
		// treat a nil Observable as "no candidate".
		obj, err := FromCatalog(tgt, nil)
		if err != nil {
			return nil, nil, err
		}

		return obj, nil, nil
	}

	// Kepler first: try FromCatalog's own elements-based construction
	// (no provider passed) before ever reaching for a kernel — see
	// WithSmallBodyKernels' doc comment for the full rationale. Falls
	// through to the kernel path below when elements weren't published or
	// don't build, or the caller forced kernels via WithSmallBodyKernels.
	if !cfg.forceSmallBodyKernels && tgt.HasElements {
		if obj, err := FromCatalog(tgt, nil); err == nil && !isFixedTarget(obj) {
			return obj, nil, nil
		}
	}

	minorProvider, err := eph.NewProvider(ctx, eph.SmallBody, tgt.SPKID,
		eph.WithTimeInterval(start.Add(-coverageMargin), end.Add(coverageMargin)))
	if err != nil {
		return nil, nil, fmt.Errorf("plan: small-body ephemeris for %q: %w", tgt.Name, err)
	}

	obj, err := FromCatalog(tgt, minorProvider)
	if err != nil {
		_ = minorProvider.Close()

		return nil, nil, err
	}

	return obj, minorProvider, nil
}

// gatherSolarSystemCandidates finds the Moon and every naked-eye planet
// that passes s. Each gets a synthetic resolve.Target (no catalog backs these,
// so there's nothing to carry through except identity/kind).
//
// A body whose magnitude cannot be computed is recorded in dropped, not left
// out as though it were too faint. Until #407 it was left out: Pluto, whose
// magnitude was not implemented, was missing at every limit, and a provider
// failure for any planet looked exactly like that planet being too faint.
func gatherSolarSystemCandidates(provider eph.Provider, s screen, dropped *skips) []bodyCandidate {
	var out []bodyCandidate

	look := func(stage string, p *Planet, kind resolve.Kind) {
		bright, err := s.passes(p)
		dropped.add(stage, p.Name(), err)

		if bright {
			out = append(out, bodyCandidate{
				id:     p.EphID(),
				target: resolve.Target{Name: p.Name(), Kind: kind, Catalog: "ephemeris"},
			})
		}
	}

	look("moon", NewMoon(provider), resolve.KindMoon)

	for _, ctor := range planetConstructors {
		p := ctor(provider)

		kind := resolve.KindPlanet
		if p.Name() == "Pluto" {
			kind = resolve.KindDwarfPlanet
		}

		look("planet", p, kind)
	}

	return out
}

// observableObject adapts an Observable to coord.Object, which
// TransitEstimate requires — Observable.Position(t) and coord.Object.ICRS(t)
// are the identical operation under different names, so this is a pure
// rename, not a behavior change.
//
// Use asObject rather than this directly. Embedding the Observable interface
// gives the wrapper Observable's methods and no others, so a wrapped Moon or
// satellite stops being a MovingBody and is read as a star at infinity: the
// ISS ranked at 64° while below the horizon (#483).
type observableObject struct{ Observable }

func (o observableObject) ICRS(t epoch.Time) (coord.ICRS, error) { return o.Position(t) }

// movingBodyObject is observableObject for a MovingBody, keeping GeocentricVec
// so observedAltAz still takes the topocentric path.
type movingBodyObject struct{ MovingBody }

func (o movingBodyObject) ICRS(t epoch.Time) (coord.ICRS, error) { return o.Position(t) }

// asObject returns obj as a coord.Object: itself if it already is one, and
// otherwise a wrapper that keeps MovingBody when obj has it.
func asObject(obj Observable) coord.Object {
	if o, ok := obj.(coord.Object); ok {
		return o
	}

	if mb, ok := obj.(MovingBody); ok {
		return movingBodyObject{mb}
	}

	return observableObject{obj}
}

// visibleSearch is what every candidate of one search is evaluated against. It
// is built before any of them and only read while they are.
type visibleSearch struct {
	site *Site

	// seed is a Context at the window's start, holding both of the
	// evaluations it interpolates between over its first day; see
	// RankObservables. A candidate moves a copy of it.
	seed        *coord.Context
	planets     eph.Provider
	air         *atmosphere.Atmosphere
	constraints []Constraint
	window      Window
	step        unit.Duration
	magLimit    float64
}

// newVisibleSearch checks everything that would fail every candidate alike, so
// that it fails the call instead.
func newVisibleSearch(site *Site, w Window, planets eph.Provider, magLimit float64, cfg visibleConfig) (*visibleSearch, error) {
	if site == nil {
		return nil, ErrNilSite
	}

	if err := checkInterval(w.Start, w.End); err != nil {
		return nil, err
	}

	if err := checkStep(cfg.step); err != nil {
		return nil, err
	}

	// A mistake in a constraint is the caller's and not every object's. A nil one
	// would also panic on another goroutine, where a caller's recover does not
	// reach.
	if err := checkThreshold("minimum altitude", cfg.minAltitude.Degrees()); err != nil {
		return nil, err
	}

	if err := checkSetup(cfg.constraints); err != nil {
		return nil, err
	}

	air := cfg.air
	if air == nil {
		var err error
		if air, err = defaultNightAir(site); err != nil {
			return nil, err
		}
	}

	if _, err := air.Extinction(vPivotNM); err != nil {
		return nil, fmt.Errorf("extinction: %w", err)
	}

	seed, err := siteContext(w.Start, site)
	if err != nil {
		return nil, err
	}

	seed.SetTime(w.Start.Add(min(w.Duration(), unit.Days(1))))
	seed.SetTime(w.Start)

	return &visibleSearch{
		site:        site,
		seed:        seed,
		planets:     planets,
		air:         air,
		constraints: cfg.searched(),
		window:      w,
		step:        cfg.step,
		magLimit:    magLimit,
	}, nil
}

// run evaluates every candidate and returns the visible ones, recording in
// dropped each that could not be evaluated.
//
// It is pure CPU/in-memory work by this point (every network fetch already
// happened) and fully independent across candidates. Unlike gatherCandidates'
// network fetches, there's no external server to be considerate of here, so
// this uses every core rather than a small fixed bound.
//
// What they share, the Sun and the Moon the constraints ask for at every
// instant all of them are sampled at, is worked out first.
func (s *visibleSearch) run(ctx context.Context, candidates []visibleCandidate, dropped *skips) []placedObject {
	sky := newRunSky(false)

	if len(candidates) > 0 {
		at := *s.seed
		sky.warm(ctx, s.window.Start, s.window.End, s.step, moving(&at), s.constraints)
	}

	type evalResult struct {
		name   string
		err    error
		object placedObject
		ok     bool
	}

	// The skip reason travels in the result rather than through parallel.Map's
	// own error return, which keeps only the first error and discards the
	// results.
	evaluated, _ := parallel.Map(candidates, 0, func(_ int, c visibleCandidate) (evalResult, error) {
		if c.closer != nil {
			defer func() { _ = c.closer.Close() }()
		}

		own := *s.seed
		object, ok, err := s.evaluate(ctx, c, moving(&own), sky)

		return evalResult{name: c.obj.Name(), object: object, ok: ok, err: err}, nil
	})

	visible := make([]placedObject, 0, len(candidates))

	for _, r := range evaluated {
		if r.ok {
			visible = append(visible, r.object)
		}

		dropped.add("candidate", r.name, r.err)
	}

	return visible
}

// evaluate runs the shared downstream pipeline every category goes through
// identically: the windows the constraints leave, the real best-observed peak
// of each and its extinction-adjusted magnitude there, the final magLimit
// check against THAT magnitude (not the pre-extinction catalog/computed
// value), and the rise, transit and set. Returns ok=false if the candidate is
// never visible, or its real, as-observed brightness turns out fainter than
// magLimit in every window (not an error — most candidates in a wide magnitude
// search won't clear either bar).
//
// The error is for a candidate dropped because it could not be evaluated, as
// distinct from one evaluated and found wanting. The search's contract is to
// skip it rather than fail — one unreachable kernel should not cost the caller
// the other forty candidates — and to say so. Every one of these used to come
// back as the same bare false as "too faint" or "never rises", so a night's
// list could be short because JPL was down and nothing said which it was.
//
// Checking the extinction-adjusted magnitude, not the raw one, matters for
// every category, not just asteroids/comets: a star cataloged well within
// magLimit (or a planet/Moon whose upstream check in
// gatherSolarSystemCandidates used other instants than this candidate's actual
// evaluation instant) can still be evaluated here near the horizon, where
// atmospheric extinction can add several magnitudes — confirmed via live
// testing: at magLimit=2, an earlier version of this check (against the
// pre-extinction value) let real results as faint as mag +8.5 through, since
// their catalog brightness alone passed even though their reported,
// as-observed ApparentMag plainly didn't. Candidates are still filtered
// loosely upstream (SearchBright's own contract, gatherSolarSystemCandidates,
// and with even more slack catalog/sbdb.SearchBright's Stage-1 bound on H/M1)
// to avoid fetching/evaluating obviously-hopeless ones at all, but this is the
// only place the bound is enforced against what's actually reported.
func (s *visibleSearch) evaluate(
	ctx context.Context, c visibleCandidate, ctxAt func(epoch.Time) *coord.Context, sky *runSky,
) (placedObject, bool, error) {
	obj := c.obj

	// A magnitude that never changes is only ever dimmed from here on, so it
	// decides before anyone looks for the object. Over a long window most of
	// what the sources give is here for the margin the moving bodies need.
	if m, fixed, has := catalogMagnitude(obj); fixed && (!has || m >= s.magLimit) {
		return placedObject{}, false, nil
	}

	check := newConstraintCheck(obj, s.site, ctxAt, sky, s.constraints)

	windows, err := check.windows(ctx, s.window.Start, s.window.End, s.step)
	if err != nil {
		return placedObject{}, false, fmt.Errorf("observable windows: %w", err)
	}

	peaked, err := s.peaks(ctx.Err, check, windows)
	if err != nil {
		return placedObject{}, false, err
	}

	placed := placedObject{vo: VisibleObject{Target: cloneTarget(c.target)}}

	for _, w := range peaked {
		vw, pos, ok, err := s.look(obj, w)
		if err != nil {
			return placedObject{}, false, err
		}

		if !ok {
			continue
		}

		vw.Unverified = check.unverified(w.Window)

		// Where it is grouped with other stars is where it is at its best.
		if best, seen := placed.vo.BestWindow(); !seen || compareWindows(vw, best) < 0 {
			placed.pos = pos
		}

		placed.vo.Windows = append(placed.vo.Windows, vw)
	}

	if len(placed.vo.Windows) == 0 {
		return placedObject{}, false, nil // evaluated: never up, or never bright enough
	}

	events, err := visibilityEventsUntil(ctx.Err, obj, s.site, s.window)
	if err != nil {
		return placedObject{}, false, fmt.Errorf("visibility events: %w", err)
	}

	for i := range placed.vo.Windows {
		w := &placed.vo.Windows[i]

		up, err := isAboveHorizon(obj, s.site, w.PeakTime)
		if err != nil {
			return placedObject{}, false, fmt.Errorf("altitude at peak: %w", err)
		}

		if up {
			w.placeInPass(events)
		}
	}

	return placed, true, nil
}

// peakedWindow is a window with the instant its object is highest in it.
type peakedWindow struct {
	heldWindow

	peak epoch.Time
}

// peaks finds when check's object is highest in each of windows. It is an
// instant the constraints hold at: where they do not, the window is cut in two
// there, and so it is at every other top of the object's path in the window.
//
// A search sees only its samples, and nothing of a constraint that fails for
// less than a step between two of them. At the top of an object's path that
// would matter most. A star that passes near the zenith is above an
// [AltitudeBand]'s top for minutes, and the best moment to look at it would be
// one the band rules out. A circumpolar star does so once a day, in one window.
//
// ended stops it, with its error.
func (s *visibleSearch) peaks(ended func() error, check *constraintCheck, windows []heldWindow) ([]peakedWindow, error) {
	altAt := altitudeOf(asObject(check.obj), check.ctxAt)

	var out []peakedWindow

	for _, w := range windows {
		tops, err := culminations(ended, altAt, w.first, w.last)
		if err != nil {
			return nil, fmt.Errorf("transit estimate: %w", err)
		}

		// w is what no top has cut off yet, and best the highest point of it so
		// far. Its edges count: an object can rise or set through all of it.
		best, err := pointAt(altAt, w.first)
		if err != nil {
			return nil, err
		}

		for _, top := range tops {
			if err := ended(); err != nil {
				return nil, fmt.Errorf("constraints at the peak: search stopped: %w", err)
			}

			if top.t.Before(w.first) {
				continue
			}

			if top.t.Sub(w.first) > edgeMargin && w.last.Sub(top.t) > edgeMargin {
				ok, err := check.holds(top.t)
				if err != nil {
					return nil, fmt.Errorf("constraints at the peak: %w", err)
				}

				if !ok {
					before, after, err := w.cut(top.t, s.samplesAround(top.t), check.holds)
					if err != nil {
						return nil, fmt.Errorf("constraints near the peak: %w", err)
					}

					if best, err = higher(altAt, best, before.last); err != nil {
						return nil, err
					}

					out = append(out, peakedWindow{heldWindow: before, peak: best.t})

					w = after
					if best, err = pointAt(altAt, w.first); err != nil {
						return nil, err
					}

					continue
				}
			}

			if top.alt > best.alt {
				best = top
			}
		}

		if best, err = higher(altAt, best, w.last); err != nil {
			return nil, err
		}

		out = append(out, peakedWindow{heldWindow: w, peak: best.t})
	}

	return out, nil
}

// pointAt is where altAt is at t.
func pointAt(altAt Evaluator, t epoch.Time) (altitudeSample, error) {
	alt, err := altAt(t)

	return altitudeSample{t, alt}, err
}

// higher is best, or where altAt is at t when that is higher.
func higher(altAt Evaluator, best altitudeSample, t epoch.Time) (altitudeSample, error) {
	at, err := pointAt(altAt, t)
	if err != nil || at.alt <= best.alt {
		return best, err
	}

	return at, nil
}

// samplesAround returns the samples of the search on either side of t.
func (s *visibleSearch) samplesAround(t epoch.Time) Window {
	before := s.window.Start.Add(s.step * unit.Duration(math.Floor(float64(t.Sub(s.window.Start)/s.step))))

	return Window{Start: before, End: before.Add(s.step)}
}

// cut returns the parts of w before and after the interval around at that holds
// fails in. That interval is between two samples, or one would have found it, and
// holds passes at both: at another instant near at it could be failing again.
func (w heldWindow) cut(
	at epoch.Time, samples Window, holds func(epoch.Time) (bool, error),
) (before, after heldWindow, err error) {
	from, to := samples.Start, samples.End
	if from.Before(w.first) {
		from = w.first
	}

	if to.After(w.last) {
		to = w.last
	}

	last, fails, err := bisect(from, at, true, holds)
	if err != nil {
		return heldWindow{}, heldWindow{}, err
	}

	before = heldWindow{Start: w.Start, End: middle(last, fails), first: w.first, last: last}

	fails, first, err := bisect(at, to, false, holds)
	if err != nil {
		return heldWindow{}, heldWindow{}, err
	}

	after = heldWindow{Start: middle(fails, first), End: w.End, first: first, last: w.last}

	return before, after, nil
}

// look describes obj at its peak in w and returns its astrometric place then.
// ok is false when it publishes no magnitude, or is no brighter than the limit
// through that much air.
func (s *visibleSearch) look(obj Observable, w peakedWindow) (vw VisibleWindow, pos coord.ICRS, ok bool, err error) {
	peak := w.peak

	pos, err = obj.Position(peak)
	if err != nil {
		return VisibleWindow{}, coord.ICRS{}, false, fmt.Errorf("position at peak: %w", err)
	}

	at, err := siteContext(peak, s.site)
	if err != nil {
		return VisibleWindow{}, coord.ICRS{}, false, fmt.Errorf("context at peak: %w", err)
	}

	aa, err := observedAltAz(obj, peak, at, pos)
	if err != nil {
		return VisibleWindow{}, coord.ICRS{}, false, fmt.Errorf("observed alt/az: %w", err)
	}

	rawMag, has, err := rawMagnitude(obj, peak)
	if err != nil {
		return VisibleWindow{}, coord.ICRS{}, false, fmt.Errorf("apparent magnitude: %w", err)
	}

	if !has {
		return VisibleWindow{}, coord.ICRS{}, false, nil
	}

	// The windows are found against the site's dipped horizon, which for an
	// elevated site lies below 0°, so a window's peak can too: a target that
	// clears the horizon a mountain observer sees without clearing the
	// astronomical one. Airmass is not defined below 0°, and it refusing used
	// to fail the whole call (#551). The horizon's extinction is used instead,
	// which is a lower bound on the extinction there, and the magnitude limit
	// decides as for any other target.
	//
	// Each part of the air through its own airmass: ozone, in a thin shell
	// 20 km up, has a third of the molecular airmass at the horizon, and
	// charging it the molecular one dimmed a target there 0.63 mag too much
	// (#625).
	extinction, err := s.air.ExtinctionToward(vPivotNM, max(aa.Alt(), angle.Zero()))
	if err != nil {
		return VisibleWindow{}, coord.ICRS{}, false, fmt.Errorf("extinction: %w", err)
	}

	seen := rawMag + extinction
	if seen >= s.magLimit {
		return VisibleWindow{}, coord.ICRS{}, false, nil
	}

	// A NaN is no fainter than any limit, and would be listed. +Inf, a body
	// that sends no light, is fainter than all of them.
	if err := checkMeasured("apparent magnitude", seen); err != nil {
		return VisibleWindow{}, coord.ICRS{}, false, err
	}

	vw = VisibleWindow{
		Window:       w.Window,
		PeakTime:     peak,
		PeakAltitude: aa.Alt(),
		PeakAzimuth:  aa.Az(),
		Direction:    coord.CompassDirection(aa.Az()),
		ApparentMag:  seen,
	}

	if full, abbr, err := constellation.Lookup(pos); err == nil {
		vw.Constellation, vw.ConstellationAbbr = full, abbr
	}

	if obj.Name() != "Moon" {
		vw.SkyNote = moonNote(s.planets, obj, peak, at)
	}

	return vw, pos, true, nil
}

// placeInPass gives w the rise, transit and set of the pass over the site it
// belongs to, from all the events of the interval searched.
//
// The object is over the geometric horizon at w's peak, as it need not be: a
// caller can look below it, and refraction lifts the end of one pass into an
// interval that begins seconds after it. Such a window is in no pass, and none of
// the events are its own.
//
// A pass ends when the object sets, so the sets divide the interval into
// passes, and w is in the one its peak is in. A transit before the rise is not of
// that pass. The object crosses the meridian every day, and at a high latitude it
// can do so below the horizon, days before.
func (w *VisibleWindow) placeInPass(events []Event) {
	var before, rise, transit, set epoch.Time

	for _, e := range events {
		if e.Kind != EventSet {
			continue
		}

		if e.Time.Before(w.PeakTime) {
			if before.IsZero() || e.Time.After(before) {
				before = e.Time
			}
		} else if set.IsZero() || e.Time.Before(set) {
			set = e.Time
		}
	}

	inPass := func(e Event) bool {
		return (before.IsZero() || e.Time.After(before)) && (set.IsZero() || !e.Time.After(set))
	}

	for _, e := range events {
		if e.Kind == EventRise && inPass(e) {
			rise = e.Time // the only one: a second would need a set between them
		}
	}

	for _, e := range events {
		if e.Kind != EventTransit || !inPass(e) || (!rise.IsZero() && e.Time.Before(rise)) {
			continue
		}

		if transit.IsZero() || apart(e.Time, w.PeakTime) < apart(transit, w.PeakTime) {
			transit = e.Time
		}
	}

	w.RiseTime, w.TransitTime, w.SetTime = rise, transit, set
}

// apart is the time between two instants, whichever comes first.
func apart(a, b epoch.Time) unit.Duration { return max(a.Sub(b), b.Sub(a)) }

// moving returns a function that moves own to whatever instant it is asked for.
func moving(own *coord.Context) func(epoch.Time) *coord.Context {
	return func(t epoch.Time) *coord.Context {
		own.SetTime(t)

		return own
	}
}

// cloneTarget copies everything t reaches, so that a caller who edits a result
// edits neither the [VisibleCandidates] it came from nor another search's.
func cloneTarget(t resolve.Target) resolve.Target {
	t.Aliases = slices.Clone(t.Aliases)
	t.MemberOf = slices.Clone(t.MemberOf)
	t.Provenance = maps.Clone(t.Provenance)
	t.Sources = slices.Clone(t.Sources)
	t.Associations = slices.Clone(t.Associations)

	return t
}

// defaultNightAir is the air a search assumes when the caller names none; see
// WithAtmosphere.
func defaultNightAir(site *Site) (*atmosphere.Atmosphere, error) {
	air, err := atmosphere.ContinentalCleanAerosol(site.Height(), atmosphere.CleanMountainAOD550).
		Ozone(atmosphere.SubtropicalOzoneDU).
		Build()
	if err != nil {
		return nil, fmt.Errorf("default air: %w", err)
	}

	return air, nil
}

// catalogMagnitude is the magnitude of an object whose magnitude is one number
// from a catalog: fixed says it is that kind of object, and has that the
// catalog had a number for it. It is the rule rawMagnitude goes by.
func catalogMagnitude(obj Observable) (m float64, fixed, has bool) {
	if _, changes := obj.(MagnitudeComputer); changes {
		return 0, false, false
	}

	sm, ok := obj.(StaticMagnitude)
	if !ok {
		return 0, true, false
	}

	m, has = sm.StaticMagnitude()

	return m, true, has
}

// rawMagnitude returns obj's magnitude before atmospheric extinction —
// via MagnitudeComputer (Planet/Asteroid/Comet, dynamic photometry) or
// StaticMagnitude (Star/DeepSkyObject, fixed catalog VMag).
//
// The three outcomes are distinct and stay distinct: a magnitude; ok false
// with a nil error, meaning obj publishes none (it exposes neither interface,
// its catalog row carried no VMag, or it computes magnitudes and has none to
// compute, ErrNoMagnitude); and a non-nil error, meaning it has one
// but the photometry could not be computed — an ephemeris lookup that failed
// under it. Returning that last case as a bare false would drop the object
// exactly like one too faint to make the cut, which is how it read before.
func rawMagnitude(obj Observable, t epoch.Time) (mag float64, ok bool, err error) {
	if mc, isMC := obj.(MagnitudeComputer); isMC {
		m, err := mc.ApparentMagnitude(t)
		if errors.Is(err, ErrNoMagnitude) {
			return 0, false, nil
		}

		if err != nil {
			return 0, false, fmt.Errorf("plan: apparent magnitude of %q: %w", obj.Name(), err)
		}

		return m, true, nil
	}

	if sm, isSM := obj.(StaticMagnitude); isSM {
		m, has := sm.StaticMagnitude()

		return m, has, nil
	}

	return 0, false, nil
}

// moonNote returns a Moon-proximity advisory when the Moon is a
// significant fraction illuminated and angularly close to obj as the site
// sees them both (see topocentricPosition), empty otherwise. This is a
// heuristic capturing the single dominant real-world "will moonlight wash
// this out" factor, not the full light-pollution-aware skybrightness model
// (see VisibleWindow.SkyNote's doc comment).
func moonNote(provider eph.Provider, obj Observable, t epoch.Time, ctx *coord.Context) string {
	fraction, _, err := MoonIllumination(t, provider)
	if err != nil || fraction < 0.5 {
		return ""
	}

	pos, err := topocentricPosition(obj, t, ctx)
	if err != nil {
		return ""
	}

	moonPos, err := topocentricPosition(NewMoon(provider), t, ctx)
	if err != nil {
		return ""
	}

	sep := coord.Separation(pos, moonPos)
	if sep.Degrees() > 30 {
		return ""
	}

	return fmt.Sprintf("Moon %.0f%% illuminated, %.0f° away — may be washed out", fraction*100, sep.Degrees())
}
