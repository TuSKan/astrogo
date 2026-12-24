---
type: Changed
pr: 1383
---
**`plan` returns an error for a target with no finite altitude (`coord.ErrNotFinite`) and for a NaN constraint threshold (the new `plan.ErrInvalidThreshold`)**, from `VisibilityEvents`, `GetDetails` and every search, ranking and schedule that gets to it. `plan.VisibleTonight` and `plan.VisibleDuring` go on without such a target and report it. A caller's own `MagnitudeComputer` with no photometry must return `plan.ErrNoMagnitude`; any other error is now returned.
