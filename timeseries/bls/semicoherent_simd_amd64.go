//go:build goexperiment.simd

package bls

import "simd/archsimd"

// clearUpper clears the vector registers' upper bits, if the processor has
// any, so that the scalar code after a vector loop runs at its speed. Left
// set, they give each scalar float instruction a false dependency on them:
// set they are found in a GOEXPERIMENT=simd build even before any vector
// code of this package runs, and they made Semicoherent's scalar kernel 2.5
// times slower.
func clearUpper() {
	if archsimd.X86.AVX() {
		archsimd.ClearAVXUpperBits()
	}
}
