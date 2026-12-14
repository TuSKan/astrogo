---
type: Added
pr: 1360
---
**`gaia.FetchEpochAstrometry` reads a Gaia DR4 source's epoch astrometry** from ESA's DataLink service, the new `remote.GaiaDataLink` endpoint: every transit as a `gaia.Transit`, its per-CCD times as offsets from J2010.0 in TCB and its local plane coordinates as angles. A source with none is `resolve.ErrNotFound`, and a product that is not that source's DR4 one is `gaia.ErrInvalidProduct`.
