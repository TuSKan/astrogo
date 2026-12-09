package main

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"runtime"
	"slices"
	"sort"
	"sync"

	"github.com/TuSKan/astrogo/timeseries"
	"github.com/TuSKan/astrogo/timeseries/bls"
	"github.com/TuSKan/astrogo/unit"
)

var errCoverage = errors.New("insufficient discovery coverage")

type peak struct {
	PeriodDays, DurationHours, MidBTJD, Depth, DepthSigma, Power float64
	SampledCycles                                                int
	// Aliases lists the higher-ranked peaks in the same report whose period
	// this one's is a simple ratio of.
	Aliases []alias `json:",omitempty"`
}

// ratio is Numerator/Denominator in lowest terms.
type ratio struct{ Numerator, Denominator int }

func (q ratio) of(days float64) float64 {
	return float64(q.Numerator) * days / float64(q.Denominator)
}

// alias says a peak's period is ratio times the period of the peak at Rank.
type alias struct {
	ratio

	Rank int
}

// aliasRatios returns the ratios m/n in lowest terms, other than 1, with m·n
// up to 12, simplest first: by m·n, then by m. At m/n of a periodic dip's
// period, a box catches the dip at one of m phases in one of every n cycles,
// so the power falls as about 1/(m·n). In the KIC 5689121 search, an eighth
// of 13.77 days ranks among the top 25 PSF peaks and an eleventh ninth among
// the aperture peaks.
func aliasRatios() []ratio {
	var out []ratio

	for mn := 2; mn <= 12; mn++ {
		for m := 1; m <= mn; m++ {
			if n := mn / m; m*n == mn && gcd(m, n) == 1 {
				out = append(out, ratio{m, n})
			}
		}
	}

	return out
}

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}

	return a
}

// labelAliases records, for each peak, every higher-ranked peak whose period
// its own is within an alias ratio of. The match uses the ranking's
// distinctness rule: the mismatch, accumulated over the span, stays within the
// higher-ranked peak's duration. Each higher-ranked peak contributes its
// simplest matching ratio.
func labelAliases(peaks []peak, spanDays float64) {
	ratios := aliasRatios()

	for i := range peaks {
		p := &peaks[i]
		p.Aliases = nil

		for k, prior := range peaks[:i] {
			for _, q := range ratios {
				target := q.of(prior.PeriodDays)
				if spanDays*math.Abs(p.PeriodDays-target)/target <= prior.DurationHours/24 {
					p.Aliases = append(p.Aliases, alias{ratio: q, Rank: k + 1})
					break
				}
			}
		}
	}
}

type settings struct {
	Config                                                         string
	MinPeriodDays, MaxPeriodDays, PeriodRatio, FirstBTJD, SpanDays float64
	TrialCount                                                     int
	DurationHours                                                  []int
}

func search(rows []sample) (settings, []peak, error) {
	var cfg settings
	if len(rows) < 2 {
		return cfg, nil, fmt.Errorf("%w: need at least two samples", errCoverage)
	}

	first := rows[0].TimeBTJD
	span := rows[len(rows)-1].TimeBTJD - first

	upper := min(25, span/2)
	if upper < .5 {
		return cfg, nil, fmt.Errorf("%w: span shorter than one day", errCoverage)
	}

	cfg = settings{Config: "planethunt-v1", MinPeriodDays: .5, MaxPeriodDays: upper, PeriodRatio: 1 + (1.0/24)/(4*span), FirstBTJD: first, SpanDays: span, DurationHours: []int{1, 2, 3, 4, 6}}

	if !finite(span) || cfg.PeriodRatio <= 1 {
		return cfg, nil, fmt.Errorf("%w: unrepresentable trial grid", errCoverage)
	}

	var grid bls.Grid
	for _, h := range cfg.DurationHours {
		grid.Durations = append(grid.Durations, unit.Hours(float64(h)))
	}

	for p := cfg.MinPeriodDays; p < upper; p *= cfg.PeriodRatio {
		grid.Periods = append(grid.Periods, unit.Days(p))
	}

	grid.Periods = append(grid.Periods, unit.Days(upper))
	cfg.TrialCount = len(grid.Periods)

	var c timeseries.LightCurve
	for _, r := range rows {
		c.TimeOffsets = append(c.TimeOffsets, unit.Days(r.TimeBTJD-first))
		c.Flux = append(c.Flux, r.Flux)
		c.FluxSigma = append(c.FluxSigma, r.Sigma)
	}

	trials, err := searchTrials(c, grid, runtime.GOMAXPROCS(0))
	if err != nil {
		return cfg, nil, fmt.Errorf("BLS search: %w", err)
	}

	ranked := rank(trials, span)

	result := make([]peak, 0, len(ranked))
	for _, t := range ranked {
		p := peak{PeriodDays: t.Period.Days(), DurationHours: t.Duration.Hours(), MidBTJD: first + t.Midpoint.Days(), Depth: t.Depth, DepthSigma: t.DepthSigma, Power: t.Power}
		p.SampledCycles = sampledCycles(rows, p)
		result = append(result, p)
	}

	return cfg, result, nil
}

