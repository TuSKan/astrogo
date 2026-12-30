package remote

import (
	"os"
	"time"
)

// EndpointID names a remote service astrogo can contact. The set below is
// exhaustive — there are no hidden hosts. Inspect them at runtime with
// Endpoints.
type EndpointID string

// All remote services astrogo can contact.
const (
	// IERSFinals2000A is the IERS Earth-orientation-parameters directory
	// serving finals2000A.all (~3.7 MB), used by time for DUT1 and polar
	// motion.
	IERSFinals2000A EndpointID = "iers.finals2000A"

	// IERSTimescales is the IERS Data Center timescale web service, which
	// answers ΔAT (TAI−UTC) at a given instant.
	//
	// Used only as a validation oracle, never at runtime. It is a point
	// query rather than a table, so a conversion would cost a network
	// round-trip and could not work offline — but it is IERS's own answer
	// rather than a republication, which makes it the one reference that
	// does not share ancestry with gofa's table, NAIF's kernel and
	// finals2000A. See internal/metrology's Reference.SharedAncestor for
	// why that distinction is worth an endpoint.
	IERSTimescales EndpointID = "iers.timescales"

	// NAIFSPK is NASA NAIF's generic-kernels SPK directory, from which
	// ephemeris/jpl downloads planetary ephemeris kernels. Sizes vary
	// widely: de440s ~32 MB, de440/de442 ~115 MB, de441 parts multi-GB.
	NAIFSPK EndpointID = "naif.spk"

	// NAIFLSK is NASA NAIF's generic-kernels directory for the leap-second
	// kernel (naif0012.tls, ~5 KB) required by ephemeris/jpl.
	NAIFLSK EndpointID = "naif.lsk"

	// NAIFPCK is NASA NAIF's generic-kernels directory for planetary
	// constants kernels — body mass parameters, radii and orientation
	// poles, as text (.tpc) rather than binary.
	//
	// A separate endpoint from NAIFLSK despite sharing a URL root, because
	// the registry is what a reader consults to see what a package fetches
	// and why; a leap-second endpoint quietly serving mass parameters
	// answers that question wrongly.
	NAIFPCK EndpointID = "naif.pck"

	// JPLHorizons is the JPL Horizons API used for small-body name
	// resolution (catalog/horizons) — small text responses only. Kernel
	// generation is a separate endpoint; see JPLHorizonsSPK.
	JPLHorizons EndpointID = "jpl.horizons"

	// JPLHorizonsSPK is the same JPL Horizons service used to generate a
	// small-body SPK kernel, which arrives base64-encoded inside the JSON
	// response (KB-MB). It is registered separately from JPLHorizons so the
	// download policy is asked about kernel generation without also being
	// asked about name resolution, which is not a download.
	JPLHorizonsSPK EndpointID = "jpl.horizons.spk"

	// JPLSBDB is the JPL Small-Body Database identify API (catalog/sbdb) —
	// resolves one object by name/designation.
	JPLSBDB EndpointID = "jpl.sbdb"

	// JPLSBDBQuery is JPL's separate SBDB query API (catalog/sbdb): bulk
	// enumeration of asteroids/comets matching a filter, distinct from
	// JPLSBDB's single-object identify endpoint.
	JPLSBDBQuery EndpointID = "jpl.sbdb.query"

	// SIMBAD is the CDS SIMBAD TAP service (catalog/simbad).
	SIMBAD EndpointID = "cds.simbad"

	// VizieR is the CDS VizieR TAP service (catalog/vizier).
	VizieR EndpointID = "cds.vizier"

	// GaiaTAP is ESA's Gaia archive TAP service (catalog/gaia).
	GaiaTAP EndpointID = "esa.gaia"

	// GaiaDataLink is ESA's Gaia archive data service, which serves each
	// source's DataLink products, its epoch astrometry among them
	// (catalog/gaia).
	GaiaDataLink EndpointID = "esa.gaia.datalink"

	// ESOSkyCalc is ESO's Cerro Paranal Advanced Sky Model service
	// (skybrightness/dataset/airglow).
	//
	// The URL is the directory the service's three operations hang off,
	// because it takes three: a POST that runs the model, a GET that
	// collects the FITS it wrote, and a GET that releases the temporary
	// directory it wrote it into. The last is not optional politeness -
	// skipping it leaves a directory on ESO's server for every request.
	ESOSkyCalc EndpointID = "eso.skycalc"

	// MAST is STScI's MAST invoke API (catalog/mast).
	MAST EndpointID = "stsci.mast"

	// CelesTrak is CelesTrak's GP element-set API (catalog/norad).
	CelesTrak EndpointID = "celestrak.gp"

	// FINK is the FINK broker's ZTF SSOFT API (catalog/fink).
	FINK EndpointID = "fink.ssoft"

	// OpenNGC is the OpenNGC catalog source CSVs on GitHub, pinned to a
	// fixed commit so catalog/openngc's fetch is reproducible.
	OpenNGC EndpointID = "openngc.github"

	// MPCObsCodes is the IAU Minor Planet Center's observatory-code list,
	// used by plan.NewMPCSite to resolve a code to an observing site.
	MPCObsCodes EndpointID = "mpc.obscodes"

	// Nominatim is OpenStreetMap's Nominatim geocoding API, used by
	// plan.NewSiteFromAddress to resolve an address to coordinates.
	Nominatim EndpointID = "osm.nominatim"

	// OpenElevation is the Open-Elevation API, used by
	// plan.NewSiteFromAddress to resolve coordinates to a height above
	// sea level.
	OpenElevation EndpointID = "open-elevation"

	// MPCORB is the IAU Minor Planet Center's orbital-element directory
	// (catalog/mpcorb). The caller names the file, because the useful
	// choice is not the same for everyone: MPCORB.DAT is every numbered
	// and multi-opposition object at 317 MB (94 MB as MPCORB.DAT.gz),
	// while NEA.txt, Distant.txt, PHA.txt and Unusual.txt are
	// single-digit-megabyte cuts of it, and CometEls.txt holds the comets.
	MPCORB EndpointID = "mpc.orb"

	// VIIRSAnnual is lightpollutionmap.info's unauthenticated mirror of
	// NASA's VIIRS annual nighttime-lights composites (Black Marble
	// VNP46A4/VJ146A4, "AllAngle_Composite_Snow_Free"), one raw
	// single-band Float32 GeoTIFF zip per year (viirs_<year>_raw.zip); the
	// caller supplies the year-specific name. Unlike NOAA/EOG's own
	// hosting of the same product, this mirror needs no OAuth2.
	//
	// LICENSE: the source data is CC0 (NASA Black Marble). The mirror asks
	// (lightpollutionmap.info/help.html FAQ 14) that use be credited to
	// "Jurij Stare, www.lightpollutionmap.info" and to "NASA's Black
	// Marble nighttime lights product".
	VIIRSAnnual EndpointID = "lightpollutionmap.viirs"

	// CALSPEC is STScI's composite stellar and solar flux standards, the
	// absolute-flux reference the HST calibration chain is built on. The
	// solar spectrum here is what fixes the absolute scale of every
	// reflected-sunlight model in this library — lunar irradiance and
	// zodiacal light both — so which reference is used is a decision, not
	// a detail.
	CALSPEC EndpointID = "stsci.calspec"

	// MPIMainzCrossSections is the MPI-Mainz UV/VIS Spectral Atlas of gaseous
	// molecules of atmospheric interest (skybrightness/dataset/crosssection).
	MPIMainzCrossSections EndpointID = "mpimainz.uvvis"
)

