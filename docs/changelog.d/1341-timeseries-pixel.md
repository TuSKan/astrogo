---
type: Added
pr: 1341
---
**Pixel-level localization of a transit, in the new `timeseries/pixel` package.** `pixel.Difference` measures the transit's depth in each pixel of a stamp, combined over the events with a cluster-robust error, and `pixel.Centroid` measures the flux-weighted centroid test and scores a dip on each candidate source. The PlanetHunt example's `localize` command is built on it.
