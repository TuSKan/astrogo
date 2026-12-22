package skybrightness

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/atmosphere"
	"github.com/TuSKan/astrogo/coord"
	eph "github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/magnitude"
	"github.com/TuSKan/astrogo/unit"
	"github.com/TuSKan/astrogo/vector"
)

// Sentinel errors for the moonlight component.
var (
	// ErrNoSolarSpectrum is returned when a ScatteredMoonlight is built
	// without a solar spectrum. There is no default: the absolute scale of
	// the ROLO model depends on which solar irradiance reference it is
	// paired with, so choosing one silently would hide a decision that
	// belongs to the caller.
	ErrNoSolarSpectrum = errors.New("skybrightness: moonlight needs a solar spectrum on the ROLO bands")

	// ErrNoEphemeris is returned when a scene has no ephemeris provider.
	ErrNoEphemeris = errors.New("skybrightness: moonlight needs an ephemeris provider in the scene")
)

// ScatteredMoonlight is the moonlight [Component]: sunlight reflected by the
// Moon and scattered once by the atmosphere into the line of sight.
//
//   - Lunar reflectance: ROLO model 311g, Kieffer & Stone (2005) Eq. 10,
//     via [magnitude.ROLOReflectance].
//   - Atmospheric scattering: molecular and aerosol single scattering,
//     using atmosphere's Rayleigh optical depth and combined phase
//     function, both after Winkler (2022) and Bucholtz (1995).
//   - Radiative transfer: [atmosphere.SingleScatteredRadiance], corrected for
//     higher scattering orders by [atmosphere.MultipleScatteringFactor].
//
// The name says scattered because that is the whole quantity: direct
// moonlight is not sky brightness, and what makes the sky bright near a
// bright Moon is the fraction of that light redirected into the observer's
// line of sight by air molecules and aerosols.
//
// This is deliberately NOT Krisciunas & Schaefer (1991). That model is a
// V-band fit and cannot answer a spectral question; reproducing a correct V
// magnitude from a wrong spectrum is exactly the failure mode this module
// exists to avoid.
//
// A value is safe for concurrent use. It caches the per-scene geometry —
// which does not depend on the viewing direction — behind a read-write
// lock, so a full-sky evaluation computes the Moon's position once rather
// than once per direction.
type ScatteredMoonlight struct {
	solar []float64

	mu     sync.RWMutex
	cached *moonGeometry

	// scratch holds the two working buffers a single direction needs: the
	// per-band scattered radiance and its resampling onto the caller's
	// grid. The Component contract forbids allocating per call, and a
	// full-sky evaluation runs this on the order of 10^4 times.
	scratch sync.Pool
}

// moonScratch is one direction's working space.
type moonScratch struct {
	bands []float64
	grid  []float64
}

// moonGeometry is everything about a scene that does not vary with the
// viewing direction.
type moonGeometry struct {
	observer *coord.Geodetic
	at       time.Time

	direction  coord.AltAz
	airmass    float64
	phaseAngle angle.Angle

	// ozoneAirmass is the Moon's beam's path through the ozone layer, which
	// it crosses before it scatters (see ozoneTransmission).
	ozoneAirmass float64

	// irradiance is the lunar spectral irradiance at the observer on the
	// 32 ROLO bands, W m^-2 nm^-1.
	irradiance []float64

	// extrapolated records that the phase angle fell outside ROLO's
	// fitted range.
	extrapolated bool

	// aboveHorizon is false when the Moon contributes nothing.
	aboveHorizon bool

	// refraction and ephemeris complete the cache key. The direction, both
	// airmasses and aboveHorizon went through the one, and every position
	// came from the other, so a scene that changes either must rebuild
	// this (#945).
	refraction atmosphere.Refraction
	ephemeris  eph.Provider
}

// NewScatteredMoonlight builds the moonlight component from the solar
// spectral irradiance at 1 AU, sampled at [magnitude.ROLOBands] and given in
// W m^-2 nm^-1.
//
// The solar spectrum is required rather than defaulted. This package ships
// no solar irradiance reference, and the choice between them — Kurucz,
// Thuillier, TSIS-1 HSRS, whichever the caller's calibration chain already
// uses — moves the absolute lunar irradiance by more than the ROLO model's
// own accuracy at some wavelengths. It travels into the provenance record.
func NewScatteredMoonlight(solarSpectrum []float64) (*ScatteredMoonlight, error) {
	bands := magnitude.ROLOBands()

	if len(solarSpectrum) != len(bands) {
		return nil, fmt.Errorf("%w: got %d values, want %d",
			ErrNoSolarSpectrum, len(solarSpectrum), len(bands))
	}

	for i, v := range solarSpectrum {
		// An infinite band was accepted, and lit the sky with it (#1038).
		if v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, fmt.Errorf("%w: band %d (%v nm) is %g",
				ErrNoSolarSpectrum, i, bands[i], v)
		}
	}

	m := &ScatteredMoonlight{solar: append([]float64(nil), solarSpectrum...)}
	m.scratch.New = func() any { return &moonScratch{bands: make([]float64, len(bands))} }

	return m, nil
}

