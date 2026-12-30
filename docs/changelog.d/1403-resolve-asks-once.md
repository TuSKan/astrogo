---
type: Fixed
pr: 1403
---
**`catalog.Resolver.Resolve` no longer asks every catalog twice before it fails.** When a catalog could not answer for the name, it searched all of them for it, and then dropped what they found.
