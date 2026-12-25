---
type: Changed
pr: 1397
---
**`remote.GetFile` caches a file only when all of it is here.** The copy must be as long as the source says, only a 200 or a 206 counts as the file, where a 202 was cached as an empty one, and a source seen to change during the copy fails the call or starts it over.
