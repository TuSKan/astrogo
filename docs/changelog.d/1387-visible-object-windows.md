---
type: Changed — BREAKING
pr: 1387
---
**`plan.VisibleObject` describes each window it can be seen in.** `Windows` is now `[]VisibleWindow`, which holds the peak, magnitude, constellation, rise, transit, set and note that were on the object; read them from `BestWindow()`.
