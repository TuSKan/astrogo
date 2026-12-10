---
type: Added
pr: 1338
---
**Fixed-ephemeris vetting of a transit candidate, in the new `timeseries/vet` package.** `vet.Events` fits each predicted transit as a box over a local line, `vet.Combine` combines the events with a cluster-robust error, and `vet.Vet` adds odd/even, secondary-eclipse and phase-control tests and flags. The exoplanet example is built on it.
