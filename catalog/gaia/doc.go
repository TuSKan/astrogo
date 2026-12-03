// Package gaia provides a resolve.Provider and resolve.ConeSearcher over one
// Gaia data release, [DR3] unless [WithRelease] names [DR4].
//
// A release's gaia_source table holds the astrometry (positions, parallaxes,
// proper motions) and photometry of billions of sources, each solution
// holding at the release's reference epoch: J2016.0 for DR3 and J2017.5 for
// DR4. Queries are ADQL, sent to the archives that publish the releases,
// ESA's, Gaia@AIP's and ARI Heidelberg's (see [DefaultEndpoint]), and the
// rows they answer become ICRS targets. Reading DR4, a provider also reads
// the very bright stars that DR4's gaia_source leaves out (see
// [Provider.ConeSearch]).
//
// DR4 fits some sources with a binary star's orbit rather than linear
// motion. Such a target names its model in
// [github.com/TuSKan/astrogo/catalog/resolve.Target.AstrometryModel], and
// [github.com/TuSKan/astrogo/plan.FromCatalog] refuses to move it.
package gaia
