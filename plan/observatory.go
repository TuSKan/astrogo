package plan

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/atmosphere"
	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/remote"
	"github.com/TuSKan/astrogo/unit"
)

// Site represents a physical observing location.
// Sites are immutable by convention.
type Site struct {
	location       *coord.Geodetic
	timeZone       *time.Location
	name           string
	mpcCode        string
	aliases        []string
	horizon        angle.Angle
	horizonProfile HorizonProfile

	// horizonAir is the air the rise and set horizon refracts through, or
	// nil for the almanacs' fixed 34′; see WithHorizonRefraction.
	horizonAir *atmosphere.Refraction

	// horizonHeight is the observer's height above the visible horizon, which
	// the rise and set horizon dips by; zero, the default, is no dip. See
	// WithHorizonHeight.
	horizonHeight unit.Length
}

// HorizonProfile computes the local horizon elevation limit at a given
// azimuth, for a site whose sky isn't uniformly clear down to a single
// scalar Horizon() — "my east horizon is blocked to 30° by a ridge, west
// is open to the flat scalar limit." azimuth is measured from North,
// increasing eastward, matching this package's existing azimuth
// convention.
//
// [Horizon] is the constraint that consumes it, gating visibility per
// azimuth — the case a scalar threshold cannot express. RiseSetThreshold and
// friends use HorizonDip, the dip of a horizon the observer looks down on
// (WithHorizonHeight), which is a different quantity. Set a profile via
// WithHorizonProfile; Site.HorizonAt
// falls back to the scalar Horizon() when none is set, so a site nobody has
// surveyed still answers.
//
// NaN says that no horizon is known at that azimuth, and [Horizon] fails a
// target there with [Result.Unknown] set.
type HorizonProfile func(azimuth angle.Angle) angle.Angle

// KnownSiteNames returns the display names of every entry in the built-in
// site list, sorted, for a caller that wants to offer a choice rather than
// look one up.
//
// The registry behind it is unexported. Handing callers the map itself would
// make the list process-wide mutable state: one package deleting or
// replacing an entry would change what every other caller in the binary
// sees, which is a reproducibility and test-isolation problem rather than a
// race one. Use [NewKnownSite] to resolve a name — it accepts aliases and is
// case- and space-insensitive.
func KnownSiteNames() []string {
	out := make([]string, 0, len(knownSites))

	for _, s := range knownSites {
		out = append(out, s.name)
	}

	slices.Sort(out)

	return out
}

