package bls_test

import (
	"errors"
	"math"
	"slices"
	"testing"

	"github.com/TuSKan/astrogo/timeseries/bls"
	"github.com/TuSKan/astrogo/unit"
)

// Over the span, a transit drifts by a quarter of the shortest duration from
// each period to the next; the grid runs from the shortest period to exactly
// the longest and keeps the durations as given.
func TestNewGridStepsByAQuarterOfTheShortestBox(t *testing.T) {
	t.Parallel()

	span := unit.Days(1470.5)
	durations := []unit.Duration{unit.Hours(2), unit.Hours(1), unit.Hours(6)}

	g, err := bls.NewGrid(span, unit.Days(.5), unit.Days(25), durations)
	if err != nil {
		t.Fatal(err)
	}

	if g.Periods[0] != unit.Days(.5) || g.Periods[len(g.Periods)-1] != unit.Days(25) {
		t.Fatalf("periods run from %v to %v, want 0.5 d to 25 d", g.Periods[0], g.Periods[len(g.Periods)-1])
	}

	quarter := unit.Hours(1).Days() / 4

	for k := range len(g.Periods) - 2 {
		a, b := g.Periods[k].Days(), g.Periods[k+1].Days()
		if drift := span.Days() * (b - a) / a; math.Abs(drift-quarter) > 1e-9*quarter {
			t.Fatalf("periods %d and %d drift apart by %g d over the span, want %g d", k, k+1, drift, quarter)
		}
	}

	if last, before := g.Periods[len(g.Periods)-1], g.Periods[len(g.Periods)-2]; !(before < last) || span.Days()*(last-before).Days()/before.Days() > quarter*(1+1e-9) {
		t.Errorf("the longest period %v follows %v by more than a step, or not at all", last, before)
	}

	// ln(50)/ln(1 + 1/(96·1470.5)) steps, plus the longest.
	if want := int(math.Ceil(math.Log(50)/math.Log1p(1/(96*1470.5)))) + 1; len(g.Periods) != want {
		t.Errorf("%d periods, want %d", len(g.Periods), want)
	}

	if !slices.Equal(g.Durations, []unit.Duration{unit.Hours(2), unit.Hours(1), unit.Hours(6)}) {
		t.Errorf("durations %v, want them as given", g.Durations)
	}

	durations[0] = unit.Hours(3)
	if g.Durations[0] != unit.Hours(2) {
		t.Error("the grid shares the caller's durations")
	}
}

func TestNewGridEdges(t *testing.T) {
	t.Parallel()

	one, err := bls.NewGrid(unit.Days(30), unit.Days(2), unit.Days(2), days(.1))
	if err != nil || !slices.Equal(one.Periods, days(2)) {
		t.Errorf("equal bounds give %v, %v; want the one period", one.Periods, err)
	}

	two, err := bls.NewGrid(unit.Days(30), unit.Days(2), unit.Days(2.0001), days(.1))
	if err != nil || !slices.Equal(two.Periods, days(2, 2.0001)) {
		t.Errorf("bounds closer than a step give %v, %v; want both", two.Periods, err)
	}

	searched, err := bls.Search(curveWithTransit(), one)
	if err != nil || len(searched) != 1 {
		t.Errorf("Search on a NewGrid grid: %d trials, %v", len(searched), err)
	}
}

func TestNewGridInvalidInput(t *testing.T) {
	t.Parallel()

	nan, inf := unit.Duration(math.NaN()), unit.Duration(math.Inf(1))

	for name, tc := range map[string]struct {
		span, shortest, longest unit.Duration
		durations               []unit.Duration
		want                    error
	}{
		"zero span":         {0, unit.Days(1), unit.Days(2), days(.1), bls.ErrInvalidInput},
		"negative span":     {unit.Days(-30), unit.Days(1), unit.Days(2), days(.1), bls.ErrInvalidInput},
		"NaN span":          {nan, unit.Days(1), unit.Days(2), days(.1), bls.ErrInvalidInput},
		"infinite span":     {inf, unit.Days(1), unit.Days(2), days(.1), bls.ErrInvalidInput},
		"zero shortest":     {unit.Days(30), 0, unit.Days(2), days(.1), bls.ErrInvalidInput},
		"bounds reversed":   {unit.Days(30), unit.Days(2), unit.Days(1), days(.1), bls.ErrInvalidInput},
		"infinite longest":  {unit.Days(30), unit.Days(1), inf, days(.1), bls.ErrInvalidInput},
		"NaN longest":       {unit.Days(30), unit.Days(1), nan, days(.1), bls.ErrInvalidInput},
		"no durations":      {unit.Days(30), unit.Days(1), unit.Days(2), nil, bls.ErrInvalidInput},
		"zero duration":     {unit.Days(30), unit.Days(1), unit.Days(2), days(.1, 0), bls.ErrInvalidInput},
		"NaN duration":      {unit.Days(30), unit.Days(1), unit.Days(2), []unit.Duration{nan}, bls.ErrInvalidInput},
		"infinite duration": {unit.Days(30), unit.Days(1), unit.Days(2), []unit.Duration{inf}, bls.ErrInvalidInput},
		// 1 + 1 s/(4·10²⁰ d) is 1.
		"ratio of one": {unit.Days(1e20), unit.Days(1), unit.Days(2), []unit.Duration{1}, bls.ErrNumericRange},
	} {
		if _, err := bls.NewGrid(tc.span, tc.shortest, tc.longest, tc.durations); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}
}
