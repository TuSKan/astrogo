---
type: Fixed
pr: 1357
---
**A cache write on Windows could fail with "Access is denied".** When a scanner, an indexer or another writer held the destination open for a moment, the rename that put a finished write in place failed, and so did the write. That rename now retries those two errors for up to 2 s, the bound Go's own toolchain uses.