// OzoneSerdyuchenko223K is the ozone cross-section file this module uses.
//
// The reference, the temperature and the atlas's own version are all in the
// name, which is why the endpoint is not Mutable: a different choice arrives
// under a different name rather than replacing this one. 223 K is the nearest
// measured temperature to the effective temperature of stratospheric ozone;
// see docs/skybrightness.md section 16.
const OzoneSerdyuchenko223K = "Ozone/O3_Serdyuchenko(2014)_223K_213-1100nm(2013 version).txt"

const (

	// IRSADust is NASA/IPAC's Galactic Dust Extinction Service.
	//
	// It serves the 100 micron thermal emission of interstellar dust that the
	// diffuse-galactic-light correlation is fitted against, reprocessed from
	// IRAS, COBE/DIRBE and Planck. Queried per position rather than downloaded
	// whole, which is why skybrightness/dataset/dust fetches and caches the
	// directions a caller asks about.
	IRSADust EndpointID = "irsa.dust"

	// SFDDustMap is the Schlegel, Finkbeiner & Davis (1998) 100 micron
	// all-sky map, as files rather than as a per-position query
	// (skybrightness/dataset/dust).
	//
	// The same data [IRSADust] serves, obtained whole. That service answers
	// one sightline per request in a couple of seconds, which is fine for a
	// handful and is the wrong shape for a sky: an all-sky map at one degree
	// is twenty thousand sightlines, and dust is indexed by galactic
	// direction, so a service with real users converges on querying the whole
	// sky one pixel at a time.
	//
	// It has to be SFD specifically and not a better modern dust product. The
	// diffuse-galactic correlation is fitted against this map, and the
	// 0.8 MJy/sr the model subtracts is this map's own zero-point term, so
	// substituting Planck's thermal-dust maps would quietly invalidate the
	// coefficients.
	//
	// Archived at Harvard Dataverse under doi:10.7910/DVN/EWCNL5. The
	// original Princeton and Berkeley distributions this data was published
	// from are both gone.
	SFDDustMap EndpointID = "sfd.dustmap"

	// SVOFilterProfile is the Spanish Virtual Observatory's Filter Profile
	// Service (skybrightness/dataset/passband).
	//
	// It serves the transmission curve of a named photometric filter along
	// with the two things a passband needs and which cannot be recovered from
	// the curve itself: the detector convention the curve is meant to be
	// integrated under, and the zero point of the magnitude system, in
	// janskys. Both are properties of how the filter was calibrated, so a
	// provider that returned only the curve would leave the caller to guess
	// them.
	SVOFilterProfile EndpointID = "svo.fps"

	// CIELuminosity is the International Commission on Illumination's own
	// dataset store.
	//
	// It serves the CIE luminous efficiency functions - photopic V(lambda)
	// and scotopic V'(lambda) - which are what turn a spectral radiance into
	// a luminance in cd m^-2. Nothing in this module can produce one without
	// them: they are measurements of the human eye and cannot be derived.
	//
	// CIE publishes both as citable datasets under CC BY-SA 4.0, over https:
	// DOI 10.25039/CIE.DS.dktna2s3 (photopic) and 10.25039/CIE.DS.gr6w4b5g
	// (scotopic). CVRL at UCL holds the same values on the same wavelengths,
	// to the last digit, but serves no TLS.
	CIELuminosity EndpointID = "cie.lum"

	// GaiaAIP is the Gaia mirror at Leibniz-Institut für Astrophysik Potsdam.
	//
	// It exists in the registry alongside the ESA archive rather than instead
	// of it. ESA was unreachable for most of a day while this answered in
	// about a second, and it carries tables ESA's own service does not expose
	// in bulk — the Hipparcos crossmatch among them.
	GaiaAIP EndpointID = "aip.gaia"

	// GaiaAIPAsync is the same Gaia@AIP service over its asynchronous
	// endpoint (skybrightness/dataset/starlight).
	//
	// A separate registration rather than a flag, because the two are
	// different protocols over one service: the synchronous endpoint answers
	// in the response body and gives up after about a minute, while this one
	// returns a job to poll and will run for as long as the service allows. A
	// whole-sky aggregation is a GROUP BY over 1.8 billion rows and does not
	// fit in the first, which is what forced the work into 787 chunks before
	// this existed.
	GaiaAIPAsync EndpointID = "gaia.aip.async"

	// GaiaStarMap is the prebuilt integrated-starlight map published with
	// astrogo's own releases (skybrightness/dataset/starlight).
	//
	// It is a release asset rather than a third-party archive because the map
	// is a derived product: 787 aggregation queries against the Gaia archive,
	// reduced to one 5 MB file. Publishing it means a caller never has to run
	// that against a shared service, and every caller gets the same numbers.
	GaiaStarMap EndpointID = "astrogo.starmap"

	// CopernicusEODATA is the Copernicus Data Space Ecosystem's
	// S3-compatible "eodata" object store. It is a general, multi-product
	// access point — Sentinel, CLMS and CAMS share one bucket, separated
	// only by key prefix — so it is named for the service, matching
	// NAIFSPK's one-endpoint/many-resources shape. CAMS-specific key
	// construction belongs to atmosphere/dataset/cams.
	//
	// Access needs Copernicus Data Space credentials (free registration,
	// then S3 keys from the user's own dashboard), resolved through AWS
	// SDK v2's standard chain. astrogo reads no credential file of its own.
	//
	// It is registered but NOT currently reachable: this is an s3:// URL and
	// astrogo has no s3:// backend, so resolving it fails with an error naming
	// the schemes that are registered. The entry stays because the URL and the
	// key layout are still right and the endpoint works the day a backend
	// lands; removing it would lose that and tell a reader less. See
	// docs/storage.md.
	CopernicusEODATA EndpointID = "copernicus.eodata"

	// KBONUSBKG is MAST's Kepler Bonus Background (KBONUS-BKG) light-curve
	// archive: one file per star, named by its zero-padded KIC under
	// directories of its first four digits and of all nine,
	// "0108/010874614/hlsp_kbonus-bkg_kepler_kepler_kic-010874614_kepler_v1.0_lc.fits".
	// fits/kplr reads the files.
	KBONUSBKG EndpointID = "stsci.kbonus-bkg"

	// KeplerTargetPixels is MAST's archive of Kepler target pixel files, laid
	// out as KBONUSBKG is, "0108/010874614/kplr010874614-2009166043257_lpd-targ.fits.gz",
	// where the timestamp names the quarter. fits/kplr reads the files.
	KeplerTargetPixels EndpointID = "stsci.kepler.tpf"

	// KeplerPRF is MAST's copy of the pixel response function files the
	// Kepler Science Office released in 2011, one per module and output,
	// "kplr13.4_2011265_prf.fits". fits/kplr reads the files.
	KeplerPRF EndpointID = "stsci.kepler.prf"

	// TESSTargets is MAST's archive of the TESS Science Processing Operations
	// Center's products for its 2-minute and 20-second targets, under
	// directories of the sector and of the TIC, zero-padded to 16 digits, in
	// four groups of four,
	// "s0002/0000/0004/0202/6209/tess2018234235059-s0002-0000000402026209-0121-s_lc.fits".
	// catalog/mast lists a star's light curves, and fits/tess reads them. A
	// file is reused on existence, as the processing first fetched.
	TESSTargets EndpointID = "stsci.tess.tid"

	// ExoplanetArchive is the NASA Exoplanet Archive's TAP service at IPAC,
	// whose tables hold the Kepler objects of interest and the confirmed
	// planets.
	ExoplanetArchive EndpointID = "nasa.exoplanetarchive"
)

