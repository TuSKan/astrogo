---
type: Fixed
pr: 1405
---
**The call that finds a file's host silent now fails with `remote.ErrUnreachable`**, as the calls after it did, and `remote.Exists` keeps to the endpoint's `DownloadTimeout` in place of waiting for up to 30 minutes.
