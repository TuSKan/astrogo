---
type: Fixed
pr: 1381
---
**A hard `plan.LimitingMagnitudeConstraint` passed a target with no magnitude even below the horizon or in Earth's shadow.** It now checks the horizon and the shadow first, and its `ScoreMultiplier` gives such a target 0, not 1. `plan.Result.Value` is always finite, so every result marshals to JSON; it could be infinite or NaN.
