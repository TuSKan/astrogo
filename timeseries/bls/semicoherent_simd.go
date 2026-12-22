//go:build goexperiment.simd

package bls

// foldChunk is a vector kernel's chunk.
const foldChunk = 256

// vector is the kernel of a bin, which writes to index, as long as times, the
// bin of each of times, of n, at frequency, and of a strongest.
func vector(
	name string,
	bin func(index []int32, times []float64, frequency float64, n int),
	strongest func(cWeight, cFlux []float64, w int) (num, den float64),
) kernel {
	fold := func(b *bins, s segment, frequency float64, n int) {
		wf := b.wf[:n]

		for lo := 0; lo < len(s.time); lo += foldChunk {
			hi := min(lo+foldChunk, len(s.time))
			index := b.index[:hi-lo]
			bin(index, s.time[lo:hi], frequency, n)

			weight, flux := s.weight[lo:hi], s.flux[lo:hi]

			for j, k := range index {
				cell := &wf[k]
				cell.weight += weight[j]
				cell.flux += flux[j]
			}
		}
	}

	return kernel{name: name, fold: fold, chunk: foldChunk, strongest: strongest}
}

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
