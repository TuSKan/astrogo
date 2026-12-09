---
type: Added
pr: 1338
---
**Fixed-ephemeris vetting of a transit candidate, in the new `timeseries/vet` package.** `vet.Events` fits each predicted transit as a box over a local line, `vet.Combine` combines the events with a cluster-robust error, and `vet.Vet` adds Planethunt's odd/even, secondary-eclipse and phase-control tests and flags. The PlanetHunt example's `holdout` and `vet` commands are built on it.
