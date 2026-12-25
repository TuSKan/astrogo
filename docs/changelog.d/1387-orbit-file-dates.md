---
type: Fixed
pr: 1387
---
**A small body's kernel is cached with the days it covers.** One generated for another date used to answer in its place, and `eph.NewProvider` then had no position to give. A number such as `433` was downloaded each time, and `1` was refused. Every kernel ended 69 s before the interval did, and began too late for the light time.
