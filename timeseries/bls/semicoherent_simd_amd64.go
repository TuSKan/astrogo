//go:build goexperiment.simd

package bls

import (
	"math"
	"simd/archsimd"
)

// clearUpper clears the vector registers' upper bits, if the processor has
// any, so that the scalar code after a vector loop runs at its speed. Left
// set, they give each scalar float instruction a false dependency on them.
// In a GOEXPERIMENT=simd build of Go 1.27 every asynchronous preemption
// leaves them set, in code with no vectors too, which made Semicoherent's
// scalar kernel 2.8 times slower (golang/go#81847). Go 1.28 fixes that and
// clears them after vector code itself (golang/go#83344), and then this
// goes.
func clearUpper() {
	if archsimd.X86.AVX() {
		archsimd.ClearAVXUpperBits()
	}
}

// binIndicesArch computes bin indices with direct AVX-512 (512-bit) or AVX2
// (256-bit) instructions, avoiding both portable simd's VPCLMULQDQ 128-bit
// downgrade and emulated magic-number floor.
func binIndicesArch(times []float64, index []int32, frequency, perPhase float64, n int) bool {
	if n > math.MaxInt32 {
		return false
	}

	if archsimd.X86.AVX512() {
		binIndicesAVX512(times, index, frequency, perPhase, n)

		return true
	}

	if archsimd.X86.AVX2() {
		binIndicesAVX2(times, index, frequency, perPhase, n)

		return true
	}

	return false
}

func binIndicesAVX512(times []float64, index []int32, frequency, perPhase float64, n int) {
	freq := archsimd.BroadcastFloat64x8(frequency)
	per := archsimd.BroadcastFloat64x8(perPhase)
	last := archsimd.BroadcastFloat64x8(float64(n - 1))

	index = index[:len(times)]

	j := 0
	for ; j+8 <= len(times); j += 8 {
		p := archsimd.LoadFloat64x8(times[j:]).Mul(freq)
		p.Sub(p.FloorScaled(0)).Mul(per).Min(last).ConvertToInt32().Store(index[j:])
	}

	archsimd.ClearAVXUpperBits()

	for ; j < len(times); j++ {
		p := times[j] * frequency
		index[j] = int32(min(int((p-math.Floor(p))*perPhase), n-1)) //nolint:gosec // bin index is in [0, n-1] and n <= math.MaxInt32
	}
}

func binIndicesAVX2(times []float64, index []int32, frequency, perPhase float64, n int) {
	freq := archsimd.BroadcastFloat64x4(frequency)
	per := archsimd.BroadcastFloat64x4(perPhase)
	last := archsimd.BroadcastFloat64x4(float64(n - 1))

	index = index[:len(times)]

	j := 0
	for ; j+4 <= len(times); j += 4 {
		p := archsimd.LoadFloat64x4(times[j:]).Mul(freq)
		p.Sub(p.Floor()).Mul(per).Min(last).ConvertToInt32().Store(index[j:])
	}

	archsimd.ClearAVXUpperBits()

	for ; j < len(times); j++ {
		p := times[j] * frequency
		index[j] = int32(min(int((p-math.Floor(p))*perPhase), n-1)) //nolint:gosec // bin index is in [0, n-1] and n <= math.MaxInt32
	}
}

// strongestArch scans boxes with direct AVX-512 (512-bit) or AVX2 (256-bit)
// instructions over single-cycle prefix sums, avoiding portable simd's
// VPCLMULQDQ 128-bit downgrade, per-iteration LoadPart checks, and
// second-cycle prefix sums.
func strongestArch(cWeight, cFlux []float64, w int) (float64, float64, bool) {
	if archsimd.X86.AVX512() {
		num, den := strongestAVX512(cWeight, cFlux, w)

		return num, den, true
	}

	if archsimd.X86.AVX2() {
		num, den := strongestAVX2(cWeight, cFlux, w)

		return num, den, true
	}

	return 0, 1, false
}