// ID implements [Component].
func (m *ScatteredMoonlight) ID() ComponentID { return Moonlight }

// AddRadiance implements [Component].
func (m *ScatteredMoonlight) AddRadiance(
	_ context.Context,
	dst SpectralRadiance,
	grid unit.SpectralGrid,
	dir coord.AltAz,
	scene *Scene,
) (Contribution, error) {
	if err := scene.Validate(); err != nil {
		return Contribution{}, err
	}

	if len(dst) != grid.Len() {
		return Contribution{}, fmt.Errorf("%w: %d destination slots, grid has %d",
			unit.ErrGridMismatch, len(dst), grid.Len())
	}

	geom, err := m.geometry(scene)
	if err != nil {
		return Contribution{}, err
	}

	flags := ApproximateMultipleScattering
	if geom.extrapolated {
		flags |= ExtrapolatedModel
	}

	// Below the horizon the Moon illuminates nothing the observer can see,
	// and above the horizon a line of sight below it is looking at ground.
	if !geom.aboveHorizon || dir.Alt() <= 0 {
		return Contribution{Flags: flags}, nil
	}

	viewAirmass, err := atmosphere.Airmass(dir.Alt())
	if err != nil {
		return Contribution{}, fmt.Errorf("skybrightness: moonlight: view airmass: %w", err)
	}

	// The scattering angle is the angle between the direction the light was
	// traveling and the direction it travels after scattering, which for a
	// source at geom.direction seen along dir is the separation between the
	// two lines of sight.
	scatter := angle.Acos(clamp(geom.direction.ToUnitVector().Dot(dir.ToUnitVector()), -1, 1))

	pressure, _ := scene.Atmosphere.Surface()
	aerosol := scene.Atmosphere.Aerosol()

	bands := magnitude.ROLOBands()

	scratch, _ := m.scratch.Get().(*moonScratch)
	defer m.scratch.Put(scratch)

	if cap(scratch.grid) < grid.Len() {
		scratch.grid = make([]float64, grid.Len())
	}

	scattered, resampled := scratch.bands, scratch.grid[:grid.Len()]

	clear(scattered)

	for i, lambda := range bands {
		if geom.irradiance[i] <= 0 {
			continue
		}

		rayleigh, err := atmosphere.RayleighOpticalDepth(lambda, pressure)
		if err != nil {
			return Contribution{}, fmt.Errorf("skybrightness: moonlight: %w", err)
		}

		aer := unit.OpticalDepth(aerosol.TauAt(lambda))

		phase, err := atmosphere.CombinedPhaseFunction(scatter.Radians(),
			rayleigh, aer, float64(aerosol.Asymmetry), atmosphere.RayleighDepolarization)
		if err != nil {
			return Contribution{}, fmt.Errorf("skybrightness: moonlight: %w", err)
		}

		// Aerosol removes light by absorption as well as scattering; the
		// single-scattering albedo is the share that scatters. Molecular
		// extinction at optical wavelengths is scattering outright.
		extinction := rayleigh + aer
		scattering := rayleigh + aer*unit.OpticalDepth(aerosol.SingleScatteringAlbedo)

		l, err := atmosphere.SingleScatteredRadiance(geom.irradiance[i], phase,
			scattering, extinction, geom.airmass, viewAirmass)
		if err != nil {
			return Contribution{}, fmt.Errorf("skybrightness: moonlight: %w", err)
		}

		// Photons scattered twice or more still reach the observer, and
		// single scattering misses them. Winkler (2022) quantifies the
		// shortfall against SAAO measurements as proportional to the
		// molecular optical depth.
		multiple, err := atmosphere.MultipleScatteringFactor(rayleigh)
		if err != nil {
			return Contribution{}, fmt.Errorf("skybrightness: moonlight: %w", err)
		}

		scattered[i] = l * multiple
	}

	// One resample, from the model's own 32 bands onto the caller's grid.
	// Doing it here rather than per band keeps the physics on the grid the
	// coefficients were fitted for.
	if err := grid.Resample(resampled, bands, scattered, 0); err != nil {
		return Contribution{}, fmt.Errorf("skybrightness: moonlight: resample: %w", err)
	}

	// The Moon's beam crosses the ozone layer before it scatters, and the
	// scattered light reaches the observer from below it, so ozone dims the
	// beam along the Moon's own path and not the line of sight. Applied on the
	// caller's grid rather than ROLO's bands, which run past 1000 nm where the
	// cross section is not tabulated.
	var uncertainty spectralUncertainty

	for i := range dst {
		lambda := grid.At(i)

		ozone, err := ozoneTransmission(scene.Atmosphere, lambda, geom.ozoneAirmass)
		if err != nil {
			return Contribution{}, fmt.Errorf("skybrightness: moonlight: %w", err)
		}

		added := resampled[i] * ozone
		dst[i] += added

		relative, err := moonlightRelativeUncertainty(lambda, pressure)
		if err != nil {
			return Contribution{}, fmt.Errorf("skybrightness: moonlight: %w", err)
		}

		uncertainty.add(grid, i, added, relative)
	}

	return uncertainty.contribution(flags, "ROLO absolute scale and the multiple-scattering coefficient"), nil
}

