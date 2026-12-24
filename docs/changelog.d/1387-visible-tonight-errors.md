---
type: Changed
pr: 1387
---
**`plan.VisibleTonight` returns an error and no results for an ended context, a nil site or a step it cannot search with.** It used to return what it had so far, panic, and report every candidate as skipped.