// knownSites maps a modest, defensible starter list of well-known observing
// sites (not an exhaustive observatory database) to fully-built *Site
// values, keyed by a lowercase/underscore slug. Coordinates and elevations
// are the published geodetic values from each site's own Wikipedia
// infobox, cross-checked against the IAU Minor Planet Center's own
// observatory code list (https://minorplanetcenter.net/iau/lists/ObsCodesF.html)
// where a code is set. A caller needing survey-grade precision for their
// own site should always supply their own measured coordinates via
// NewSite — this table is a convenience for "somewhere near Mauna Kea,"
// not a substitute for that. Callers reach it through KnownSiteNames and
// NewKnownSite.
var knownSites = map[string]knownSite{
	"greenwich": known(Site{
		name:     "Greenwich",
		location: coord.MustGeodetic(angle.LatDeg(51.4772), angle.Longitude{}, 45),
		mpcCode:  "000",
		aliases:  []string{"Royal Observatory"},
		horizon:  angle.Zero(),
	}, "Europe/London"),
	"mauna_kea": known(Site{
		name:     "Mauna Kea",
		location: coord.MustGeodetic(angle.LatDeg(19.8263), angle.LonDeg(-155.47441), 4145),
		mpcCode:  "568",
		aliases:  []string{"Keck", "W. M. Keck Observatory"},
		horizon:  angle.Zero(),
	}, "Pacific/Honolulu"),
	"paranal": known(Site{
		name:     "Paranal",
		location: coord.MustGeodetic(angle.LatDeg(-24.62722), angle.LonDeg(-70.40417), 2635),
		mpcCode:  "309",
		aliases:  []string{"VLT", "Cerro Paranal", "Very Large Telescope"},
		horizon:  angle.Zero(),
	}, "America/Santiago"),
	"la_palma": known(Site{
		name:     "La Palma",
		location: coord.MustGeodetic(angle.LatDeg(28.7636), angle.LonDeg(-17.8947), 2396),
		mpcCode:  "950",
		aliases:  []string{"Roque de los Muchachos", "ORM"},
		horizon:  angle.Zero(),
	}, "Atlantic/Canary"),
	"cerro_tololo": known(Site{
		name:     "Cerro Tololo",
		location: coord.MustGeodetic(angle.LatDeg(-30.16917), angle.LonDeg(-70.80639), 2207),
		mpcCode:  "807",
		aliases:  []string{"CTIO"},
		horizon:  angle.Zero(),
	}, "America/Santiago"),
	"kitt_peak": known(Site{
		name:     "Kitt Peak",
		location: coord.MustGeodetic(angle.LatDeg(31.9583), angle.LonDeg(-111.5967), 2096),
		mpcCode:  "695",
		aliases:  []string{"KPNO"},
		horizon:  angle.Zero(),
	}, "America/Phoenix"),
	"la_silla": known(Site{
		name:     "La Silla",
		location: coord.MustGeodetic(angle.LatDeg(-29.2575), angle.LonDeg(-70.7375), 2400),
		mpcCode:  "809",
		aliases:  []string{"ESO La Silla"},
		horizon:  angle.Zero(),
	}, "America/Santiago"),
	"siding_spring": known(Site{
		name:     "Siding Spring",
		location: coord.MustGeodetic(angle.LatDeg(-31.27333), angle.LonDeg(149.06444), 1165),
		mpcCode:  "413",
		aliases:  []string{"SSO"},
		horizon:  angle.Zero(),
	}, "Australia/Sydney"),
	"palomar": known(Site{
		name:     "Palomar",
		location: coord.MustGeodetic(angle.LatDeg(33.3564), angle.LonDeg(-116.865), 1712),
		mpcCode:  "675",
		aliases:  []string{"Palomar Mountain", "Palomar Observatory"},
		horizon:  angle.Zero(),
	}, "America/Los_Angeles"),
	"cerro_pachon": known(Site{
		name:     "Cerro Pachón",
		location: coord.MustGeodetic(angle.LatDeg(-30.24464), angle.LonDeg(-70.74942), 2647),
		mpcCode:  "X05",
		aliases:  []string{"Rubin Observatory", "Vera C. Rubin Observatory", "LSST"},
		horizon:  angle.Zero(),
	}, "America/Santiago"),
}

// normalizeSiteName lowercases and replaces spaces with underscores so lookups match
// "Mauna Kea", "mauna kea", and "MaunaKea" alike.
func normalizeSiteName(s string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), " ", "_"))
}

// lookupKnownSite finds a knownSites entry by its map key (the normalized
// form of its Name) or any Alias, case- and space-insensitive.
func lookupKnownSite(name string) (knownSite, bool) {
	want := normalizeSiteName(name)

	if s, ok := knownSites[want]; ok {
		return s, true
	}

	for _, s := range knownSites {
		// The site's own display name, before its aliases.
		//
		// It used to be checked only via the map key, which works for every
		// site whose name happens to normalize to that key and fails for the
		// one that does not: "Cerro Pachón" normalizes to "cerro_pachón"
		// while its key is "cerro_pachon", so the name astrogo prints for
		// that site was a name astrogo could not resolve. Found by
		// KnownSiteNames, which made the round trip testable.
		if normalizeSiteName(s.name) == want {
			return s, true
		}

		for _, alias := range s.aliases {
			if normalizeSiteName(alias) == want {
				return s, true
			}
		}
	}

	return knownSite{}, false
}

// NewKnownSite looks up name (matched against every built-in site's Name
// and Aliases, case- and space-insensitive; [KnownSiteNames] lists them) and
// returns its *Site, or ErrUnknownSite if no entry matches. Every call for
// one site returns the same *Site.
//
// The site's time zone comes from the host's zone database, and the error
// loading it is returned: a Windows machine without Go installed, or a
// minimal container, has none. A program that must run there imports
// time/tzdata.
//
// A caller wanting a variant (a different horizon, time zone, ...) chains
// the returned Site's own WithHorizon/WithTimeZone rather than have
// NewKnownSite rebuild one, since those already do exactly that without
// duplicating this lookup's logic.
func NewKnownSite(name string) (*Site, error) {
	k, ok := lookupKnownSite(name)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownSite, name)
	}

	return k.site()
}

