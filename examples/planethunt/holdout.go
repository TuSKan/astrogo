package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"slices"
	"sort"
	"strconv"
)

// holdoutRule is the split Planethunt's Kepler pilot declares before its
// search.
const holdoutRule = "the last max(2, ceil(N/4)) of the N usable quarters, those with a PSF fraction of at least 0.5 and at least 300 accepted PSF rows, chosen before the search"

// ephemeris is the frozen period, midpoint and box duration the held-out
// quarters are measured at, and where it came from.
type ephemeris struct {
	Source                             string
	PeriodDays, MidBTJD, DurationHours float64
}

// transitEvent is one predicted transit within one quarter, fitted on its
// own: an exposure-averaged box at the frozen midpoint and duration, plus an
// intercept and slope, within a window of half-width
// min(max(3D, 0.15 day), 0.23P). InBox counts the exposures that overlap the
// box; Before and After those wholly a duration or more before and after the
// midpoint.
type transitEvent struct {
	Cycle, Quarter        int
	PredictedBTJD         float64
	InBox, Before, After  int
	Depth, DepthSigma     float64
	NoiseFloor, Inflation float64
}

// combinedDepth combines the events by inverse variance. WhiteSigma is the
// formal error; ClusterSigma treats the events as independent clusters,
// from their scatter about the mean; Sigma is the larger, and SNR is Depth
// over Sigma. PositiveFraction is the share of events deeper than zero, and
// MaxPositiveShare the largest share one event holds of the positive depths,
// each weighted by its inverse variance. MinLeaveOneOutSNR is the lowest SNR
// left when any one event is dropped, so it needs two events.
type combinedDepth struct {
	Events                                  int
	Depth, WhiteSigma, ClusterSigma, Sigma  float64
	SNR, PositiveFraction, MaxPositiveShare float64
	MinLeaveOneOutSNR                       *float64 `json:",omitempty"`
}

type holdoutExtraction struct {
	Extraction string
	Events     []transitEvent
	Combined   *combinedDepth `json:",omitempty"`
}

type holdoutReport struct {
	Product                            keplerProduct
	Rule                               string
	DiscoveryQuarters, HoldoutQuarters []int
	Discovery                          []keplerSearch `json:",omitempty"`
	Frozen                             ephemeris
	Holdout                            []holdoutExtraction
}

// parseEphemeris reads a period in days, a midpoint in BTJD and a duration in
// hours. The command checks the values once the ephemeris is frozen.
func parseEphemeris(args []string) (ephemeris, error) {
	e := ephemeris{Source: "given"}

	for i, v := range []*float64{&e.PeriodDays, &e.MidBTJD, &e.DurationHours} {
		x, err := strconv.ParseFloat(args[i], 64)
		if err != nil {
			return e, fmt.Errorf("%w: ephemeris value %q", errUsage, args[i])
		}

		*v = x
	}

	return e, nil
}

// check refuses an ephemeris whose transit windows cannot be fitted.
func (e ephemeris) check() error {
	if d := e.DurationHours / 24; !(d > 0) || !(d < .23*e.PeriodDays) || !finite(e.PeriodDays) || !finite(e.MidBTJD) {
		return fmt.Errorf("%w: the ephemeris needs a finite midpoint and period, and a positive duration under 0.23 of the period", errUsage)
	}

	return nil
}

// usableQuarters lists in order the quarters with a PSF fraction of at least
// 0.5 and at least 300 accepted PSF rows.
func usableQuarters(p keplerProduct) []int {
	var usable []int

	for _, q := range p.Quarters {
		rows := len(inQuarters(p.PSF.accepted, []int{q.Quarter}))
		if q.PSFFraction >= .5 && rows >= 300 {
			usable = append(usable, q.Quarter)
		}
	}

	slices.Sort(usable)

	return usable
}

// usableRows keeps the rows of the quarters qs, each quarter divided by its
// median flux, sorted by time.
func usableRows(rows []sample, qs []int) []sample {
	out := normalized(inQuarters(rows, qs))
	slices.SortStableFunc(out, func(a, b sample) int { return cmp.Compare(a.TimeBTJD, b.TimeBTJD) })

	return out
}

