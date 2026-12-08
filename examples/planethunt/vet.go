package main

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
)

// vetControls is how many phase offsets the controls try, as Planethunt's
// Kepler pilot and audit do.
const vetControls = 24

// phaseControl combines the events at midpoints offset by Phase periods from
// the frozen ones, with the frozen transits themselves cut out.
type phaseControl struct {
	combinedDepth

	Phase float64
}

// phaseControls are the offsets tried, (k + 0.5)/vetControls of a period
// except those within max(0.06, 2D/P) of the transit or of phase 0.5, and the
// controls among them with at least three events. With ten controls or more,
// DepthScatter is the median absolute deviation of their depths,
// DepthOverScatter the primary depth over it, and Rank the share of controls
// at least as deep as the primary, counting the primary: (1 + k)/(1 + n).
type phaseControls struct {
	Offsets                              int
	DepthScatter, DepthOverScatter, Rank *float64 `json:",omitempty"`
	Measurements                         []phaseControl
}

// rank sets DepthScatter, DepthOverScatter and Rank against the primary
// depth, once there are ten measurements.
func (c *phaseControls) rank(primary *combinedDepth) {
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

	scatter := mad(depths)
	rank := float64(1+deeper) / float64(1+n)
	c.DepthScatter, c.Rank = &scatter, &rank

	if scatter > 0 {
		over := primary.Depth / scatter
		c.DepthOverScatter = &over
	}
}

// vetExtraction is Planethunt's fixed-ephemeris vetting of one extraction.
// Primary combines every event; Odd and Even the odd and even cycles, with
// OddEvenSigma their difference over its error; Secondary the events at
// phase 0.5, fitted with the transit's duration. A combination with no
// events is null.
type vetExtraction struct {
	Extraction                    string
	Primary, Odd, Even, Secondary *combinedDepth
	OddEvenSigma                  *float64
	Controls                      phaseControls
	Flags                         []string
	Events                        []transitEvent
}

// depthRatio is the aperture depth over the PSF depth. Sigma propagates both
// errors to first order as if they were independent; the extractions share
// photons, which correlates them and would make the true error smaller.
type depthRatio struct{ Ratio, Sigma float64 }

// quarterComparison sets one quarter's depths beside its aperture.
// MedianPSFFlux and MedianApertureFlux, e-/s, are the medians each depth is
// relative to. A dip on the star itself deepens the PSF flux, which models
// that star alone, by its whole depth, and the aperture flux, which holds
// FluxFraction of the star's light among every other source's, by
// OnTargetRatio = FluxFraction × MedianPSFFlux / MedianApertureFlux of it.
type quarterComparison struct {
	quarter

	MedianPSFFlux, MedianApertureFlux float64
	OnTargetRatio                     float64
	PSF, Aperture                     *combinedDepth
	ApertureToPSF                     *depthRatio
}

// seasonComparison combines the quarters of one season, whose apertures
// cover the same pixels.
type seasonComparison struct {
	Season        int
	Quarters      []int
	PSF, Aperture *combinedDepth
	ApertureToPSF *depthRatio
}

type vetReport struct {
	Product        keplerProduct
	UsableQuarters []int
	Ephemeris      ephemeris
	Extractions    []vetExtraction
	ApertureToPSF  *depthRatio
	Seasons        []seasonComparison
	Quarters       []quarterComparison
}

func depthRatioOf(aperture, psf *combinedDepth) *depthRatio {
	if aperture == nil || psf == nil || psf.Depth == 0 {
		return nil
	}

	r := aperture.Depth / psf.Depth

	return &depthRatio{r, math.Hypot(aperture.Sigma, r*psf.Sigma) / math.Abs(psf.Depth)}
}

func cycleParity(events []transitEvent, parity int) []transitEvent {
	return slices.DeleteFunc(slices.Clone(events), func(e transitEvent) bool { return e.Cycle&1 != parity })
}

func eventsIn(events []transitEvent, qs []int) []transitEvent {
	return slices.DeleteFunc(slices.Clone(events), func(e transitEvent) bool { return !slices.Contains(qs, e.Quarter) })
}

// vet measures one extraction's usable rows, normalized and sorted by time,
// at the ephemeris e.
func vet(name string, rows []sample, exposure float64, e ephemeris) vetExtraction {
	v := vetExtraction{Extraction: name, Events: localEvents(rows, exposure, e, nil)}
	v.Primary = combine(v.Events)
	v.Odd, v.Even = combine(cycleParity(v.Events, 1)), combine(cycleParity(v.Events, 0))

	if v.Odd != nil && v.Even != nil {
		s := math.Abs(v.Odd.Depth-v.Even.Depth) / math.Hypot(v.Odd.Sigma, v.Even.Sigma)
		v.OddEvenSigma = &s
	}

	secondary := e
	secondary.MidBTJD += e.PeriodDays / 2
	v.Secondary = combine(localEvents(rows, exposure, secondary, nil))

	guard := max(.06, 2*e.DurationHours/24/e.PeriodDays)

	for k := range vetControls {
		o := (float64(k) + .5) / vetControls
		if min(o, 1-o) <= guard || math.Abs(o-.5) <= guard {
			continue
		}

		v.Controls.Offsets++

		shifted := e
		shifted.MidBTJD += o * e.PeriodDays

		if c := combine(localEvents(rows, exposure, shifted, &e)); c != nil && c.Events >= 3 {
			v.Controls.Measurements = append(v.Controls.Measurements, phaseControl{*c, o})
		}
	}

	v.Controls.rank(v.Primary)
	v.Flags = vetFlags(v)

	return v
}