// knownSite is a built-in site whose time zone is named, not yet loaded.
// Loading one reads the host's zone database, which may be absent, and at
// package initialization that failure would have no caller to go to.
type knownSite struct {
	Site

	// site returns the Site with its time zone, built on the first call;
	// every call after returns that call's *Site, or its error.
	site func() (*Site, error)
}

// known is the knownSites entry for s, in the IANA time zone named zone.
func known(s Site, zone string) knownSite {
	return knownSite{
		Site: s,
		site: sync.OnceValues(func() (*Site, error) {
			tz, err := time.LoadLocation(zone)
			if err != nil {
				return nil, fmt.Errorf("plan: time zone of known site %q: %w", s.name, err)
			}

			built := s
			built.timeZone = tz

			return &built, nil
		}),
	}
}

// SiteOption configures optional NewSite parameters.
type SiteOption func(*Site)

// WithHorizon sets the site's local horizon limit (e.g., 0 deg for ideal,
// 20 deg for trees/hills). Defaults to angle.Zero() if omitted.
func WithHorizon(h angle.Angle) SiteOption {
	return func(s *Site) { s.horizon = h }
}

// WithHorizonProfile sets a per-azimuth horizon profile, consulted by
// Site.HorizonAt in preference to the scalar Horizon() wherever it's set.
// A nil profile (the default) makes HorizonAt fall back to Horizon() for
// every azimuth. See HorizonProfile's doc comment for the current
// (additive-only) scope.
func WithHorizonProfile(p HorizonProfile) SiteOption {
	return func(s *Site) { s.horizonProfile = p }
}

// WithHorizonRefraction sets the air whose refraction lifts a body onto the
// rise and set horizon, in place of the almanacs' fixed 34′: the pressure,
// temperature and wavelength of the air along the horizon, and its model, nil
// for the default, which is Bennett-NA there. A zero pressure is no
// refraction, and the horizon is then the dip alone.
//
// It is the air the line of sight grazes, which is not always the site's.
// From a summit over the sea it is the air near the water, which refracts
// about as the almanacs assume, not the summit's thin air, which refracts
// much less; over a land horizon near the site's own height it is the site's
// air, [Site.Refraction] or measured values.
//
// The refraction is taken at 0° of apparent altitude and added to any dip
// ([WithHorizonHeight]), as the almanacs add their 34′ (see
// [Site.RiseSetThreshold]). At 10 °C and
// 1010 hPa it is 33.8′. Observed horizon refraction varies from night to
// night by more than any of this corrects: against timed sunrises and
// sunsets no model predicts a rise or set better than about 2 minutes
// (Wilson 2018), and none here claims to.
func WithHorizonRefraction(air atmosphere.Refraction) SiteOption {
	return func(s *Site) { s.horizonAir = &air }
}

// WithHorizonHeight sets the observer's height above the visible horizon,
// from which the rise and set horizon dips by 1.76′·√h ([Site.HorizonDip]):
// the height of a summit or a ship's deck above the sea it looks out over,
// or of a mountain above the plain it overlooks. Without it there is no dip,
// as USNO and the almanacs assume.
//
// It is not the site's height above the ellipsoid. A city on a plateau looks
// out on the plateau, not down on a horizon 1,600 m below: a dip from
// Denver's height above the ellipsoid would rise the Sun 7.1 minutes before
// USNO does. A site that does look down on a sea or a plain from its own
// height passes that height.
func WithHorizonHeight(h unit.Length) SiteOption {
	return func(s *Site) { s.horizonHeight = h }
}

// WithTimeZone sets the site's local time zone. Defaults to UTC if omitted
// (see Site.TimeZone).
func WithTimeZone(tz *time.Location) SiteOption {
	return func(s *Site) { s.timeZone = tz }
}

// WithMPCCode sets the site's IAU Minor Planet Center observatory code
// (e.g. "568" for Mauna Kea). Purely informational metadata — see
// Site.MPCCode's doc comment for why it doesn't participate in Equal.
func WithMPCCode(code string) SiteOption {
	return func(s *Site) { s.mpcCode = code }
}

