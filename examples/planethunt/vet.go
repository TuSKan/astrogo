package main

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"

	"github.com/TuSKan/astrogo/timeseries/vet"
	"github.com/TuSKan/astrogo/unit"
)

// vetControls is how many phase offsets the controls try, as Planethunt's
// Kepler pilot and audit do.
const vetControls = 24

// vetExtraction is timeseries/vet's report on one extraction, with its
// events in BTJD and quarters: Planethunt's fixed-ephemeris vetting. A
// combination with no events is null.
type vetExtraction struct {
	Extraction                    string
	Primary, Odd, Even, Secondary *vet.Combined
	OddEvenSigma                  *float64
	Controls                      vet.PhaseControls
	Flags                         []vet.Flag
	Events                        []transitEvent

	events []vet.Event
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
	PSF, Aperture                     *vet.Combined
	ApertureToPSF                     *depthRatio
}

// seasonComparison combines the quarters of one season, whose apertures
// cover the same pixels.
type seasonComparison struct {
	Season        int
	Quarters      []int
	PSF, Aperture *vet.Combined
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

func depthRatioOf(aperture, psf *vet.Combined) *depthRatio {
	if aperture == nil || psf == nil || psf.Depth == 0 {
		return nil
	}

	r := aperture.Depth / psf.Depth

	return &depthRatio{r, math.Hypot(aperture.Sigma, r*psf.Sigma) / math.Abs(psf.Depth)}
}

func eventsIn(events []vet.Event, qs []int) []vet.Event {
	return slices.DeleteFunc(slices.Clone(events), func(e vet.Event) bool { return !slices.Contains(qs, e.Segment) })
}

// vetRows measures one extraction's usable rows, normalized and sorted by
// time, at the ephemeris e.
func vetRows(name string, rows []sample, exposure unit.Duration, e ephemeris) (vetExtraction, error) {
	r, err := vet.Vet(lightCurve(rows), exposure, vetEphemeris(e), vetControls)
	if err != nil {
		return vetExtraction{}, fmt.Errorf("vet %s: %w", name, err)
	}

	return vetExtraction{
		Extraction: name, Primary: r.Primary, Odd: r.Odd, Even: r.Even, Secondary: r.Secondary,
		OddEvenSigma: r.OddEvenSigma, Controls: r.Controls, Flags: r.Flags, Events: transitEvents(r.Events), events: r.Events,
	}, nil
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

	for _, x := range []extraction{p.PSF, p.Aperture} {
		v, err := vetRows(x.Name, usableRows(x.accepted, r.UsableQuarters), unit.Seconds(p.ExposureSeconds), e)
		if err != nil {
			return err
		}

		r.Extractions = append(r.Extractions, v)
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
		c.PSF = vet.Combine(eventsIn(psf.events, []int{meta.Quarter}))
		c.Aperture = vet.Combine(eventsIn(aperture.events, []int{meta.Quarter}))
		c.ApertureToPSF = depthRatioOf(c.Aperture, c.PSF)
		r.Quarters = append(r.Quarters, c)
	}

	slices.SortFunc(r.Quarters, func(a, b quarterComparison) int { return a.Quarter - b.Quarter })

	for _, season := range slices.Sorted(maps.Keys(seasons)) {
		qs := seasons[season]
		slices.Sort(qs)

		c := seasonComparison{Season: season, Quarters: qs, PSF: vet.Combine(eventsIn(psf.events, qs)), Aperture: vet.Combine(eventsIn(aperture.events, qs))}
		c.ApertureToPSF = depthRatioOf(c.Aperture, c.PSF)
		r.Seasons = append(r.Seasons, c)
	}

	if err := json.NewEncoder(out).Encode(r); err != nil {
		return fmt.Errorf("write vet report: %w", err)
	}

	return nil
}
