---
type: Changed
pr: 1381
---
**A constraint returns an error for an input it cannot measure**, which ends the search or schedule that asks it, but for `plan.VisibleDuring`: a target or ephemeris position that is not finite, a refraction model that gives no finite angle, a `plan.SkyDepth` of NaN, a `plan.TimeWindow` edge or `plan.Horizon` margin that is NaN or infinite. Most used to pass or fail targets. Leave a window's side open with the zero `Time`.
