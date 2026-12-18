---
type: Changed
pr: 1371
---
**`bls.Semicoherent` is about 1.4 times faster, and 3 times built with `GOEXPERIMENT=simd`**, which bins the measurements and scores the boxes with the `simd` package's vectors.
