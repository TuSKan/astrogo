package bls

import (
	"cmp"
	"fmt"
	"math"
	"slices"

	"github.com/TuSKan/astrogo/timeseries"
	"github.com/TuSKan/astrogo/unit"
)

// maxPhaseBins bounds the phase bins of one period of a semicoherent search,
// which each of its goroutines holds in memory.
const maxPhaseBins = 1 << 24

// Semicoherent returns, for each period of grid in input order, a power at each
// of its durations in order: the sum over the light curve's segments of the
// power of the strongest box of that duration in the segment alone, each
// segment folded at the period by itself, so the result is the sum of each
// segment's searched apart. A periodic dip adds its power from every segment
// whatever its phase in each, so a period grid fine enough to hold a transit's
// phase over the longest segment, rather than over the whole light curve, finds
// it; that grid is coarser by the ratio of the two spans. A candidate's period
// is then refined over the whole light curve: by Semicoherent with no Segments,
// a single segment, and finally by Search. Segments nil puts every measurement
// in one segment.
//
// A period P is cut into ⌈P/s⌉ equal phase bins, s a third of the shortest
// duration, the phase of a time offset t being t/P − ⌊t/P⌋. A box is the
// duration's nearest whole number of consecutive bins, so at least three, and
// wraps across phase zero; a duration that rounds to every bin adds no power at
// that period. A box's power is the one Search gives, ½·W·δ², for a dip of
// depth δ > 0 holding inverse variance W, against the weighted mean of the
// segment's measurements outside it. A segment adds the power of its strongest
// such box, or none if no box holds a dip: a box holding none or all of its
// measurements has no depth.
//
// The light curve's times, fluxes and errors are as Search requires, and
// Segments nil or one label per measurement; the measurements may come in any
// order, and each segment's are summed in time order, those at the same time in
// input order. The grid is as Search requires, and its longest period must need
// at most 2²⁴ bins. Otherwise the error wraps [ErrInvalidInput]; a segment's
// mean flux or a power that float64 cannot represent wraps [ErrNumericRange],
// and a power's error is the first failing period's, in grid order.
// Semicoherent spreads the periods over up to GOMAXPROCS goroutines, and its
// result does not depend on how many; each works in memory proportional to the
// longest period's bins. Concurrent searches can share inputs. Semicoherent
// neither mutates nor retains them. Built with GOEXPERIMENT=simd, it bins the
// measurements and scores the boxes with the simd package's vectors, in the
// same bins, to the same powers but for rounding.
func Semicoherent(curve timeseries.LightCurve, grid Grid) ([][]float64, error) {
	step, err := phaseStep(grid, 3)
	if err != nil {
		return nil, err
	}

	longest := int(math.Ceil(slices.Max(grid.Periods).Days() / step))
	if longest > maxPhaseBins {
		return nil, fmt.Errorf("%w: the longest period needs %d phase bins, more than %d", ErrInvalidInput, longest, maxPhaseBins)
	}

	if _, _, err := observations(curve); err != nil {
		return nil, err
	}

	segs, err := segmented(curve)
	if err != nil {
		return nil, err
	}

	nd := len(grid.Durations)
	flat := make([]float64, len(grid.Periods)*nd)

	power := make([][]float64, len(grid.Periods))
	for i := range power {
		power[i] = flat[i*nd : (i+1)*nd : (i+1)*nd]
	}

	err = eachPeriod(len(power), func() func(int) error {
		b := newBins(longest)

		return func(i int) error {
			return b.scan(segs, grid.Periods[i], grid.Durations, step, power[i])
		}
	})
	if err != nil {
		return nil, err
	}

	return power, nil
}

// segment holds one segment's measurements in time order: their time offsets
// in days, their weights, and their fluxes less the segment's weighted mean
// flux, times their weights. Each segment depends on its own measurements
// alone, so a light curve's power is the sum of its segments' searched apart.
type segment struct {
	time, weight, flux []float64
	total              float64
}

