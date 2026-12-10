---
type: Added
pr: 1348
---
**`timeseries.Detrend` divides a light curve by the running median of its flux,** within each segment and up to the first gap longer than a given span, optionally leaving masked measurements, such as a known transit, out of every median. It returns the measurements it kept, in input order, with their indices, and `timeseries.ErrInvalidInput` reports a light curve or window it cannot use. `examples/26_exoplanet` detrends with it.
