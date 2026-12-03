---
type: Changed — BREAKING
pr: 1315
---
**`atmosphere`'s pressures and temperatures are typed.** `Refraction.Pressure` is a `unit.PressureHPa` and `Refraction.Temperature` a `unit.TemperatureC`; `Builder.Surface` takes a `unit.PressureHPa` and a `unit.TemperatureK`, `RayleighOpticalDepth` a `unit.PressureHPa`, and `CrossSection.TemperatureK` is a `unit.TemperatureK`. Untyped constants compile unchanged and keep their units; a `float64` variable needs a conversion, and a kelvin temperature goes into `Refraction` through `unit.TemperatureK.Celsius`.
