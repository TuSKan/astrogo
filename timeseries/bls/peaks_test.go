package bls_test

import (
	"math"
	"math/rand/v2"
	"slices"
	"sort"
	"testing"

	"github.com/TuSKan/astrogo/timeseries"
	"github.com/TuSKan/astrogo/timeseries/bls"
	"github.com/TuSKan/astrogo/unit"
)

// trial is a valid trial at period seconds with the given power and a box of
// duration seconds.
func trial(period, duration, power float64) bls.Trial {
	return bls.Trial{Period: unit.Duration(period), Duration: unit.Duration(duration), Valid: true, Power: power}
}

// brutePeaks follows Peaks's documentation directly: each run of equal power
// found by looking both ways from every trial, and every candidate checked
// against every peak kept before it.
func brutePeaks(trials []bls.Trial, span unit.Duration) []bls.Trial {
	s := slices.Clone(trials)
	sort.SliceStable(s, func(i, j int) bool { return s[i].Period < s[j].Period })

	weaker := func(k int, power float64) bool { return k < 0 || k >= len(s) || !s[k].Valid || s[k].Power < power }

	var peaks []bls.Trial

	for i, tr := range s {
		if !tr.Valid || (i > 0 && s[i-1].Valid && s[i-1].Power == tr.Power) {
			continue
		}

		j := i
		for j+1 < len(s) && s[j+1].Valid && s[j+1].Power == tr.Power {
			j++
		}

		if weaker(i-1, tr.Power) && weaker(j+1, tr.Power) {
			peaks = append(peaks, tr)
		}
	}

	sort.SliceStable(peaks, func(i, j int) bool {
		if peaks[i].Power != peaks[j].Power {
			return peaks[i].Power > peaks[j].Power
		}

		return peaks[i].Period < peaks[j].Period
	})

	var kept []bls.Trial

	for _, p := range peaks {
		resolved := false

		for _, q := range kept {
			if float64(span)*math.Abs(float64(p.Period-q.Period))/float64(q.Period) <= float64(q.Duration) {
				resolved = true
			}
		}

		if !resolved {
			kept = append(kept, p)
		}
	}

	return kept
}

// Random trials with few distinct powers, so runs and ties are common, and
// spans that resolve a handful of neighbors: Peaks, scanning only near each
// candidate, keeps what the brute force keeps, in the same order, whatever the
// input order.
func TestPeaksMatchesBruteForce(t *testing.T) {
	t.Parallel()

	rng := rand.New(rand.NewPCG(1345, 1347))

	for range 400 {
		n := rng.IntN(300)

		trials := make([]bls.Trial, n)
		period := 1e5

		for i := range trials {
			period += 100 + 1900*rng.Float64()
			trials[i] = trial(period, []float64{1e3, 4e3, 2e4}[rng.IntN(3)], float64(1+rng.IntN(6)))
			trials[i].Valid = rng.IntN(8) != 0
		}

		rng.Shuffle(n, func(i, j int) { trials[i], trials[j] = trials[j], trials[i] })

		input := slices.Clone(trials)
		span := unit.Duration(1e5 + 3e6*rng.Float64())

		got, want := bls.Peaks(trials, span), brutePeaks(trials, span)
		if !slices.Equal(got, want) {
			t.Fatalf("span %v: Peaks %d peaks %+v, brute force %d %+v", span, len(got), got, len(want), want)
		}

		if !slices.Equal(trials, input) {
			t.Fatal("Peaks reordered its input")
		}
	}
}

