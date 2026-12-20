// Package vet measures a transit candidate at a fixed ephemeris. Each
// predicted transit is fitted on its own, a box-shaped dip over a local line,
// and the events are combined by inverse variance with an error robust to
// their scatter. A real
// transit then has to pass the tests a false positive fails: its odd and even
// cycles agree, nothing dims half a period away, and its depth stands out from
// the depths found at the same ephemeris shifted in phase.
//
// It takes a [timeseries.LightCurve] and a [timeseries.Ephemeris], with
// times as [unit.Duration] offsets from an origin the caller keeps, and
// performs no I/O. The caller selects and normalizes the measurements,
// chooses the ephemeris, and decides what the flags mean for its candidate.
package vet

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"

	"github.com/TuSKan/astrogo/timeseries"
	"github.com/TuSKan/astrogo/timeseries/internal/boxfit"
	"github.com/TuSKan/astrogo/unit"
)

// ErrInvalidInput reports a light curve, exposure or ephemeris the vetting
// cannot use.
var ErrInvalidInput = errors.New("vet: invalid input")

// Event is the fit of one predicted transit in one segment: Depth, a fraction
// of the flux, and its error DepthSigma. Cycle counts periods from the
// ephemeris's midpoint, and Predicted is the transit's predicted midpoint.
// InBox exposures overlap the box, and Before and After lie more than a
// duration before and after its center. NoiseFloor is the scatter of the
// successive out-of-box differences over √2, the least error any measurement
// is given, and Inflation the reduced χ² the depth's error was scaled by when
// it exceeded one.
type Event struct {
	Cycle, Segment        int
	Predicted             unit.Duration
	InBox, Before, After  int
	Depth, DepthSigma     float64
	NoiseFloor, Inflation float64
}

// Combined is the inverse-variance combination of Events events. Depth has
// the formal error WhiteSigma and the cluster-robust error ClusterSigma, which
// grows with the events' scatter about it; Sigma is the larger, and SNR is
// Depth over Sigma. PositiveFraction is the share of events deeper than zero,
// and MaxPositiveShare the largest one's share of their summed weighted depth,
// near 1 when a single event carries the signal. MinLeaveOneOutSNR, for two
// events or more, is the lowest SNR left when any one event is dropped.
type Combined struct {
	Events                                  int
	Depth, WhiteSigma, ClusterSigma, Sigma  float64
	SNR, PositiveFraction, MaxPositiveShare float64
	MinLeaveOneOutSNR                       *float64 `json:",omitempty"`
}

// PhaseControl combines the events at the ephemeris shifted by Phase periods,
// with the measurements within a duration of the real transits removed.
type PhaseControl struct {
	Combined

	Phase float64
}

// PhaseControls are the shifted ephemerides tried and the controls among them
// with at least three events. Offsets counts the shifts tried: the phases
// (k + 0.5)/n for the n controls asked for, except those within
// max(0.06, 2·Duration/Period) of the transit or of phase 0.5. With ten
// controls or more, DepthScatter is the median absolute deviation of their
// depths, DepthOverScatter the primary depth over it, and Rank the share of
// controls at least as deep as the primary, counting the primary: (1 + k)/(1 + n).
type PhaseControls struct {
	Offsets                              int
	DepthScatter, DepthOverScatter, Rank *float64 `json:",omitempty"`
	Measurements                         []PhaseControl
}

// Flag names a reason to doubt a candidate.
type Flag string

// The flags Vet raises. The first six weigh against the candidate; the last
// three say that a test could not be made.
const (
	FewerThanThreeEvents     Flag = "fewer_than_three_usable_events"
	SingleEventDominance     Flag = "single_event_dominance"
	LocalFitUnavailable      Flag = "local_fit_unavailable"
	WeakLocalDepth           Flag = "weak_local_depth"
	OddEvenDiscrepancy       Flag = "odd_even_discrepancy"
	SecondaryDimming         Flag = "secondary_dimming"
	OddEvenUnavailable       Flag = "odd_even_unavailable"
	SecondaryUnavailable     Flag = "secondary_unavailable"
	PhaseControlsUnavailable Flag = "phase_controls_unavailable"
)

