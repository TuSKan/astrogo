---
type: Fixed
pr: 1397
---
**A file read by parts over HTTP gives the bytes asked for, or an error.** From a server that ignores `Range`, `remote.Open` and `remote.GetFile` took the start of the file for the part asked for, with no error. A server that sends less of a range than was asked for is asked for the rest, and a file that changes while it is read is an error.
