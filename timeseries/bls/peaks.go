package bls

import (
	"cmp"
	"math"
	"slices"

	"github.com/TuSKan/astrogo/timeseries"
	"github.com/TuSKan/astrogo/unit"
)

// Peaks returns the trials that are peaks of power across the periods,
// strongest first. Ordered by period, a peak is a valid trial, or a run of
// valid trials of equal power, whose neighbors on either side are weaker or
// not valid; a run is represented by its shortest period. [Search] fits two
// boxes holding the same measurements identically, so a dip that one box
// catches over a range of periods is one run. The peaks are then taken by
// power, ties by shorter period, and one is dropped if a stronger one kept
// resolves it: over span, the time the light curve covers, their transits
// drift apart by no more than the kept one's Duration,
// span·|P − Pkept|/Pkept ≤ Duration_kept. Trials may come in any order. Peaks
// neither mutates nor retains trials.
func Peaks(trials []Trial, span unit.Duration) []Trial {
	sorted := slices.Clone(trials)
	slices.SortStableFunc(sorted, func(a, b Trial) int { return cmp.Compare(a.Period, b.Period) })

	var peaks []Trial

	for i := 0; i < len(sorted); {
		t := sorted[i]
		if !t.Valid {
			i++
			continue
		}

		end := i + 1
		for end < len(sorted) && sorted[end].Valid && sorted[end].Power == t.Power {
			end++
		}

		left := i == 0 || !sorted[i-1].Valid || sorted[i-1].Power < t.Power
		right := end == len(sorted) || !sorted[end].Valid || sorted[end].Power < t.Power

		if left && right {
			peaks = append(peaks, t)
		}

		i = end
	}

	slices.SortStableFunc(peaks, func(a, b Trial) int {
		return cmp.Or(cmp.Compare(b.Power, a.Power), cmp.Compare(a.Period, b.Period))
	})

	// kept is in rank order and byPeriod the same peaks by period. A kept peak
	// resolves a period only within its Duration, so a scan outward from the
	// period stops past twice the longest one: the drift grows with the
	// distance, and twice covers its rounding.
	var kept, byPeriod []Trial

	var longest unit.Duration

	for _, p := range peaks {
		at, _ := slices.BinarySearchFunc(byPeriod, p.Period, func(q Trial, period unit.Duration) int {
			return cmp.Compare(q.Period, period)
		})

		if !resolvedNear(p, byPeriod, at, span, longest) {
			kept = append(kept, p)
			byPeriod = slices.Insert(byPeriod, at, p)
			longest = max(longest, p.Duration)
		}
	}

	return kept
}

// resolvedNear reports whether a peak in byPeriod, scanned outward from
// index at, resolves p.
func resolvedNear(p Trial, byPeriod []Trial, at int, span, longest unit.Duration) bool {
	for _, side := range []struct{ from, step int }{{at - 1, -1}, {at, 1}} {
		for k := side.from; k >= 0 && k < len(byPeriod); k += side.step {
			q := byPeriod[k]
			if resolves(p.Period, q.Period, q.Duration, span) {
				return true
			}

			if drift(p.Period, q.Period, span) > 2*float64(longest) {
				break
			}
		}
	}

	return false
}

// drift is how far apart, over span, transits at period and at of fall.
func drift(period, of, span unit.Duration) float64 {
	return float64(span) * math.Abs(float64(period-of)) / float64(of)
}

// resolves reports whether a box of duration at period of resolves period:
// over span, their transits drift apart by no more than duration.
func resolves(period, of, duration, span unit.Duration) bool {
	return drift(period, of, span) <= float64(duration)
}

// Alias reports whether p's period is an alias of q's: whether, for a ratio
// m/n in lowest terms other than one with m·n at most 12, q resolves p's
// period as [Peaks] judges it once q's period is multiplied by m/n. At m/n of
// a dip's period a box catches the dip at one of m phases in one of every n
// cycles, so its power falls as about 1/(m·n). Alias returns the simplest such
// ratio, the smallest m·n and then the smallest m, and ok false if none fits.
func Alias(p, q timeseries.Ephemeris, span unit.Duration) (m, n int, ok bool) {
	for mn := 2; mn <= 12; mn++ {
		for m := 1; m <= mn; m++ {
			n := mn / m
			if m*n != mn || gcd(m, n) != 1 {
				continue
			}

			of := unit.Duration(float64(m) * float64(q.Period) / float64(n))
			if resolves(p.Period, of, q.Duration, span) {
				return m, n, true
			}
		}
	}

	return 0, 0, false
}

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}

	return a
}
