---
type: Added
pr: 1387
---
**`plan.GatherVisibleCandidates` asks the catalogs once for many searches.** `plan.WithCandidates` then answers for any site, and any window and magnitude limit inside the gathered ones, with no further catalog query. A night's candidates serve `plan.VisibleTonight` from any instant of that night.