// Kind distinguishes request/response APIs from bulk file downloads. What
// backend serves a KindFile endpoint's bytes is a property of its URL's
// scheme, resolved by remote/file, not of Kind.
type Kind string

const (
	// KindAPI marks endpoints whose network access is the explicit purpose
	// of the call that triggers it (a catalog resolve, a raster lookup).
	// Reachable by default; gate with Disable or SetOffline.
	KindAPI Kind = "api"

	// KindFile marks bulk file endpoints, whose fetches are downloads: the
	// download policy is asked about each, and each is logged.
	KindFile Kind = "file"
)

// cacheable reports whether this Kind delivers bulk file content that
// GetFile can fetch by name from a bucket URL.
//
// This is GetFile's question, not CacheDir's. Every endpoint has a cache
// directory — somewhere to put a decoded payload is not the same as being
// fetchable as a file.
func (k Kind) cacheable() bool { return k == KindFile }

// Mirror is another host of what an [Endpoint] serves, or of a part of it; see
// [Endpoint.Mirrors].
type Mirror struct {
	// URL is the base request URL of the API at this host, or the directory its
	// files are in, as [Endpoint.URL] is.
	URL string
	// Serves is nil for a mirror that has everything the endpoint serves, under the
	// same names, which may be asked for any request.
	//
	// For a mirror that has only a part, the keys name that part, such as the
	// schemas of a TAP service. The mirror is then asked only for a [PostForm]
	// that says what it needs, and only when every need is a key here, spelled
	// the same. It is passed over for a PostForm that says nothing, and for
	// every [Get], [GetJSON] and [PostJSON], which cannot say. A mirror of files
	// is asked for those whose names are keys here.
	//
	// Each value is the mirror's own name for its key: the name a file has there.
	// For an API the two are the same, since a mirror is sent the request
	// unchanged.
	Serves map[string]string
}

// has reports whether the mirror is known to have all of needs. When needs is
// empty the request has not said what it reads, so only a mirror with
// everything is.
func (m Mirror) has(needs []string) bool {
	if m.Serves == nil {
		return true
	}

	for _, need := range needs {
		if _, ok := m.Serves[need]; !ok {
			return false
		}
	}

	return len(needs) > 0
}

// nameOf is the name that file name of the endpoint has at m, and whether m has it.
func (m Mirror) nameOf(name string) (string, bool) {
	if m.Serves == nil {
		return name, true
	}

	there, ok := m.Serves[name]

	return there, ok
}

