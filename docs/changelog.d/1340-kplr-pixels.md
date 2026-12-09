---
type: Added
pr: 1340
---
**Kepler target pixel and PRF files, in `fits/kplr`.** `kplr.ReadTargetPixels` reads a long-cadence target pixel file, each pixel's calibrated flux and error per exposure with the stamp's place on the CCD and its WCS, and `kplr.ReadPRF` reads a pixel response function file, its images on their shared grid and where on the CCD each was measured. The PlanetHunt example's `localize` reads through them.
