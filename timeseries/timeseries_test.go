package timeseries_test

import (
	"math"
	"slices"
	"testing"

	"github.com/TuSKan/astrogo/timeseries"
	"github.com/TuSKan/astrogo/unit"
)

// TestCycle: a time is in the cycle of the nearest predicted transit, before
// the midpoint as after it, and a time halfway between two transits is in the
// even one.
func TestCycle(t *testing.T) {
	e := timeseries.Ephemeris{Period: unit.Days(4), Midpoint: unit.Days(10), Duration: unit.Hours(3)}

	for _, tc := range []struct {
		days float64
		want int
	}{
		{10, 0}, {11.9, 0}, {8.1, 0}, {14, 1}, {2, -2}, {-30, -10},
		{12, 0}, {16, 2}, {20, 2}, {8, 0}, {4, -2}, // halfway: the even cycle
		{12.0001, 1}, {7.9999, -1},
	} {
		if got := e.Cycle(unit.Days(tc.days)); got != tc.want {
			t.Errorf("a time of %g d: cycle %d, want %d", tc.days, got, tc.want)
		}
	}
}

// TestPredicted: each cycle's predicted midpoint is Midpoint plus that many
// periods, and its cycle is that cycle, for a period and midpoint no float64
// holds exactly, over the cycles a mission's light curve spans.
func TestPredicted(t *testing.T) {
	e := timeseries.Ephemeris{Period: unit.Days(13.769413569662944), Midpoint: unit.Days(-2030.687110167298),
		Duration: unit.Hours(2.137601300762142)}

	if got := e.Predicted(0); got != e.Midpoint {
		t.Errorf("cycle 0 at %v, want the midpoint %v", got, e.Midpoint)
	}

	for n := -400; n <= 400; n++ {
		p := e.Predicted(n)
		if want := e.Midpoint.Days() + float64(n)*e.Period.Days(); math.Abs(p.Days()-want) > 1e-9 {
			t.Fatalf("cycle %d at %v d, want %v d", n, p.Days(), want)
		}

		if got := e.Cycle(p); got != n {
			t.Fatalf("cycle %d's predicted midpoint is in cycle %d", n, got)
		}
	}
}

// TestSampled: a transit counts once however many times fall in its window,
// which holds its start and not its end, before cycle 0 as after it, and times
// between windows count toward none.
func TestSampled(t *testing.T) {
	e := timeseries.Ephemeris{Period: 10, Midpoint: 3, Duration: 2}

	for _, tc := range []struct {
		times []unit.Duration
		want  int
	}{
		{nil, 0},
		{[]unit.Duration{2}, 1},
		{[]unit.Duration{4}, 0},
		{[]unit.Duration{3.999}, 1},
		{[]unit.Duration{7, 8, 9, -1}, 0},
		{[]unit.Duration{12.5, -7.5, 2, 12.7, 13.99, 2, -25, 7}, 3},
		{[]unit.Duration{-27}, 1},
		{[]unit.Duration{-8, -6, 22, 24}, 2},
	} {
		input := slices.Clone(tc.times)
		if got := e.Sampled(tc.times); got != tc.want {
			t.Errorf("%v: %d transits sampled, want %d", tc.times, got, tc.want)
		}

		if !slices.Equal(tc.times, input) {
			t.Errorf("Sampled reordered %v", input)
		}
	}
}
