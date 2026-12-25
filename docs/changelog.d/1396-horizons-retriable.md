---
type: Fixed
pr: 1396
---
**A Horizons outage during kernel generation keeps `remote.ErrRetriable` and the name of the host**, which its error lost, so a caller that checks that mark sees an outage as one.
