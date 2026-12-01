---
type: Changed
pr: 1296
---
**`coord`'s radial-velocity correction is checked against JPL Horizons (DE441) instead of Astropy**, which shared its SOFA ephemeris. The barycentric and heliocentric corrections agree to 2.9 mm/s. `coord.Context.BarycentricRadialVelocity` is now also checked at ±300 km/s, where the cross term a zero-velocity target hides is visible.
