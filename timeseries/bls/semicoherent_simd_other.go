//go:build goexperiment.simd && !amd64

package bls

func clearUpper() {}

func binIndicesArch([]float64, []int32, float64, float64, int) bool { return false }

func strongestArch(_, _ []float64, _ int) (float64, float64, bool) { return 0, 1, false }
