---
type: Changed
pr: 1383
---
**`plan` returns an error for a target with no finite altitude (`coord.ErrNotFinite`) and for a NaN constraint threshold (the new `plan.ErrInvalidThreshold`)**, from every search, ranking, schedule, `VisibilityEvents` and `GetDetails`. A caller's own `MagnitudeComputer` with no photometry must return `plan.ErrNoMagnitude`; any other error now ends the search.
