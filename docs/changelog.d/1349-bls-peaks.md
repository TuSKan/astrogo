---
type: Added
pr: 1349
---
**`bls.NewGrid`, `bls.Peaks` and `bls.Alias` build a search's period grid and read its results.** `bls.NewGrid` steps the periods so that over the light curve's span a transit drifts a quarter of the shortest box from one to the next. `bls.Peaks` ranks the local maxima of power, a run of equal power as one, and drops each peak a stronger one resolves. `bls.Alias` names the simplest ratio m/n, m·n up to 12, at which one peak's period matches another's. `timeseries.Ephemeris.Sampled` counts the transits that have a measurement in their window. `examples/26_exoplanet` uses all four.