// splitQuarters returns the discovery and held-out quarters under
// holdoutRule.
func splitQuarters(p keplerProduct) ([]int, []int, error) {
	usable := usableQuarters(p)

	n := max(2, (len(usable)+3)/4)
	if len(usable) <= n {
		return nil, nil, fmt.Errorf("%w: %d usable quarters leave none to search after holding out %d", errCoverage, len(usable), n)
	}

	return usable[:len(usable)-n], usable[len(usable)-n:], nil
}

func inQuarters(rows []sample, qs []int) []sample {
	return slices.DeleteFunc(slices.Clone(rows), func(r sample) bool { return !slices.Contains(qs, r.Quarter) })
}

func median(xs []float64) float64 {
	s := slices.Clone(xs)
	slices.Sort(s)

	m := len(s) / 2
	if len(s)%2 == 0 {
		return (s[m-1] + s[m]) / 2
	}

	return s[m]
}

// mad is the median absolute deviation scaled to a Gaussian's sigma.
func mad(xs []float64) float64 {
	m := median(xs)

	dev := make([]float64, len(xs))
	for i, x := range xs {
		dev[i] = math.Abs(x - m)
	}

	return 1.4826 * median(dev)
}

// normalized divides each quarter's flux and errors by the median of that
// quarter's flux. It does not detrend: each event fits its own line.
func normalized(rows []sample) []sample {
	out := slices.Clone(rows)

	for _, q := range quarterOrder(rows) {
		var flux []float64

		for _, r := range rows {
			if r.Quarter == q {
				flux = append(flux, r.Flux)
			}
		}

		m := median(flux)

		for i := range out {
			if out[i].Quarter == q {
				out[i].Flux /= m
				out[i].Sigma /= m
			}
		}
	}

	return out
}

// localEvents fits every predicted transit in rows, which are sorted by time,
// as Planethunt's independent vetting does. Each point's error is raised to
// an empirical floor, the scatter of successive out-of-box differences over
// √2, and the depth error is inflated by the fit's reduced χ² when that
// exceeds one. A window with fewer than 12 exposures, across quarters, or an
// event with fewer than two in the box or four on either side, is skipped.
// The duration must be under 0.23 of the period, so the window exceeds it.
// With exclude, the rows within its duration of its own midpoints are dropped
// once the window has been counted, as Planethunt's phase controls drop the
// real transits.
func localEvents(rows []sample, exposure float64, e ephemeris, exclude *ephemeris) []transitEvent {
	period, epoch, duration := e.PeriodDays, e.MidBTJD, e.DurationHours/24
	window := min(max(3*duration, .15), .23*period)

	var cycles []int

	for _, r := range rows {
		if n := int(math.RoundToEven((r.TimeBTJD - epoch) / period)); !slices.Contains(cycles, n) {
			cycles = append(cycles, n)
		}
	}

	slices.Sort(cycles)

	var events []transitEvent

	for _, n := range cycles {
		center := epoch + float64(n)*period
		a := sort.Search(len(rows), func(i int) bool { return rows[i].TimeBTJD >= center-window })
		b := sort.Search(len(rows), func(i int) bool { return rows[i].TimeBTJD >= center+window })

		if b-a < 12 {
			continue
		}

		for _, q := range quarterOrder(rows[a:b]) {
			part := inQuarters(rows[a:b], []int{q})
			if exclude != nil {
				part = slices.DeleteFunc(part, func(r sample) bool {
					return math.Abs(phase(r.TimeBTJD, *exclude)) <= exclude.DurationHours/24
				})
			}

			if ev, ok := fitEvent(part, exposure, center, duration, window); ok {
				ev.Cycle, ev.Quarter = n, q
				events = append(events, ev)
			}
		}
	}

	return events
}

// phase is t's offset in days from the nearest midpoint of e, in
// [−P/2, P/2), taking the remainder toward minus infinity as Python does.
func phase(t float64, e ephemeris) float64 {
	m := math.Mod(t-e.MidBTJD+e.PeriodDays/2, e.PeriodDays)
	if m < 0 {
		m += e.PeriodDays
	}

	return m - e.PeriodDays/2
}

