package gaia

import (
	"fmt"

	"github.com/TuSKan/astrogo/epoch"
)

// Release is the Gaia data release a [Provider] reads.
type Release int

const (
	// DR3 is Gaia Data Release 3, published in 2022, whose astrometry holds
	// at J2016.0. A provider reads it unless [WithRelease] names another.
	DR3 Release = iota

	// DR4 is Gaia Data Release 4, published in 2026, whose astrometry holds
	// at J2017.5.
	//
	// A provider reads DR4's gaia_source, the two billion sources whose
	// astrometry and photometry ESA consolidated, and the bright-star
	// solutions [Provider.ConeSearch] describes, but none of the other
	// sources gaia_source leaves out. Its source list is new: a DR3 source
	// may keep its source_id, take another, or merge or split, so a DR3
	// identifier reaches its DR4 source only through ESA's DR3 cross-match,
	// and only where ESA marks the pair a probable match. DR4 publishes no
	// Hipparcos-2 or Tycho-2 cross-match, so a DR4 source carries neither
	// identifier and neither resolves.
	//
	// A DR4 source whose astrometry comes from a binary-star solution says
	// so in [github.com/TuSKan/astrogo/catalog/resolve.Target.AstrometryModel],
	// and its V magnitude follows DR4's own relation,
	// [github.com/TuSKan/astrogo/magnitude.GaiaDR4ToJohnsonV].
	DR4
)

// String returns the release as a Gaia designation spells it: "DR3" or
// "DR4".
func (r Release) String() string {
	switch r {
	case DR3:
		return "DR3"
	case DR4:
		return "DR4"
	default:
		return fmt.Sprintf("Release(%d)", int(r))
	}
}

// Option configures a [Provider] that [New] builds.
type Option func(*Provider)

// WithRelease makes a provider read release r rather than [DR3].
func WithRelease(r Release) Option {
	return func(p *Provider) { p.release = r }
}

// known reports whether r is a release this package reads.
func (r Release) known() bool { return r == DR3 || r == DR4 }

// schema is the schema that holds the release's tables, at every archive that
// serves the release. Each of a provider's queries reads that one alone, and
// says so to remote, which passes over a mirror registered without it.
func (r Release) schema() string {
	if r == DR4 {
		return "gaiadr4"
	}

	return "gaiadr3"
}

// refEpoch is the release's reference epoch, as a Julian year in TCB: where a
// moving cone center is sought, and when a row that names no ref_epoch of
// its own holds.
func (r Release) refEpoch() epoch.Time {
	if r == DR4 {
		return julianEpoch(2017.5)
	}

	return julianEpoch(2016.0)
}

// julianEpoch is the Julian year y in TCB, the scale and form Gaia gives
// ref_epoch in: J2017.5 is JD 2457936.875 (TCB). TT runs about 20 s behind
// TCB here, which no proper motion notices but an epoch compared to the
// microsecond does.
func julianEpoch(y float64) epoch.Time {
	return epoch.FromJDParts(2451545.0, (y-2000)*365.25, epoch.TCB)
}

// sources is what every query reads: the release's gaia_source, and for DR3
// each source joined to its Hipparcos-2 and Tycho-2 counterparts in Gaia's
// own best-neighbor cross-matches, where it has one. Every archive that serves
// the release has these tables under these names.
func (r Release) sources() string {
	if r == DR4 {
		return "gaiadr4.gaia_source AS g"
	}

	return "gaiadr3.gaia_source AS g" +
		" LEFT OUTER JOIN gaiadr3.hipparcos2_best_neighbour AS hip ON hip.source_id = g.source_id" +
		" LEFT OUTER JOIN gaiadr3.tycho2tdsc_merge_best_neighbour AS tyc ON tyc.source_id = g.source_id"
}

// astrometry is the columns of a source's astrometry, each named as
// targetFromRow reads it: the source ID and reference epoch, the position,
// proper motion and parallax, and their errors and correlations. Every
// release's gaia_source has them, and so does DR4's bright-star table.
const astrometry = "g.source_id AS source_id, g.ref_epoch AS ref_epoch, g.ra AS ra, g.dec AS dec, " +
	"g.pmra AS pmra, g.pmdec AS pmdec, g.parallax AS parallax, " +
	"g.ra_error AS ra_error, g.dec_error AS dec_error, g.pmra_error AS pmra_error, g.pmdec_error AS pmdec_error, " +
	"g.ra_dec_corr AS ra_dec_corr, g.ra_pmra_corr AS ra_pmra_corr, g.ra_pmdec_corr AS ra_pmdec_corr, " +
	"g.dec_pmra_corr AS dec_pmra_corr, g.dec_pmdec_corr AS dec_pmdec_corr, g.pmra_pmdec_corr AS pmra_pmdec_corr"

// columns is what every query of gaia_source selects: the astrometry, and
// the photometry V is derived from. DR3 adds the Hipparcos-2 and Tycho-2
// counterparts with their cross-match flags; DR4 adds where its astrometry
// comes from, and the RP magnitude its V relation starts from.
func (r Release) columns() string {
	const photometry = ", g.phot_g_mean_mag AS phot_g_mean_mag, g.bp_rp AS bp_rp"

	if r == DR4 {
		return astrometry + photometry + ", g.astrometry_origin AS astrometry_origin, g.phot_rp_mean_mag AS phot_rp_mean_mag"
	}

	return astrometry + photometry + ", hip.original_ext_source_id AS hip_id, hip.xm_flag AS hip_xm_flag, " +
		"tyc.original_ext_source_id AS tyc_id, tyc.xm_flag AS tyc_xm_flag"
}

// linearOrigins are the values of DR4's astrometry_origin that name a
// single-star solution, whose position moves linearly from ref_epoch: AGIS's,
// the source-environment analysis's and the crowded-field analysis's. Every
// other value names a binary-star model (an orbit, an acceleration, a
// variability-induced mover), and is taken for one: a value DR4's
// documentation does not list is not taken for linear motion.
var linearOrigins = map[string]bool{
	"all_source_astrometry":   true,
	"gaia_source_environment": true,
	"crowded_field_source":    true,
}
