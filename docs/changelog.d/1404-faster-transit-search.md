---
type: Changed
pr: 1404
---
**`bls.Search` and `timeseries.Detrend` are faster, with the same results to the last bit.** The search no longer fits a box that its bound shows to be weaker than the best one so far, and `Detrend` moves one sorted window along instead of sorting each measurement's.
