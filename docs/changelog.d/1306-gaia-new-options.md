---
type: Changed — BREAKING
pr: 1306
---
**`gaia.New` takes options**, `gaia.New(endpoint, opts ...gaia.Option)`. Every call compiles as before; only code holding `gaia.New` as a `func(remote.EndpointID) (*gaia.Provider, error)` value has to change.