// The two terms of the moonlight's uncertainty that its sources quantify.
//
// ROLO's absolute scale is uncertain by 5 to 10 per cent (Stone & Kieffer
// 2004), and the upper end is taken. The multiple-scattering factor
// 1 + 4.5*tau_R is Winkler's (2022) revision of Noll et al.'s (2012)
// 1 + 2.2*tau_R. Neither paper states an uncertainty for its coefficient, so
// the difference between the two is taken as the factor's.
const (
	roloAbsoluteScale      = 0.10
	nollMultipleScattering = 2.2
)

// roloVelikodskyScale corrects ROLO's absolute scale. Velikodsky et al.
// (2011), Icarus 214, 30, find ROLO's albedo 13 per cent too faint at
// 603 nm. Jones et al. (2013), A&A 560, A91, the moonlight model in ESO's
// sky model, divide the albedo at every wavelength by 0.87, "since there is
// no information about the wavelength dependence for this correction", and
// so does this (#938). It is worth 0.15 mag: against Krisciunas & Schaefer
// (1991)'s measured moonlit sky the component reads 0.19 mag faint with it and
// would read 0.34 without.
const roloVelikodskyScale = 0.87

// moonlightRelativeUncertainty combines the two terms in quadrature at one
// wavelength, under a surface pressure in hPa.
//
// In V that comes to 16 per cent at Paranal's pressure and 18 at sea level,
// below the 0.2 mag, about 20 per cent, Jones et al. (2013) found for a full
// radiative-transfer moonlight model against 141 spectra: the cross-check that
// the two terms are the right size.
func moonlightRelativeUncertainty(lambda unit.WavelengthNM, pressure unit.PressureHPa) (float64, error) {
	rayleigh, err := atmosphere.RayleighOpticalDepth(lambda, pressure)
	if err != nil {
		return 0, fmt.Errorf("uncertainty: %w", err)
	}

	winkler, err := atmosphere.MultipleScatteringFactor(rayleigh)
	if err != nil {
		return 0, fmt.Errorf("uncertainty: %w", err)
	}

	noll := 1 + nollMultipleScattering*float64(rayleigh)

	return math.Hypot(roloAbsoluteScale, (winkler-noll)/winkler), nil
}

