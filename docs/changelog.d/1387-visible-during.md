---
type: Added
pr: 1387
---
**`plan.VisibleDuring` finds what can be seen in any window**, twilight, an afternoon or a week, under whatever constraints `plan.WithConstraints` adds. `plan.VisibleTonight` is now that search over one astronomical night. A constraint's error about one object leaves that object out, reported with `plan.ErrIncomplete`, and the search goes on.
