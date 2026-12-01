---
type: Changed
pr: 1292
---
**`remote` asks an endpoint's mirrors without its token**, so an endpoint that carries one, as Gaia@AIP does, can have mirrors. A token set with `remote.WithAuthToken` reaches only the host it was issued for.
