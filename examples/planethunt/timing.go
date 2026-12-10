package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"sort"

	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/timeseries/transit"
	"github.com/TuSKan/astrogo/unit"
)

var errTiming = errors.New("transit timing")

// EpochBTJD labels cycle zero. The ephemeris only locates a search window.
type timingConfig struct {
	TIC                                                                     int
	EpochBTJD, PeriodDays, RadiusRatio, ScaledSemimajorAxis, Impact, U1, U2 float64
	WindowHours, SearchMinutes                                              float64
	Calibration                                                             []intervalCalibration `json:",omitempty"`
}

type intervalCalibration struct {
	CadenceSeconds, Factor68, Factor95 float64
}

type eventTiming struct {
	Cycle                                               int
	SeedBTJD                                            float64
	Status                                              string
	Samples                                             int
	Coverage                                            transit.Coverage
	MidBTJD, SigmaSeconds, Depth, DepthSigma, ChiSquare *float64
	Half68Seconds, Half95Seconds                        *float64
}

type timingReport struct {
	Method, File, ProductSHA256, ConfigSHA256, TimeSystem string
	Sector, DataRelease, AcceptedRows, RejectedRows       int
	ProcessingVersion                                     string
	CadenceSeconds                                        float64
	Config                                                timingConfig
	Events                                                []eventTiming
}

// transitMask reports the times within half of a predicted midpoint, on a
// linear ephemeris, so detrending leaves the transits out of its medians.
func transitMask(epochBTJD, periodDays, half float64) func(float64) bool {
	return func(btjd float64) bool { return math.Abs(math.Remainder(btjd-epochBTJD, periodDays)) < half }
}

