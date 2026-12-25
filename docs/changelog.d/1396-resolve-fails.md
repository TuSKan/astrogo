---
type: Changed — BREAKING
pr: 1396
---
**`catalog.Resolver.Resolve` fails when a catalog it needs cannot answer.** That is one it asked about the object found, as Gaia is, or any of them when no catalog resolves the name and only a search matches it: with SIMBAD out, `Resolve("Merope")` was the Merope Nebula. It returned the target and no error. `catalog.Resolver.Search` still returns such a match, beside `catalog.ErrIncomplete`.
