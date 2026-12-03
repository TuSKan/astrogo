---
type: Changed
pr: 1319
---
**VALIDATION.md's list of what is incomplete says what the radial-velocity correction still leaves out**: the terms that depend on the target. It had said the correction was checked against Astropy and left out the observer's clock terms, which `coord.Context.ObserverFrameShift` carries.