// Report is the vetting of one light curve. Primary combines every event, Odd
// and Even the odd and even cycles, with OddEvenSigma their depths' difference
// over its error, and Secondary the events half a period later, fitted with
// the transit's duration. A combination of no events is nil.
type Report struct {
	Primary, Odd, Even, Secondary *Combined
	OddEvenSigma                  *float64 `json:",omitempty"`
	Controls                      PhaseControls
	Flags                         []Flag
	Events                        []Event
}

// Events fits every predicted transit the light curve covers. An event's
// window spans min(max(3·Duration, 0.15 day), 0.23·Period) on each side of its
// predicted midpoint and is skipped below 12 measurements; in each segment it
// spans, the measurements are fitted as flux = c0 + c1·t − depth·box, box
// being the fraction of each exposure, of length exposure, inside the
// transit. A fit needs at least two measurements in the box, two outside it,
// and four more than a duration before its center and after it. Each error is
// raised to the event's NoiseFloor, a missing, non-finite or non-positive one
// taken as it, and the depth's error is inflated by the fit's reduced χ² when
// that exceeds one.
//
// The light curve's times must be finite and sorted and its fluxes finite,
// normalized so a depth reads as a fraction of the flux. The exposure must be
// positive, and the ephemeris's midpoint and period finite and its duration
// positive and under 0.23 of the period, so an event's window exceeds it.
// Anything else is refused with [ErrInvalidInput].
func Events(lc timeseries.LightCurve, exposure unit.Duration, e timeseries.Ephemeris) ([]Event, error) {
	if err := check(lc, exposure, e); err != nil {
		return nil, err
	}

	return events(lc, exposure, e, nil), nil
}

// Combine combines the events by inverse variance, as [Combined] describes.
// It returns nil for no events, and its result is undefined for an event
// whose DepthSigma is not positive and finite, which [Events] never returns.
func Combine(events []Event) *Combined {
	if len(events) == 0 {
		return nil
	}

	c := Combined{Events: len(events)}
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
		lowest := minLeaveOneOutSNR(events)
		c.MinLeaveOneOutSNR = &lowest
	}

	return &c
}