// WithSiteAliases sets additional names this site is known by (e.g. "Keck" for
// Mauna Kea). Purely informational metadata — see Site.Aliases' doc
// comment for why it doesn't participate in Equal.
func WithSiteAliases(aliases ...string) SiteOption {
	return func(s *Site) { s.aliases = aliases }
}

// NewSite creates an observing site named name at latitude lat, longitude
// lon and height above the WGS84 ellipsoid. The location must be one
// [coord.NewGeodetic] accepts, and its error is returned otherwise:
//
//	site, err := plan.NewSite("Quinta Calixto",
//		angle.LatDeg(-22.528478), angle.LonDeg(-46.473002), unit.Meters(835.05))
//
// opts are optional parameters: see WithHorizon, WithHorizonProfile,
// WithHorizonRefraction, WithHorizonHeight, WithTimeZone, WithMPCCode, and
// WithSiteAliases.
func NewSite(name string, lat angle.Latitude, lon angle.Longitude, height unit.Length, opts ...SiteOption) (*Site, error) {
	loc, err := coord.NewGeodetic(lat, lon, height)
	if err != nil {
		return nil, fmt.Errorf("plan: site %q: %w", name, err)
	}

	s := &Site{
		name:     name,
		location: loc,
		horizon:  angle.Zero(),
	}

	for _, opt := range opts {
		opt(s)
	}

	if err := checkHorizon(s.horizon); err != nil {
		return nil, err
	}

	// A height above the horizon that is not a length would dip every rise
	// and set by NaN, or by a negative amount, without an error.
	if h := s.horizonHeight.Meters(); math.IsNaN(h) || math.IsInf(h, 0) || h < 0 {
		return nil, fmt.Errorf("%w: %v", ErrInvalidHorizonHeight, s.horizonHeight)
	}

	// A NaN temperature in the horizon air moved every rise and set by
	// refracting as −150 °C, SOFA's clamp of it (#903).
	if s.horizonAir != nil {
		if err := s.horizonAir.Validate(); err != nil {
			return nil, fmt.Errorf("plan: site %q horizon refraction: %w", name, err)
		}
	}

	return s, nil
}

// geocodeResult is one row of a Nominatim /search response — only the
// fields NewSiteFromAddress uses are decoded.
type geocodeResult struct {
	Lat string `json:"lat"`
	Lon string `json:"lon"`
}

// elevationResponse is an Open-Elevation /lookup response — only the
// field NewSiteFromAddress uses is decoded.
type elevationResponse struct {
	Results []struct {
		Elevation float64 `json:"elevation"`
	} `json:"results"`
}

// NewSiteFromAddress builds a Site by geocoding a free-text address (e.g.
// "Quinta Calixto, Extrema, MG, Brazil") via OpenStreetMap's Nominatim API
// (remote.Nominatim) — for when a site's coordinates aren't already known.
// Nominatim doesn't report elevation, so the
// resolved latitude/longitude is then looked up against the Open-Elevation
// API (remote.OpenElevation) to fill in height above sea level. Like every
// other remote.KindAPI endpoint, both are reachable by default; disable
// one with remote.DisableEndpoint or remote.SetOffline(true) if that's
// undesired — a caller who already knows a site's coordinates and height
// builds it with [NewSite], which needs neither.
func NewSiteFromAddress(ctx context.Context, name, address string, opts ...SiteOption) (*Site, error) {
	lat, lon, err := geocodeAddress(ctx, address)
	if err != nil {
		return nil, err
	}

	heightMeters, err := lookupElevation(ctx, lat, lon)
	if err != nil {
		return nil, err
	}

	return NewSite(name, angle.LatDeg(lat), angle.LonDeg(lon), unit.Meters(heightMeters), opts...)
}

// geocodeAddress resolves address to decimal-degree latitude/longitude via
// the Nominatim API (remote.Nominatim).
func geocodeAddress(ctx context.Context, address string) (lat, lon float64, err error) {
	client := remote.Default()

	q := url.Values{}
	q.Set("q", address)
	q.Set("format", "json")
	q.Set("limit", "1")

	var results []geocodeResult
	if err := client.GetJSON(ctx, remote.Nominatim, "", q, &results); err != nil {
		return 0, 0, fmt.Errorf("plan: geocode %q: %w", address, err)
	}

	if len(results) == 0 {
		return 0, 0, fmt.Errorf("%w: %q", ErrGeocodeNoResult, address)
	}

	lat, err = strconv.ParseFloat(results[0].Lat, 64)
	if err != nil {
		return 0, 0, fmt.Errorf("plan: geocode %q: parse latitude: %w", address, err)
	}

	lon, err = strconv.ParseFloat(results[0].Lon, 64)
	if err != nil {
		return 0, 0, fmt.Errorf("plan: geocode %q: parse longitude: %w", address, err)
	}

	return lat, lon, nil
}

