//go:build goexperiment.simd

package bls

import (
	"math"
	"simd"
)

// foldChunk is how many measurements the vector fold bins at a time.
const foldChunk = 256

// fold adds each of s's measurements to its phase bin, of n, at frequency,
// perPhase being n: the bins are computed as many at a time as a vector holds,
// foldChunk measurements at a time, and the measurements added in order into
// interleaved {weight, flux} bins, the vector registers' upper bits cleared
// between, as after strongest's vectors, so the scalar code after each runs
// at its speed.
func (b *bins) fold(s segment, frequency, perPhase float64, n int) {
	wf := b.wf[:n]

	var chunk [foldChunk]int32

	for lo := 0; lo < len(s.time); lo += foldChunk {
		hi := min(lo+foldChunk, len(s.time))
		index := chunk[:hi-lo]
		binIndices(s.time[lo:hi], index, frequency, perPhase, n)

		w, f := s.weight[lo:hi], s.flux[lo:hi]
		if len(index) > 0 {
			_, _ = w[len(index)-1], f[len(index)-1]
		}

		for j, k := range index {
			cell := &wf[k]
			cell.weight += w[j]
			cell.flux += f[j]
		}
	}
}

// binIndices writes to index the bin of each of times, of n bins at
// frequency, perPhase being n: ⌊(φ − ⌊φ⌋)·n⌋, at most n − 1, of its phase φ.
func binIndices(times []float64, index []int32, frequency, perPhase float64, n int) {
	if binIndicesArch(times, index, frequency, perPhase, n) {
		return
	}

	magic, one := simd.BroadcastFloat64s(0x1.8p52), simd.BroadcastFloat64s(1)
	freq, per, last := simd.BroadcastFloat64s(frequency), simd.BroadcastFloat64s(perPhase), simd.BroadcastFloat64s(float64(n-1))
	two52, bits52 := simd.BroadcastFloat64s(0x1p52), simd.BroadcastUint64s(math.Float64bits(0x1p52))

	floor := func(x simd.Float64s) simd.Float64s {
		r := x.Add(magic).Sub(magic)

		return r.Sub(one.Masked(r.Greater(x)))
	}

	lanes := magic.Len()

	var tmp [64]uint64 // a vector holds at most 2048 bits

	j := 0
	for ; j+lanes <= len(times); j += lanes {
		t := simd.LoadFloat64s(times[j:])
		phase := t.Mul(freq)
		k := floor(phase.Sub(floor(phase)).Mul(per)).Min(last)
		k.Add(two52).ToBits().Sub(bits52).Store(tmp[:lanes])

		for i := range lanes {
			index[j+i] = int32(tmp[i]) //nolint:gosec // bin index is in [0, n-1]
		}
	}

	clearUpper()

	for ; j < len(times); j++ {
		phase := times[j] * frequency
		index[j] = int32(min(int((phase-math.Floor(phase))*perPhase), n-1)) //nolint:gosec // bin index is in [0, n-1]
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

	if num, den, ok := strongestArch(cWeight, cFlux, w); ok {
		return num, den
	}

	totalW, totalF := cWeight[n], cFlux[n]
	zero := simd.BroadcastFloat64s(0)
	bestNum, bestDen := zero, simd.BroadcastFloat64s(1)
	wVec, fVec := simd.BroadcastFloat64s(totalW), simd.BroadcastFloat64s(totalF)
	lanes := zero.Len()

	lo, hi := cWeight[:n-w+1], cWeight[w:n+1]
	flo, fhi := cFlux[:n-w+1], cFlux[w:n+1]

	k := 0
	for ; k+lanes <= len(lo); k += lanes {
		win := simd.LoadFloat64s(hi[k:]).Sub(simd.LoadFloat64s(lo[k:]))
		fin := simd.LoadFloat64s(fhi[k:]).Sub(simd.LoadFloat64s(flo[k:]))
		wout := wVec.Sub(win)
		dip := fVec.Mul(win).Sub(wVec.Mul(fin))
		num, den := dip.Mul(dip), win.Mul(wout).Mul(wout)
		better := dip.Greater(zero).And(den.Greater(zero)).And(num.Mul(bestDen).Greater(bestNum.Mul(den)))
		bestNum, bestDen = num.IfElse(better, bestNum), den.IfElse(better, bestDen)
	}

	outLo, outHi := cWeight[1:w], cWeight[n-w+1:n]
	fOutLo, fOutHi := cFlux[1:w], cFlux[n-w+1:n]

	i := 0
	for ; i+lanes <= len(outLo); i += lanes {
		wout := simd.LoadFloat64s(outHi[i:]).Sub(simd.LoadFloat64s(outLo[i:]))
		fout := simd.LoadFloat64s(fOutHi[i:]).Sub(simd.LoadFloat64s(fOutLo[i:]))
		win := wVec.Sub(wout)
		dip := wVec.Mul(fout).Sub(fVec.Mul(wout))
		num, den := dip.Mul(dip), win.Mul(wout).Mul(wout)
		better := dip.Greater(zero).And(den.Greater(zero)).And(num.Mul(bestDen).Greater(bestNum.Mul(den)))
		bestNum, bestDen = num.IfElse(better, bestNum), den.IfElse(better, bestDen)
	}

	var nums, dens [64]float64 // a vector holds at most 2048 bits

	bestNum.Store(nums[:lanes])
	bestDen.Store(dens[:lanes])
	clearUpper()

	return reduceStrongest(nums[:lanes], dens[:lanes], cWeight, cFlux, w, k, i)
}

// reduceStrongest reduces the per-lane best (num, den) candidates and finishes
// the scalar tails of the non-wrapping (from k) and wrapping (from i) loops.
func reduceStrongest(nums, dens, cWeight, cFlux []float64, w, k, i int) (float64, float64) {
	n := len(cWeight) - 1
	totalW, totalF := cWeight[n], cFlux[n]
	num, den := 0.0, 1.0

	for lane, laneNum := range nums {
		if laneNum*den > num*dens[lane] {
			num, den = laneNum, dens[lane]
		}
	}

	lo, hi := cWeight[:n-w+1], cWeight[w:n+1]
	flo, fhi := cFlux[:n-w+1], cFlux[w:n+1]

	for ; k < len(lo); k++ {
		win, fin := hi[k]-lo[k], fhi[k]-flo[k]
		wout := totalW - win

		if dip := totalF*win - totalW*fin; dip > 0 {
			if d := win * wout * wout; d > 0 && dip*dip*den > num*d {
				num, den = dip*dip, d
			}
		}
	}

	outLo, outHi := cWeight[1:w], cWeight[n-w+1:n]
	fOutLo, fOutHi := cFlux[1:w], cFlux[n-w+1:n]

	for ; i < len(outLo); i++ {
		wout, fout := outHi[i]-outLo[i], fOutHi[i]-fOutLo[i]
		win := totalW - wout

		if dip := totalW*fout - totalF*wout; dip > 0 {
			if d := win * wout * wout; d > 0 && dip*dip*den > num*d {
				num, den = dip*dip, d
			}
		}
	}

	return num, den
}
