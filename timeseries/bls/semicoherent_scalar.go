//go:build !goexperiment.simd

package bls

import "math"

// fold adds each of s's measurements to its phase bin, of n, at frequency,
// perPhase being n: ⌊(φ − ⌊φ⌋)·n⌋, at most n − 1, of its phase φ.
func (b *bins) fold(s segment, frequency, perPhase float64, n int) {
	weight, flux := b.weight[:n], b.flux[:n]

	for j, t := range s.time {
		phase := t * frequency
		k := min(int((phase-math.Floor(phase))*perPhase), n-1)
		weight[k] += s.weight[j]
		flux[k] += s.flux[j]
	}
}

// strongest is the strongest dip's (F'W − FW')² and WW'² of the boxes whose
// prefix sums of weight start at lo and end at mid, the bins outside each
// ending at hi, and of flux the same at flo, fmid and fhi, as scan describes.
func strongest(lo, mid, hi, flo, fmid, fhi []float64) (float64, float64) {
	mid, hi, flo, fmid, fhi = mid[:len(lo)], hi[:len(lo)], flo[:len(lo)], fmid[:len(lo)], fhi[:len(lo)]
	num, den := 0.0, 1.0

	for k := range lo {
		win, wout := mid[k]-lo[k], hi[k]-mid[k]
		if dip := (fhi[k]-fmid[k])*win - (fmid[k]-flo[k])*wout; dip > 0 && dip*dip*den > num*(win*wout*wout) {
			num, den = dip*dip, win*wout*wout
		}
	}

	return num, den
}