func fitEvent(rows []sample, exposure, center, duration, window float64) (transitEvent, bool) {
	ev := transitEvent{PredictedBTJD: center}
	x := make([]float64, len(rows))
	box := make([]float64, len(rows))

	var out []float64

	for i, r := range rows {
		x[i] = r.TimeBTJD - center
		overlap := max(0, min(x[i]+exposure/2, duration/2)-max(x[i]-exposure/2, -duration/2))

		box[i] = overlap / exposure
		switch {
		case box[i] > 0:
			ev.InBox++
		default:
			out = append(out, r.Flux)
		}

		if x[i] < -duration {
			ev.Before++
		} else if x[i] > duration {
			ev.After++
		}
	}

	// An exposure longer than the box can overlap it from beyond a
	// duration away, so the flanks alone do not guarantee two out-of-box
	// points.
	if ev.InBox < 2 || ev.Before < 4 || ev.After < 4 || len(out) < 2 {
		return ev, false
	}

	diffs := make([]float64, len(out)-1)
	for i := range diffs {
		diffs[i] = out[i+1] - out[i]
	}

	ev.NoiseFloor = mad(diffs) / math.Sqrt2
	if ev.NoiseFloor <= 0 {
		ev.NoiseFloor = max(mad(out), 1e-8)
	}

	flux := make([]float64, len(rows))
	sigma := make([]float64, len(rows))

	for i, r := range rows {
		flux[i], sigma[i] = r.Flux, r.Sigma
	}

	var ok bool

	ev.Depth, ev.DepthSigma, ev.Inflation, ok = boxDepth(x, box, flux, sigma, ev.NoiseFloor, window)

	return ev, ok
}

// boxDepth fits flux = c0 + c1·x/window − depth·box by weighted least
// squares. Each error is raised to at least floor, and a missing or
// non-positive one is taken as floor. The depth's error is inflated by the
// reduced χ² when that exceeds one, and a singular fit is refused.
func boxDepth(x, box, flux, sigma []float64, floor, window float64) (depth, depthSigma, inflation float64, ok bool) {
	var normal [3][3]float64

	var rhs [3]float64

	w := make([]float64, len(x))
	for i := range x {
		s := sigma[i]
		if !finite(s) || s <= 0 {
			s = floor
		}

		s = max(s, floor)
		w[i] = 1 / (s * s)

		f := [3]float64{1, x[i] / window, -box[i]}
		for j := range 3 {
			rhs[j] += w[i] * f[j] * flux[i]
			for k := range 3 {
				normal[j][k] += w[i] * f[j] * f[k]
			}
		}
	}

	cov, ok := invert3(normal)
	if !ok {
		return 0, 0, 0, false
	}

	var beta [3]float64

	for j := range 3 {
		for k := range 3 {
			beta[j] += cov[j][k] * rhs[k]
		}
	}

	var chi2 float64

	for i := range x {
		res := flux[i] - (beta[0] + beta[1]*x[i]/window - beta[2]*box[i])
		chi2 += w[i] * res * res
	}

	inflation = max(1, chi2/float64(max(1, len(x)-3)))

	return beta[2], math.Sqrt(cov[2][2] * inflation), inflation, true
}

// invert3 inverts a 3×3 matrix by its cofactors, refusing a singular one.
func invert3(m [3][3]float64) ([3][3]float64, bool) {
	var inv [3][3]float64

	for i := range 3 {
		for j := range 3 {
			a, b := (j+1)%3, (j+2)%3
			c, d := (i+1)%3, (i+2)%3
			inv[i][j] = m[a][c]*m[b][d] - m[a][d]*m[b][c]
		}
	}

	det := m[0][0]*inv[0][0] + m[0][1]*inv[1][0] + m[0][2]*inv[2][0]
	if det == 0 || !finite(det) {
		return inv, false
	}

	for i := range 3 {
		for j := range 3 {
			inv[i][j] /= det
		}
	}

	return inv, true
}

