---
type: Changed
pr: 1387
---
**`plan.ObservableWindows` puts an instant that one constraint rejects to none after it**, and asks a `LimitingMagnitudeConstraint` last. A constraint that returns an error ends the search only where every one before it passed. `plan.Find` is now the same search, so a target that cannot be placed in the sky is an error from it whatever the constraints ask. A search, a schedule and `plan.ObserveTransits` refuse a constraint set up wrong, with a NaN threshold say, before they begin, and a nil constraint is the new `plan.ErrNilConstraint` everywhere. It used to panic.