// minLeaveOneOutSNR computes the lowest combined SNR when any single event is
// omitted, in O(n) time without per-event slice cloning. Prefix and suffix sums
// avoid weight cancellation; the rare event whose omission removes more than
// half of the anchored spread falls back to a direct zero-allocation pass.
func minLeaveOneOutSNR(events []Event) float64 {
	n := len(events)
	if n == 2 {
		return min(events[1].Depth/events[1].DepthSigma, events[0].Depth/events[0].DepthSigma)
	}

	w := make([]float64, n)
	prefW := make([]float64, n+1)
	prefWD := make([]float64, n+1)
	heaviest := 0

	for i, e := range events {
		if !math.IsNaN(e.Depth) && !math.IsNaN(e.DepthSigma) {
			wi := 1 / (e.DepthSigma * e.DepthSigma)
			w[i] = wi
			prefW[i+1] = prefW[i] + wi
			prefWD[i+1] = prefWD[i] + wi*e.Depth

			if wi > w[heaviest] {
				heaviest = i
			}
		} else {
			prefW[i+1] = prefW[i]
			prefWD[i+1] = prefWD[i]
		}
	}

	suffW := make([]float64, n+1)
	suffWD := make([]float64, n+1)

	for i := n - 1; i >= 0; i-- {
		suffW[i] = suffW[i+1] + w[i]
		if w[i] > 0 {
			suffWD[i] = suffWD[i+1] + w[i]*events[i].Depth
		} else {
			suffWD[i] = suffWD[i+1]
		}
	}

	anchorSW := prefW[heaviest] + suffW[heaviest+1]
	anchor := (prefWD[heaviest] + suffWD[heaviest+1]) / anchorSW

	prefC := make([]float64, n+1)
	prefB := make([]float64, n+1)
	prefA := make([]float64, n+1)

	for i, e := range events {
		wi := w[i]
		if wi > 0 {
			w2 := wi * wi
			delta := e.Depth - anchor
			prefC[i+1] = prefC[i] + w2
			prefB[i+1] = prefB[i] + w2*delta
			prefA[i+1] = prefA[i] + w2*delta*delta
		} else {
			prefC[i+1], prefB[i+1], prefA[i+1] = prefC[i], prefB[i], prefA[i]
		}
	}

	suffC := make([]float64, n+1)
	suffB := make([]float64, n+1)
	suffA := make([]float64, n+1)

	for i := n - 1; i >= 0; i-- {
		wi := w[i]
		if wi > 0 {
			w2 := wi * wi
			delta := events[i].Depth - anchor
			suffC[i] = suffC[i+1] + w2
			suffB[i] = suffB[i+1] + w2*delta
			suffA[i] = suffA[i+1] + w2*delta*delta
		} else {
			suffC[i], suffB[i], suffA[i] = suffC[i+1], suffB[i+1], suffA[i+1]
		}
	}

	scale := float64(n-1) / float64(n-2)
	lowest := math.Inf(1)

	for j := range n {
		swJ := prefW[j] + suffW[j+1]
		meanJ := (prefWD[j] + suffWD[j+1]) / swJ
		white := math.Sqrt(1 / swJ)

		aJ := prefA[j] + suffA[j+1]
		bJ := prefB[j] + suffB[j+1]
		cJ := prefC[j] + suffC[j+1]
		shift := meanJ - anchor
		numJ := aJ - 2*shift*bJ + shift*shift*cJ

		var spread float64

		if numJ < .5*aJ {
			for i, e := range events {
				if i != j && w[i] > 0 {
					a := (e.Depth - meanJ) * w[i] / swJ
					spread += a * a
				}
			}
		} else {
			spread = max(0, numJ) / (swJ * swJ)
		}

		cluster := math.Sqrt(spread * scale)
		lowest = min(lowest, meanJ/max(white, cluster))
	}

	return lowest
}

// Vet measures the light curve at the ephemeris: the events [Events] fits,
// their combinations, controls phase-shifted controls, and the flags. A flag
// is raised for fewer than three events, for one event holding more than half
// the summed weighted depth, for no events or a primary SNR under 5, for odd
// and even depths more than 3σ apart, for a secondary SNR over 3, and for a
// test without the events to make it. It refuses what [Events] refuses, and
// a negative number of controls.
func Vet(lc timeseries.LightCurve, exposure unit.Duration, e timeseries.Ephemeris, controls int) (Report, error) {
	if err := check(lc, exposure, e); err != nil {
		return Report{}, err
	}

	if controls < 0 {
		return Report{}, fmt.Errorf("%w: %d phase controls", ErrInvalidInput, controls)
	}

	r := Report{Events: events(lc, exposure, e, nil)}
	r.Primary = Combine(r.Events)
	r.Odd, r.Even = Combine(cycleParity(r.Events, 1)), Combine(cycleParity(r.Events, 0))

	if r.Odd != nil && r.Even != nil {
		s := math.Abs(r.Odd.Depth-r.Even.Depth) / math.Hypot(r.Odd.Sigma, r.Even.Sigma)
		r.OddEvenSigma = &s
	}

	secondary := e
	secondary.Midpoint += e.Period / 2
	r.Secondary = Combine(events(lc, exposure, secondary, nil))

	guard := max(.06, float64(2*e.Duration/e.Period))

	for k := range controls {
		o := (float64(k) + .5) / float64(controls)
		if min(o, 1-o) <= guard || math.Abs(o-.5) <= guard {
			continue
		}

		r.Controls.Offsets++

		shifted := e
		shifted.Midpoint += unit.Duration(o) * e.Period

		if c := Combine(events(lc, exposure, shifted, &e)); c != nil && c.Events >= 3 {
			r.Controls.Measurements = append(r.Controls.Measurements, PhaseControl{*c, o})
		}
	}

	r.Controls.rank(r.Primary)
	r.Flags = r.flags()

	return r, nil
}

