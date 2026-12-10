package main

import (
	"errors"
	"fmt"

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
// its own is an alias of, as bls.Alias judges it: the mismatch, accumulated
// over the span, stays within the higher-ranked peak's duration. Each
// higher-ranked peak contributes its simplest matching ratio.
func labelAliases(peaks []peak, spanDays float64) {
	for i := range peaks {
		p := &peaks[i]
		p.Aliases = nil

		for k, prior := range peaks[:i] {
			if m, n, ok := bls.Alias(p.ephemeris(), prior.ephemeris(), unit.Days(spanDays)); ok {
				p.Aliases = append(p.Aliases, alias{ratio: ratio{m, n}, Rank: k + 1})
			}
		}
	}
}

// ephemeris is p's period and duration as bls.Alias takes them.
func (p peak) ephemeris() timeseries.Ephemeris {
	return timeseries.Ephemeris{Period: unit.Days(p.PeriodDays), Duration: unit.Hours(p.DurationHours)}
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

	var durations []unit.Duration
	for _, h := range cfg.DurationHours {
		durations = append(durations, unit.Hours(float64(h)))
	}

	grid, err := bls.NewGrid(unit.Days(span), unit.Days(cfg.MinPeriodDays), unit.Days(upper), durations)
	if err != nil {
		return cfg, nil, fmt.Errorf("%w: %w", errCoverage, err)
	}

	cfg.TrialCount = len(grid.Periods)
	c := lightCurve(rows, first)

	trials, err := bls.Search(c, grid)
	if err != nil {
		return cfg, nil, fmt.Errorf("BLS search: %w", err)
	}

	ranked := bls.Peaks(trials, unit.Days(span))

	result := make([]peak, 0, len(ranked))
	for _, t := range ranked {
		result = append(result, peak{PeriodDays: t.Period.Days(), DurationHours: t.Duration.Hours(), MidBTJD: first + t.Midpoint.Days(),
			Depth: t.Depth, DepthSigma: t.DepthSigma, Power: t.Power, SampledCycles: t.Sampled(c.TimeOffsets)})
	}

	return cfg, result, nil
}
