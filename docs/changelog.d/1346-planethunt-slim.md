---
type: Changed
pr: 1346
---
**The PlanetHunt example reads every input plain or gzipped**, its light curves as well as its target pixel and PRF files, through one FITS reader, and no longer touches Arrow types. Its reports are unchanged.