// check refuses what Events and Vet cannot use.
func check(lc timeseries.LightCurve, exposure unit.Duration, e timeseries.Ephemeris) error {
	n := len(lc.TimeOffsets)
	if len(lc.Flux) != n || len(lc.FluxSigma) != n || (lc.Segments != nil && len(lc.Segments) != n) {
		return fmt.Errorf("%w: %d times, %d fluxes, %d errors and %d segments",
			ErrInvalidInput, n, len(lc.Flux), len(lc.FluxSigma), len(lc.Segments))
	}

	for i, t := range lc.TimeOffsets {
		if !finite(float64(t)) || !finite(lc.Flux[i]) {
			return fmt.Errorf("%w: measurement %d has time %v and flux %v", ErrInvalidInput, i, t, lc.Flux[i])
		}

		if i > 0 && t < lc.TimeOffsets[i-1] {
			return fmt.Errorf("%w: measurement %d precedes the one before it", ErrInvalidInput, i)
		}
	}

	if !(exposure > 0) || !finite(float64(exposure)) {
		return fmt.Errorf("%w: an exposure of %v", ErrInvalidInput, exposure)
	}

	if err := boxfit.CheckEphemeris(e); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidInput, err)
	}

	return nil
}

// events fits each cycle the light curve covers in each segment its window
// spans. With exclude, the measurements within its duration of its own
// midpoints are dropped once the window has been counted, as the phase
// controls drop the real transits.
func events(lc timeseries.LightCurve, exposure unit.Duration, e timeseries.Ephemeris, exclude *timeseries.Ephemeris) []Event {
	window := min(max(3*e.Duration, unit.Days(.15)), .23*e.Period)
	times := lc.TimeOffsets

	var cycles []int

	for _, t := range times {
		if n := e.Cycle(t); len(cycles) == 0 || cycles[len(cycles)-1] != n {
			cycles = append(cycles, n)
		}
	}

	var out []Event

	for _, n := range cycles {
		center := e.Predicted(n)
		a := sort.Search(len(times), func(i int) bool { return times[i] >= center-window })
		b := sort.Search(len(times), func(i int) bool { return times[i] >= center+window })

		if b-a < 12 {
			continue
		}

		for _, s := range segmentOrder(lc.Segments, a, b) {
			var rows []int

			for i := a; i < b; i++ {
				if segment(lc.Segments, i) != s {
					continue
				}

				if exclude != nil && math.Abs(float64(phase(times[i], *exclude))) <= float64(exclude.Duration) {
					continue
				}

				rows = append(rows, i)
			}

			if ev, ok := fit(lc, rows, exposure, center, e.Duration, window); ok {
				ev.Cycle, ev.Segment = n, s
				out = append(out, ev)
			}
		}
	}

	return out
}

// segment is measurement i's segment.
func segment(segments []int, i int) int {
	if segments == nil {
		return 0
	}

	return segments[i]
}

// segmentOrder lists the segments of measurements a to b in the order they
// first appear.
func segmentOrder(segments []int, a, b int) []int {
	var order []int

	for i := a; i < b; i++ {
		if s := segment(segments, i); !slices.Contains(order, s) {
			order = append(order, s)
		}
	}

	return order
}

// phase is t's offset from the nearest of e's midpoints, in [−P/2, P/2).
func phase(t unit.Duration, e timeseries.Ephemeris) unit.Duration {
	m := unit.Duration(math.Mod(float64(t-e.Midpoint+e.Period/2), float64(e.Period)))
	if m < 0 {
		m += e.Period
	}

	return m - e.Period/2
}

