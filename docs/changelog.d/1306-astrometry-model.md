---
type: Added
pr: 1306
---
**`resolve.Target.AstrometryModel` names astrometry that is not linear motion**, as a Gaia DR4 binary star's orbital solution is. The catalog merge prefers any linear solution over one, and `plan.FromCatalog` refuses to move one, with `plan.ErrNonlinearMotion`.
