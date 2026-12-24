---
type: Fixed
pr: 1384
---
**An error for a file that a server refused now carries the HTTP status**, read through `interface{ HTTPStatus() int }` as for an API call, and names the URL and the host that answered. It used to read `permission denied` or `file does not exist`, even when the server was down. Refusals by Horizons and FINK keep their status too.
