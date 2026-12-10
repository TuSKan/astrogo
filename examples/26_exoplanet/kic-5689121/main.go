// Package main walks KIC 5689121, a star that was never a Kepler target but
// fell in the pixels of one, KIC 5689116, through astrogo's time-series
// packages: it searches the star's Kepler Bonus Background light curve,
// freezes the strongest dip, measures it in quarters the search never saw,
// vets it and locates it on the pixels, then asks the NASA Exoplanet Archive
// what it lists for the star. The Kepler files download once, through
// remote, into astrogo's cache.
package main

import (
	"context"
	"log"
	"os"

	"github.com/TuSKan/astrogo/examples/26_exoplanet/internal/exoplanet"
)

// kic is the star's number in the Kepler Input Catalog.
const kic = 5689121

func main() {
	if err := exoplanet.Walk(context.Background(), os.Stdout, kic); err != nil {
		log.Fatal(err)
	}
}
