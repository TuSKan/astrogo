// Package bls searches a light curve for periodic box-shaped dips with the Box
// Least Squares method of Kovács, Zucker & Mazeh (2002, A&A 391, 369),
// weighting each measurement by its inverse variance. It searches a
// [timeseries.LightCurve] and gives each trial period's best box as a
// [timeseries.Ephemeris]. For transit work, pass barycentric exposure
// midpoints relative to one origin. The caller selects the exposures, removes
// trends, as [timeseries.Detrend] does, and chooses the trial grid, which
// [NewGrid] can build. [Peaks] ranks the trials of a search, and [Alias]
// tells whether one peak's period is a simple ratio of another's; the caller
// judges which candidate periods are real. [Semicoherent] sums the strongest
// boxes of a light curve's segments, each folded by itself, a first pass over
// a long light curve on a grid set by its longest segment rather than by its
// whole span.
//
// The power of a box is half the χ² it removes from a constant light curve
// when the level outside it is taken as known, ½·W·δ², with W the summed
// inverse variance inside the box and δ its depth: the objective Astropy's
// BoxLeastSquares calls "likelihood". Each period costs O(N) to fold N
// measurements, order them by phase bin and sum those sharing their bins, and
// each duration O(G log G) over the G groups that leaves, fewer than two per
// phase bin.
package bls

