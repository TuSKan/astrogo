---
type: Changed
pr: 1294
---
**`coord.Context.BarycentricDelay` is checked against JPL Horizons (DE441) instead of Astropy**, which read the same SOFA ephemeris. Against DE441 the delay is up to about 0.4 ms off, because SOFA's series is fitted to DE405, whose barycenter differs. Its documentation and VALIDATION.md now say so. The site's part of the delay agrees to 0.1 µs. The method was since removed from `coord`: `plan.BarycentricDelay` replaces it.