// weightedDepth is the inverse-variance mean of the events' depths, its formal
// error and its cluster-robust error, which for one event is the formal one.
func weightedDepth(events []transitEvent) (depth, white, cluster float64) {
	var total float64
	for _, e := range events {
		total += 1 / (e.DepthSigma * e.DepthSigma)
	}

	white = 1 / math.Sqrt(total)
	for _, e := range events {
		depth += e.Depth / (e.DepthSigma * e.DepthSigma) / total
	}

	cluster = white

	if n := float64(len(events)); n > 1 {
		var s float64

		for _, e := range events {
			a := 1 / (e.DepthSigma * e.DepthSigma) / total
			s += (a * (e.Depth - depth)) * (a * (e.Depth - depth))
		}

		cluster = math.Sqrt(s * n / (n - 1))
	}

	return depth, white, cluster
}

func combine(events []transitEvent) *combinedDepth {
	if len(events) == 0 {
		return nil
	}

	c := combinedDepth{Events: len(events)}
	c.Depth, c.WhiteSigma, c.ClusterSigma = weightedDepth(events)
	c.Sigma = max(c.WhiteSigma, c.ClusterSigma)
	c.SNR = c.Depth / c.Sigma

	var positive, largest float64

	for _, e := range events {
		if e.Depth > 0 {
			w := e.Depth / (e.DepthSigma * e.DepthSigma)
			positive += w
			largest = max(largest, w)
			c.PositiveFraction++
		}
	}

	c.PositiveFraction /= float64(len(events))
	if positive > 0 {
		c.MaxPositiveShare = largest / positive
	}

	if len(events) > 1 {
		lowest := math.Inf(1)

		for j := range events {
			d, white, cluster := weightedDepth(slices.Delete(slices.Clone(events), j, j+1))
			lowest = min(lowest, d/max(white, cluster))
		}

		c.MinLeaveOneOutSNR = &lowest
	}

	return &c
}

// holdoutCommand reproduces Planethunt's Kepler holdout measurement: split
// the quarters before any search, freeze an ephemeris, and fit every
// predicted transit of each extraction's usable quarters, undetrended and
// with that extraction's own errors, keeping the events in held-out quarters.
// Without a given ephemeris it searches each extraction's discovery quarters
// and freezes the PSF extraction's highest-ranked peak.
func holdoutCommand(path string, given *ephemeris, out io.Writer) error {
	p, err := readKepler(path)
	if err != nil {
		return err
	}

	r := holdoutReport{Product: p, Rule: holdoutRule}
	if r.DiscoveryQuarters, r.HoldoutQuarters, err = splitQuarters(p); err != nil {
		return err
	}

	xs := []*extraction{&r.Product.PSF, &r.Product.Aperture}
	usable := make([][]sample, len(xs))

	for i, x := range xs {
		usable[i] = usableRows(x.accepted, slices.Concat(r.DiscoveryQuarters, r.HoldoutQuarters))

		if given != nil {
			continue
		}

		x.accepted = inQuarters(x.accepted, r.DiscoveryQuarters)
		x.detrend()

		cfg, ranked, err := search(x.accepted)
		if err != nil {
			return fmt.Errorf("%s discovery search: %w", x.Name, err)
		}

		s := keplerSearch{Extraction: x.Name, Search: cfg, Peaks: ranked[:min(len(ranked), keplerPeaks)]}
		labelAliases(s.Peaks, cfg.SpanDays)
		r.Discovery = append(r.Discovery, s)

		if i == 0 {
			if len(ranked) == 0 {
				return fmt.Errorf("%w: no peak in the PSF discovery search", errCoverage)
			}

			top := ranked[0]
			r.Frozen = ephemeris{"PSF discovery search, rank 1", top.PeriodDays, top.MidBTJD, top.DurationHours}
		}
	}

	if given != nil {
		r.Frozen = *given
	}

	if err := r.Frozen.check(); err != nil {
		return err
	}

	for i, x := range xs {
		events := slices.DeleteFunc(localEvents(usable[i], p.ExposureSeconds/86400, r.Frozen, nil), func(e transitEvent) bool {
			return !slices.Contains(r.HoldoutQuarters, e.Quarter)
		})

		h := holdoutExtraction{Extraction: x.Name, Events: events}
		h.Combined = combine(h.Events)
		r.Holdout = append(r.Holdout, h)
	}

	if err := json.NewEncoder(out).Encode(r); err != nil {
		return fmt.Errorf("write holdout report: %w", err)
	}

	return nil
}