// fit fits one event to the measurements rows, centered at center.
func fit(lc timeseries.LightCurve, rows []int, exposure, center, duration, window unit.Duration) (Event, bool) {
	ev := Event{Predicted: center}
	x := make([]float64, len(rows))
	box := make([]float64, len(rows))
	flux := make([]float64, len(rows))
	sigma := make([]float64, len(rows))

	var out []float64

	for j, i := range rows {
		d := lc.TimeOffsets[i] - center
		x[j], flux[j], sigma[j] = float64(d), lc.Flux[i], lc.FluxSigma[i]
		box[j] = boxfit.Overlap(float64(d), float64(exposure), float64(duration))

		if box[j] > 0 {
			ev.InBox++
		} else {
			out = append(out, flux[j])
		}

		if d < -duration {
			ev.Before++
		} else if d > duration {
			ev.After++
		}
	}

	// An exposure longer than the box can overlap it from beyond a duration
	// away, so the flanks alone do not guarantee two out-of-box measurements.
	if ev.InBox < 2 || ev.Before < 4 || ev.After < 4 || len(out) < 2 {
		return ev, false
	}

	ev.NoiseFloor = boxfit.SuccessiveScatter(out)
	if ev.NoiseFloor <= 0 {
		ev.NoiseFloor = max(boxfit.MAD(out), 1e-8)
	}

	var ok bool

	ev.Depth, ev.DepthSigma, ev.Inflation, ok = boxfit.Depth(x, box, flux, sigma, ev.NoiseFloor, float64(window))

	return ev, ok
}

// weightedDepth is the inverse-variance mean of the events' depths, its formal
// error and its cluster-robust error, which for one event is the formal one.
func weightedDepth(events []Event) (depth, white, cluster float64) {
	depths, sigmas := make([]float64, len(events)), make([]float64, len(events))
	for i, e := range events {
		depths[i], sigmas[i] = e.Depth, e.DepthSigma
	}

	return boxfit.Combine(depths, sigmas, len(events))
}

// cycleParity keeps the events of odd cycles for parity 1 and even ones for 0.
func cycleParity(events []Event, parity int) []Event {
	return slices.DeleteFunc(slices.Clone(events), func(e Event) bool { return e.Cycle&1 != parity })
}

// rank sets DepthScatter, DepthOverScatter and Rank against the primary
// depth, once there are ten measurements.
func (c *PhaseControls) rank(primary *Combined) {
	n := len(c.Measurements)
	if n < 10 || primary == nil {
		return
	}

	depths := make([]float64, n)
	deeper := 0

	for i, m := range c.Measurements {
		depths[i] = m.Depth
		if m.Depth >= primary.Depth {
			deeper++
		}
	}

	scatter := boxfit.MAD(depths)
	rank := float64(1+deeper) / float64(1+n)
	c.DepthScatter, c.Rank = &scatter, &rank

	if scatter > 0 {
		over := primary.Depth / scatter
		c.DepthOverScatter = &over
	}
}

// flags raises the six flags against the candidate, then three for evidence
// missing: no odd or no even cycle, no event at phase 0.5, or too few phase
// controls to rank the transit.
func (r *Report) flags() []Flag {
	flags := []Flag{}
	p := r.Primary

	if p == nil || p.Events < 3 {
		flags = append(flags, FewerThanThreeEvents)
	}

	if p != nil && p.MaxPositiveShare > .5 {
		flags = append(flags, SingleEventDominance)
	}

	if p == nil {
		flags = append(flags, LocalFitUnavailable)
	} else if p.SNR < 5 {
		flags = append(flags, WeakLocalDepth)
	}

	if r.OddEvenSigma != nil && *r.OddEvenSigma > 3 {
		flags = append(flags, OddEvenDiscrepancy)
	}

	if r.Secondary != nil && r.Secondary.SNR > 3 {
		flags = append(flags, SecondaryDimming)
	}

	if r.OddEvenSigma == nil {
		flags = append(flags, OddEvenUnavailable)
	}

	if r.Secondary == nil {
		flags = append(flags, SecondaryUnavailable)
	}

	if r.Controls.Rank == nil {
		flags = append(flags, PhaseControlsUnavailable)
	}

	return flags
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }
