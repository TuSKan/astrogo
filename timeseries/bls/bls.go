// Package bls searches a light curve for periodic box-shaped dips with the Box
// Least Squares method of Kovács, Zucker & Mazeh (2002, A&A 391, 369),
// weighting each measurement by its inverse variance. It searches a
// [timeseries.LightCurve] and gives each trial period's best box as a
// [timeseries.Ephemeris]. For transit work, pass barycentric exposure
// midpoints relative to one origin. The caller selects the exposures, removes
// trends, chooses the trial grid, and interprets aliases and candidate
// periods.
//
// The power of a box is half the χ² it removes from a constant light curve
// when the level outside it is taken as known, ½·W·δ², with W the summed
// inverse variance inside the box and δ its depth: the objective Astropy's
// BoxLeastSquares calls "likelihood". Each period and duration costs
// O(N log N) for N measurements.
package bls

import (
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/TuSKan/astrogo/timeseries"
	"github.com/TuSKan/astrogo/unit"
)

// ErrInvalidInput marks malformed light curves and search grids.
var ErrInvalidInput = errors.New("bls: invalid input")

// ErrNumericRange marks a search beyond float64 resolution or range.
var ErrNumericRange = errors.New("bls: numeric range exceeded")

// Grid gives the periods to evaluate and the box widths to try at every period.
type Grid struct {
	Periods   []unit.Duration
	Durations []unit.Duration
}

// Trial describes the highest-power supported dip at one period. Its
// Ephemeris holds the period, the box's width on the phase grid as its
// Duration, and the box's center as its Midpoint, in [0, Period) from the
// caller's time origin.
type Trial struct {
	timeseries.Ephemeris

	Valid      bool    // False if no box separates a dip from a measured baseline.
	Depth      float64 // Out-of-box minus in-box weighted mean flux.
	DepthSigma float64 // One-sigma depth error, assuming independent measurement errors.
	Power      float64 // ½·W·Depth², W the summed inverse variance inside the box.
}

type sums struct{ weight, flux float64 }

func (a sums) plus(b sums) sums {
	return sums{a.weight + b.weight, a.flux + b.flux}
}

type observation struct {
	time float64
	sums sums
}

func finite(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }

func observations(curve timeseries.LightCurve) ([]observation, float64, error) {
	n := len(curve.TimeOffsets)
	if n < 2 || len(curve.Flux) != n || len(curve.FluxSigma) != n {
		return nil, 0, fmt.Errorf("%w: need at least two aligned times, fluxes and uncertainties", ErrInvalidInput)
	}

	data := make([]observation, n)
	origin := math.Inf(1)

	var totalWeight, totalAbsFlux float64

	for i, t := range curve.TimeOffsets {
		y, sigma := curve.Flux[i], curve.FluxSigma[i]
		if !finite(t.Seconds()) || !finite(y) || !finite(sigma) || sigma <= 0 {
			return nil, 0, fmt.Errorf("%w: invalid time, flux or uncertainty at observation %d", ErrInvalidInput, i)
		}

		w := (1 / sigma) / sigma
		wy := (y - curve.Flux[0]) * w
		totalWeight += w

		totalAbsFlux += math.Abs(wy)
		if w == 0 || !finite(totalWeight) || !finite(totalAbsFlux) {
			return nil, 0, fmt.Errorf("%w: unrepresentable weighted flux or variance at observation %d", ErrNumericRange, i)
		}

		data[i] = observation{t.Days(), sums{w, wy}}
		origin = min(origin, data[i].time)
	}

	// Finite: a finite unit.Duration in seconds is a finite span in days.
	for i := range data {
		data[i].time -= origin
	}

	return data, origin, nil
}

