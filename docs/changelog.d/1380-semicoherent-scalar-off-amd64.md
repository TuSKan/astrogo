---
type: Changed
pr: 1380
---
**Built with `GOEXPERIMENT=simd` for anything but amd64, `bls.Semicoherent` runs its scalar kernel.** The `simd` package's 128-bit vectors were slower on an Apple M1, 30.5 µs a scan against 21.6 µs. Under WebAssembly they took about a quarter less time, but CI does not build that.
