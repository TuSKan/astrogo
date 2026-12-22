//go:build goexperiment.simd

package bls

import "simd/archsimd"

// kernels asks the processor for its vectors rather than the simd package,
// which uses 128 bits on one without VPCLMULQDQ, an instruction these loops do
// not need, unless GODEBUG has simd=+. A processor without AVX2 gets the scalar
// kernel: in 128-bit vectors this one took a fifth longer.
//
// Each of the kernels clears the vector registers' upper bits after a loop, so
// that the scalar code after it runs at its speed. Left set, they give each
// scalar float instruction a false dependency on them. In a GOEXPERIMENT=simd
// build of Go 1.27 every asynchronous preemption leaves them set, in code with
// no vectors too, which made the scalar kernel 2.8 times slower
// (golang/go#81847). Go 1.28 fixes that and clears them after vector code
// itself (golang/go#83344), and then the calls go.
func kernels() []kernel {
	var ks []kernel

	if archsimd.X86.AVX512() {
		ks = append(ks, kernel{name: "AVX-512", bin: binAVX512, strongest: strongestAVX512})
	}

	if archsimd.X86.AVX2() {
		ks = append(ks, kernel{name: "AVX2", bin: binAVX2, strongest: strongestAVX2})
	}

	return append(ks, scalar)
}

func binAVX512(index []int32, times []float64, frequency float64, n int) {
	freq, per := archsimd.BroadcastFloat64x8(frequency), archsimd.BroadcastFloat64x8(float64(n))
	last := archsimd.BroadcastFloat64x8(float64(n - 1))

	j := 0
	for ; j+8 <= len(times); j += 8 {
		phase := archsimd.LoadFloat64x8(times[j:]).Mul(freq)
		phase.Sub(phase.FloorScaled(0)).Mul(per).Min(last).ConvertToInt32().Store(index[j:])
	}

	archsimd.ClearAVXUpperBits()
	binTail(index[j:], times[j:], frequency, n)
}

// strongestAVX512 keeps the strongest dip's pair in each lane, chosen by cross
// products under a mask, and then the strongest lane's.
//
//nolint:dupl // archsimd's vector types share no interface that inlines.
func strongestAVX512(cWeight, cFlux []float64, w int) (num, den float64) {
	n := len(cWeight) - 1
	zero := archsimd.BroadcastFloat64x8(0)
	bestNum, bestDen := zero, archsimd.BroadcastFloat64x8(1)
	totalW, totalF := archsimd.BroadcastFloat64x8(cWeight[n]), archsimd.BroadcastFloat64x8(cFlux[n])

	lo, hi := cWeight[:n-w+1], cWeight[w:n+1]
	flo, fhi := cFlux[:n-w+1], cFlux[w:n+1]

	k := 0
	for ; k+8 <= len(lo); k += 8 {
		win := archsimd.LoadFloat64x8(hi[k:]).Sub(archsimd.LoadFloat64x8(lo[k:]))
		fin := archsimd.LoadFloat64x8(fhi[k:]).Sub(archsimd.LoadFloat64x8(flo[k:]))
		wout := totalW.Sub(win)
		dip := totalF.Mul(win).Sub(totalW.Mul(fin))
		num, den := dip.Mul(dip), win.Mul(wout).Mul(wout)
		better := dip.Greater(zero).And(den.Greater(zero)).And(num.Mul(bestDen).Greater(bestNum.Mul(den)))
		bestNum, bestDen = num.IfElse(better, bestNum), den.IfElse(better, bestDen)
	}

	lo, hi = cWeight[1:w], cWeight[n-w+1:n]
	flo, fhi = cFlux[1:w], cFlux[n-w+1:n]

	i := 0
	for ; i+8 <= len(lo); i += 8 {
		wout := archsimd.LoadFloat64x8(hi[i:]).Sub(archsimd.LoadFloat64x8(lo[i:]))
		fout := archsimd.LoadFloat64x8(fhi[i:]).Sub(archsimd.LoadFloat64x8(flo[i:]))
		win := totalW.Sub(wout)
		dip := totalW.Mul(fout).Sub(totalF.Mul(wout))
		num, den := dip.Mul(dip), win.Mul(wout).Mul(wout)
		better := dip.Greater(zero).And(den.Greater(zero)).And(num.Mul(bestDen).Greater(bestNum.Mul(den)))
		bestNum, bestDen = num.IfElse(better, bestNum), den.IfElse(better, bestDen)
	}

	var nums, dens [8]float64

	bestNum.Store(nums[:])
	bestDen.Store(dens[:])
	archsimd.ClearAVXUpperBits()

	return strongestLane(nums[:], dens[:], cWeight, cFlux, w, k, i)
}

