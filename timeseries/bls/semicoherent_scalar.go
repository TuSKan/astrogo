//go:build !goexperiment.simd || !amd64

package bls

func kernels() []kernel { return []kernel{scalar} }
