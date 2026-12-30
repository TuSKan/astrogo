---
type: Fixed
pr: 1406
---
**One source's refused file no longer stands for another's.** After `remote.SetURL` named a second source, a file with the same ETag as the one refused from the first failed with `ErrRejectedSource` and was not fetched.
