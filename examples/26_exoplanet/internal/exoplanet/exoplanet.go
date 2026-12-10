// Package exoplanet walks one Kepler star through astrogo's time-series
// packages and prints a plain-text summary. It fetches the star's Kepler
// Bonus Background light curve, the target pixel files whose pixels hold the
// star and the Kepler PRF files through remote, which downloads each once
// into astrogo's cache. It searches the quarters it does not hold out for a
// periodic dip, freezes the best ephemeris, measures the held-out quarters,
// vets the transit, locates it on the pixels among the star's Gaia
// neighbors, and only then asks the NASA Exoplanet Archive what it lists for
// the star.
package exoplanet

import (
	"context"
	"fmt"
	"io"

	"github.com/TuSKan/astrogo/catalog/gaia"
)

// Walk walks the star with Kepler Input Catalog number kic and writes the
// summary to out.
func Walk(ctx context.Context, out io.Writer, kic int) error {
	provider, err := gaia.New(gaia.DefaultEndpoint)
	if err != nil {
		return fmt.Errorf("gaia: %w", err)
	}

	w, err := walk(ctx, options{kic: kic, prf: newPRFLibrary(), gaia: provider})
	if err != nil {
		return err
	}

	return w.write(out)
}
