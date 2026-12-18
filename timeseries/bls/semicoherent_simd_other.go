//go:build goexperiment.simd && !amd64

package bls

// clearUpper does nothing: only amd64's scalar float instructions depend on
// the vector registers' upper bits.
func clearUpper() {}
