---
type: Fixed
pr: 1396
---
**`catalog.Resolver.Search` reports a Gaia or VizieR it could not ask about a match** with `catalog.ErrIncomplete`; it dropped the failure. A source `catalog.NewProvider` refuses is reported too, where `catalog.NewResolver` left it out.
