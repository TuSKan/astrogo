package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"

	"github.com/TuSKan/astrogo/timeseries"
	"github.com/TuSKan/astrogo/timeseries/vet"
	"github.com/TuSKan/astrogo/unit"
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

// transitEvent is a timeseries/vet event as the reports give it: its segment
// is its quarter, and its predicted midpoint a BTJD.
type transitEvent struct {
	Cycle, Quarter        int
	PredictedBTJD         float64
	InBox, Before, After  int
	Depth, DepthSigma     float64
	NoiseFloor, Inflation float64
}

type holdoutExtraction struct {
	Extraction string
	Events     []transitEvent
	Combined   *vet.Combined `json:",omitempty"`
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

// lightCurve is rows, sorted by time, as timeseries/vet takes them: times
// since BTJD 0, and each row's quarter as its segment.
func lightCurve(rows []sample) timeseries.LightCurve {
	lc := timeseries.LightCurve{
		TimeOffsets: make([]unit.Duration, len(rows)),
		Flux:        make([]float64, len(rows)),
		FluxSigma:   make([]float64, len(rows)),
		Segments:    make([]int, len(rows)),
	}

	for i, r := range rows {
		lc.TimeOffsets[i], lc.Flux[i], lc.FluxSigma[i], lc.Segments[i] = unit.Days(r.TimeBTJD), r.Flux, r.Sigma, r.Quarter
	}

	return lc
}

// vetEphemeris is e as timeseries/vet takes it, its midpoint since BTJD 0.
func vetEphemeris(e ephemeris) timeseries.Ephemeris {
	return timeseries.Ephemeris{Period: unit.Days(e.PeriodDays), Midpoint: unit.Days(e.MidBTJD), Duration: unit.Hours(e.DurationHours)}
}

func transitEvents(events []vet.Event) []transitEvent {
	out := make([]transitEvent, len(events))
	for i, e := range events {
		out[i] = transitEvent{
			Cycle: e.Cycle, Quarter: e.Segment, PredictedBTJD: e.Predicted.Days(),
			InBox: e.InBox, Before: e.Before, After: e.After,
			Depth: e.Depth, DepthSigma: e.DepthSigma, NoiseFloor: e.NoiseFloor, Inflation: e.Inflation,
		}
	}

	return out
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
		events, err := vet.Events(lightCurve(usable[i]), unit.Seconds(p.ExposureSeconds), vetEphemeris(r.Frozen))
		if err != nil {
			return fmt.Errorf("%s holdout: %w", x.Name, err)
		}

		held := slices.DeleteFunc(events, func(e vet.Event) bool { return !slices.Contains(r.HoldoutQuarters, e.Segment) })
		r.Holdout = append(r.Holdout, holdoutExtraction{Extraction: x.Name, Events: transitEvents(held), Combined: vet.Combine(held)})
	}

	if err := json.NewEncoder(out).Encode(r); err != nil {
		return fmt.Errorf("write holdout report: %w", err)
	}

	return nil
}