// A run of equal power is one peak at its shortest period; a run beside a
// stronger trial is a shoulder, and so is a trial beside a stronger one; an
// unsupported neighbor counts as weaker; equal peaks rank by shorter period.
func TestPeaksTakesARunAsOnePeak(t *testing.T) {
	t.Parallel()

	// span 1 s against hour-long boxes resolves nothing.
	powers := []float64{1, 3, 3, 3, 1, 2, 5, 4, 4, 0, 3, 0}

	trials := make([]bls.Trial, 0, len(powers))

	for i, p := range powers {
		tr := trial(float64(1e4*(i+1)), 1e-3, p)
		tr.Valid = p > 0
		trials = append(trials, tr)
	}

	got := bls.Peaks(trials, 1)

	want := []bls.Trial{trials[6], trials[1], trials[10]}
	if !slices.Equal(got, want) {
		t.Errorf("peaks %+v, want those at %v, %v and %v", got, want[0].Period, want[1].Period, want[2].Period)
	}

	if bls.Peaks(nil, 1) != nil || bls.Peaks([]bls.Trial{{Period: 1}}, 1) != nil {
		t.Error("no valid trial, yet a peak")
	}
}

// A peak is dropped when a stronger one kept resolves it, the drift equal to
// the kept peak's duration included, and judged by the kept peak's duration,
// not its own.
func TestPeaksDropsWhatAStrongerPeakResolves(t *testing.T) {
	t.Parallel()

	// Over 100 s, periods of 1000 s and 1010 s drift apart by exactly 1 s.
	for _, tc := range []struct {
		duration float64
		kept     int
	}{{1, 1}, {.999, 2}} {
		strong, dip, weak := trial(1000, tc.duration, 10), trial(1005, 1e6, 1), trial(1010, 1e6, 5)

		if got := bls.Peaks([]bls.Trial{weak, dip, strong}, 100); len(got) != tc.kept || got[0] != strong {
			t.Errorf("a %g s box keeps %+v, want %d peaks, the 1000 s one first", tc.duration, got, tc.kept)
		}
	}
}

func TestAlias(t *testing.T) {
	t.Parallel()

	q := timeseries.Ephemeris{Period: unit.Days(10), Duration: unit.Days(.1)}
	span := unit.Days(100)

	for _, tc := range []struct {
		period float64
		m, n   int
		ok     bool
	}{
		{20, 2, 1, true},
		{5, 1, 2, true},
		{10. * 2 / 3, 2, 3, true},
		{10. * 3 / 4, 3, 4, true},
		{10. * 4 / 3, 4, 3, true},
		{10. / 12, 1, 12, true},
		// Within 0.1 d of drift over 100 d: 1e-3 of the period.
		{20 * (1 + .9e-3), 2, 1, true},
		{20 * (1 + 1.1e-3), 0, 0, false},
		// One is no alias, and 5/7 is past m·n ≤ 12.
		{10, 0, 0, false},
		{10. * 5 / 7, 0, 0, false},
		{10. / 13, 0, 0, false},
	} {
		p := timeseries.Ephemeris{Period: unit.Days(tc.period)}
		if m, n, ok := bls.Alias(p, q, span); m != tc.m || n != tc.n || ok != tc.ok {
			t.Errorf("%.6g d against 10 d: %d/%d %v, want %d/%d %v", tc.period, m, n, ok, tc.m, tc.n, tc.ok)
		}
	}
}

// When several ratios fit, the simplest wins: the smallest m·n, then the
// smallest m; and the drift may equal q's duration.
func TestAliasPrefersTheSimplestRatio(t *testing.T) {
	t.Parallel()

	q := timeseries.Ephemeris{Period: 1200, Duration: 1e9}
	if m, n, ok := bls.Alias(timeseries.Ephemeris{Period: 2400}, q, 1); m != 1 || n != 2 || !ok {
		t.Errorf("with every ratio in range: %d/%d %v, want 1/2", m, n, ok)
	}

	// Over 100 s, 2/1 of 1000 s is 2000 s, and 2020 s drifts 1 s from it.
	edge := timeseries.Ephemeris{Period: 1000, Duration: 1}
	if m, n, ok := bls.Alias(timeseries.Ephemeris{Period: 2020}, edge, 100); m != 2 || n != 1 || !ok {
		t.Errorf("at the edge of resolution: %d/%d %v, want 2/1", m, n, ok)
	}
}