// Endpoint describes one remote service: where it lives, what it is for,
// and how much data a request against it moves.
type Endpoint struct {
	// ID is the registry key.
	ID EndpointID
	// URL is what the endpoint is addressed by. For KindFile it is the
	// exact string handed to [OpenFS], and it must be a directory-style
	// prefix — the filesystem root the caller's name argument resolves
	// within, never one exact resource. For KindAPI it is the base request
	// URL.
	//
	// Override with SetURL to reach a mirror, a proxy, or a different
	// filesystem entirely. Because the string is passed through untouched,
	// everything [OpenFS] understands works here: scheme-specific connection
	// details the backend parses, plus two portable wrappers that apply on
	// every scheme —
	//
	//	?prefix=mirror/openngc/   scope the filesystem to a subdirectory
	//	?key=archive/dump.dat     serve one exact object under any name
	//
	// The "key" form is how to point an endpoint at a single file, since a
	// bare single-object URL has no room for the caller's name and simply
	// fails to resolve. See TestKeyParamServesOneObjectUnderAnyName and
	// TestWithoutKeyParamANameResolvesUnderneath in remote/file.
	URL string
	// Kind is KindAPI or KindFile.
	Kind Kind
	// Subsystem names the astrogo package family using this endpoint. For
	// KindFile it is also the cache key prefix resolved by CacheDir; for
	// KindAPI it is descriptive only.
	Subsystem string
	// Description says what the endpoint provides, including the real
	// service host when URL does not name it directly.
	Description string
	// TokenEnv names the environment variable holding an API token for this
	// service, or is empty when the service needs none.
	//
	// The name is registered rather than hardcoded at a call site so the
	// registry stays the single source of truth for how astrogo talks to a
	// service. astrogo reads no credential file of its own — the same rule
	// the Copernicus endpoint follows — so the value comes from the
	// environment, is never written to disk by this module, and is sent in a
	// header rather than a query string.
	//
	// A token is an optimization, never a requirement: every endpoint that
	// declares one must still work without it.
	TokenEnv string
	// InsecureReason explains why this endpoint is addressed over cleartext
	// http:// rather than https://, and must be non-empty whenever it is.
	//
	// Cleartext is a real exposure for a library like this one, in both
	// directions: what is requested reveals what is being observed, and what
	// comes back is a physical constant or a catalog position that anything
	// on the path can rewrite. So it is never a default and never an
	// oversight — TestNoUndeclaredCleartextEndpoints refuses any http:// URL
	// that does not record a reason here.
	//
	// The reason belongs in the registry rather than a comment because it is
	// a property of the endpoint that a test can check, and because it should
	// be re-examined: an upstream that gains TLS makes its exemption stale,
	// and there is no way to notice that if the justification is prose.
	InsecureReason string
	// Mirrors are other hosts of the same API (KindAPI), or of a part of it,
	// tried in order when the host at URL is not serving it: it gives no answer, which
	// [ErrUnreachable] marks; it redirects in a circle or to nowhere; it
	// answers 404 or 405, a path or a method it does not serve; or it answers
	// 429, turning this client away, or a 5xx, once its retries are spent. Any
	// other answer is the answer, so a mirror is never asked to settle a
	// request the primary refused as malformed.
	//
	// A mirror that has only a part of the API is asked only for a request that
	// says what it needs, when the mirror has all of it, and is passed over for
	// any other; see [Mirror.Serves].
	//
	// Register mirrors only for an API where a 404 means the service is not
	// there, as for a TAP sync endpoint, never for one where it means "no such
	// object".
	//
	// When no host serves a request, or a mirror refuses it, the error holds
	// what each host asked said. errors.Is asks every one of them, while
	// errors.As finds a single one's status: the refusal, or else the first. A
	// mirror that was passed over was not asked, and the error does not name it.
	//
	// A mirror is asked with the endpoint's timeout, retries and pacing but
	// no Authorization header, so a token a caller set for the endpoint
	// (TokenEnv) never reaches another operator's host.
	//
	// The mirrors of a KindFile endpoint are other hosts of the same files, and
	// one is asked when the host at URL does not give the file, for whatever
	// reason: a 403 or a 404 as well, or a file that is not the one on record
	// ([Endpoint.SHA256]) or, with none on record, that the caller's check refuses. A
	// host that is busy, or breaks off, is asked again only once each mirror has had
	// its turn. One that sends nothing for Timeout is left for the next, unless that
	// one is busy: then not before it can be asked again. All of them share the
	// DownloadTimeout. A file is not at any host, [fs.ErrNotExist], when all of them
	// say so. A Mutable endpoint has none: only its own host knows which version is
	// current.
	//
	// [SetURL] clears them, since a URL the caller chose is the one it wants,
	// and [Reset] restores them.
	Mirrors []Mirror
	// Files lists the fixed set of names a KindFile endpoint serves, when
	// its content is a known manifest rather than caller-named objects.
	// Nil where the caller names the object (JPL kernels).
	Files []string
	// SHA256 holds the SHA-256 of files this KindFile endpoint serves, in
	// lowercase hex, by the name a request gives. A download with another hash is
	// refused, whichever host sent it, one set with [SetURL] included. A copy
	// that is cached already is not hashed. Never set for a Mutable endpoint.
	SHA256 map[string]string
	// ApproxSize is the typical bytes moved per fetch; SizeVaries means it
	// varies too much to state.
	ApproxSize int64
	// Timeout is the API request timeout (KindAPI). For a KindFile endpoint it is
	// how long a host may send nothing while another one is there to be asked. Zero
	// means DefaultAPITimeout.
	Timeout time.Duration
	// DownloadTimeout bounds a whole download (KindFile): every attempt at every
	// host, and the waits between them. Zero means DefaultDownloadTimeout.
	DownloadTimeout time.Duration
	// Enabled gates all access to the endpoint.
	Enabled bool
	// IdempotentPost declares that a POST to this endpoint (KindAPI) is a
	// query: sent again, it gets the same document back and changes nothing
	// on the server, as a TAP sync query or a JSON search does. Such a POST is
	// retried under the client's RetryPolicy, as a GET is. False sends a POST
	// once, which is right where a POST creates something: GaiaAIPAsync's UWS
	// job, which a blind retry could start twice.
	IdempotentPost bool
	// Mutable marks a KindFile endpoint whose upstream content can change
	// (IERS, OpenNGC): a cached copy is revalidated against the source's
	// current ETag before reuse. false means versioned/immutable content
	// (JPL kernels), reused on existence alone.
	Mutable bool
	// Downloadable reports whether this endpoint serves file downloads, which
	// the download policy is asked about and the log reports — true for every
	// KindFile endpoint, and for JPLHorizonsSPK, whose KindAPI response
	// carries a whole kernel. A KindAPI endpoint returning only small payloads
	// leaves this false; the policy is never asked about it.
	Downloadable bool
}

// SizeVaries marks an endpoint whose per-fetch size cannot be usefully
// approximated.
const SizeVaries int64 = -1

// DefaultDownloadTimeout applies to a KindFile endpoint whose
// DownloadTimeout is zero.
const DefaultDownloadTimeout = 10 * time.Minute

// horizonsURL is shared by JPLHorizons and JPLHorizonsSPK: one service,
// a name lookup and a download.
const horizonsURL = "https://ssd.jpl.nasa.gov/api/horizons.api"

// copernicusEODATAURL addresses the Copernicus eodata bucket. Everything
// past "?" is the connection configuration an s3:// backend parses
// (url.Values-encoded):
// the service is not AWS, so it needs its real HTTPS host, an immutable
// hostname, path-style addressing, and a placeholder region the SDK will not
// reject. Expressing it here rather than in Go keeps remote free of
// S3-specific code and lets SetURL retarget it. No s3:// backend is
// registered today, so the endpoint does not resolve; docs/storage.md §10
// records why. See TestCopernicusURLCarriesS3ConnectionParams.
const copernicusEODATAURL = "s3://eodata?endpoint=https%3A%2F%2Feodata.dataspace.copernicus.eu" +
	"&hostname_immutable=true&region=default&use_path_style=true"

