---
type: Added
pr: 1320
---
**`remote.CacheContents` and `remote.EvictCached`, to see what the cache holds and drop one object from it.** `remote.CacheContents` lists every cached object as a `remote.CachedObject`: its key, the bytes it takes with the ETag, lock and partial body beside it, when it was written, and whether only an interrupted download's partial body is there. `remote.EvictCached` removes one key and everything beside it, so the next fetch downloads it again. While a download of that key is in progress it refuses with `remote.ErrCacheBusy` instead of waiting. Both are also `remote.Client` methods.
