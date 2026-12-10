---
type: Changed
pr: 1349
---
**`bls.Search` spreads its periods over up to GOMAXPROCS goroutines, and boxes holding the same measurements fit identically at every period.** The result does not depend on the number of goroutines, and an error is the first failing period's, as before. Each period's best box is fitted again to its measurements summed in input order, so a box that catches one dip over a range of periods reports the same `Depth`, `DepthSigma` and `Power` there, bit for bit.
