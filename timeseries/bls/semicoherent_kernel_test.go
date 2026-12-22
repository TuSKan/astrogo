package bls

import (
	"math"
	"math/rand/v2"
	"testing"

	"github.com/TuSKan/astrogo/unit"
)

// Semicoherent takes the first kernel, and the scalar one, which every
// processor can run, comes last. The tests below go through all of them.
func TestKernelsEndWithTheScalarOne(t *testing.T) {
	t.Parallel()

	ks := kernels()
	if last := ks[len(ks)-1].name; last != "scalar" {
		t.Errorf("the last kernel is %s, want the scalar one", last)
	}
}

// The fold puts each measurement in the bin ⌊(φ − ⌊φ⌋)·n⌋, at most n − 1, of
// its phase φ, with every kernel: the vector folds' floors are math.Floor's.
// The row counts cross a vector's width and foldChunk, and the times are
// negative and positive, some on a bin's edge, some so little below a whole
// phase that φ − ⌊φ⌋ rounds to one, and some up to nearly maxPhase cycles away.
func TestFoldBinsEachMeasurementByItsPhase(t *testing.T) {
	t.Parallel()

	for _, kern := range kernels() {
		t.Run(kern.name, func(t *testing.T) {
			t.Parallel()

			r := rand.New(rand.NewPCG(3, 4))

			for _, rows := range []int{0, 1, 7, 8, 9, 31, 255, 256, 257, 1000} {
				for _, p := range []float64{.5013, 10.0 / 3, 13, 24.9} {
					n := int(math.Ceil(p * 72))

					s := segment{time: make([]float64, rows), weight: make([]float64, rows), flux: make([]float64, rows)}
					for j := range rows {
						s.time[j], s.weight[j], s.flux[j] = -500+1000*r.Float64(), r.Float64(), r.NormFloat64()

						switch j % 5 {
						case 1:
							s.time[j] = float64(r.IntN(9*n)-4*n) * p / float64(n)
						case 3:
							s.time[j] = -1e-18 * r.Float64()
						case 4:
							s.time[j] = .99 * maxPhase * p * (2*r.Float64() - 1)
						}
					}

					b := newBins(kern, n)
					kern.fold(b, s, 1/p, n)

					want := make([]sums, n)

					for j, tj := range s.time {
						phase := float64(tj * (1 / p))
						k := min(int((phase-math.Floor(phase))*float64(n)), n-1)
						want[k] = want[k].plus(sums{s.weight[j], s.flux[j]})
					}

					for k := range n {
						if b.wf[k] != want[k] {
							t.Fatalf("%d rows, period %v: bin %d holds %v, want %v", rows, p, k, b.wf[k], want[k])
						}
					}
				}
			}
		})
	}
}

// strongest finds the box whose dip has the most power, with every kernel, over
// prefix sums with empty bins, for every count of boxes up to past a vector's
// width several times, and every width.
func TestStrongestIsTheMostPowerfulDip(t *testing.T) {
	t.Parallel()

	for _, kern := range kernels() {
		t.Run(kern.name, func(t *testing.T) {
			t.Parallel()

			r := rand.New(rand.NewPCG(5, 6))

			for n := 2; n <= 70; n++ {
				// Two cycles, so that no box here wraps.
				cWeight, cFlux := make([]float64, 2*n+1), make([]float64, 2*n+1)
				weight, flux := make([]float64, n), make([]float64, n)

				for k := range n {
					if r.Float64() < .7 {
						weight[k] = r.Float64() / float64(n)
						flux[k] = r.NormFloat64() * weight[k]
					}
				}

				for k := range 2 * n {
					cWeight[k+1], cFlux[k+1] = cWeight[k]+weight[k%n], cFlux[k]+flux[k%n]
				}

				for w := 1; w < n; w++ {
					want := 0.0

					for k := range n {
						win, wout := 0.0, 0.0

						for i := range n {
							if i < w {
								win += weight[(k+i)%n]
							} else {
								wout += weight[(k+i)%n]
							}
						}

						if win == 0 || wout == 0 {
							continue
						}

						if depth := (cFlux[k+n]-cFlux[k+w])/wout - (cFlux[k+w]-cFlux[k])/win; depth > 0 {
							want = max(want, win*depth*depth)
						}
					}

					num, den := kern.strongest(cWeight[:n+1], cFlux[:n+1], w)
					if got := num / den; !(math.Abs(got-want) <= 1e-12*want) {
						t.Fatalf("%d bins, boxes of %d: W·depth² %v, want %v", n, w, got, want)
					}
				}
			}
		})
	}
}

// A measurement whose weight is lost to rounding beside the rest's leaves the
// boxes that hold all of the rest, or that leave it out alone, no weight
// outside them but some flux. Every kernel passes over them, where a power
// over that weight would be infinite.
func TestStrongestPassesOverAWeightLostToRounding(t *testing.T) {
	t.Parallel()

	for _, kern := range kernels() {
		t.Run(kern.name, func(t *testing.T) {
			t.Parallel()

			const n = 64

			for _, light := range []int{0, 40} {
				cWeight, cFlux := make([]float64, n+1), make([]float64, n+1)

				lost := false

				for k := range n {
					var bin sums

					switch k {
					case light:
						bin = sums{1e-20, 1e-20}
					case 20:
						bin = sums{.5, -1e-19}
					case 21:
						bin = sums{.5, 1e-19}
					}

					cWeight[k+1], cFlux[k+1] = cWeight[k]+bin.weight, cFlux[k]+bin.flux
					lost = lost || bin.weight > 0 && cWeight[k+1] == cWeight[k]
				}

				if light > 20 && !lost {
					t.Fatal("the light measurement's weight is not lost")
				}

				for w := 1; w < n; w++ {
					if num, den := kern.strongest(cWeight, cFlux, w); !(den > 0) || !finite(num/den) {
						t.Errorf("light bin %d, boxes of %d: pair %v and %v, want a finite power", light, w, num, den)
					}
				}
			}
		})
	}
}

// Every kernel gives Semicoherent's scan the same power but for rounding, at
// periods whose bins are of every number modulo a vector's.
func TestScanDoesNotDependOnTheKernel(t *testing.T) {
	t.Parallel()

	r := rand.New(rand.NewPCG(7, 8))

	segs := make([]segment, 3)
	for i := range segs {
		rows := 700 + 41*i
		s := segment{time: make([]float64, rows), weight: make([]float64, rows), flux: make([]float64, rows), total: 1e6}

		for j := range rows {
			s.time[j], s.weight[j] = 90*float64(i)+float64(j)*.0204, 1/float64(rows)
			s.flux[j] = r.NormFloat64() * s.weight[j]
		}

		segs[i] = s
	}

	durations := []unit.Duration{unit.Days(.1), unit.Days(.13), unit.Days(.17), unit.Days(.25), unit.Days(.5)}
	step := durations[0].Days() / 3

	for _, kern := range kernels() {
		t.Run(kern.name, func(t *testing.T) {
			t.Parallel()

			for i := range 40 {
				period := unit.Days(1.3 + .037*float64(i))
				got, want := make([]float64, len(durations)), make([]float64, len(durations))

				for _, run := range []struct {
					kern kernel
					out  []float64
				}{{kern, got}, {scalar, want}} {
					if err := newBins(run.kern, 512).scan(segs, period, durations, step, run.out); err != nil {
						t.Fatal(err)
					}
				}

				for d := range durations {
					if !(want[d] > 0) || !(math.Abs(got[d]-want[d]) <= 1e-13*want[d]) {
						t.Fatalf("period %v, duration %v: power %v, want the scalar kernel's %v", period, durations[d], got[d], want[d])
					}
				}
			}
		})
	}
}

// BenchmarkScan scans a season of Kepler's 29.4-minute exposures at 13 days
// with each kernel, single-threaded, and times the kernel's two loops apart:
// the fold, and the strongest box of 4 hours. With GOEXPERIMENT=simd on an
// Intel processor the scalar one can read about three times slower than it is:
// preemption leaves the upper halves of the vector registers set
// (golang/go#81847). The default build times it.
func BenchmarkScan(b *testing.B) {
	s := segment{total: 1}
	for j := range 4400 {
		s.time = append(s.time, float64(j)*.0204)
		s.weight = append(s.weight, 1./4400)
		s.flux = append(s.flux, .001*math.Sin(float64(j))/4400)
	}

	durations := []unit.Duration{unit.Hours(1), unit.Hours(2), unit.Hours(3), unit.Hours(4), unit.Hours(6)}
	out := make([]float64, len(durations))

	for _, k := range kernels() {
		bins := newBins(k, 1000)
		all := func() error { return bins.scan([]segment{s}, unit.Days(13), durations, 1./72, out) }

		// This leaves the prefix sums that strongest reads.
		if err := all(); err != nil {
			b.Fatal(err)
		}

		b.Run(k.name+"/all", func(b *testing.B) {
			for b.Loop() {
				if err := all(); err != nil {
					b.Fatal(err)
				}
			}
		})

		b.Run(k.name+"/fold", func(b *testing.B) {
			for b.Loop() {
				k.fold(bins, s, 1./13, 936)
			}
		})

		b.Run(k.name+"/strongest", func(b *testing.B) {
			for b.Loop() {
				k.strongest(bins.cWeight[:937], bins.cFlux[:937], 12)
			}
		})
	}
}
