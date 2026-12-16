---
type: Added
pr: 1365
---
**`gaia.Provider.EclipsingBinaries` reads a release's eclipsing binaries around a position**: each source's period, and the time, duration and depth of each of its eclipses, from the model Gaia fitted to its G-band light curve (`vari_eclipsing_binary`, DR3 or DR4), as `gaia.EclipsingBinary` and `gaia.Eclipse`. Eclipse times are in TDB, converted from Gaia's TCB; they agree within three standard deviations with the Kepler pipeline's ephemerides of four Kepler eclipsing binaries.
