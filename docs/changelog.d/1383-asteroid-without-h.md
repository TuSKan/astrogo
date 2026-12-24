---
type: Fixed
pr: 1383
---
**An asteroid built without `WithHG` or `WithHG1G2` was given H = 0**, a bright magnitude and, with an albedo, a size. It now has neither, and its magnitude is the new `plan.ErrNoMagnitude`. `plan.LimitingMagnitudeConstraint` and the scheduling strategies no longer hide a failed magnitude or score: the error is returned.
