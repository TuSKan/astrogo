package main

import (
	"fmt"
	"maps"
	"math"
	"slices"

	"github.com/TuSKan/astrogo/timeseries/vet"
	"github.com/TuSKan/astrogo/unit"
)

// vetControls is how many phase offsets the controls try, as Planethunt's
// Kepler pilot and audit do.
const vetControls = 24

// vetted is timeseries/vet's report on one extraction: Planethunt's
// fixed-ephemeris vetting.
type vetted struct {
	vet.Report

	Extraction string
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

// vetReport vets both extractions over the usable quarters and compares
// their depths, overall and quarter by quarter.
type vetReport struct {
	Extractions   []vetted
	ApertureToPSF *depthRatio
	Quarters      []quarterComparison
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

// vetQuarters vets both extractions of the usable quarters at the ephemeris
// e, as Planethunt's independent vetting does, and compares their depths
// quarter by quarter.
func vetQuarters(p keplerProduct, usable []int, e ephemeris) (vetReport, error) {
	var r vetReport

	for _, x := range []extraction{p.PSF, p.Aperture} {
		v, err := vet.Vet(lightCurve(usableRows(x.accepted, usable), 0), unit.Seconds(p.ExposureSeconds), e.offsets(), vetControls)
		if err != nil {
			return r, fmt.Errorf("vet %s: %w", x.Name, err)
		}

		r.Extractions = append(r.Extractions, vetted{Report: v, Extraction: x.Name})
	}

	psf, aperture := r.Extractions[0], r.Extractions[1]
	r.ApertureToPSF = depthRatioOf(aperture.Primary, psf.Primary)

	quarters := map[int]quarter{}

	for _, meta := range p.Quarters {
		if slices.Contains(usable, meta.Quarter) {
			quarters[meta.Quarter] = meta
		}
	}

	for _, q := range slices.Sorted(maps.Keys(quarters)) {
		quarterMedian := func(rows []sample) float64 {
			in := inQuarters(rows, []int{q})
			flux := make([]float64, 0, len(in))

			for _, s := range in {
				flux = append(flux, s.Flux)
			}

			return median(flux)
		}

		meta := quarters[q]
		c := quarterComparison{quarter: meta, MedianPSFFlux: quarterMedian(p.PSF.accepted), MedianApertureFlux: quarterMedian(p.Aperture.accepted)}
		c.OnTargetRatio = meta.FluxFraction * c.MedianPSFFlux / c.MedianApertureFlux
		c.PSF = vet.Combine(eventsIn(psf.Events, []int{q}))
		c.Aperture = vet.Combine(eventsIn(aperture.Events, []int{q}))
		c.ApertureToPSF = depthRatioOf(c.Aperture, c.PSF)
		r.Quarters = append(r.Quarters, c)
	}

	return r, nil
}