// searchTrials splits the period grid into contiguous parts and searches
// them concurrently. A trial depends only on its own period, the data and
// the durations, so the result is the same as one bls.Search call over the
// whole grid, in the same order.
func searchTrials(c timeseries.LightCurve, grid bls.Grid, workers int) ([]bls.Trial, error) {
	n := len(grid.Periods)
	size := max(1, (n+workers-1)/max(1, workers))
	parts := make([][]bls.Trial, (n+size-1)/size)
	errs := make([]error, len(parts))

	var wg sync.WaitGroup

	for k := range parts {
		wg.Go(func() {
			part := bls.Grid{Periods: grid.Periods[k*size : min(n, (k+1)*size)], Durations: grid.Durations}
			parts[k], errs[k] = bls.Search(c, part)
		})
	}

	wg.Wait()

	if err := errors.Join(errs...); err != nil {
		return nil, err
	}

	return slices.Concat(parts...), nil
}

func rank(trials []bls.Trial, span float64) []bls.Trial {
	var peaks []bls.Trial

	for i := 0; i < len(trials); {
		t := trials[i]
		if !t.Valid {
			i++
			continue
		}

		end := i + 1
		for end < len(trials) && trials[end].Valid && trials[end].Power == t.Power {
			end++
		}

		left := i == 0 || !trials[i-1].Valid || trials[i-1].Power < t.Power

		right := end == len(trials) || !trials[end].Valid || trials[end].Power < t.Power
		if left && right {
			peaks = append(peaks, t)
		}

		i = end
	}

	slices.SortFunc(peaks, func(a, b bls.Trial) int {
		if v := cmp.Compare(b.Power, a.Power); v != 0 {
			return v
		}

		return cmp.Compare(a.Period, b.Period)
	})

	var kept []bls.Trial

	for _, p := range peaks {
		closePeak := false

		for _, q := range kept {
			if span*math.Abs(p.Period.Days()-q.Period.Days())/q.Period.Days() <= q.Duration.Days() {
				closePeak = true
				break
			}
		}

		if !closePeak {
			kept = append(kept, p)
		}
	}

	return kept
}

// A sampled cycle has at least one accepted midpoint in its half-open box.
// This is a cadence-coverage count, independent of the measured flux.
func sampledCycles(rows []sample, p peak) int {
	half := p.DurationHours / 48
	start := int(math.Ceil((rows[0].TimeBTJD - p.MidBTJD - half) / p.PeriodDays))
	stop := int(math.Floor((rows[len(rows)-1].TimeBTJD - p.MidBTJD + half) / p.PeriodDays))
	n := 0

	for k := start; k <= stop; k++ {
		mid := p.MidBTJD + float64(k)*p.PeriodDays

		index := sort.Search(len(rows), func(i int) bool { return rows[i].TimeBTJD >= mid-half })
		if index < len(rows) && rows[index].TimeBTJD < mid+half {
			n++
		}
	}

	return n
}
