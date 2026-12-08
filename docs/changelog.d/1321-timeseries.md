---
type: Added
pr: 1321
---
**Box Least Squares search and transit timing, in the new `timeseries/bls` and `timeseries/transit` packages.** `bls.Search` weights each measurement by its inverse variance and agrees with Astropy's `BoxLeastSquares`. `transit.Template.Fit` measures one midpoint at a time from an exposure-averaged, limb-darkened model, withholds it when coverage, depth or uniqueness falls short, and reports an error that accounts for correlated noise.