// defaultEndpoints is the built-in registry table — the single source of
// truth for where astrogo connects. Packages resolve a URL through URL(id)
// at request-build time, never from a literal of their own.
func defaultEndpoints() map[EndpointID]Endpoint {
	// ARI Heidelberg, a mirror of both Gaia archives, dropped gaiadr3 when it
	// published DR4 on 2026-12-02. It answers a DR3 query 400 "Unknown table",
	// an answer that would end the search and pass an outage of the other two
	// for a malformed query.
	gaiaARI := Mirror{
		URL:    "https://gaia.ari.uni-heidelberg.de/tap/sync",
		Serves: map[string]string{"gaiadr4": "gaiadr4"},
	}

	return map[EndpointID]Endpoint{
		// finals2000A is produced by the IERS Rapid Service/Prediction Center
		// at USNO, and is fetched from USNO's own server. The IERS data center
		// republishes it, and was the source until it began answering every
		// request with a firewall page and HTTP 400 on 2026-10-26: every
		// download failed, and every epoch fell back to zero DUT1 and polar
		// motion, up to 8.8″ topocentric. USNO's copy was checked line for line
		// against one the data center served in July 2026: identical over the
		// 18,000 settled rows. USNO sends no ETag, so a cached copy is reused
		// while its size matches the source's (see unchanged).
		IERSFinals2000A: {
			ID:              IERSFinals2000A,
			URL:             "https://maia.usno.navy.mil/ser7/",
			Kind:            KindFile,
			Subsystem:       "iers",
			Description:     "IERS Earth-orientation parameters (finals2000A.all), from USNO",
			ApproxSize:      3_800_000,
			Enabled:         true,
			DownloadTimeout: 30 * time.Second,
			Mutable:         true,
			Downloadable:    true,
		},
		IERSTimescales: {
			ID:          IERSTimescales,
			URL:         "https://datacenter.iers.org/webservice/REST/timescales/RestController.php",
			Kind:        KindAPI,
			Subsystem:   "time",
			Description: "IERS timescale web service (ΔAT at an instant; validation oracle only)",
			ApproxSize:  1_000,
			Enabled:     true,
			Timeout:     30 * time.Second,
		},
		NAIFSPK: {
			ID:              NAIFSPK,
			URL:             "https://naif.jpl.nasa.gov/pub/naif/generic_kernels/spk/",
			Kind:            KindFile,
			Subsystem:       "jpl",
			Description:     "NASA NAIF planetary ephemeris SPK kernels (de440s ~32 MB, de440/de442 ~115 MB, de441 multi-GB)",
			ApproxSize:      SizeVaries,
			Enabled:         true,
			DownloadTimeout: 30 * time.Minute,
			Mutable:         false,
			Downloadable:    true,
		},
		NAIFLSK: {
			ID:              NAIFLSK,
			URL:             "https://naif.jpl.nasa.gov/pub/naif/generic_kernels/",
			Kind:            KindFile,
			Subsystem:       "jpl",
			Description:     "NASA NAIF leap-second kernel (naif0012.tls)",
			ApproxSize:      6_000,
			Enabled:         true,
			DownloadTimeout: 1 * time.Minute,
			Mutable:         false,
			Downloadable:    true,
		},
		NAIFPCK: {
			ID:              NAIFPCK,
			URL:             "https://naif.jpl.nasa.gov/pub/naif/generic_kernels/",
			Kind:            KindFile,
			Subsystem:       "jpl",
			Description:     "NASA NAIF planetary constants kernels (gm_de440.tpc ~12 KB, pck00011.tpc ~130 KB)",
			ApproxSize:      200_000,
			Enabled:         true,
			DownloadTimeout: 1 * time.Minute,
			Mutable:         false,
			Downloadable:    true,
		},
		JPLHorizons: {
			ID:          JPLHorizons,
			URL:         horizonsURL,
			Kind:        KindAPI,
			Subsystem:   "catalog/horizons",
			Description: "JPL Horizons API (small-body name resolution)",
			ApproxSize:  100_000,
			Enabled:     true,
			Timeout:     2 * time.Minute,
		},
		JPLHorizonsSPK: {
			ID:           JPLHorizonsSPK,
			URL:          horizonsURL,
			Kind:         KindAPI,
			Subsystem:    "ephemeris/jpl",
			Description:  "JPL Horizons API (small-body SPK kernel generation)",
			ApproxSize:   SizeVaries,
			Enabled:      true,
			Timeout:      2 * time.Minute,
			Downloadable: true,
		},
		JPLSBDB: {
			ID:          JPLSBDB,
			URL:         "https://ssd-api.jpl.nasa.gov/sbdb.api",
			Kind:        KindAPI,
			Subsystem:   "catalog/sbdb",
			Description: "JPL Small-Body Database identify API",
			ApproxSize:  100_000,
			Enabled:     true,
			Timeout:     30 * time.Second,
		},
		JPLSBDBQuery: {
			ID:          JPLSBDBQuery,
			URL:         "https://ssd-api.jpl.nasa.gov/sbdb_query.api",
			Kind:        KindAPI,
			Subsystem:   "catalog/sbdb",
			Description: "JPL Small-Body Database bulk query API (asteroid/comet browse)",
			ApproxSize:  SizeVaries,
			Enabled:     true,
			Timeout:     30 * time.Second,
		},
		SIMBAD: {
			ID:  SIMBAD,
			URL: "https://simbad.cds.unistra.fr/simbad/sim-tap/sync",
			// The Harvard CfA and IDIA mirrors, both answering the same ADQL
			// on 2026-11-16 while the primary gave no answer. The CfA mirror's
			// data then ran to 2026-10-14.
			Mirrors: []Mirror{
				{URL: "https://simbad.cfa.harvard.edu/simbad/sim-tap/sync"},
				{URL: "https://simbad.idia.ac.za/simbad/sim-tap/sync"},
			},
			Kind:           KindAPI,
			Subsystem:      "catalog/simbad",
			Description:    "CDS SIMBAD TAP service",
			ApproxSize:     100_000,
			Enabled:        true,
			Timeout:        30 * time.Second,
			IdempotentPost: true,
		},
		VizieR: {
			ID: VizieR,
			// No mirror: VizieR's mirrors serve its web interface, not this
			// TAP service, and the TAP links on their pages lead back here.
			URL:            "https://tapvizier.u-strasbg.fr/TAPVizieR/tap/sync",
			Kind:           KindAPI,
			Subsystem:      "catalog/vizier",
			Description:    "CDS VizieR TAP service",
			ApproxSize:     100_000,
			Enabled:        true,
			Timeout:        30 * time.Second,
			IdempotentPost: true,
		},
		ESOSkyCalc: {
			ID:             ESOSkyCalc,
			URL:            "https://etimecalret-002.eso.org/observing/etc/",
			Kind:           KindAPI,
			Subsystem:      "skybrightness/dataset/airglow",
			Description:    "ESO SkyCalc Cerro Paranal Advanced Sky Model",
			ApproxSize:     20_000_000,
			Enabled:        true,
			Timeout:        3 * time.Minute,
			IdempotentPost: true,
		},
		GaiaTAP: {
			ID:  GaiaTAP,
			URL: "https://gea.esac.esa.int/tap-server/tap/sync",
			// Gaia@AIP and ARI Heidelberg, two of ESA's partner data centers,
			// serve Gaia's tables under ESA's names, ARI those of DR4 alone.
			// On 2026-12-01 both answered catalog/gaia's own queries while
			// ESA's archive was down for DR4. catalog/gaia asks every one of them for
			// "votable", the only name all three accept, and reads each
			// serialization they answer with.
			Mirrors: []Mirror{
				{URL: "https://gaia.aip.de/tap/sync"},
				gaiaARI,
			},
			Kind:           KindAPI,
			Subsystem:      "catalog/gaia",
			Description:    "ESA Gaia archive TAP service",
			ApproxSize:     100_000,
			Enabled:        true,
			Timeout:        30 * time.Second,
			IdempotentPost: true,
		},
		GaiaDataLink: {
			ID:  GaiaDataLink,
			URL: "https://gea.esac.esa.int/data-server/data",
			// No mirrors: ESA's TAP service has no epoch_astrometry table,
			// and Gaia@AIP, which lists one, serves it through its own
			// query interface rather than this request. On 2026-12-14 one
			// product took 24 s to 97 s to arrive, so the timeout, which
			// bounds a whole call and its retries, is minutes.
			Kind:        KindAPI,
			Subsystem:   "catalog/gaia",
			Description: "ESA Gaia archive DataLink data service",
			ApproxSize:  200_000,
			Enabled:     true,
			Timeout:     5 * time.Minute,
		},
		// A name answers in a second, but a CAOM cone search takes from
		// seconds to minutes: a 6-degree cone of TESS light curves took 278 s
		// on 2026-12-16.
		MAST: {
			ID:             MAST,
			URL:            "https://mast.stsci.edu/api/v0/invoke",
			Kind:           KindAPI,
			Subsystem:      "catalog/mast",
			Description:    "STScI MAST invoke API",
			ApproxSize:     100_000,
			Enabled:        true,
			Timeout:        5 * time.Minute,
			IdempotentPost: true,
		},
		CelesTrak: {
			ID:          CelesTrak,
			URL:         "https://celestrak.org/NORAD/elements/gp.php",
			Kind:        KindAPI,
			Subsystem:   "catalog/norad",
			Description: "CelesTrak GP element sets (TLEs)",
			ApproxSize:  100_000,
			Enabled:     true,
			Timeout:     30 * time.Second,
		},
		FINK: {
			ID:             FINK,
			URL:            "https://api.ztf.fink-portal.org/api/v1/ssoft",
			Kind:           KindAPI,
			Subsystem:      "catalog/fink",
			Description:    "FINK broker ZTF solar-system object feature table",
			ApproxSize:     SizeVaries,
			Enabled:        true,
			Timeout:        120 * time.Second,
			IdempotentPost: true,
		},
		OpenNGC: {
			ID:          OpenNGC,
			URL:         "https://raw.githubusercontent.com/mattiaverga/OpenNGC/36cb178a0f69dba8bfc03a99c10512831edf1c6b/database_files/",
			Kind:        KindFile,
			Subsystem:   "openngc",
			Description: "OpenNGC catalog source CSVs (NGC.csv, addendum.csv), pinned to a fixed commit",
			// The larger file, NGC.csv, is 3,876,288 bytes at the pinned
			// commit. This read 2,000,000, and a size cap is checked against
			// the size the source reports, so a cap of ApproxSize refused it
			// (#659; TestListedFilesFitTheirApproxSize).
			ApproxSize:      4_000_000,
			Enabled:         true,
			DownloadTimeout: 2 * time.Minute,
			Mutable:         true,
			Downloadable:    true,
			Files:           []string{"NGC.csv", "addendum.csv"},
		},
		MPCObsCodes: {
			ID:        MPCObsCodes,
			URL:       "https://www.minorplanetcenter.net/iau/lists/",
			Kind:      KindFile,
			Subsystem: "plan",
			Description: "IAU Minor Planet Center observatory-code list — code, longitude " +
				"and the two parallax constants for ~2,700 sites",
			ApproxSize:      200_000,
			Enabled:         true,
			DownloadTimeout: 2 * time.Minute,
			// New codes are assigned continuously and existing rows are
			// revised as sites are resurveyed, so a cached copy is
			// revalidated rather than reused on existence alone.
			Mutable:      true,
			Downloadable: true,
			// ObsCodes.html is the plain list; the .html suffix is the MPC's
			// name for it, not a description of the content — the body is a
			// fixed-width table inside a single <pre> element.
			Files: []string{"ObsCodes.html"},
		},
		Nominatim: {
			ID:          Nominatim,
			URL:         "https://nominatim.openstreetmap.org/search",
			Kind:        KindAPI,
			Subsystem:   "plan",
			Description: "OpenStreetMap Nominatim geocoding API (address to coordinates)",
			ApproxSize:  2_000,
			Enabled:     true,
			Timeout:     30 * time.Second,
		},
		OpenElevation: {
			ID:          OpenElevation,
			URL:         "https://api.open-elevation.com/api/v1/lookup",
			Kind:        KindAPI,
			Subsystem:   "plan",
			Description: "Open-Elevation API (coordinates to height above sea level)",
			ApproxSize:  2_000,
			Enabled:     true,
			Timeout:     30 * time.Second,
		},
		MPCORB: {
			ID:        MPCORB,
			URL:       "https://www.minorplanetcenter.net/iau/MPCORB/",
			Kind:      KindFile,
			Subsystem: "mpcorb",
			Description: "IAU Minor Planet Center orbital elements in MPCORB export format " +
				"(MPCORB.DAT 317 MB, 94 MB gzipped; NEA.txt, Distant.txt, PHA.txt, " +
				"Unusual.txt 0.5-8.6 MB each), and comets in CometEls.txt (0.16 MB)",
			// Two orders of magnitude between the whole catalog and the
			// subsets, and the caller picks. A single figure here would either
			// refuse a 0.5 MB fetch under a small grant or wave a 317 MB one
			// through under it; SizeVaries makes the caller state a budget.
			ApproxSize:      SizeVaries,
			Enabled:         true,
			DownloadTimeout: 30 * time.Minute,
			// Regenerated daily as new observations arrive, so a cached copy
			// is revalidated against the source ETag rather than reused on
			// existence alone.
			Mutable:      true,
			Downloadable: true,
		},
		VIIRSAnnual: {
			ID:        VIIRSAnnual,
			URL:       "https://www2.lightpollutionmap.info/data/v2/",
			Kind:      KindFile,
			Subsystem: "atlas",
			Description: "NASA VIIRS annual nighttime-lights composites (Black Marble VNP46A4/VJ146A4), " +
				"mirrored unauthenticated by lightpollutionmap.info, one raw GeoTIFF zip per year. " +
				"Source data CC0; credit \"Jurij Stare, www.lightpollutionmap.info\" and " +
				"\"NASA's Black Marble nighttime lights product\".",
			ApproxSize:      SizeVaries, // ~700 MB (2012) to ~1 GB (2025)
			Enabled:         true,
			DownloadTimeout: 60 * time.Minute,
			Mutable:         true, // past years are occasionally reprocessed in place
			Downloadable:    true,
		},
		IRSADust: {
			ID:        IRSADust,
			URL:       "https://irsa.ipac.caltech.edu/cgi-bin/DUST/nph-dust",
			Kind:      KindAPI,
			Subsystem: "skybrightness/dataset/dust",
			Description: "NASA/IPAC Galactic Dust Extinction Service; 100 micron emission in " +
				"MJy/sr and E(B-V), from IRAS, COBE/DIRBE and Planck",
			Enabled: true,
			Timeout: 60 * time.Second,
		},

		SFDDustMap: {
			ID: SFDDustMap,
			// The Dataverse file-access endpoint, with the numeric file
			// identifiers as names. Not filenames, because Dataverse
			// addresses a deposited file by id; the deposit is
			// doi:10.7910/DVN/EWCNL5 and the ids are checked against the
			// FITS headers the files actually carry.
			URL:       "https://dataverse.harvard.edu/api/access/datafile/",
			Kind:      KindFile,
			Subsystem: "skybrightness/dataset/dust",
			Description: "Schlegel, Finkbeiner & Davis (1998) 100 micron all-sky maps, " +
				"4096 squared per galactic hemisphere in MJy/sr",
			Files: []string{"2902710", "2902711"},
			// Of the files Dataverse served on 2026-08-22. NERSC's were the same on
			// 2026-12-23.
			SHA256: map[string]string{
				"2902710": "e67d37f1f700db87e2f387c9bc086870b7334afc1d7b18b693fc336041426eab",
				"2902711": "d5e4528ae8c49c1a14e055f902a94b3859269fa167545b18bce1f12ba4123758",
			},
			// NERSC's public copy of the same two files, under their own names.
			Mirrors: []Mirror{{
				URL: "https://portal.nersc.gov/cfs/cosmo/data/dust/v0_1/maps/",
				Serves: map[string]string{
					"2902710": "SFD_i100_4096_ngp.fits",
					"2902711": "SFD_i100_4096_sgp.fits",
				},
			}},
			// Each hemisphere is 67,115,520 bytes: a 4096-square float32
			// image, 64 MiB, and 6,656 bytes of FITS header and padding.
			// This read 64 << 20, which is under the file, so the size check
			// after the request refused every grant of ApproxSize (#659).
			ApproxSize:      67_115_520,
			Enabled:         true,
			Downloadable:    true,
			Mutable:         false, // a 1999 archival product with a DOI
			DownloadTimeout: 20 * time.Minute,
		},

		CIELuminosity: {
			ID:        CIELuminosity,
			URL:       "https://files.cie.co.at/Publications-datasets/",
			Kind:      KindFile,
			Subsystem: "skybrightness/dataset/luminosity",
			Description: "CIE luminous efficiency functions, CC BY-SA 4.0: photopic " +
				"V(lambda) 360-830 nm and scotopic V'(lambda) 380-780 nm, 1 nm steps",
			// Per file: 9,891 and 7,218 bytes, measured 2026-10-13.
			ApproxSize:      12_000,
			Enabled:         true,
			DownloadTimeout: time.Minute,
			Downloadable:    true,
			Files:           []string{"CIE_sle_photopic.csv", "CIE_sle_scotopic.csv"},
		},

		SVOFilterProfile: {
			ID:        SVOFilterProfile,
			URL:       "https://svo2.cab.inta-csic.es/theory/fps/fps.php",
			Kind:      KindAPI,
			Subsystem: "skybrightness/dataset/passband",
			Description: "Spanish Virtual Observatory Filter Profile Service; filter " +
				"transmission curves with detector convention and zero point",
			Enabled: true,
			Timeout: 60 * time.Second,
		},

		//nolint:gosec // TokenEnv names an environment variable; it is not a credential
		GaiaAIP: {
			ID:        GaiaAIP,
			URL:       "https://gaia.aip.de/tap/sync",
			Kind:      KindAPI,
			Subsystem: "catalog/gaia, skybrightness/dataset/starlight",
			Description: "Gaia@AIP TAP mirror; serves every Gaia release plus the Hipparcos " +
				"crossmatch tables, and answers far faster than the ESA archive",
			Enabled:        true,
			Timeout:        60 * time.Second,
			IdempotentPost: true,
			// TokenEnv holds the *name* of an environment variable, never a
			// secret. The registry is the right place for it precisely
			// because nothing else should have to know it.
			TokenEnv: "ASTROGO_GAIA_AIP_TOKEN",
			// ESA's own archive, then ARI Heidelberg, asked without the
			// token, which is Gaia@AIP's alone.
			Mirrors: []Mirror{
				{URL: "https://gea.esac.esa.int/tap-server/tap/sync"},
				gaiaARI,
			},
		},

		//nolint:gosec // TokenEnv names an environment variable; it is not a credential
		GaiaAIPAsync: {
			ID:        GaiaAIPAsync,
			URL:       "https://gaia.aip.de/tap/async",
			Kind:      KindAPI,
			Subsystem: "skybrightness/dataset/starlight",
			Description: "Gaia@AIP TAP mirror, asynchronous endpoint; runs a query as a job " +
				"rather than in the response, for aggregations too large to answer inline",
			Enabled:  true,
			Timeout:  5 * time.Minute,
			TokenEnv: "ASTROGO_GAIA_AIP_TOKEN",
		},

		MPIMainzCrossSections: {
			ID:        MPIMainzCrossSections,
			URL:       "https://www.uv-vis-spectral-atlas-mainz.org/uvvis_data/cross_sections/",
			Kind:      KindFile,
			Subsystem: "skybrightness/dataset/crosssection",
			Description: "MPI-Mainz UV/VIS Spectral Atlas; ozone absorption cross sections of " +
				"Serdyuchenko et al. (2014), 213-1100 nm at eleven temperatures",
			ApproxSize:      4 << 20,
			Enabled:         true,
			DownloadTimeout: 5 * time.Minute,
			Mutable:         false, // the reference, temperature and version are in the filename
			Downloadable:    true,
			Files:           []string{OzoneSerdyuchenko223K},
		},

		GaiaStarMap: {
			ID:        GaiaStarMap,
			URL:       "https://github.com/TuSKan/astrogo/releases/download/starmap-v2/",
			Kind:      KindFile,
			Subsystem: "skybrightness/dataset/starlight",
			Description: "Integrated starlight aggregated from Gaia DR3 onto HEALPix order 8, " +
				"in Johnson-Cousins B, V, R and I, extended to the bright end with Hipparcos",
			ApproxSize:      24 << 20,
			Enabled:         true,
			DownloadTimeout: 5 * time.Minute,
			Mutable:         false, // the cut and the order are in the filename
			Downloadable:    true,
			Files:           []string{"starmap-o8-BVRI-total.txt.gz"},
		},

		CALSPEC: {
			ID:        CALSPEC,
			URL:       "https://archive.stsci.edu/hlsps/reference-atlases/cdbs/current_calspec/",
			Kind:      KindFile,
			Subsystem: "skybrightness/dataset/solar",
			Description: "STScI CALSPEC absolute flux standards; sun_reference_stis_002.fits is " +
				"the solar spectrum from 100 nm to 2.7 um (Colina, Bohlin & Castelli 1996)",
			ApproxSize:      3 << 20,
			Enabled:         true,
			DownloadTimeout: 5 * time.Minute,
			Mutable:         false, // versioned in the filename
			Downloadable:    true,
			Files:           []string{"sun_reference_stis_002.fits"},
		},
		CopernicusEODATA: {
			ID:        CopernicusEODATA,
			URL:       copernicusEODATAURL,
			Kind:      KindFile,
			Subsystem: "atmosphere/dataset/cams",
			Description: "Copernicus Data Space Ecosystem EODATA object store " +
				"(https://eodata.dataspace.copernicus.eu) — a multi-product bucket (Sentinel, CLMS, " +
				"CAMS, ...) keyed by product prefix. astrogo reads the CAMS/GLOBAL/... prefix for " +
				"CAMS global analysis NetCDF-4 files. Not reachable at present: the URL is s3:// and " +
				"no s3:// backend is registered (see docs/storage.md).",
			ApproxSize:      SizeVaries, // 1.3 MB (lnsp) to ~180 MB (a 137-level aerosol tracer)
			Enabled:         true,
			DownloadTimeout: 30 * time.Minute,
			Mutable:         true, // CAMS publishes new analysis cycles ~4x/day and reprocesses
			Downloadable:    true,
		},
		KBONUSBKG: {
			ID:              KBONUSBKG,
			URL:             "https://archive.stsci.edu/hlsps/kbonus-bkg/lcs/",
			Kind:            KindFile,
			Subsystem:       "kepler",
			Description:     "MAST's Kepler Bonus Background light curves, DOI 10.17909/7jbr-w430",
			ApproxSize:      SizeVaries, // 4.8 MB for Kepler-6's 8 quarters, 8.8 MB for KIC 5689121's 13
			Enabled:         true,
			DownloadTimeout: 5 * time.Minute,
			Mutable:         false, // versioned in the filename
			Downloadable:    true,
		},
		KeplerTargetPixels: {
			ID:              KeplerTargetPixels,
			URL:             "https://archive.stsci.edu/missions/kepler/target_pixel_files/",
			Kind:            KindFile,
			Subsystem:       "kepler",
			Description:     "MAST's Kepler target pixel files, gzipped",
			ApproxSize:      SizeVaries, // 0.5 to 2.2 MB for KIC 5689116's stamps, 0.5 to 5.3 MB for Kepler-6's
			Enabled:         true,
			DownloadTimeout: 5 * time.Minute,
			Mutable:         false, // the mission's final processing
			Downloadable:    true,
		},
		KeplerPRF: {
			ID:              KeplerPRF,
			URL:             "https://archive.stsci.edu/missions/kepler/fpc/prf/",
			Kind:            KindFile,
			Subsystem:       "kepler",
			Description:     "MAST's Kepler pixel response function files of 2011",
			ApproxSize:      6 << 20,
			Enabled:         true,
			DownloadTimeout: 5 * time.Minute,
			Mutable:         false, // versioned in the filename
			Downloadable:    true,
		},
		TESSTargets: {
			ID:              TESSTargets,
			URL:             "https://archive.stsci.edu/missions/tess/tid/",
			Kind:            KindFile,
			Subsystem:       "tess",
			Description:     "MAST's TESS SPOC light curves and target pixel files",
			ApproxSize:      SizeVaries, // 1.8 to 2.1 MB for WASP-4's eight 2-minute light curves
			Enabled:         true,
			DownloadTimeout: 5 * time.Minute,
			// SPOC reprocesses a sector under the same file name, so a
			// cached copy is the processing first fetched, which its
			// DATA_REL and PROCVER name: WASP-4's sector 2 light curve,
			// named for 2018, is data release 42, of 2020.
			Mutable:      false,
			Downloadable: true,
		},
		ExoplanetArchive: {
			ID:             ExoplanetArchive,
			URL:            "https://exoplanetarchive.ipac.caltech.edu/TAP/sync",
			Kind:           KindAPI,
			Subsystem:      "examples/26_exoplanet",
			Description:    "NASA Exoplanet Archive TAP sync service",
			ApproxSize:     10_000,
			Enabled:        true,
			Timeout:        60 * time.Second,
			IdempotentPost: true,
		},
	}
}

// Token returns the API token registered for an endpoint, or an empty string
// when the endpoint declares none or the environment does not supply one.
//
// A token is always an optimization and never a requirement: Gaia@AIP serves
// anonymously but caps a query at a five-second statement timeout, and an
// identified caller gets a far larger budget. Code that uses this must work
// when it returns nothing.
//
// The value is read from the environment on each call rather than cached, so a
// process that acquires a token mid-run picks it up, and nothing holds a secret
// in memory longer than the request that uses it.
func Token(id EndpointID) string {
	ep, ok := Lookup(id)
	if !ok || ep.TokenEnv == "" {
		return ""
	}

	return os.Getenv(ep.TokenEnv)
}
