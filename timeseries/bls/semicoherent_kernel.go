package bls

import "math"

// foldChunk is how many measurements fold bins at a time.
const foldChunk = 256

// kernel is one way to run a semicoherent search's two inner loops. Every
// kernel gives the same bins, and the same strongest box but for rounding.
// kernels, one per build, lists those that the processor can run, the fastest
// first and scalar last.
type kernel struct {
	name string
	// bin writes to index the bin of each of times, of n bins, n at most
	// maxPhaseBins, at frequency: ⌊(φ − ⌊φ⌋)·n⌋, at most n − 1, of its phase
	// φ, under maxPhase in size. index is as long as times. The scalar kernel has none: it bins each
	// measurement as it adds it, a tenth faster than through an index.
	bin func(index []int32, times []float64, frequency float64, n int)
	// strongest is the strongest dip's (F'W − FW')² and WW'², as scan
	// describes, over the boxes of w bins, 0 < w < n, in the prefix sums
	// cWeight and cFlux of n bins, each n + 1 long; 0 and 1 if there is no
	// dip. The boxes that do not wrap are cWeight[k+w] − cWeight[k], k from 0
	// to n − w, and those that do are what is left outside
	// cWeight[k+n−w] − cWeight[k], k from 1 to w − 1.
	strongest func(cWeight, cFlux []float64, w int) (num, den float64)
}

var scalar = kernel{name: "scalar", strongest: strongestScalar}

// fold adds each of s's measurements to its phase bin, of n, at frequency,
// in order, a kernel's bin finding the bins of foldChunk of them at a time.
func (b *bins) fold(s segment, frequency float64, n int) {
	wf := b.wf[:n]

	if b.kernel.bin == nil {
		perPhase := float64(n)
		weight, flux := s.weight[:len(s.time)], s.flux[:len(s.time)]

		for j, t := range s.time {
			cell := &wf[phaseBin(t, frequency, perPhase, n)]
			cell.weight += weight[j]
			cell.flux += flux[j]
		}

		return
	}

	for lo := 0; lo < len(s.time); lo += foldChunk {
		hi := min(lo+foldChunk, len(s.time))
		index := b.index[:hi-lo]
		b.kernel.bin(index, s.time[lo:hi], frequency, n)

		weight, flux := s.weight[lo:hi], s.flux[lo:hi]

		for j, k := range index {
			cell := &wf[k]
			cell.weight += weight[j]
			cell.flux += flux[j]
		}
	}
}

// phaseBin is the bin of time, of n, at frequency, perPhase being n. The phase
// is rounded before its floor is taken from it, as the vectors round it: arm64
// would otherwise fuse the two, and put a time on a bin's edge in the other bin.
func phaseBin(time, frequency, perPhase float64, n int) int {
	phase := float64(time * frequency)

	return min(int((phase-math.Floor(phase))*perPhase), n-1)
}

func strongestScalar(cWeight, cFlux []float64, w int) (num, den float64) {
	return strongestFrom(0, 1, cWeight, cFlux, w, 0, 0)
}

// strongestFrom is the stronger of the dip whose pair is num and den and those
// of the boxes that strongest scores, less the first k that do not wrap and
// the first i that do: a vector kernel's tail, and the whole scalar one.
func strongestFrom(num, den float64, cWeight, cFlux []float64, w, k, i int) (float64, float64) {
	n := len(cWeight) - 1
	totalW, totalF := cWeight[n], cFlux[n]

	lo, hi := cWeight[k:n-w+1], cWeight[k+w:n+1]
	flo, fhi := cFlux[k:n-w+1], cFlux[k+w:n+1]
	hi, flo, fhi = hi[:len(lo)], flo[:len(lo)], fhi[:len(lo)]

	for j, l := range lo {
		win, fin := hi[j]-l, fhi[j]-flo[j]
		wout := totalW - win

		if dip := totalF*win - totalW*fin; dip > 0 {
			if d := win * wout * wout; d > 0 && dip*dip*den > num*d {
				num, den = dip*dip, d
			}
		}
	}

	lo, hi = cWeight[1+i:w], cWeight[n-w+1+i:n]
	flo, fhi = cFlux[1+i:w], cFlux[n-w+1+i:n]
	hi, flo, fhi = hi[:len(lo)], flo[:len(lo)], fhi[:len(lo)]

	for j, l := range lo {
		wout, fout := hi[j]-l, fhi[j]-flo[j]
		win := totalW - wout

		if dip := totalW*fout - totalF*wout; dip > 0 {
			if d := win * wout * wout; d > 0 && dip*dip*den > num*d {
				num, den = dip*dip, d
			}
		}
	}

	return num, den
}
