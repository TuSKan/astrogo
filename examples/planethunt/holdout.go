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

// holdoutEvent is one predicted transit within one quarter, fitted on its
// own: an exposure-averaged box at the frozen midpoint and duration, plus an
// intercept and slope, within a window of half-width
// min(max(3D, 0.15 day), 0.23P). InBox counts the exposures that overlap the
// box; Before and After those wholly a duration or more before and after the
// midpoint.
type holdoutEvent struct {
	Cycle, Quarter        int
	PredictedBTJD         float64
	InBox, Before, After  int
	Depth, DepthSigma     float64
	NoiseFloor, Inflation float64
}

// holdoutDepth combines the events by inverse variance. WhiteSigma is the
// formal error; ClusterSigma treats the events as independent clusters,
// from their scatter about the mean; Sigma is the larger.
type holdoutDepth struct {
	Events                                 int
	Depth, WhiteSigma, ClusterSigma, Sigma float64
}

type holdoutExtraction struct {
	Extraction string
	Events     []holdoutEvent
	Combined   *holdoutDepth `json:",omitempty"`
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

// splitQuarters returns the discovery and held-out quarters under
// holdoutRule.
func splitQuarters(p keplerProduct) ([]int, []int, error) {
	var usable []int

	for _, q := range p.Quarters {
		rows := len(inQuarters(p.PSF.accepted, []int{q.Quarter}))
		if q.PSFFraction >= .5 && rows >= 300 {
			usable = append(usable, q.Quarter)
		}
	}

	slices.Sort(usable)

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
func localEvents(rows []sample, exposure float64, e ephemeris) []holdoutEvent {
	period, epoch, duration := e.PeriodDays, e.MidBTJD, e.DurationHours/24
	window := min(max(3*duration, .15), .23*period)

	var cycles []int

	for _, r := range rows {
		if n := int(math.RoundToEven((r.TimeBTJD - epoch) / period)); !slices.Contains(cycles, n) {
			cycles = append(cycles, n)
		}
	}

	slices.Sort(cycles)

	var events []holdoutEvent

	for _, n := range cycles {
		center := epoch + float64(n)*period
		a := sort.Search(len(rows), func(i int) bool { return rows[i].TimeBTJD >= center-window })
		b := sort.Search(len(rows), func(i int) bool { return rows[i].TimeBTJD >= center+window })

		if b-a < 12 {
			continue
		}

		for _, q := range quarterOrder(rows[a:b]) {
			if ev, ok := fitEvent(inQuarters(rows[a:b], []int{q}), exposure, center, duration, window); ok {
				ev.Cycle, ev.Quarter = n, q
				events = append(events, ev)
			}
		}
	}

	return events
}

func fitEvent(rows []sample, exposure, center, duration, window float64) (holdoutEvent, bool) {
	ev := holdoutEvent{PredictedBTJD: center}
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

	// The normal equations of flux = c0 + c1·x/window − depth·box.
	var normal [3][3]float64

	var rhs [3]float64

	w := make([]float64, len(rows))
	for i, r := range rows {
		sigma := r.Sigma
		if !finite(sigma) || sigma <= 0 {
			sigma = ev.NoiseFloor
		}

		sigma = max(sigma, ev.NoiseFloor)
		w[i] = 1 / (sigma * sigma)

		f := [3]float64{1, x[i] / window, -box[i]}
		for j := range 3 {
			rhs[j] += w[i] * f[j] * r.Flux
			for k := range 3 {
				normal[j][k] += w[i] * f[j] * f[k]
			}
		}
	}

	cov, ok := invert3(normal)
	if !ok {
		return ev, false
	}

	var beta [3]float64

	for j := range 3 {
		for k := range 3 {
			beta[j] += cov[j][k] * rhs[k]
		}
	}

	var chi2 float64

	for i, r := range rows {
		res := r.Flux - (beta[0] + beta[1]*x[i]/window - beta[2]*box[i])
		chi2 += w[i] * res * res
	}

	ev.Inflation = max(1, chi2/float64(max(1, len(rows)-3)))
	ev.Depth, ev.DepthSigma = beta[2], math.Sqrt(cov[2][2]*ev.Inflation)

	return ev, true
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

func combine(events []holdoutEvent) *holdoutDepth {
	if len(events) == 0 {
		return nil
	}

	var total float64
	for _, e := range events {
		total += 1 / (e.DepthSigma * e.DepthSigma)
	}

	c := holdoutDepth{Events: len(events), WhiteSigma: 1 / math.Sqrt(total)}
	for _, e := range events {
		c.Depth += e.Depth / (e.DepthSigma * e.DepthSigma) / total
	}

	c.ClusterSigma = c.WhiteSigma

	if n := float64(len(events)); n > 1 {
		var s float64

		for _, e := range events {
			a := 1 / (e.DepthSigma * e.DepthSigma) / total
			s += (a * (e.Depth - c.Depth)) * (a * (e.Depth - c.Depth))
		}

		c.ClusterSigma = math.Sqrt(s * n / (n - 1))
	}

	c.Sigma = max(c.WhiteSigma, c.ClusterSigma)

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
		usable[i] = normalized(inQuarters(x.accepted, slices.Concat(r.DiscoveryQuarters, r.HoldoutQuarters)))
		slices.SortStableFunc(usable[i], func(a, b sample) int { return cmp.Compare(a.TimeBTJD, b.TimeBTJD) })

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

	if d := r.Frozen.DurationHours / 24; !(d > 0) || !(d < .23*r.Frozen.PeriodDays) || !finite(r.Frozen.PeriodDays) || !finite(r.Frozen.MidBTJD) {
		return fmt.Errorf("%w: the frozen ephemeris needs a finite midpoint and period, and a positive duration under 0.23 of the period", errUsage)
	}

	for i, x := range xs {
		events := slices.DeleteFunc(localEvents(usable[i], p.ExposureSeconds/86400, r.Frozen), func(e holdoutEvent) bool {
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