func timeProduct(p product, cfg timingConfig) (timingReport, error) {
	if cfg.TIC <= 0 || cfg.TIC != p.TIC || !finite(cfg.EpochBTJD) || !finite(cfg.WindowHours) || !finite(cfg.SearchMinutes) ||
		cfg.WindowHours <= 0 || cfg.SearchMinutes <= 0 || cfg.WindowHours >= cfg.PeriodDays*12 {
		return timingReport{}, fmt.Errorf("%w: invalid target, reference epoch or event window", errTiming)
	}

	model, err := transit.NewTemplate(transit.Geometry{Period: unit.Days(cfg.PeriodDays), RadiusRatio: cfg.RadiusRatio,
		ScaledSemimajorAxis: cfg.ScaledSemimajorAxis, Impact: cfg.Impact, U1: cfg.U1, U2: cfg.U2})
	if err != nil {
		return timingReport{}, fmt.Errorf("timing template: %w", err)
	}

	window := unit.Hours(cfg.WindowHours)

	search := unit.Minutes(cfg.SearchMinutes)
	if search+model.Duration() > window {
		return timingReport{}, fmt.Errorf("%w: window must allow transit, search and local baselines", errTiming)
	}

	// The transit can sit anywhere in the search, so mask that much more.
	if err := p.detrend(transitMask(cfg.EpochBTJD, cfg.PeriodDays, (search + model.Duration()/2).Days())); err != nil {
		return timingReport{}, err
	}

	r := timingReport{Method: "circular-quadratic-ld-v2", File: p.File, ProductSHA256: p.SHA256, TimeSystem: "BJD_TDB - 2457000",
		Sector: p.Sector, DataRelease: p.DataRelease, ProcessingVersion: p.ProcessingVersion, Config: cfg,
		CadenceSeconds: unit.Days(p.CadenceDays).Seconds(), AcceptedRows: len(p.Accepted), RejectedRows: len(p.Rejected), Events: []eventTiming{}}

	var cal *intervalCalibration

	for _, v := range cfg.Calibration {
		if !finite(v.CadenceSeconds) || !finite(v.Factor68) || !finite(v.Factor95) || v.CadenceSeconds <= 0 || v.Factor68 <= 0 || v.Factor95 < v.Factor68 {
			return r, fmt.Errorf("%w: invalid interval calibration", errTiming)
		}

		if math.Abs(r.CadenceSeconds-v.CadenceSeconds) < .001 {
			if cal != nil {
				return r, fmt.Errorf("%w: ambiguous cadence calibration", errTiming)
			}

			cal = &v
		}
	}

	if len(p.Accepted) == 0 {
		return r, fmt.Errorf("%w: no usable exposures", errTiming)
	}

	first, last := p.Accepted[0].TimeBTJD, p.Accepted[len(p.Accepted)-1].TimeBTJD
	margin := (search + model.Duration()/2).Days()
	a := math.Ceil((first - margin - cfg.EpochBTJD) / cfg.PeriodDays)

	b := math.Floor((last + margin - cfg.EpochBTJD) / cfg.PeriodDays)
	if !finite(a) || !finite(b) || math.Abs(a) > math.MaxInt32 || math.Abs(b) > math.MaxInt32 || b-a > 100000 {
		return r, fmt.Errorf("%w: unrepresentable cycle range", errTiming)
	}

	for k := int64(a); k <= int64(b); k++ {
		seed := math.FMA(float64(k), cfg.PeriodDays, cfg.EpochBTJD)
		cut := func(bound float64) int {
			return sort.Search(len(p.Accepted), func(i int) bool { return p.Accepted[i].TimeBTJD >= bound })
		}
		lo, hi := cut(seed-window.Days()), cut(seed+window.Days())

		e := eventTiming{Cycle: int(k), SeedBTJD: seed, Samples: hi - lo}
		if lo < hi && p.Accepted[lo].Segment != p.Accepted[hi-1].Segment {
			e.Status = "discontinuous segment"
			r.Events = append(r.Events, e)

			continue
		}

		rows := make([]transit.Exposure, 0, hi-lo)
		for _, v := range p.Accepted[lo:hi] {
			rows = append(rows, transit.Exposure{Offset: unit.Days(v.TimeBTJD - seed), Width: unit.Days(p.CadenceDays), Flux: v.Flux, Sigma: v.Sigma})
		}

		m, err := model.Fit(rows, search)
		if err != nil {
			return r, fmt.Errorf("cycle %d: %w", k, err)
		}

		e.Status = m.Status.String()

		e.Coverage = m.Coverage
		if m.Status == transit.Measured {
			instant, ok := m.Midpoint(epoch.FromJDParts(p.ReferenceBJD, seed, epoch.TDB))
			if !ok {
				return r, fmt.Errorf("%w: invalid measured barycentric epoch", errTiming)
			}

			day, frac := instant.JDParts()

			mid, sigma := (day-p.ReferenceBJD)+frac, m.Sigma.Seconds()
			if cal != nil {
				h68, h95 := cal.Factor68*sigma, cal.Factor95*sigma
				if math.Abs(m.Offset.Seconds())+h95 >= search.Seconds() {
					e.Status = "unconstrained calibrated interval"
					r.Events = append(r.Events, e)

					continue
				}

				e.Half68Seconds = &h68
				e.Half95Seconds = &h95
			}

			e.MidBTJD = &mid
			e.SigmaSeconds = &sigma
			e.Depth = &m.Depth
			e.DepthSigma = &m.DepthSigma
			e.ChiSquare = &m.ChiSquare
		}

		r.Events = append(r.Events, e)
	}

	return r, nil
}

func timingCommand(config, path string, w io.Writer) error {
	raw, err := os.ReadFile(config)
	if err != nil {
		return fmt.Errorf("read timing configuration: %w", err)
	}

	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()

	var cfg timingConfig
	if err = decoder.Decode(&cfg); err != nil {
		return fmt.Errorf("decode timing configuration: %w", err)
	}

	if err = decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: expected one timing configuration", errTiming)
	}

	p, err := readProduct(path)
	if err != nil {
		return err
	}

	r, err := timeProduct(p, cfg)
	if err != nil {
		return err
	}

	r.ConfigSHA256 = fmt.Sprintf("%x", sha256.Sum256(raw))

	if err := json.NewEncoder(w).Encode(r); err != nil {
		return fmt.Errorf("write timing report: %w", err)
	}

	return nil
}
