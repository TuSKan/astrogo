---
type: Changed — BREAKING
pr: 1304
---
**The barycentric (Rømer) delay moved from `coord.Context` to `plan`, which takes the Earth from an ephemeris**: `plan.BarycentricDelay` and `plan.ArrivalAtObserver` take a provider, as `plan.ObserveTransits` now does before its constraints, and each `coord.Context` method was removed. With a JPL kernel a BJD_TDB agrees with JPL Horizons to 0.1 µs; a nil provider is `ephemeris.Default()`, up to 0.4 ms off as before.
