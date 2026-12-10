package main

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/TuSKan/astrogo/timeseries"
	"github.com/TuSKan/astrogo/timeseries/vet"
	"github.com/TuSKan/astrogo/unit"
)

// ephemeris is the frozen period, midpoint and box duration every step after
// the search measures at, and where it came from.
type ephemeris struct {
	Source                             string
	PeriodDays, MidBTJD, DurationHours float64
}

// parseEphemeris reads "PERIOD_DAYS,MID_BTJD,DURATION_HOURS".
func parseEphemeris(s string) (ephemeris, error) {
	e := ephemeris{Source: "as given"}

	parts := strings.Split(s, ",")
	if len(parts) != 3 {
		return e, fmt.Errorf("%w: -ephemeris takes PERIOD_DAYS,MID_BTJD,DURATION_HOURS", errUsage)
	}

	for i, v := range []*float64{&e.PeriodDays, &e.MidBTJD, &e.DurationHours} {
		x, err := strconv.ParseFloat(strings.TrimSpace(parts[i]), 64)
		if err != nil {
			return e, fmt.Errorf("%w: ephemeris value %q", errUsage, parts[i])
		}

		*v = x
	}

	return e, e.check()
}

// check refuses an ephemeris whose transit windows cannot be fitted.
func (e ephemeris) check() error {
	if d := e.DurationHours / 24; !(d > 0) || !(d < .23*e.PeriodDays) || !finite(e.PeriodDays) || !finite(e.MidBTJD) {
		return fmt.Errorf("%w: the ephemeris needs a finite midpoint and period, and a positive duration under 0.23 of the period", errUsage)
	}

	return nil
}

// offsets is e as the timeseries packages take it, its midpoint since BTJD 0.
func (e ephemeris) offsets() timeseries.Ephemeris {
	return timeseries.Ephemeris{Period: unit.Days(e.PeriodDays), Midpoint: unit.Days(e.MidBTJD), Duration: unit.Hours(e.DurationHours)}
}

func median(xs []float64) float64 {
	s := slices.Clone(xs)
	slices.Sort(s)

	m := len(s) / 2
	if len(s)%2 == 0 {
		return (s[m-1] + s[m]) / 2
	}

	return s[m]
}

// normalized divides each quarter's flux and errors by the median of that
// quarter's flux. It does not detrend: each event fits its own line.
func normalized(rows []sample) []sample {
	out := slices.Clone(rows)

	quarters := map[int][]float64{}
	for _, r := range rows {
		quarters[r.Quarter] = append(quarters[r.Quarter], r.Flux)
	}

	medians := map[int]float64{}
	for q, flux := range quarters {
		medians[q] = median(flux)
	}

	for i := range out {
		out[i].Flux /= medians[out[i].Quarter]
		out[i].Sigma /= medians[out[i].Quarter]
	}

	return out
}

// usableRows keeps the rows of the quarters qs, each quarter divided by its
// median flux, sorted by time.
func usableRows(rows []sample, qs []int) []sample {
	out := normalized(inQuarters(rows, qs))
	slices.SortStableFunc(out, func(a, b sample) int { return cmp.Compare(a.TimeBTJD, b.TimeBTJD) })

	return out
}

// lightCurve is rows, in their order, as the timeseries packages take them:
// times since originBTJD, and each row's quarter as its segment.
func lightCurve(rows []sample, originBTJD float64) timeseries.LightCurve {
	lc := timeseries.LightCurve{
		TimeOffsets: make([]unit.Duration, len(rows)),
		Flux:        make([]float64, len(rows)),
		FluxSigma:   make([]float64, len(rows)),
		Segments:    make([]int, len(rows)),
	}

	for i, r := range rows {
		lc.TimeOffsets[i], lc.Flux[i], lc.FluxSigma[i], lc.Segments[i] = unit.Days(r.TimeBTJD-originBTJD), r.Flux, r.Sigma, r.Quarter
	}

	return lc
}

// heldOut is one extraction measured in the held-out quarters.
type heldOut struct {
	Extraction string
	Events     []vet.Event
	Combined   *vet.Combined
}

// measureHoldout fits every predicted transit of each extraction's usable
// quarters at the frozen ephemeris e, undetrended and with that extraction's
// own errors, and combines the events in the held-out quarters, as
// Planethunt's Kepler pilot does.
func measureHoldout(p keplerProduct, usable, held []int, e ephemeris) ([]heldOut, error) {
	var out []heldOut

	for _, x := range []extraction{p.PSF, p.Aperture} {
		events, err := vet.Events(lightCurve(usableRows(x.accepted, usable), 0), unit.Seconds(p.ExposureSeconds), e.offsets())
		if err != nil {
			return nil, fmt.Errorf("%s holdout: %w", x.Name, err)
		}

		events = slices.DeleteFunc(events, func(ev vet.Event) bool { return !slices.Contains(held, ev.Segment) })
		out = append(out, heldOut{Extraction: x.Name, Events: events, Combined: vet.Combine(events)})
	}

	return out, nil
}
