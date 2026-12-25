---
type: Changed
pr: 1389
---
**The error of a failed API request names the host of a status, and keeps what the other hosts said.** When a mirror refused a query, the failures of the hosts asked before it were dropped, so an outage read as a bad query.
