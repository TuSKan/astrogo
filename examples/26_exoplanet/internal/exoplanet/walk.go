package exoplanet

import (
	"context"
	"fmt"

	"github.com/TuSKan/astrogo/catalog/resolve"
)

// listedPeaks is how many ranked peaks the summary lists per extraction. A
// long baseline retains thousands of distinct local maxima.
const listedPeaks = 10

// options are the star to walk, the PRF files to fit, and the Gaia archive
// to seek its neighbors in.
type options struct {
	kic  int
	prf  *prfLibrary
	gaia resolve.ConeSearcher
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

// walkthrough is every step's result.
type walkthrough struct {
	Product                   keplerProduct
	Usable, Searched, HeldOut []int
	Discovery                 []discovery
	Frozen                    ephemeris
	Holdout                   []heldOut
	Vet                       vetReport
	Localize                  *localizeReport
	Archive                   archiveReport
}

// walk fetches the light curve and takes it through each step in turn. The
// NASA Exoplanet Archive is asked last, so nothing before depends on it.
func walk(ctx context.Context, o options) (walkthrough, error) {
	p, err := readKepler(ctx, o.kic)
	if err != nil {
		return walkthrough{}, err
	}

	w := walkthrough{Product: p, Usable: usableQuarters(p)}
	if w.Searched, w.HeldOut, err = splitQuarters(p); err != nil {
		return w, err
	}

	if err := w.discover(); err != nil {
		return w, err
	}

	if w.Holdout, err = measureHoldout(p, w.Usable, w.HeldOut, w.Frozen); err != nil {
		return w, err
	}

	if w.Vet, err = vetQuarters(p, w.Usable, w.Frozen); err != nil {
		return w, err
	}

	if w.Localize, err = localize(ctx, o.gaia, o.prf, p, w.Frozen); err != nil {
		return w, err
	}

	if w.Archive, err = askArchive(ctx, p, w.Frozen, w.Discovery[0].Search); err != nil {
		return w, err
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
	w.Frozen = ephemeris{top.PeriodDays, top.MidBTJD, top.DurationHours}

	return w.Frozen.check()
}
