//go:build goexperiment.simd && !amd64

package bls

import (
	"math"
	"simd"
)

// kernels leaves the simd package's vectors out where it only emulates them.
func kernels() []kernel {
	if simd.Emulated() {
		return []kernel{scalar}
	}

	return []kernel{{name: "simd", bin: binSIMD, strongest: strongestSIMD}, scalar}
}

// maxLanes is more float64s than any of the simd package's vectors holds.
const maxLanes = 64

// binSIMD rounds φ to the nearest whole number by adding and taking away
// 1.5·2⁵², exactly for |φ| < maxPhase, and takes one from those above φ, so its
// floor is math.Floor's. A whole number k below 2⁵² added to 2⁵² is k in the
// low bits.
func binSIMD(index []int32, times []float64, frequency float64, n int) {
	magic, one := simd.BroadcastFloat64s(0x1.8p52), simd.BroadcastFloat64s(1)
	freq, per, last := simd.BroadcastFloat64s(frequency), simd.BroadcastFloat64s(float64(n)), simd.BroadcastFloat64s(float64(n-1))
	two52, bits52 := simd.BroadcastFloat64s(0x1p52), simd.BroadcastUint64s(math.Float64bits(0x1p52))

	floor := func(x simd.Float64s) simd.Float64s {
		r := x.Add(magic).Sub(magic)

		return r.Sub(one.Masked(r.Greater(x)))
	}

	lanes := magic.Len()

	var whole [maxLanes]uint64

	j := 0
	for ; j+lanes <= len(times); j += lanes {
		phase := simd.LoadFloat64s(times[j:]).Mul(freq)
		k := floor(phase.Sub(floor(phase)).Mul(per)).Min(last)
		k.Add(two52).ToBits().Sub(bits52).Store(whole[:lanes])

		for lane, k := range whole[:lanes] {
			index[j+lane] = int32(k) //nolint:gosec // k is under maxPhaseBins
		}
	}

	binTail(index[j:], times[j:], frequency, n)
}

// strongestSIMD keeps the strongest dip's pair in each lane, chosen by cross
// products under a mask, and then the strongest lane's.
func strongestSIMD(cWeight, cFlux []float64, w int) (num, den float64) {
	n := len(cWeight) - 1
	zero := simd.BroadcastFloat64s(0)
	bestNum, bestDen := zero, simd.BroadcastFloat64s(1)
	totalW, totalF := simd.BroadcastFloat64s(cWeight[n]), simd.BroadcastFloat64s(cFlux[n])
	lanes := zero.Len()

	lo, hi := cWeight[:n-w+1], cWeight[w:n+1]
	flo, fhi := cFlux[:n-w+1], cFlux[w:n+1]

	k := 0
	for ; k+lanes <= len(lo); k += lanes {
		win := simd.LoadFloat64s(hi[k:]).Sub(simd.LoadFloat64s(lo[k:]))
		fin := simd.LoadFloat64s(fhi[k:]).Sub(simd.LoadFloat64s(flo[k:]))
		wout := totalW.Sub(win)
		dip := totalF.Mul(win).Sub(totalW.Mul(fin))
		num, den := dip.Mul(dip), win.Mul(wout).Mul(wout)
		better := dip.Greater(zero).And(den.Greater(zero)).And(num.Mul(bestDen).Greater(bestNum.Mul(den)))
		bestNum, bestDen = num.IfElse(better, bestNum), den.IfElse(better, bestDen)
	}

	lo, hi = cWeight[1:w], cWeight[n-w+1:n]
	flo, fhi = cFlux[1:w], cFlux[n-w+1:n]

	i := 0
	for ; i+lanes <= len(lo); i += lanes {
		wout := simd.LoadFloat64s(hi[i:]).Sub(simd.LoadFloat64s(lo[i:]))
		fout := simd.LoadFloat64s(fhi[i:]).Sub(simd.LoadFloat64s(flo[i:]))
		win := totalW.Sub(wout)
		dip := totalW.Mul(fout).Sub(totalF.Mul(wout))
		num, den := dip.Mul(dip), win.Mul(wout).Mul(wout)
		better := dip.Greater(zero).And(den.Greater(zero)).And(num.Mul(bestDen).Greater(bestNum.Mul(den)))
		bestNum, bestDen = num.IfElse(better, bestNum), den.IfElse(better, bestDen)
	}

	var nums, dens [maxLanes]float64

	bestNum.Store(nums[:lanes])
	bestDen.Store(dens[:lanes])

	return strongestLane(nums[:lanes], dens[:lanes], cWeight, cFlux, w, k, i)
}
