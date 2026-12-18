---
type: Changed
pr: 1371
---
**`bls.Semicoherent` is about 2.7 times faster, and 3.4 times built with `GOEXPERIMENT=simd`**, which bins the measurements and scores the boxes with the `simd` package's vectors.
