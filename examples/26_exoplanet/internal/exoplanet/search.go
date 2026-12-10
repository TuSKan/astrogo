package exoplanet

import (
	"errors"
	"fmt"

	"github.com/TuSKan/astrogo/timeseries"
	"github.com/TuSKan/astrogo/timeseries/bls"
	"github.com/TuSKan/astrogo/unit"
)

var errCoverage = errors.New("insufficient coverage")

// peak is one ranked peak of a search. MidBTJD is its box's fitted midpoint,
// Depth is in fractional flux, and SampledCycles counts the predicted boxes
// holding at least one accepted exposure. Aliases lists the higher-ranked
// peaks whose period this one's is a simple ratio of.
type peak struct {
	PeriodDays, DurationHours, MidBTJD, Depth, DepthSigma, Power float64
	SampledCycles                                                int
	Aliases                                                      []alias
}

// alias says a peak's period is Numerator/Denominator times the period of
// the peak at Rank.
type alias struct{ Numerator, Denominator, Rank int }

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
				p.Aliases = append(p.Aliases, alias{m, n, k + 1})
			}
		}
	}
}

// ephemeris is p's period and duration as bls.Alias takes them.
func (p peak) ephemeris() timeseries.Ephemeris {
	return timeseries.Ephemeris{Period: unit.Days(p.PeriodDays), Duration: unit.Hours(p.DurationHours)}
}

// settings is the search's grid: periods from MinPeriodDays to
// MaxPeriodDays, min(25 days, half the span), each PeriodRatio times the one
// before, and boxes of DurationHours, as bls.NewGrid builds them.
type settings struct {
	MinPeriodDays, MaxPeriodDays, PeriodRatio, FirstBTJD, SpanDays float64
	TrialCount                                                     int
	DurationHours                                                  []int
}

// search runs Box Least Squares over rows, sorted by time, and returns every
// peak bls.Peaks ranks.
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

	cfg = settings{MinPeriodDays: .5, MaxPeriodDays: upper, PeriodRatio: 1 + (1.0/24)/(4*span), FirstBTJD: first, SpanDays: span, DurationHours: []int{1, 2, 3, 4, 6}}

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