func phaseStep(grid Grid) (float64, error) {
	if len(grid.Periods) == 0 || len(grid.Durations) == 0 {
		return 0, fmt.Errorf("%w: empty period or duration grid", ErrInvalidInput)
	}

	for _, values := range [][]unit.Duration{grid.Periods, grid.Durations} {
		for _, v := range values {
			if !finite(v.Seconds()) || v.Days() <= 0 {
				return 0, fmt.Errorf("%w: periods and durations must be positive and finite", ErrInvalidInput)
			}
		}
	}

	if slices.Max(grid.Durations) >= slices.Min(grid.Periods) {
		return 0, fmt.Errorf("%w: every duration must be shorter than every period", ErrInvalidInput)
	}

	step := slices.Min(grid.Durations).Days() / 10
	// We index two folded cycles. Each bin and its successor must be
	// distinguishable in a float64 even on the second cycle.
	if step == 0 || slices.Max(grid.Periods).Days()/step >= 1<<51 {
		return 0, fmt.Errorf("%w: phase spacing too fine to resolve at the largest period", ErrNumericRange)
	}

	return step, nil
}

// Search returns one trial per input period, in input order. The light
// curve's measurements may come in any order, repeated times being separate
// samples; every time and flux must be finite and every FluxSigma positive and
// finite, and Segments are ignored. Phase bin spacing is one tenth the
// shortest trial duration, anchored at the earliest sample.
// Durations are rounded to the nearest whole bin, and one that rounds to the
// whole period is skipped at that period. Windows include their left
// edge and exclude their right edge. Bins wrap across phase zero.
// Exact power ties prefer the shorter fitted width, then the earliest canonical
// midpoint. An unsupported trial retains its period and has zero fit fields.
// Invalid inputs or unrepresentable numerical results return an error and no
// partial results, wrapping [ErrInvalidInput] or [ErrNumericRange]. Concurrent
// searches can share inputs. Search neither mutates nor retains them.
func Search(curve timeseries.LightCurve, grid Grid) ([]Trial, error) {
	step, err := phaseStep(grid)
	if err != nil {
		return nil, err
	}

	data, origin, err := observations(curve)
	if err != nil {
		return nil, err
	}

	n := len(data)
	phases := make([]observation, n)
	scratch := make([]observation, n)
	bins := make([]int64, 2*n)
	tree := make([]sums, 2*n)

	trials := make([]Trial, len(grid.Periods))
	for i, p := range grid.Periods {
		for j, obs := range data {
			phases[j] = observation{fold(obs.time, p.Days()), obs.sums}
		}

		for j, obs := range sortPhases(phases, scratch) {
			bins[j] = int64(math.Floor(obs.time / step))
			bins[n+j] = int64(math.Floor((obs.time + p.Days()) / step))
			tree[n+j] = obs.sums
		}

		for j := n - 1; j > 0; j-- {
			tree[j] = tree[2*j].plus(tree[2*j+1])
		}

		best := Trial{Period: p}
		for _, d := range grid.Durations {
			err = searchWidth(&best, bins, tree, step, origin, d.Days())
			if err != nil {
				return nil, err
			}
		}

		trials[i] = best
	}

	return trials, nil
}

// fold returns math.Mod(t, period), bit for bit, for finite t ≥ 0 and finite
// period > 0. The remainder is representable, so t − q·period rounded once,
// as math.FMA rounds, is exact when q is the true quotient. Below 2⁵² the
// integer under t/period is a float64, so rounding t/period never falls below
// it: q is the true quotient or one more, and then the remainder is negative.
// math.Mod reduces by repeated scaling instead, one step per binary order of
// t/period, and cost a fifth of a search.
func fold(t, period float64) float64 {
	q := math.Floor(t / period)
	if q >= 1<<52 {
		return math.Mod(t, period)
	}

	if r := math.FMA(-q, period, t); r >= 0 {
		return r
	}

	return math.FMA(-(q - 1), period, t)
}

