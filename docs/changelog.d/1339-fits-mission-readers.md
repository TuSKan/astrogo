---
type: Added
pr: 1339
---
**Mission light curves, in the new `fits/kepler` and `fits/tess` packages.** `kepler.ReadBonusLightCurve` reads a Kepler Bonus Background (KBONUS-BKG) light curve, PSF and aperture photometry per quarter, and `tess.ReadLightCurve` reads a TESS SPOC light curve, each from a `fits.File` the caller has read, with times as `unit.Duration` offsets from the product's BJD_TDB origin. The PlanetHunt example reads through them.
