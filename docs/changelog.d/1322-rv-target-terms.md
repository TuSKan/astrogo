---
type: Changed
pr: 1322
---
**`coord.Context.BarycentricRadialVelocity` and `coord.Context.ObservedRadialVelocity` apply the radial-velocity terms that depend on the target, as Wright & Eastman (2014) do.** For a target with kinematics, its proper motion and parallax turn the line of sight, and its radial velocity is referred to its direction at the catalog epoch, so the secular acceleration is removed; their light-travel term is subtracted. The Shapiro delay's term applies to every direction. It is under 4 mm/s more than 18° from the Sun.