// Provenance implements [Component].
func (m *ScatteredMoonlight) Provenance() Provenance {
	return Provenance{
		Model:            "ROLO lunar reflectance with molecular and aerosol single scattering",
		Version:          "311g",
		PrimaryReference: "Kieffer, H.H. & Stone, T.C. (2005), AJ 129, 2887, doi:10.1086/430185",
		SecondaryReferences: []string{
			"Winkler, H. (2022), MNRAS 514, 208, doi:10.1093/mnras/stac1387",
			"Bucholtz, A. (1995), Appl. Opt. 34, 2765",
			"Henyey, L.G. & Greenstein, J.L. (1941), ApJ 93, 70",
			"Pickering, K.A. (2002), DIO 12, 20 (airmass)",
		},
		Equations: "Kieffer & Stone Eq. 10; Winkler Eq. 9, 10, 12, 13; " +
			"single-scattering transfer derived in atmosphere.SingleScatteredRadiance",
		ValidityDomain: "Lunar phase angle 1.55 to 97 degrees; ROLO's 32 bands span " +
			"350 to 2383.6 nm and the model is undefined outside them. Optical " +
			"wavelengths, clear sky, Moon above the horizon.",
		KnownApproximations: []string{
			"Multiple scattering enters as Winkler's broadband empirical factor " +
				"1 + 4.5*tau_R, fitted at one site under low aerosol loading, not as " +
				"a radiative-transfer solution.",
			"Selenographic libration angles are not supplied, costing at most " +
				"0.03 in ln A by Kieffer & Stone Table 5's own accounting.",
			"The selenographic longitude of the Sun is taken as the phase angle " +
				"from the Earth's center, positive before full Moon. That leaves out " +
				"the libration and the Sun's latitude on the Moon: under 0.01 in ln A " +
				"at 554 nm, and up to 0.035 in the near infrared.",
			"ROLO is defined at 32 discrete bands; values between them are a " +
				"linear interpolation and are not reliable across the telluric " +
				"water bands near 943 and 1400 nm.",
			"A homogeneous, plane-parallel atmosphere with airmass in place of " +
				"sec(z); no cloud, no ground reflection.",
		},
		ExpectedAccuracy: "ROLO's absolute scale is uncertain by 5-10% (Stone & Kieffer " +
			"2004), and the multiple-scattering coefficient by the factor of two " +
			"between Noll et al. (2012) and Winkler (2022); together 16-18% in V, " +
			"which the uncertainty budget carries. Velikodsky et al. (2011) find " +
			"ROLO 13% faint at 603 nm, and the albedo is divided by 0.87 at every " +
			"wavelength, as Jones et al. (2013) do. The solar spectrum the caller " +
			"supplies carries its own uncertainty, which is not included. Measured " +
			"against Krisciunas & Schaefer (1991) Table 1, ten moonlit-sky V " +
			"measurements at Mauna Kea, the component reads 0.19 mag faint on " +
			"average in V with the CALSPEC solar spectrum, within that budget " +
			"(#938).",
	}
}

// geometry returns the direction-independent part of the calculation,
// recomputing it only when the scene changes.
func (m *ScatteredMoonlight) geometry(scene *Scene) (*moonGeometry, error) {
	m.mu.RLock()
	cached := m.cached
	m.mu.RUnlock()

	if cached.matches(scene) {
		return cached, nil
	}

	fresh, err := m.computeGeometry(scene)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	m.cached = fresh
	m.mu.Unlock()

	return fresh, nil
}

// matches reports whether this geometry was computed for the given scene.
func (g *moonGeometry) matches(scene *Scene) bool {
	return g != nil && g.at.Equal(scene.Time) && g.observer == scene.Observer &&
		sameRefraction(g.refraction, scene.Atmosphere.Refraction()) &&
		sameProvider(g.ephemeris, scene.Ephemeris)
}

