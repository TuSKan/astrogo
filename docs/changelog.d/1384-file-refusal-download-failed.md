---
type: Changed
pr: 1384
---
**`remote.ErrDownloadFailed` now also matches a transfer that was refused or cut off, and a cache write that failed.** For a file refused over HTTP, `errors.Is` with `fs.ErrNotExist` or `fs.ErrPermission` works as before. `os.IsNotExist` and `os.IsPermission` no longer match one, since neither unwraps the error that carries the status.