// segmented splits a light curve that observations accepts into its segments,
// in increasing label order.
func segmented(curve timeseries.LightCurve) ([]segment, error) {
	labels, n := curve.Segments, len(curve.TimeOffsets)
	if labels != nil && len(labels) != n {
		return nil, fmt.Errorf("%w: %d segment labels for %d measurements", ErrInvalidInput, len(labels), n)
	}

	time := make([]float64, n)
	for i, t := range curve.TimeOffsets {
		time[i] = t.Days()
	}

	order := make([]int, n)
	for i := range order {
		order[i] = i
	}

	label := func(i int) int {
		if labels == nil {
			return 0
		}

		return labels[i]
	}

	slices.SortStableFunc(order, func(a, b int) int {
		return cmp.Or(cmp.Compare(label(a), label(b)), cmp.Compare(time[a], time[b]))
	})

	var segs []segment

	for lo := 0; lo < len(order); {
		hi := lo + 1
		for hi < len(order) && label(order[hi]) == label(order[lo]) {
			hi++
		}

		s := segment{time: make([]float64, hi-lo), weight: make([]float64, hi-lo), flux: make([]float64, hi-lo)}

		var total sums

		for j, i := range order[lo:hi] {
			sigma := curve.FluxSigma[i]
			s.time[j], s.weight[j] = time[i], (1/sigma)/sigma
			total = total.plus(sums{s.weight[j], s.weight[j] * curve.Flux[i]})
		}

		mean := total.flux / total.weight
		if !finite(mean) {
			return nil, fmt.Errorf("%w: unrepresentable weighted mean flux of segment %d", ErrNumericRange, label(order[lo]))
		}

		// Weights summing to one keep a box's sums, and the products scan
		// compares, near one whatever the flux errors' scale.
		s.total = total.weight
		for j, i := range order[lo:hi] {
			s.weight[j] /= s.total
			s.flux[j] = (curve.Flux[i] - mean) * s.weight[j]
		}

		segs = append(segs, s)
		lo = hi
	}

	return segs, nil
}

// bins holds one period's phase bins: each bin's summed weight and weighted
// flux, and their prefix sums over two folded cycles, so that a box wrapping
// across phase zero, and the bins outside it, are each one difference. Bins
// holding no measurement add exactly zero, so a box or its complement holding
// none has a weight of exactly zero. The second cycle's sums are the first's
// plus the segment's total weight and flux. The fold and the scan for the
// strongest box are built with the simd package's vectors when the toolchain
// has it, GOEXPERIMENT=simd, and scalar otherwise.
type bins struct {
	weight, flux   []float64
	cWeight, cFlux []float64
	widths         []int
}

func newBins(n int) bins {
	return bins{
		weight: make([]float64, n), flux: make([]float64, n),
		cWeight: make([]float64, 2*n+1), cFlux: make([]float64, 2*n+1),
	}
}

func (b *bins) scan(segs []segment, period unit.Duration, durations []unit.Duration, step float64, out []float64) error {
	p := period.Days()
	n := int(math.Ceil(p / step))
	frequency, perPhase := 1/p, float64(n)

	// n ≥ P/s, so every duration, at least 3s, rounds to at least 3 bins.
	b.widths = b.widths[:0]
	for _, d := range durations {
		b.widths = append(b.widths, int(math.Round(d.Days()/p*perPhase)))
	}

	// Local slices keep their bounds in registers through the loops.
	weight, flux, cWeight, cFlux := b.weight[:n], b.flux[:n], b.cWeight[:2*n+1], b.cFlux[:2*n+1]

	for _, s := range segs {
		clear(weight)
		clear(flux)

		b.fold(s, frequency, perPhase, n)

		for k := range n {
			cWeight[k+1] = cWeight[k] + weight[k]
			cFlux[k+1] = cFlux[k] + flux[k]
		}

		for k := range n {
			cWeight[n+k+1] = cWeight[k+1] + cWeight[n]
			cFlux[n+k+1] = cFlux[k+1] + cFlux[n]
		}

		for d, w := range b.widths {
			if w >= n {
				continue
			}

			// The box starting at bin k spans cWeight[k:k+w+1] and its
			// complement cWeight[k+w:k+n+1], so the three bounds of the
			// boxes are the prefix sums from 0, w and n, n of each. With W
			// and F a box's weight and weighted flux, and W' and F' those of
			// the bins outside it, the depth F'/W' − F/W is (F'W − FW')/(WW'),
			// positive with F'W − FW', and the power ½·W·depth² is
			// (F'W − FW')²/(2WW'²), the weights scaled back by the segment's
			// total. strongest returns the strongest dip's (F'W − FW')² and
			// WW'², 0 and 1 if there is none, comparing boxes by cross
			// products with no division. A box or a complement holding no
			// measurement has a weight and a flux of exactly zero, so
			// F'W − FW' is zero and it is passed over.
			num, den := strongest(cWeight[:n], cWeight[w:w+n], cWeight[n:2*n], cFlux[:n], cFlux[w:w+n], cFlux[n:2*n])

			best := s.total * (num / den) / 2
			if !finite(best) {
				return fmt.Errorf("%w: unrepresentable power at period %v", ErrNumericRange, period)
			}

			out[d] += best
		}
	}

	return nil
}
