// Package main walks Kepler-6, the star of the hot Jupiter Kepler-6 b,
// through astrogo's time-series packages without knowing the planet: it
// searches the star's Kepler light curve, freezes the strongest dip, measures
// it in quarters the search never saw, vets it and locates it on the pixels.
// Only then does it ask the NASA Exoplanet Archive for the planet's period,
// midpoint, duration and depth, and set its own beside them. The Kepler
// files download once, through remote, into astrogo's cache.
package main

import (
	"context"
	"log"
	"os"

	"github.com/TuSKan/astrogo/examples/26_exoplanet/internal/exoplanet"
)

// kepler6 is Kepler-6's number in the Kepler Input Catalog.
const kepler6 = 10874614

func main() {
	if err := exoplanet.Walk(context.Background(), os.Stdout, kepler6); err != nil {
		log.Fatal(err)
	}
}