// sortPhases orders phases by time, keeping input order among equal times, and
// returns whichever of phases and scratch holds the result. Folded times are
// finite and non-negative, so their IEEE 754 bit patterns order as unsigned
// integers, and a least-significant-digit radix sort on those bits is stable:
// at most eight linear passes, skipping each byte every time shares.
// slices.SortStableFunc costs O(n log² n) moves, and on light curves of tens
// of thousands of exposures it dominated a search.
func sortPhases(phases, scratch []observation) []observation {
	var counts [8][256]int

	for _, obs := range phases {
		for d := range counts {
			counts[d][digit(obs.time, d)]++
		}
	}

	src, dst := phases, scratch

	for d := range counts {
		c := &counts[d]
		if c[digit(src[0].time, d)] == len(src) {
			continue
		}

		offset := 0
		for b, count := range c {
			c[b], offset = offset, offset+count
		}

		for _, obs := range src {
			b := digit(obs.time, d)
			dst[c[b]] = obs
			c[b]++
		}

		src, dst = dst, src
	}

	return src
}

// digit returns byte d of x's bit pattern, counting from the least significant.
func digit(x float64, d int) uint64 { return (math.Float64bits(x) >> (8 * d)) & 0xff }

// sumRange sums disjoint subsets directly. Subtracting nearly equal cumulative
// weights loses a low-weight baseline when a few exposures dominate a transit.
func sumRange(tree []sums, lo, hi int) sums {
	n := len(tree) / 2

	var s sums

	for lo, hi = lo+n, hi+n; lo < hi; lo, hi = lo/2, hi/2 {
		if lo%2 != 0 {
			s = s.plus(tree[lo])
			lo++
		}

		if hi%2 != 0 {
			hi--
			s = s.plus(tree[hi])
		}
	}

	return s
}

func wrap(x, period float64) float64 {
	x = math.Mod(x, period)
	if x < 0 {
		x += period
	}

	if x >= period {
		return 0
	}

	return x
}

func searchWidth(best *Trial, bins []int64, tree []sums, step, origin, requested float64) error {
	period := best.Period.Days()
	width := int64(math.Round(requested / step))

	duration := float64(width) * step
	if duration >= period {
		return nil
	}

	n := len(bins) / 2
	stop := int64(math.Ceil(period / step))
	mid0 := wrap(wrap(origin, period)+duration/2, period)
	// Even in a gap, check the point where canonical midpoints wrap to zero:
	// it can win the earliest-midpoint tie without changing membership.
	reset := int64(math.Ceil((period - mid0) / step))

	lo, hi := 0, 0
	for start := int64(0); start < stop; {
		for lo < n && bins[lo] < start {
			lo++
		}

		for hi < len(bins) && bins[hi] < start+width {
			hi++
		}

		if hi > lo && hi-lo < n {
			a, b := lo, hi

			crosses := b > n
			if crosses {
				a, b = b-n, lo
			}

			inner := sumRange(tree, a, b)

			outer := sumRange(tree, 0, a).plus(sumRange(tree, b, n))
			if crosses {
				inner, outer = outer, inner
			}

			depth := outer.flux/outer.weight - inner.flux/inner.weight
			if depth > 0 {
				score := (depth * math.Sqrt(inner.weight)) / math.Sqrt2
				power := score * score

				sigma := math.Hypot(1/math.Sqrt(inner.weight), 1/math.Sqrt(outer.weight))
				if !finite(power) || !finite(sigma) {
					return fmt.Errorf("%w: unrepresentable fit at period %v", ErrNumericRange, best.Period)
				}

				mid := unit.Days(wrap(float64(start)*step+mid0, period))
				if mid >= best.Period {
					mid = 0
				}

				d := unit.Days(duration)
				if !best.Valid || power > best.Power || (power == best.Power && (d < best.Duration || (d == best.Duration && mid < best.Midpoint))) {
					*best = Trial{
						Period: best.Period, Midpoint: mid, Duration: d,
						Valid: true, Depth: depth, DepthSigma: sigma, Power: power,
					}
				}
			}
		}

		next := stop
		if lo < n {
			next = min(next, bins[lo]+1)
		}

		if hi < len(bins) {
			next = min(next, bins[hi]-width+1)
		}

		if start < reset {
			next = min(next, reset)
		}

		start = next
	}

	return nil
}
