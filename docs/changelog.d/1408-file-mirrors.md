---
type: Added
pr: 1408
---
**`remote.Endpoint.Mirrors` can list other hosts of a file.** `GetFile` and `Exists` ask each of them when the endpoint's own host does not give the file, a refusal or a wrong hash included, before they ask any host again.