import (
	"errors"
	"fmt"
	"math"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"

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

// keyed is a measurement's weighted sums under its key: its phase bin on the
// first folded cycle, shifted up past the offset of its bin on the second.
type keyed struct {
	key  int64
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

// phaseStep checks grid and returns the phase bin spacing of a search with
// perShortest bins in the shortest duration.
func phaseStep(grid Grid, perShortest float64) (float64, error) {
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

	step := slices.Min(grid.Durations).Days() / perShortest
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
// midpoint. The chosen box's Depth, DepthSigma and Power are fitted to its
// measurements summed one at a time in input order, so two trials whose boxes
// hold the same measurements report the same fit, bit for bit, whatever their
// periods. An unsupported trial retains its period and has zero fit fields.
// Invalid inputs or unrepresentable numerical results return an error and no
// partial results, wrapping [ErrInvalidInput] or [ErrNumericRange]; the error
// is the first failing period's, in grid order. Search spreads the periods
// over up to GOMAXPROCS goroutines, and its result does not depend on how
// many; each goroutine works in its own memory, proportional to the number of
// measurements. Concurrent searches can share inputs. Search neither mutates
// nor retains them.
func Search(curve timeseries.LightCurve, grid Grid) ([]Trial, error) {
	step, err := phaseStep(grid, 10)
	if err != nil {
		return nil, err
	}

	data, origin, err := observations(curve)
	if err != nil {
		return nil, err
	}

	var total, totalC sums
	for _, obs := range data {
		total, totalC = compensated(total, totalC, obs.sums)
	}

	trials := make([]Trial, len(grid.Periods))

	err = eachPeriod(len(trials), func() func(int) error {
		o := newOrder(len(data))

		return func(i int) error {
			trial, err := o.search(data, grid.Periods[i], grid.Durations, step, origin, total, totalC)
			trials[i] = trial

			return err
		}
	})
	if err != nil {
		return nil, err
	}

	return trials, nil
}

// eachPeriod runs the n periods of a search over up to GOMAXPROCS goroutines,
// each calling worker once for the function that searches period i in that
// goroutine's own memory. It returns the error of the first period in index
// order that fails: periods are handed out in index order and each one taken
// runs to its end, so when one fails every earlier one has been searched.
func eachPeriod(n int, worker func() func(i int) error) error {
	var (
		next   atomic.Int64
		failed atomic.Bool
		mu     sync.Mutex
		wg     sync.WaitGroup
	)

	first, firstErr := n, error(nil)

	for range min(runtime.GOMAXPROCS(0), n) {
		wg.Go(func() {
			search := worker()

			for !failed.Load() {
				i := int(next.Add(1) - 1)
				if i >= n {
					return
				}

				if err := search(i); err != nil {
					mu.Lock()
					if i < first {
						first, firstErr = i, err
					}
					mu.Unlock()
					failed.Store(true)

					return
				}
			}
		})
	}

	wg.Wait()

	return firstErr
}

// box is a window on the phase grid: width bins from bin start, on either
// folded cycle.
type box struct{ start, width int64 }

func (b box) holds(bin int64) bool { return bin >= b.start && bin < b.start+b.width }

// search returns the trial at period: the most powerful box of any duration,
// refitted against total, the sum of data with its carried error totalC.
func (o *order) search(data []observation, period unit.Duration, durations []unit.Duration, step, origin float64, total, totalC sums) (Trial, error) {
	o.fold(data, period.Days(), step)

	best, chosen := Trial{Period: period}, box{}
	for _, d := range durations {
		if err := searchWidth(&best, &chosen, o, step, origin, d.Days()); err != nil {
			return Trial{}, err
		}
	}

	if !best.Valid {
		return best, nil
	}

	return o.refit(best, chosen, data, total, totalC)
}

// refit fits best again to the measurements its box b holds, summed one at a
// time in input order, against the rest: total, the sum of every measurement
// with its carried error, less the box's. The search's sums, grouped by the
// period's phase bins, agree with these to rounding; these depend only on
// which measurements the box holds. A refitted depth can fall to zero only if
// the search's was within rounding of it, and the trial is then unsupported.
func (o *order) refit(best Trial, b box, data []observation, total, totalC sums) (Trial, error) {
	n := len(data)

	var inner, innerC sums

	for j := range n {
		if b.holds(o.measured[j]) || b.holds(o.measured[n+j]) {
			inner, innerC = compensated(inner, innerC, data[j].sums)
		}
	}

	outer := sums{less(total.weight, totalC.weight, inner.weight, innerC.weight), less(total.flux, totalC.flux, inner.flux, innerC.flux)}

	depth, sigma, power, err := fit(inner.plus(innerC), outer, best.Period)
	if err != nil {
		return Trial{}, err
	}

	if !(depth > 0) {
		return Trial{Period: best.Period}, nil
	}

	best.Depth, best.DepthSigma, best.Power = depth, sigma, power

	return best, nil
}

// fitPower returns the depth and power of a box holding inner below a baseline
// of outer without computing DepthSigma (which searchWidth only needs for a
// winning box, and refit recomputes).
func fitPower(inner, outer sums, period unit.Duration) (depth, power float64, err error) {
	depth = outer.flux/outer.weight - inner.flux/inner.weight
	if !(depth > 0) {
		return depth, 0, nil
	}

	score := (depth * math.Sqrt(inner.weight)) / math.Sqrt2
	power = score * score

	if !finite(power) {
		return 0, 0, fmt.Errorf("%w: unrepresentable fit at period %v", ErrNumericRange, period)
	}

	return depth, power, nil
}

// fit returns the depth of a box holding inner below a baseline of outer and,
// if the box is a dip, the depth's error and the box's power. An
// unrepresentable error or power is an error.
func fit(inner, outer sums, period unit.Duration) (depth, sigma, power float64, err error) {
	depth = outer.flux/outer.weight - inner.flux/inner.weight
	if !(depth > 0) {
		return depth, 0, 0, nil
	}

	score := (depth * math.Sqrt(inner.weight)) / math.Sqrt2
	power = score * score

	sigma = math.Hypot(1/math.Sqrt(inner.weight), 1/math.Sqrt(outer.weight))
	if !finite(power) || !finite(sigma) {
		return 0, 0, 0, fmt.Errorf("%w: unrepresentable fit at period %v", ErrNumericRange, period)
	}

	return depth, sigma, power, nil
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

// order holds one period's measurements folded and summed by phase bins.
// Whether a box holds a measurement depends only on the measurement's bin on
// the first folded cycle and its bin on the second, so the measurements
// sharing both are summed into one group, and groups are ordered by those
// bins. bins[g] is the g-th group's bin on the first cycle and bins[groups+g]
// its bin on the second, both non-decreasing in g. tree is a sum tree over
// the groups in that order, and prefix[g] and suffix[g] sum those before and
// from g. measured[j] and measured[n+j] are the j-th of the n measurements'
// bins on the two cycles.
type order struct {
	groups         int
	keys, scratch  []keyed
	bins, measured []int64
	tree           []sums
	prefix, suffix []sums
	counts         [][1 << radixBits]int
}

// radixBits is the widest digit the radix sort sorts on in one pass.
const radixBits = 11

// newOrder allocates an order for n measurements.
func newOrder(n int) order {
	return order{
		keys: make([]keyed, n), scratch: make([]keyed, n), bins: make([]int64, 2*n), measured: make([]int64, 2*n),
		tree: make([]sums, 2*n), prefix: make([]sums, n+1), suffix: make([]sums, n+1),
	}
}

// fold folds data at period and groups it by its bin on the first cycle, then
// by its bin on the second. Both bins are non-decreasing functions of the
// phase, so the groups fall in phase order. The keys are bounded by the
// number of bins in a period, so a least-significant-digit radix sort orders
// them in at most a few linear passes.
func (o *order) fold(data []observation, period, step float64) {
	n := len(data)
	lowest, highest := int64(math.MaxInt64), int64(math.MinInt64)

	for j, obs := range data {
		phase := fold(obs.time, period)
		first, second := int64(math.Floor(phase/step)), int64(math.Floor((phase+period)/step))
		o.measured[j], o.measured[n+j] = first, second
		lowest, highest = min(lowest, second-first), max(highest, second-first)
	}

	// The second bin is the first plus the whole bins in a period, or one
	// more: shift makes room for that offset below the first bin.
	shift := length(highest - lowest)

	var largest int64

	for j, obs := range data {
		k := o.measured[j]<<shift | (o.measured[n+j] - o.measured[j] - lowest)
		o.keys[j] = keyed{k, obs.sums}
		largest = max(largest, k)
	}

	ordered := o.sort(largest)
	g := merge(ordered)
	mask := int64(1)<<shift - 1

	for j, k := range ordered[:g] {
		first := k.key >> shift
		o.bins[j], o.bins[g+j] = first, first+k.key&mask+lowest
		o.tree[g+j] = k.sums
	}

	for j := g - 1; j > 0; j-- {
		o.tree[j] = o.tree[2*j].plus(o.tree[2*j+1])
	}

	o.groups = g
	o.accumulate()
}

// sort orders o.keys, none above largest, by key, keeping their order among
// equal keys, and returns whichever of o.keys and o.scratch holds the
// result. It splits the keys' bits into the fewest digits of at most
// radixBits, as equal as can be, and skips a digit every key shares.
func (o *order) sort(largest int64) []keyed {
	width := length(largest)
	digits := (width + radixBits - 1) / radixBits
	width = (width + max(digits, 1) - 1) / max(digits, 1)

	for len(o.counts) < digits {
		o.counts = append(o.counts, [1 << radixBits]int{})
	}

	size, mask := 1<<width, int64(1)<<width-1
	counts := o.counts[:digits]

	for d := range counts {
		clear(counts[d][:size])
	}

	for _, k := range o.keys {
		for d := range counts {
			counts[d][k.key>>(width*d)&mask]++
		}
	}

	src, dst := o.keys, o.scratch

	for d := range counts {
		c := counts[d][:size]
		if c[src[0].key>>(width*d)&mask] == len(src) {
			continue
		}

		offset := 0
		for b, count := range c {
			c[b], offset = offset, offset+count
		}

		for _, k := range src {
			b := k.key >> (width * d) & mask
			dst[c[b]] = k
			c[b]++
		}

		src, dst = dst, src
	}

	return src
}

// length is the number of bits a non-negative x takes.
func length(x int64) int {
	n := 0
	for x>>n != 0 {
		n++
	}

	return n
}

// merge sums each run of equal keys in ordered, in order and compensated,
// into the first places of ordered, and returns how many runs there were.
func merge(ordered []keyed) int {
	g := 0

	var s, c sums

	for _, k := range ordered {
		if g == 0 || k.key != ordered[g-1].key {
			if g > 0 {
				ordered[g-1].sums = s.plus(c)
			}

			ordered[g].key = k.key
			g++
			s, c = sums{}, sums{}
		}

		s, c = compensated(s, c, k.sums)
	}

	ordered[g-1].sums = s.plus(c)

	return g
}

// accumulate sums the ordered groups from each end, compensated. The sums
// outside a window that does not wrap, and inside one that does, are a
// prefix and a suffix of the order, so neither is a difference of nearly
// equal totals.
func (o *order) accumulate() {
	g := o.groups

	var s, c sums

	for j := range g {
		s, c = compensated(s, c, o.tree[g+j])
		o.prefix[j+1] = s.plus(c)
	}

	s, c = sums{}, sums{}

	for j := g - 1; j >= 0; j-- {
		s, c = compensated(s, c, o.tree[g+j])
		o.suffix[j] = s.plus(c)
	}

	o.suffix[g] = sums{}
}

// less returns (a + ac) − (b + bc), a and b running sums and ac and bc their
// carried errors, with a − b's rounding error found by TwoSum and carried, so
// a small difference of large sums keeps the precision of the sums' carried
// errors rather than of a and b.
func less(a, ac, b, bc float64) float64 {
	s := a - b
	z := s - a

	return s + (((a - (s - z)) + (-b - z)) + (ac - bc))
}

// compensated adds x to the running sum s, carrying each addition's exact
// rounding error, found by Knuth's TwoSum, in c.
func compensated(s, c, x sums) (sums, sums) {
	add := func(s, c, x float64) (float64, float64) {
		t := s + x
		z := t - s

		return t, c + ((s - (t - z)) + (x - z))
	}

	s.weight, c.weight = add(s.weight, c.weight, x.weight)
	s.flux, c.flux = add(s.flux, c.flux, x.flux)

	return s, c
}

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

// searchWidth slides a box of the requested width over the phase grid and
// keeps in best, and its window in chosen, any box more powerful than best.
func searchWidth(best *Trial, chosen *box, o *order, step, origin, requested float64) error {
	period := best.Period.Days()
	width := int64(math.Round(requested / step))

	duration := float64(width) * step
	if duration >= period {
		return nil
	}

	n := o.groups
	bins, tree := o.bins[:2*n], o.tree[:2*n]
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
			var inner, outer sums

			if hi > n {
				// The window wraps: it holds a prefix and a suffix of the
				// order, and the baseline lies between them.
				inner, outer = o.prefix[hi-n].plus(o.suffix[lo]), sumRange(tree, hi-n, lo)
			} else {
				inner, outer = sumRange(tree, lo, hi), o.prefix[lo].plus(o.suffix[hi])
			}

			depth, power, err := fitPower(inner, outer, best.Period)
			if err != nil {
				return err
			}

			if depth > 0 {
				d := unit.Days(duration)
				if !best.Valid || power > best.Power || (power == best.Power && d <= best.Duration) {
					mid := unit.Days(wrap(float64(start)*step+mid0, period))
					if mid >= best.Period {
						mid = 0
					}

					if !best.Valid || power > best.Power || (power == best.Power && (d < best.Duration || (d == best.Duration && mid < best.Midpoint))) {
						*best = Trial{
							Period: best.Period, Midpoint: mid, Duration: d,
							Valid: true, Depth: depth,
							DepthSigma: math.Hypot(1/math.Sqrt(inner.weight), 1/math.Sqrt(outer.weight)),
							Power:      power,
						}
						*chosen = box{start, width}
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
