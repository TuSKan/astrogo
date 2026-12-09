---
type: Added
pr: 1344
---
**`timeseries.LightCurve` and `timeseries.Ephemeris`, shared by the timeseries packages.** `bls.Search` and `vet.Vet` take the same light curve, and the ephemeris that `vet` and `pixel` take is what each `bls.Trial` now holds; `timeseries.Ephemeris.Cycle` numbers the transit nearest a time and `timeseries.Ephemeris.Predicted` gives its midpoint.