// computeGeometry resolves the Moon's position, phase and irradiance.
func (m *ScatteredMoonlight) computeGeometry(scene *Scene) (*moonGeometry, error) {
	if scene.Ephemeris == nil {
		return nil, ErrNoEphemeris
	}

	at := epoch.FromGo(scene.Time)

	in := eph.At(scene.Ephemeris, at)

	moon, err := in.Geometric(eph.Moon, eph.Earth)
	if err != nil {
		return nil, fmt.Errorf("skybrightness: moonlight: moon state: %w", err)
	}

	sun, err := in.Geometric(eph.Sun, eph.Earth)
	if err != nil {
		return nil, fmt.Errorf("skybrightness: moonlight: sun state: %w", err)
	}

	// The Moon where the site sees it: its apparent place seen from the site
	// itself, in SOFA's order (#840). It used to be placed from the Earth's
	// center, as a star is, which put it up to its horizontal parallax, about
	// 0.95 degrees, above where the site sees it: a Moon at 9.2 degrees was
	// charged 5.50 airmasses instead of 6.02, and one just below the site's
	// horizon lit its sky (#646).
	ctx, err := coord.NewContext(at, scene.Observer, scene.Atmosphere.Refraction())
	if err != nil {
		return nil, fmt.Errorf("skybrightness: moonlight: %w", err)
	}

	apparent, err := in.Apparent(eph.Moon, eph.Site(ctx))
	if err != nil {
		return nil, fmt.Errorf("skybrightness: moonlight: moon apparent state: %w", err)
	}

	altaz := ctx.TopocentricToObserved(apparent.Pos)

	geom := &moonGeometry{
		observer:     scene.Observer,
		at:           scene.Time,
		refraction:   scene.Atmosphere.Refraction(),
		ephemeris:    scene.Ephemeris,
		direction:    altaz,
		aboveHorizon: altaz.Alt() > 0,
		irradiance:   make([]float64, len(magnitude.ROLOBands())),
	}

	if !geom.aboveHorizon {
		return geom, nil
	}

	geom.airmass, err = atmosphere.Airmass(altaz.Alt())
	if err != nil {
		return nil, fmt.Errorf("skybrightness: moonlight: moon airmass: %w", err)
	}

	geom.ozoneAirmass, err = atmosphere.OzoneAirmass(altaz.Alt())
	if err != nil {
		return nil, fmt.Errorf("skybrightness: moonlight: moon ozone airmass: %w", err)
	}

	// The phase angle is the observation's, at the Moon between the Sun and
	// the site, which differs from the Earth's center's by up to the same
	// parallax. The Sun's selenographic longitude is measured from the mean
	// sub-Earth point, so it stays the Earth's center's.
	geom.phaseAngle = phaseAngleAt(moon.Pos, sun.Pos, ctx.ObsVec())

	reflectance := make([]float64, len(geom.irradiance))

	err = magnitude.ROLOReflectance(reflectance, magnitude.ROLOGeometry{
		PhaseAngle:     geom.phaseAngle,
		SolarLongitude: solarSelenographicLongitude(moon.Pos, sun.Pos, phaseAngleAt(moon.Pos, sun.Pos, vector.Vec3{})),
	})
	if err != nil && !errors.Is(err, magnitude.ErrROLOPhaseRange) {
		return nil, fmt.Errorf("skybrightness: moonlight: %w", err)
	}

	geom.extrapolated = err != nil

	for i := range reflectance {
		reflectance[i] /= roloVelikodskyScale
	}

	// Distances: the Sun-Moon leg in AU, the Moon-observer leg in km.
	//
	// The second is topocentric. An Earth radius is 1.7 per cent of the
	// Moon's distance and irradiance goes as its inverse square, so using the
	// geocentric distance costs up to 3.3 per cent — an observer with the Moon
	// overhead is that much closer to it than the Earth's center is. The
	// correction is one subtraction because coord.Context already computes the
	// observer's geocentric position in ICRS to do its own parallax work.
	//
	// Both vectors are in au, which is the frame ephemeris positions come in;
	// naming that here is what the typed argument then carries.
	sunMoon := unit.AU(moon.Pos.Sub(sun.Pos).Norm())
	topocentric := unit.AU(moon.Pos.Sub(ctx.ObsVec()).Norm())

	if err := magnitude.ROLOIrradiance(geom.irradiance, reflectance, m.solar,
		sunMoon, topocentric); err != nil {
		return nil, fmt.Errorf("skybrightness: moonlight: %w", err)
	}

	return geom, nil
}

// phaseAngleAt returns the Sun-Moon-observer angle from geocentric position
// vectors, the observer's included: the angle at the Moon between the
// directions to the Sun and to the observer. A zero observer is the Earth's
// center.
func phaseAngleAt(moon, sun, observer vector.Vec3) angle.Angle {
	toObserver := observer.Sub(moon)
	toSun := sun.Sub(moon)

	denom := toObserver.Norm() * toSun.Norm()
	if denom == 0 {
		return 0
	}

	return angle.Acos(clamp(toObserver.Dot(toSun)/denom, -1, 1))
}

// solarSelenographicLongitude returns the selenographic longitude of the
// Sun, east positive: positive before full Moon, when the Sun lights the
// Moon's eastern half, and negative after.
//
// Its size is taken as phase, the phase angle from the Earth's center. The
// Moon's prime meridian is the mean sub-Earth point, so the two differ by the
// libration in longitude, up to 8 degrees, and near full Moon by the latitudes
// too, the libration's and the Sun's. That is worth under 0.01 in ln A at
// 554 nm, and up to 0.035 in the near infrared at the crescent end of ROLO's
// range.
//
// The sign is the longitude's own. Kieffer & Stone (2005) write the phase
// angle negative before full Moon, and the longitude was once given that sign
// here, which made the waxing Moon fainter than the waning one at the same
// phase angle. Their measurements have it brighter (Figure 6), as Eq. 10 does
// with this sign. Figure 7 is no guide: its curves are Eq. 10 with the
// longitude negative before full Moon, against the measurements in Figure 6.
//
// Waxing is read from the sense of the Sun-to-Moon rotation about the
// celestial pole, which agrees with the ecliptic pole except where the two
// bodies are nearly aligned: near full Moon, where the longitude is near zero
// and its sign matters little, and near new Moon, which is far outside ROLO's
// validity range.
func solarSelenographicLongitude(moon, sun vector.Vec3, phase angle.Angle) angle.Angle {
	if sun.Cross(moon).Z > 0 {
		return phase // Moon east of the Sun: waxing
	}

	return -phase
}

// clamp confines v to [lo, hi].
func clamp(v, lo, hi float64) float64 {
	return math.Max(lo, math.Min(hi, v))
}
