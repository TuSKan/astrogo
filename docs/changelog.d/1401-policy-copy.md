---
type: Fixed
pr: 1401
---
**A download policy that writes to its endpoint no longer changes the registry.** The function given to `remote.SetPolicy` got the registry's own slices, and now gets copies.
