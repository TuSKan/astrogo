//go:build !goexperiment.simd

package bls

import "math"

// fold adds each of s's measurements to its phase bin, of n, at frequency,
// perPhase being n: ⌊(φ − ⌊φ⌋)·n⌋, at most n − 1, of its phase φ.
func (b *bins) fold(s segment, frequency, perPhase float64, n int) {
	wf := b.wf[:n]

	for j, t := range s.time {
		phase := t * frequency
		k := min(int((phase-math.Floor(phase))*perPhase), n-1)
		cell := &wf[k]
		cell.weight += s.weight[j]
		cell.flux += s.flux[j]
	}
}

// strongest is the strongest dip's (F'W − FW')² and WW'² over all n boxes of
// width w in the single-cycle prefix sums cWeight and cFlux (length n + 1), as
// scan describes. Non-wrapping boxes subtract prefix sums directly; wrapping
// boxes subtract their contiguous complement so empty boxes or complements
// always yield exact zero weight without needing a second cycle of prefix sums.
func strongest(cWeight, cFlux []float64, w int) (float64, float64) {
	n := len(cWeight) - 1
	if n <= 0 || w <= 0 || w >= n {
		return 0, 1
	}

	cFlux = cFlux[:n+1]
	totalW, totalF := cWeight[n], cFlux[n]
	bestNum, bestDen := 0.0, 1.0

	// Non-wrapping boxes: [k, k+w) for k in [0, n-w].
	lo, hi := cWeight[:n-w+1], cWeight[w:n+1]
	flo, fhi := cFlux[:n-w+1], cFlux[w:n+1]

	for k, l := range lo {
		win, fin := hi[k]-l, fhi[k]-flo[k]
		wout := totalW - win

		if dip := totalF*win - totalW*fin; dip > 0 {
			if den := win * wout * wout; den > 0 && dip*dip*bestDen > bestNum*den {
				bestNum, bestDen = dip*dip, den
			}
		}
	}

	// Wrapping boxes: complement is [j, n-w+j) for j in [1, w-1].
	outLo, outHi := cWeight[1:w], cWeight[n-w+1:n]
	fOutLo, fOutHi := cFlux[1:w], cFlux[n-w+1:n]

	for i, l := range outLo {
		wout, fout := outHi[i]-l, fOutHi[i]-fOutLo[i]
		win := totalW - wout

		if dip := totalW*fout - totalF*wout; dip > 0 {
			if den := win * wout * wout; den > 0 && dip*dip*bestDen > bestNum*den {
				bestNum, bestDen = dip*dip, den
			}
		}
	}

	return bestNum, bestDen
}