// vetFlags raises Planethunt's flags, then three for evidence missing here:
// no odd or no even cycle, no event at phase 0.5, or too few phase controls
// to rank the transit.
func vetFlags(v vetExtraction) []string {
	flags := []string{}
	p := v.Primary

	if p == nil || p.Events < 3 {
		flags = append(flags, "fewer_than_three_usable_events")
	}

	if p != nil && p.MaxPositiveShare > .5 {
		flags = append(flags, "single_event_dominance")
	}

	if p == nil {
		flags = append(flags, "local_fit_unavailable")
	} else if p.SNR < 5 {
		flags = append(flags, "weak_local_depth")
	}

	if v.OddEvenSigma != nil && *v.OddEvenSigma > 3 {
		flags = append(flags, "odd_even_discrepancy")
	}

	if v.Secondary != nil && v.Secondary.SNR > 3 {
		flags = append(flags, "secondary_dimming")
	}

	if v.OddEvenSigma == nil {
		flags = append(flags, "odd_even_unavailable")
	}

	if v.Secondary == nil {
		flags = append(flags, "secondary_unavailable")
	}

	if v.Controls.Rank == nil {
		flags = append(flags, "phase_controls_unavailable")
	}

	return flags
}

// vetCommand vets both extractions of a KBONUS product's usable quarters at
// a given ephemeris, as Planethunt's independent vetting does, and compares
// their depths quarter by quarter and season by season.
func vetCommand(path string, e ephemeris, out io.Writer) error {
	if err := e.check(); err != nil {
		return err
	}

	p, err := readKepler(path)
	if err != nil {
		return err
	}

	r := vetReport{Product: p, UsableQuarters: usableQuarters(p), Ephemeris: e}
	if len(r.UsableQuarters) == 0 {
		return fmt.Errorf("%w: no usable quarter", errCoverage)
	}

	exposure := p.ExposureSeconds / 86400
	for _, x := range []extraction{p.PSF, p.Aperture} {
		r.Extractions = append(r.Extractions, vet(x.Name, usableRows(x.accepted, r.UsableQuarters), exposure, e))
	}

	psf, aperture := r.Extractions[0], r.Extractions[1]
	r.ApertureToPSF = depthRatioOf(aperture.Primary, psf.Primary)

	seasons := map[int][]int{}

	for _, meta := range p.Quarters {
		if !slices.Contains(r.UsableQuarters, meta.Quarter) {
			continue
		}

		seasons[meta.Season] = append(seasons[meta.Season], meta.Quarter)

		quarterMedian := func(rows []sample) float64 {
			in := inQuarters(rows, []int{meta.Quarter})
			flux := make([]float64, 0, len(in))

			for _, s := range in {
				flux = append(flux, s.Flux)
			}

			return median(flux)
		}

		c := quarterComparison{quarter: meta, MedianPSFFlux: quarterMedian(p.PSF.accepted), MedianApertureFlux: quarterMedian(p.Aperture.accepted)}
		c.OnTargetRatio = meta.FluxFraction * c.MedianPSFFlux / c.MedianApertureFlux
		c.PSF = combine(eventsIn(psf.Events, []int{meta.Quarter}))
		c.Aperture = combine(eventsIn(aperture.Events, []int{meta.Quarter}))
		c.ApertureToPSF = depthRatioOf(c.Aperture, c.PSF)
		r.Quarters = append(r.Quarters, c)
	}

	slices.SortFunc(r.Quarters, func(a, b quarterComparison) int { return a.Quarter - b.Quarter })

	for _, season := range slices.Sorted(maps.Keys(seasons)) {
		qs := seasons[season]
		slices.Sort(qs)

		c := seasonComparison{Season: season, Quarters: qs, PSF: combine(eventsIn(psf.Events, qs)), Aperture: combine(eventsIn(aperture.Events, qs))}
		c.ApertureToPSF = depthRatioOf(c.Aperture, c.PSF)
		r.Seasons = append(r.Seasons, c)
	}

	if err := json.NewEncoder(out).Encode(r); err != nil {
		return fmt.Errorf("write vet report: %w", err)
	}

	return nil
}
