---
type: Fixed
pr: 1397
---
**A download that was cut off goes on where it stopped.** `remote.GetFile` always started over. It goes on when the source proves that the file is the same, by a strong ETag or by a `Last-Modified` at least a day old, as NAIF's kernels have.
