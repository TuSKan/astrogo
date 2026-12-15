---
type: Added
pr: 1363
---
**`transit.FitGeometry` fits a transit's geometry to every transit of a light curve at once**: the radius ratio, scaled semimajor axis, impact parameter and limb darkening, with the period, the midpoint and a baseline, from a box search's `timeseries.Ephemeris`, as a `transit.GeometryFit` whose geometry `transit.NewTemplate` takes. `transit.NewTemplate` builds a template in about 60% of the time it took.
