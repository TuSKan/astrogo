// Package mast resolves object names through the Mikulski Archive for Space
// Telescopes' name lookup, the Mast.Name.Lookup service, which relays a query
// to NED or SIMBAD and answers with the object's position. While MAST reports that
// it cannot reach SIMBAD, what NED has for a name is an error, since it can be
// another object.
//
// Of MAST's archive searches it asks two, outside the provider, both of the
// CAOM observation table: [TESSLightCurves] lists a star's TESS light
// curves, and [TESSLightCurvesWithin] those of every star in a cone, by their
// paths under remote.TESSTargets. The mission catalogs are not searched, and
// the provider does not claim a cone search.
package mast
