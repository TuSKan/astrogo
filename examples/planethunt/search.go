package main

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"

	"github.com/TuSKan/astrogo/timeseries/bls"
	"github.com/TuSKan/astrogo/unit"
)

var errCoverage = errors.New("insufficient discovery coverage")

type peak struct {
	PeriodDays, DurationHours, MidBTJD, Depth, DepthSigma, Power float64
	SampledCycles                                                int
	HarmonicsOfHigherRanks                                       []int `json:",omitempty"`
}

type settings struct {
	Config                                               string
	MinPeriodDays, MaxPeriodDays, PeriodRatio, FirstBTJD float64
	TrialCount                                           int
	DurationHours                                        []int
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

	cfg = settings{Config: "planethunt-v1", MinPeriodDays: .5, MaxPeriodDays: upper, PeriodRatio: 1 + (1.0/24)/(4*span), FirstBTJD: first, DurationHours: []int{1, 2, 3, 4, 6}}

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

	var c bls.LightCurve
	for _, r := range rows {
		c.TimeOffsets = append(c.TimeOffsets, unit.Days(r.TimeBTJD-first))
		c.Flux = append(c.Flux, r.Flux)
		c.FluxSigma = append(c.FluxSigma, r.Sigma)
	}

	trials, err := bls.Search(c, grid)
	if err != nil {
		return cfg, nil, fmt.Errorf("BLS search: %w", err)
	}

	ranked := rank(trials, span)

	result := make([]peak, 0, len(ranked))
	for _, t := range ranked {
		p := peak{PeriodDays: t.Period.Days(), DurationHours: t.Duration.Hours(), MidBTJD: first + t.MidpointOffset.Days(), Depth: t.Depth, DepthSigma: t.DepthSigma, Power: t.Power}
		p.SampledCycles = sampledCycles(rows, p)

		for k, prior := range result {
			for _, factor := range []float64{.5, 2} {
				if span*math.Abs(p.PeriodDays-factor*prior.PeriodDays)/(factor*prior.PeriodDays) <= prior.DurationHours/24 {
					p.HarmonicsOfHigherRanks = append(p.HarmonicsOfHigherRanks, k+1)
					break
				}
			}
		}

		result = append(result, p)
	}

	return cfg, result, nil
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
