//go:build goexperiment.simd

package bls

import "simd/archsimd"

// clearUpper clears the vector registers' upper bits, if the processor has
// any, so that the scalar code after a vector loop runs at its speed. Left
// set, they give each scalar float instruction a false dependency on them.
// In a GOEXPERIMENT=simd build of Go 1.27 every asynchronous preemption
// leaves them set, in code with no vectors too, which made Semicoherent's
// scalar kernel 2.8 times slower (golang/go#81847). Go 1.28 fixes that and
// clears them after vector code itself (golang/go#83344), and then this
// goes.
func clearUpper() {
	if archsimd.X86.AVX() {
		archsimd.ClearAVXUpperBits()
	}
}
