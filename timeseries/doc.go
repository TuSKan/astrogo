// Package timeseries holds what its subpackages share: a [LightCurve], and
// the [Ephemeris] of a transit found in it. [Detrend] divides a light curve
// by the running median of its flux, which leaves a transit's fractional
// depth for the subpackages to find. They take a light curve in the order a
// transit is studied:
//
//   - timeseries/bls searches a light curve for periodic box-shaped dips, and
//     gives each trial period's best box as an ephemeris.
//   - timeseries/transit measures each transit's midpoint with a model of the
//     planet crossing a limb-darkened star.
//   - timeseries/vet measures a candidate at a fixed ephemeris: each predicted
//     transit, their combination, and the tests a false positive fails.
//   - timeseries/pixel locates a transit on the pixels it was observed in: a
//     difference image, the centroid test and a pixel response function fit.
//
// Times are [unit.Duration] offsets from an origin the caller keeps, and no
// package performs I/O: fits/kplr and fits/tess read a mission's products
// from a file the caller has read. The caller selects the measurements. To plan observations of a transit, plan.TransitEphemeris
// holds an ephemeris in absolute time.
package timeseries
