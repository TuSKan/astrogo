package timeseries_test

import (
	"fmt"

	"github.com/TuSKan/astrogo/timeseries"
	"github.com/TuSKan/astrogo/unit"
)

// An ephemeris numbers the transits from its midpoint, and predicts each one.
func ExampleEphemeris() {
	e := timeseries.Ephemeris{Period: unit.Days(3.5), Midpoint: unit.Days(100), Duration: unit.Hours(2.4)}

	n := e.Cycle(unit.Days(131.2))
	fmt.Printf("cycle %d, predicted at %.1f d\n", n, e.Predicted(n).Days())
	// Output:
	// cycle 9, predicted at 131.5 d
}
