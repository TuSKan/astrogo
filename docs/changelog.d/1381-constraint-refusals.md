---
type: Changed
pr: 1381
---
**A constraint returns an error for an input it cannot measure, which ends the search or schedule**: a target or ephemeris position that is not finite, a `plan.SkyDepth` of NaN, a `plan.TimeWindow` edge or `plan.Horizon` margin that is NaN or infinite. Each used to pass or fail targets. Leave a window's side open with the zero `Time`.
