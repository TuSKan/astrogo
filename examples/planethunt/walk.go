package main

import (
	"context"
	"fmt"

	"github.com/TuSKan/astrogo/catalog/resolve"
)

// listedPeaks is how many ranked peaks the summary lists per extraction. A
// long baseline retains thousands of distinct local maxima.
const listedPeaks = 10

// options are what the command was given: the light curve, an ephemeris to
// freeze instead of searching, and the target pixel files to localize the
// dip on, with the Gaia archive to seek sources in and the PRF files to fit.
type options struct {
	path  string
	given *ephemeris
	tpfs  []string
	prf   *prfLibrary
	gaia  resolve.ConeSearcher
}

// discovery is one extraction's search of the quarters not held out: how
// many rows it searched, those detrending rejected, the grid, and the
// listed peaks.
type discovery struct {
	Extraction string
	Rows       int
	Rejected   []rejection
	Search     settings
	Peaks      []peak
}

// walkthrough is every step's result. Discovery is empty when the
// ephemeris was given, and Localize nil without target pixel files.
type walkthrough struct {
	Product                   keplerProduct
	Usable, Searched, HeldOut []int
	Discovery                 []discovery
	Frozen                    ephemeris
	Holdout                   []heldOut
	Vet                       vetReport
	Localize                  *localizeReport
}

// walk reads the light curve and takes it through each step in turn.
func walk(ctx context.Context, o options) (walkthrough, error) {
	p, err := readKepler(o.path)
	if err != nil {
		return walkthrough{}, err
	}

	w := walkthrough{Product: p, Usable: usableQuarters(p)}
	if w.Searched, w.HeldOut, err = splitQuarters(p); err != nil {
		return w, err
	}

	if o.given != nil {
		w.Frozen = *o.given
	} else if err := w.discover(); err != nil {
		return w, err
	}

	if w.Holdout, err = measureHoldout(p, w.Usable, w.HeldOut, w.Frozen); err != nil {
		return w, err
	}

	if w.Vet, err = vetQuarters(p, w.Usable, w.Frozen); err != nil {
		return w, err
	}

	if len(o.tpfs) > 0 {
		if w.Localize, err = localize(ctx, o.gaia, o.prf, p, w.Frozen, o.tpfs); err != nil {
			return w, err
		}
	}

	return w, nil
}

// discover searches each extraction's quarters not held out, detrended, and
// freezes the PSF search's highest-ranked peak.
func (w *walkthrough) discover() error {
	for _, x := range []extraction{w.Product.PSF, w.Product.Aperture} {
		rows, rejected, err := x.detrended(w.Searched)
		if err != nil {
			return err
		}

		cfg, ranked, err := search(rows)
		if err != nil {
			return fmt.Errorf("%s search: %w", x.Name, err)
		}

		d := discovery{Extraction: x.Name, Rows: len(rows), Rejected: rejected, Search: cfg, Peaks: ranked[:min(len(ranked), listedPeaks)]}
		labelAliases(d.Peaks, cfg.SpanDays)
		w.Discovery = append(w.Discovery, d)
	}

	if len(w.Discovery[0].Peaks) == 0 {
		return fmt.Errorf("%w: no peak in the PSF search", errCoverage)
	}

	top := w.Discovery[0].Peaks[0]
	w.Frozen = ephemeris{"the PSF search's highest-ranked peak", top.PeriodDays, top.MidBTJD, top.DurationHours}

	return w.Frozen.check()
}
