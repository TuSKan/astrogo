---
type: Added
pr: 1364
---
**`mast.TESSLightCurves` lists a star's TESS light curves, and `remote.TESSTargets` serves them**: each SPOC light curve's sector, its exposure and its path in MAST's archive of TESS targets, from MAST's CAOM observation table. `remote.GetFile` fetches each file once into the cache, and `tess.ReadLightCurve` reads it.