// lookupElevation resolves a latitude/longitude to a height above sea
// level (meters) via the Open-Elevation API (remote.OpenElevation).
func lookupElevation(ctx context.Context, lat, lon float64) (float64, error) {
	client := remote.Default()

	q := url.Values{}
	q.Set("locations", fmt.Sprintf("%.6f,%.6f", lat, lon))

	var resp elevationResponse
	if err := client.GetJSON(ctx, remote.OpenElevation, "", q, &resp); err != nil {
		return 0, fmt.Errorf("plan: elevation lookup (%.6f,%.6f): %w", lat, lon, err)
	}

	if len(resp.Results) == 0 {
		return 0, fmt.Errorf("%w: elevation (%.6f,%.6f)", ErrGeocodeNoResult, lat, lon)
	}

	return resp.Results[0].Elevation, nil
}

// Name returns the site's human-readable name.
func (s *Site) Name() string { return s.name }

// Location returns the site's geodetic location.
func (s *Site) Location() *coord.Geodetic { return s.location }

// Horizon returns the local horizon elevation limit.
func (s *Site) Horizon() angle.Angle { return s.horizon }

// HorizonProfile returns the site's per-azimuth horizon profile, or nil if
// none was set via WithHorizonProfile.
func (s *Site) HorizonProfile() HorizonProfile { return s.horizonProfile }

// HorizonAt returns the local horizon elevation limit at azimuth: the
// profile's value if one is set via WithHorizonProfile, otherwise the
// scalar Horizon() for every azimuth.
func (s *Site) HorizonAt(azimuth angle.Angle) angle.Angle {
	if s.horizonProfile != nil {
		return s.horizonProfile(azimuth)
	}

	return s.horizon
}

// MPCCode returns the site's IAU Minor Planet Center observatory code, or
// "" if none was set. Informational metadata only — see WithMPCCode.
func (s *Site) MPCCode() string { return s.mpcCode }

// Aliases returns a copy of the additional names this site is known by, or
// nil if none were set. Informational metadata only — see WithSiteAliases.
func (s *Site) Aliases() []string {
	if s.aliases == nil {
		return nil
	}

	out := make([]string, len(s.aliases))
	copy(out, s.aliases)

	return out
}

// TimeZone returns the site's local time zone, or UTC if nil.
func (s *Site) TimeZone() *time.Location {
	if s.timeZone == nil {
		return time.UTC
	}

	return s.timeZone
}

// Longitude returns the site's geodetic longitude.
func (s *Site) Longitude() angle.Longitude { return s.location.Lon() }

// Latitude returns the site's geodetic latitude.
func (s *Site) Latitude() angle.Latitude { return s.location.Lat() }

// Height returns the site's height above the reference ellipsoid.
func (s *Site) Height() unit.Length { return s.location.Height() }

// Refraction returns a refraction profile adjusted for the site's elevation
// using the ICAO International Standard Atmosphere barometric formula.
// Pressure and temperature are reduced for altitude; humidity, wavelength,
// and the refraction model are inherited from the sea-level standard.
func (s *Site) Refraction() atmosphere.Refraction {
	return atmosphere.AtAltitude(s.location.Height())
}

// HorizonDip returns the dip of the visible horizon below the level one:
// 1.76′·√h for h the observer's height above that horizon in meters
// ([WithHorizonHeight]), the apparent dip, which includes terrestrial
// refraction (see [atmosphere.HorizonDip]). It is zero unless the site says
// it looks down on its horizon, whatever its height above the ellipsoid; 786
// m above the sea it is 0.82°, where the geometric dip, with no refraction,
// would be 0.90°.
func (s *Site) HorizonDip() angle.Angle {
	return atmosphere.HorizonDip(s.horizonHeight)
}

