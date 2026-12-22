//go:build goexperiment.simd

package bls

// binTail is what a vector kernel's bin leaves over, of fewer times than a
// vector holds.
func binTail(index []int32, times []float64, frequency float64, n int) {
	for j, t := range times {
		index[j] = int32(phaseBin(t, frequency, float64(n), n)) //nolint:gosec // n is at most maxPhaseBins
	}
}

// strongestLane is strongestFrom the strongest of the pairs that each lane of
// a vector kernel is left with.
func strongestLane(nums, dens []float64, cWeight, cFlux []float64, w, k, i int) (float64, float64) {
	num, den := 0.0, 1.0

	for lane, laneNum := range nums {
		if laneNum*den > num*dens[lane] {
			num, den = laneNum, dens[lane]
		}
	}

	return strongestFrom(num, den, cWeight, cFlux, w, k, i)
}
