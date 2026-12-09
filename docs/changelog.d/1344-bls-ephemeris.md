---
type: Changed — BREAKING
pr: 1344
---
**`bls.Search` takes a `timeseries.LightCurve`, and `bls.Trial` embeds its best box as a `timeseries.Ephemeris`.** `bls.LightCurve` was removed: build a `timeseries.LightCurve` with the same fields. `bls.Trial.MidpointOffset` is now `bls.Trial.Midpoint`; `Period` and `Duration` are promoted from the embedded ephemeris, so they read as before, and `trial.Ephemeris` passes the box to `vet.Vet`.