func binAVX2(index []int32, times []float64, frequency float64, n int) {
	freq, per := archsimd.BroadcastFloat64x4(frequency), archsimd.BroadcastFloat64x4(float64(n))
	last := archsimd.BroadcastFloat64x4(float64(n - 1))

	j := 0
	for ; j+4 <= len(times); j += 4 {
		phase := archsimd.LoadFloat64x4(times[j:]).Mul(freq)
		phase.Sub(phase.Floor()).Mul(per).Min(last).ConvertToInt32().Store(index[j:])
	}

	archsimd.ClearAVXUpperBits()
	binTail(index[j:], times[j:], frequency, n)
}

// strongestAVX2 is strongestAVX512 in 256-bit vectors.
//
//nolint:dupl // archsimd's vector types share no interface that inlines.
func strongestAVX2(cWeight, cFlux []float64, w int) (num, den float64) {
	n := len(cWeight) - 1
	zero := archsimd.BroadcastFloat64x4(0)
	bestNum, bestDen := zero, archsimd.BroadcastFloat64x4(1)
	totalW, totalF := archsimd.BroadcastFloat64x4(cWeight[n]), archsimd.BroadcastFloat64x4(cFlux[n])

	lo, hi := cWeight[:n-w+1], cWeight[w:n+1]
	flo, fhi := cFlux[:n-w+1], cFlux[w:n+1]

	k := 0
	for ; k+4 <= len(lo); k += 4 {
		win := archsimd.LoadFloat64x4(hi[k:]).Sub(archsimd.LoadFloat64x4(lo[k:]))
		fin := archsimd.LoadFloat64x4(fhi[k:]).Sub(archsimd.LoadFloat64x4(flo[k:]))
		wout := totalW.Sub(win)
		dip := totalF.Mul(win).Sub(totalW.Mul(fin))
		num, den := dip.Mul(dip), win.Mul(wout).Mul(wout)
		better := dip.Greater(zero).And(den.Greater(zero)).And(num.Mul(bestDen).Greater(bestNum.Mul(den)))
		bestNum, bestDen = num.IfElse(better, bestNum), den.IfElse(better, bestDen)
	}

	lo, hi = cWeight[1:w], cWeight[n-w+1:n]
	flo, fhi = cFlux[1:w], cFlux[n-w+1:n]

	i := 0
	for ; i+4 <= len(lo); i += 4 {
		wout := archsimd.LoadFloat64x4(hi[i:]).Sub(archsimd.LoadFloat64x4(lo[i:]))
		fout := archsimd.LoadFloat64x4(fhi[i:]).Sub(archsimd.LoadFloat64x4(flo[i:]))
		win := totalW.Sub(wout)
		dip := totalW.Mul(fout).Sub(totalF.Mul(wout))
		num, den := dip.Mul(dip), win.Mul(wout).Mul(wout)
		better := dip.Greater(zero).And(den.Greater(zero)).And(num.Mul(bestDen).Greater(bestNum.Mul(den)))
		bestNum, bestDen = num.IfElse(better, bestNum), den.IfElse(better, bestDen)
	}

	var nums, dens [4]float64

	bestNum.Store(nums[:])
	bestDen.Store(dens[:])
	archsimd.ClearAVXUpperBits()

	return strongestLane(nums[:], dens[:], cWeight, cFlux, w, k, i)
}
