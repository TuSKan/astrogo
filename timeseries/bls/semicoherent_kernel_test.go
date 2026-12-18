package bls

import (
	"math"
	"math/rand/v2"
	"testing"
)

// The fold puts each measurement in the bin ⌊(φ − ⌊φ⌋)·n⌋, at most n − 1, of
// its phase φ, in either build: the vector fold's floor is math.Floor's. The
// row counts cross a vector's width and foldChunk, and the times are negative
// and positive.
func TestFoldBinsEachMeasurementByItsPhase(t *testing.T) {
	t.Parallel()

	r := rand.New(rand.NewPCG(3, 4))

	for _, rows := range []int{0, 1, 7, 8, 9, 31, 255, 256, 257, 1000} {
		s := segment{time: make([]float64, rows), weight: make([]float64, rows), flux: make([]float64, rows)}
		for j := range rows {
			s.time[j], s.weight[j], s.flux[j] = -500+1000*r.Float64(), r.Float64(), r.NormFloat64()
		}

		for _, p := range []float64{.5013, 10.0 / 3, 13, 24.9} {
			n := int(math.Ceil(p * 72))
			b := newBins(n)
			b.fold(s, 1/p, float64(n), n)

			weight, flux := make([]float64, n), make([]float64, n)

			for j, tj := range s.time {
				phase := tj * (1 / p)
				k := min(int((phase-math.Floor(phase))*float64(n)), n-1)
				weight[k] += s.weight[j]
				flux[k] += s.flux[j]
			}

			for k := range n {
				if b.weight[k] != weight[k] || b.flux[k] != flux[k] {
					t.Fatalf("%d rows, period %v: bin %d holds %v and %v, want %v and %v", rows, p, k, b.weight[k], b.flux[k], weight[k], flux[k])
				}
			}
		}
	}
}

// strongest finds the box whose dip has the most power, in either build, over
// prefix sums with empty bins, for every count of boxes up to past a vector's
// width twice, and every width.
func TestStrongestIsTheMostPowerfulDip(t *testing.T) {
	t.Parallel()

	r := rand.New(rand.NewPCG(5, 6))

	for n := 2; n <= 70; n++ {
		cWeight, cFlux := make([]float64, 2*n+1), make([]float64, 2*n+1)
		weight, flux := make([]float64, n), make([]float64, n)

		for k := range n {
			if r.Float64() < .7 {
				weight[k] = r.Float64() / float64(n)
				flux[k] = r.NormFloat64() * weight[k]
			}
		}

		for k := range n {
			cWeight[k+1], cFlux[k+1] = cWeight[k]+weight[k], cFlux[k]+flux[k]
		}

		for k := range n {
			cWeight[n+k+1], cFlux[n+k+1] = cWeight[k+1]+cWeight[n], cFlux[k+1]+cFlux[n]
		}

		for w := 1; w < n; w++ {
			want := 0.0

			for k := range n {
				win, wout := cWeight[k+w]-cWeight[k], cWeight[k+n]-cWeight[k+w]
				if win == 0 || wout == 0 {
					continue
				}

				if depth := (cFlux[k+n]-cFlux[k+w])/wout - (cFlux[k+w]-cFlux[k])/win; depth > 0 {
					want = max(want, win*depth*depth)
				}
			}

			num, den := strongest(cWeight[:n], cWeight[w:w+n], cWeight[n:2*n], cFlux[:n], cFlux[w:w+n], cFlux[n:2*n])
			if got := num / den; math.Abs(got-want) > 1e-12*want {
				t.Fatalf("%d bins, boxes of %d: W·depth² %v, want %v", n, w, got, want)
			}
		}
	}
}
