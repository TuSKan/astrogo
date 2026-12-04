---
type: Changed — BREAKING
pr: 1323
---
**`coord.SunBarycentric`, `coord.BarycentricToHeliocentric`, `coord.HeliocentricToBarycentric`, `coord.Context.HeliocentricRVCorrection`, `coord.Context.ObserverFrameShift`, `coord.Context.BarycentricRadialVelocity` and `coord.Context.ObservedRadialVelocity` return their value alone, and `coord.ErrSofaEpv00Failed` was removed.** Their only error was a failure status from SOFA's Epv00, which never reports one, so none of them could fail.