// standardRefraction is the conventional refraction at the horizon, 34′,
// that USNO and the Astronomical Almanac fold into every rise and set
// threshold, in degrees. It is a fixed convention, not the refraction of the
// air on the night: two almanacs agree on a rise only because both use it.
const standardRefraction = 0.5667

// RiseSetThreshold returns the rise/set altitude threshold for a point
// source (star) at this site:
//
//	alt = −(standard refraction + horizon dip)
//
// the rule [Site.SunRiseSetThreshold] follows, without a semi-diameter. The
// rise/set solver compares it with the geometric altitude, so a point source
// rises when its center is 34′ plus the dip below the geometric horizon:
// when, by convention, refraction lifts it onto the visible one. USNO's
// rise/set definitions and Skyfield's find_risings put a star's horizon at
// the same −34′.
//
// With no dip, the default: −0.5667°, at any height. 786 m above a sea
// horizon ([WithHorizonHeight]): −1.389°.
//
// With [WithHorizonRefraction] the 34′ is instead the refraction of the air
// the site names, here and in the Sun's and Moon's thresholds.
func (s *Site) RiseSetThreshold() angle.Angle {
	return angle.Deg(-s.horizonRefraction() - s.HorizonDip().Degrees())
}

// SunRiseSetThreshold returns the sunrise/sunset altitude threshold.
// The Sun rises when its geometric center is at:
//
//	alt = −(semi-diameter + standard refraction + horizon dip)
//
// This matches the USNO definition (Explanatory Supplement to the
// Astronomical Almanac, §9.311):
//   - Solar semi-diameter: 16' (0.2667°)
//   - Standard atmospheric refraction at horizon: 34' (0.5667°)
//   - Horizon dip: 1.76'√h for h the height above the visible horizon, zero
//     unless [WithHorizonHeight] sets it
//
// Total with no dip: −(16' + 34') = −50' = −0.8333°. With
// [WithHorizonRefraction] the 34' is that air's refraction.
func (s *Site) SunRiseSetThreshold() angle.Angle {
	const sunSemiDiameter = 0.2667 // degrees, ~16 arcmin

	return angle.Deg(-sunSemiDiameter - s.horizonRefraction() - s.HorizonDip().Degrees())
}

// MoonRiseSetThreshold returns the rise/set altitude threshold for the
// Moon's center at its mean semi-diameter, on the convention of
// SunRiseSetThreshold:
//
//	alt = −(mean semi-diameter + standard refraction + horizon dip)
//
// It is the mean, 15.5′. The Moon's semi-diameter follows its distance, from
// 14.7′ to 16.8′, which the topocentric correction in GeocentricToObserved
// does not change: that moves the Moon's center by its parallax. So the
// threshold is off by up to 1.3′, and a moonrise against it by up to 28 s
// at 60°N. [MoonEvents] uses [Site.RiseSetThreshold] with
// [EventSpec.UpperLimb], which takes the semi-diameter at each instant;
// this is for a check at one instant that can carry that error.
func (s *Site) MoonRiseSetThreshold() angle.Angle {
	const moonSemiDiameter = 0.2583 // degrees, ~15.5 arcmin (mean)

	return angle.Deg(-moonSemiDiameter - s.horizonRefraction() - s.HorizonDip().Degrees())
}

// String returns a compact representation of the site, appending the MPC
// code (when set) as a bracketed suffix.
func (s *Site) String() string {
	if s.mpcCode != "" {
		return fmt.Sprintf("Site(%s [%s]: %s, Hor=%s)", s.name, s.mpcCode, s.location, s.horizon)
	}

	return fmt.Sprintf("Site(%s: %s, Hor=%s)", s.name, s.location, s.horizon)
}

