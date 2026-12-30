---
type: Changed
pr: 1405
---
**`remote.GetFile` and `remote.Exists` ask a file's source again when it is busy, fails or cuts the transfer off**, as API calls do, within the endpoint's `DownloadTimeout`. A `RetryPolicy` or a `WithRetries` set with `SetAPIOptions` now applies to downloads too, and the error of one that failed to the end matches `ErrRetriable`.
