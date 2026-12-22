---
type: Added
pr: 1381
---
**`plan.Result.Unknown` marks a check that had nothing to decide on**, such as a target with no magnitude, and `plan.MissingDataPolicy`, set as `LimitingMagnitudeConstraint.Missing`, says whether a hard cutoff passes one, as it does by default. A `plan.SkyDepth` returns `plan.ErrSkyDomainLimit` for a sky its model does not cover.