// Equal reports whether s and other represent the same observing site
// (same name, location, horizon, and time zone).
//
// MPCCode and Aliases deliberately do NOT participate in this comparison —
// they're informational metadata about which named registry entry (if
// any) a site came from, not part of its physical/observational identity.
// A hand-built Site at Mauna Kea's exact coordinates is the same *site* as
// the registry's Mauna Kea entry even without carrying its MPC code.
// HorizonProfile also does not participate — func values are not
// comparable in Go (a plain == would be a compile error), and there's no
// meaningful equality to define between two arbitrary azimuth→altitude
// functions short of calling both at every azimuth.
//
// Coordinates and horizon are compared with a tolerance of 1e-12 radians
// (~0.2 μas) to avoid false negatives from float64 round-trip drift.
func (s *Site) Equal(other *Site) bool {
	if s == nil || other == nil {
		return s == other
	}

	tzEqual := false
	if s.timeZone == nil && other.timeZone == nil {
		tzEqual = true
	} else if s.timeZone != nil && other.timeZone != nil {
		tzEqual = s.timeZone.String() == other.timeZone.String()
	}

	const eps = 1e-12 // radians, ~0.2 μas

	return s.name == other.name &&
		math.Abs(s.location.Lon().Radians()-other.location.Lon().Radians()) < eps &&
		math.Abs(s.location.Lat().Radians()-other.location.Lat().Radians()) < eps &&
		math.Abs(s.location.Height().Meters()-other.location.Height().Meters()) < eps &&
		math.Abs(s.horizon.Radians()-other.horizon.Radians()) < eps &&
		s.horizonHeight == other.horizonHeight &&
		sameHorizonAir(s.horizonAir, other.horizonAir) &&
		tzEqual
}

// sameHorizonAir reports whether two sites refract their horizons alike. The
// model is compared by type, as skybrightness compares refraction settings:
// every model astrogo ships is a stateless empty struct, and comparing the
// interface directly would panic for a caller's own non-comparable one.
func sameHorizonAir(a, b *atmosphere.Refraction) bool {
	if a == nil || b == nil {
		return a == b
	}

	if a.Pressure != b.Pressure || a.Temperature != b.Temperature ||
		a.Humidity != b.Humidity || a.Wavelength != b.Wavelength {
		return false
	}

	return reflect.TypeOf(a.Model) == reflect.TypeOf(b.Model)
}

// WithHorizon returns a copy of s with the given horizon limit, or
// [ErrInvalidHorizon] for one below -90° or above 90°.
func (s *Site) WithHorizon(h angle.Angle) (*Site, error) {
	if err := checkHorizon(h); err != nil {
		return nil, err
	}

	site := s.clone()
	site.horizon = h

	return site, nil
}

// WithTimeZone returns a copy of s with the given time zone.
func (s *Site) WithTimeZone(tz *time.Location) *Site {
	site := s.clone()
	site.timeZone = tz

	return site
}

// LocalSiderealTime returns the Local Apparent Sidereal Time (LAST) at the
// observer's location for the given time.
//
// LAST = GAST + east longitude
//
// It uses the IAU 2006 GAST model (Gst06a).
// Returns an error if IERS EOP data is unavailable for the UT1 conversion.
func (s *Site) LocalSiderealTime(t epoch.Time) (angle.Angle, error) {
	gast, err := t.GAST()
	if err != nil {
		return angle.Zero(), fmt.Errorf("LocalSiderealTime: %w", err)
	}

	lst := gast.Radians() + s.location.Lon().Radians()
	// Normalize to [0, 2π)
	lst = math.Mod(lst, 2*math.Pi)
	if lst < 0 {
		lst += 2 * math.Pi
	}

	return angle.Rad(lst), nil
}

// clone returns a copy of s, for a With method to change one field of. It
// copies the struct whole rather than field by field, so a field added to Site
// is carried without being named here. The location and the aliases are the
// copy's own, since a caller can write to the location [Site.Location] returns.
func (s *Site) clone() *Site {
	site := *s
	site.aliases = s.Aliases()

	if s.location != nil {
		location := *s.location
		site.location = &location
	}

	return &site
}

// horizonRefraction is the refraction at the horizon the rise and set
// thresholds use, in degrees: the almanacs' 34′, or with
// WithHorizonRefraction, that air's refraction at 0° of apparent altitude.
func (s *Site) horizonRefraction() float64 {
	if s.horizonAir == nil {
		return standardRefraction
	}

	return s.horizonAir.RefractFromApparent(angle.Zero()).Degrees()
}

// checkHorizon returns [ErrInvalidHorizon] for a horizon limit below -90° or
// above 90°.
func checkHorizon(h angle.Angle) error {
	if h.Degrees() < -90 || h.Degrees() > 90 {
		return ErrInvalidHorizon
	}

	return nil
}
