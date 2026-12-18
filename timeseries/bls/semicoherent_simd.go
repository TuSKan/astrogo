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
// foldChunk measurements at a time, and the measurements added in order, the
// vector registers' upper bits cleared between, as after strongest's vectors,
// so the scalar code after each runs at its speed.
func (b *bins) fold(s segment, frequency, perPhase float64, n int) {
	weight, flux := b.weight[:n], b.flux[:n]

	var chunk [foldChunk]uint64

	for lo := 0; lo < len(s.time); lo += foldChunk {
		hi := min(lo+foldChunk, len(s.time))
		index := chunk[:hi-lo]
		binIndices(s.time[lo:hi], index, frequency, perPhase, n)
		clearUpper()

		w, f := s.weight[lo:hi], s.flux[lo:hi]
		for j, k := range index {
			weight[k] += w[j]
			flux[k] += f[j]
		}
	}
}

// binIndices writes to index the bin of each of times, of n bins at
// frequency, perPhase being n: ⌊(φ − ⌊φ⌋)·n⌋, at most n − 1, of its phase φ.
// A vector rounds φ to the nearest whole number by adding and taking away
// 1.5·2⁵², exactly for |φ| < 2⁵¹, and takes one from those above φ, so its
// floor is math.Floor's, and the bins those of the scalar fold.
func binIndices(times []float64, index []uint64, frequency, perPhase float64, n int) {
	magic, one := simd.BroadcastFloat64s(0x1.8p52), simd.BroadcastFloat64s(1)
	freq, per, last := simd.BroadcastFloat64s(frequency), simd.BroadcastFloat64s(perPhase), simd.BroadcastFloat64s(float64(n-1))
	two52, bits52 := simd.BroadcastFloat64s(0x1p52), simd.BroadcastUint64s(math.Float64bits(0x1p52))

	floor := func(x simd.Float64s) simd.Float64s {
		r := x.Add(magic).Sub(magic)

		return r.Sub(one.Masked(r.Greater(x)))
	}

	// A part vector past the last time holds zeros, binned and not stored.
	for j := 0; j < len(times); j += magic.Len() {
		t, _ := simd.LoadFloat64sPart(times[j:])
		phase := t.Mul(freq)
		k := floor(phase.Sub(floor(phase)).Mul(per)).Min(last)
		// A whole number k below 2⁵² added to 2⁵² is k in the low bits.
		k.Add(two52).ToBits().Sub(bits52).StorePart(index[j:])
	}
}

// strongest is the strongest dip's (F'W − FW')² and WW'² of the boxes whose
// prefix sums of weight start at lo and end at mid, the bins outside each
// ending at hi, and of flux the same at flo, fmid and fhi, as scan describes,
// as many boxes at a time as a vector holds: each lane keeps its strongest
// dip's pair, chosen by cross products under a mask, and then the lanes'
// strongest is chosen. A part vector past the last box holds zeros, a box
// with no dip.
func strongest(lo, mid, hi, flo, fmid, fhi []float64) (float64, float64) {
	zero := simd.BroadcastFloat64s(0)
	bestNum, bestDen := zero, simd.BroadcastFloat64s(1)

	lanes := zero.Len()
	for k := 0; k < len(lo); k += lanes {
		l, _ := simd.LoadFloat64sPart(lo[k:])
		m, _ := simd.LoadFloat64sPart(mid[k:])
		h, _ := simd.LoadFloat64sPart(hi[k:])
		fl, _ := simd.LoadFloat64sPart(flo[k:])
		fm, _ := simd.LoadFloat64sPart(fmid[k:])
		fh, _ := simd.LoadFloat64sPart(fhi[k:])
		win, wout := m.Sub(l), h.Sub(m)
		dip := fh.Sub(fm).Mul(win).Sub(fm.Sub(fl).Mul(wout))
		num, den := dip.Mul(dip), win.Mul(wout).Mul(wout)
		better := dip.Greater(zero).And(num.Mul(bestDen).Greater(bestNum.Mul(den)))
		bestNum, bestDen = num.IfElse(better, bestNum), den.IfElse(better, bestDen)
	}

	var nums, dens [64]float64 // a vector holds at most 2048 bits

	bestNum.Store(nums[:lanes])
	bestDen.Store(dens[:lanes])
	clearUpper()

	num, den := 0.0, 1.0
	for i := range lanes {
		if nums[i]*den > num*dens[i] {
			num, den = nums[i], dens[i]
		}
	}

	return num, den
}
