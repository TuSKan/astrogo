---
type: Added
pr: 1343
---
**A pixel response function fit in `timeseries/pixel`, and Kepler's PRF for a stamp in `fits/kplr`.** `pixel.FitPRF` fits a PRF, given as the `pixel.PRF` interface, to a difference image: an offset correcting the sources' positions, each source's fit at its corrected position, and a fit with the position free. `kplr.PRF.ForStamp` blends a PRF file's images for one target pixel file's stamp as lightkurve does, into a `kplr.StampPRF` that `pixel.FitPRF` takes. The PlanetHunt example's `localize -prf` is built on both.
