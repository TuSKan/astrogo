//go:build !goexperiment.simd

package bls

func kernels() []kernel { return []kernel{scalar} }
