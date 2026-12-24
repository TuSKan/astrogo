---
type: Fixed
pr: 1384
---
**A file download no longer fails when the program closes `net/http`'s default connections**, with `http: CloseIdleConnections called`. Downloads now use connections of their own, configured like `http.DefaultTransport`, as API calls already did. An `http.RoundTripper` of another type installed there is no longer used for them.
