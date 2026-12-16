// Package mast resolves object names through the Mikulski Archive for Space
// Telescopes' name lookup, the Mast.Name.Lookup service, which relays a query
// to NED or SIMBAD and answers with the object's position.
//
// Of MAST's archive searches it asks one, outside the provider:
// [TESSLightCurves] lists a star's TESS light curves from the CAOM
// observation table, by their paths under remote.TESSTargets. The mission
// catalogs are not searched, and the provider does not claim a cone search.
package mast