//nolint:dupl // Float64x8 and Float64x4 are concrete archsimd types requiring separate intrinsic loops.
func strongestAVX512(cWeight, cFlux []float64, w int) (float64, float64) {
	n := len(cWeight) - 1
	zero := archsimd.BroadcastFloat64x8(0)
	bestNum, bestDen := zero, archsimd.BroadcastFloat64x8(1)
	wVec, fVec := archsimd.BroadcastFloat64x8(cWeight[n]), archsimd.BroadcastFloat64x8(cFlux[n])

	lo, hi := cWeight[:n-w+1], cWeight[w:n+1]
	flo, fhi := cFlux[:n-w+1], cFlux[w:n+1]

	k := 0
	for ; k+8 <= len(lo); k += 8 {
		win := archsimd.LoadFloat64x8(hi[k:]).Sub(archsimd.LoadFloat64x8(lo[k:]))
		fin := archsimd.LoadFloat64x8(fhi[k:]).Sub(archsimd.LoadFloat64x8(flo[k:]))
		wout := wVec.Sub(win)
		dip := fVec.Mul(win).Sub(wVec.Mul(fin))
		num, den := dip.Mul(dip), win.Mul(wout).Mul(wout)
		better := dip.Greater(zero).And(den.Greater(zero)).And(num.Mul(bestDen).Greater(bestNum.Mul(den)))
		bestNum, bestDen = num.IfElse(better, bestNum), den.IfElse(better, bestDen)
	}

	outLo, outHi := cWeight[1:w], cWeight[n-w+1:n]
	fOutLo, fOutHi := cFlux[1:w], cFlux[n-w+1:n]

	i := 0
	for ; i+8 <= len(outLo); i += 8 {
		wout := archsimd.LoadFloat64x8(outHi[i:]).Sub(archsimd.LoadFloat64x8(outLo[i:]))
		fout := archsimd.LoadFloat64x8(fOutHi[i:]).Sub(archsimd.LoadFloat64x8(fOutLo[i:]))
		win := wVec.Sub(wout)
		dip := wVec.Mul(fout).Sub(fVec.Mul(wout))
		num, den := dip.Mul(dip), win.Mul(wout).Mul(wout)
		better := dip.Greater(zero).And(den.Greater(zero)).And(num.Mul(bestDen).Greater(bestNum.Mul(den)))
		bestNum, bestDen = num.IfElse(better, bestNum), den.IfElse(better, bestDen)
	}

	var nums, dens [8]float64

	bestNum.Store(nums[:])
	bestDen.Store(dens[:])
	archsimd.ClearAVXUpperBits()

	return reduceStrongest(nums[:], dens[:], cWeight, cFlux, w, k, i)
}

//nolint:dupl // Float64x8 and Float64x4 are concrete archsimd types requiring separate intrinsic loops.
func strongestAVX2(cWeight, cFlux []float64, w int) (float64, float64) {
	n := len(cWeight) - 1
	zero := archsimd.BroadcastFloat64x4(0)
	bestNum, bestDen := zero, archsimd.BroadcastFloat64x4(1)
	wVec, fVec := archsimd.BroadcastFloat64x4(cWeight[n]), archsimd.BroadcastFloat64x4(cFlux[n])

	lo, hi := cWeight[:n-w+1], cWeight[w:n+1]
	flo, fhi := cFlux[:n-w+1], cFlux[w:n+1]

	k := 0
	for ; k+4 <= len(lo); k += 4 {
		win := archsimd.LoadFloat64x4(hi[k:]).Sub(archsimd.LoadFloat64x4(lo[k:]))
		fin := archsimd.LoadFloat64x4(fhi[k:]).Sub(archsimd.LoadFloat64x4(flo[k:]))
		wout := wVec.Sub(win)
		dip := fVec.Mul(win).Sub(wVec.Mul(fin))
		num, den := dip.Mul(dip), win.Mul(wout).Mul(wout)
		better := dip.Greater(zero).And(den.Greater(zero)).And(num.Mul(bestDen).Greater(bestNum.Mul(den)))
		bestNum, bestDen = num.IfElse(better, bestNum), den.IfElse(better, bestDen)
	}

	outLo, outHi := cWeight[1:w], cWeight[n-w+1:n]
	fOutLo, fOutHi := cFlux[1:w], cFlux[n-w+1:n]

	i := 0
	for ; i+4 <= len(outLo); i += 4 {
		wout := archsimd.LoadFloat64x4(outHi[i:]).Sub(archsimd.LoadFloat64x4(outLo[i:]))
		fout := archsimd.LoadFloat64x4(fOutHi[i:]).Sub(archsimd.LoadFloat64x4(fOutLo[i:]))
		win := wVec.Sub(wout)
		dip := wVec.Mul(fout).Sub(fVec.Mul(wout))
		num, den := dip.Mul(dip), win.Mul(wout).Mul(wout)
		better := dip.Greater(zero).And(den.Greater(zero)).And(num.Mul(bestDen).Greater(bestNum.Mul(den)))
		bestNum, bestDen = num.IfElse(better, bestNum), den.IfElse(better, bestDen)
	}

	var nums, dens [4]float64

	bestNum.Store(nums[:])
	bestDen.Store(dens[:])
	archsimd.ClearAVXUpperBits()

	return reduceStrongest(nums[:], dens[:], cWeight, cFlux, w, k, i)
}
