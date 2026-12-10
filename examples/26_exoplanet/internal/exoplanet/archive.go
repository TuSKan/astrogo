package exoplanet

import (
	"context"
	"fmt"
	"math"
	"net/url"

	"github.com/TuSKan/astrogo/remote"
	"github.com/TuSKan/astrogo/timeseries/bls"
	"github.com/TuSKan/astrogo/unit"
)

// koi is one Kepler object of interest the NASA Exoplanet Archive's
// cumulative KOI table lists for a star: its KOI name, its planet's name
// once confirmed, its disposition, and the transit the Kepler pipeline
// fitted, with the upper error of its period and midpoint. MidBKJD is BJD −
// 2454833; DepthPPM is the fitted model's depth.
type koi struct {
	Name          string  `json:"kepoi_name"`
	Planet        *string `json:"kepler_name"`
	Disposition   string  `json:"koi_disposition"`
	PeriodDays    float64 `json:"koi_period"`
	PeriodError   float64 `json:"koi_period_err1"`
	MidBKJD       float64 `json:"koi_time0bk"`
	MidError      float64 `json:"koi_time0bk_err1"`
	DurationHours float64 `json:"koi_duration"`
	DepthPPM      float64 `json:"koi_depth"`
}

// ephemeris is k's transit on the example's time axis, BTJD.
func (k koi) ephemeris() ephemeris {
	return ephemeris{k.PeriodDays, k.MidBKJD + bkjdToBTJD, k.DurationHours}
}

// koiMatch sets the frozen ephemeris beside a KOI. Numerator and Denominator
// are the ratio m/n of the KOI's period the frozen one is, 1/1 when the two
// predict the same transits over the searched span. PeriodDays is the frozen
// period less the KOI's, beside GridStepDays, the step of the search's period
// grid at the frozen period, below which the search cannot tell periods
// apart. MidMinutes is the frozen midpoint less the KOI's predicted midpoint
// nearest it, Cycles KOI periods on.
type koiMatch struct {
	KOI                      koi
	Numerator, Denominator   int
	PeriodDays, GridStepDays float64
	MidMinutes               float64
	Cycles                   int
}

// archiveReport is what the archive lists for the star, and the KOI the
// frozen ephemeris matches, if any.
type archiveReport struct {
	KIC   int
	KOIs  []koi
	Match *koiMatch
}

// askArchive asks the NASA Exoplanet Archive for the star's KOIs and
// matches the frozen ephemeris e to them over the span of the search s.
func askArchive(ctx context.Context, p keplerProduct, e ephemeris, s settings) (archiveReport, error) {
	r := archiveReport{KIC: p.KIC}

	query := url.Values{
		"query": {fmt.Sprintf("select kepoi_name, kepler_name, koi_disposition, koi_period, koi_period_err1, "+
			"koi_time0bk, koi_time0bk_err1, koi_duration, koi_depth from cumulative where kepid = %d order by kepoi_name", p.KIC)},
		"format": {"json"},
	}

	if err := remote.GetJSON(ctx, remote.ExoplanetArchive, "", query, &r.KOIs); err != nil {
		return r, fmt.Errorf("NASA Exoplanet Archive: %w", err)
	}

	for _, k := range r.KOIs {
		if m, ok := match(e, k, s); ok {
			r.Match = &m

			break
		}
	}

	return r, nil
}

// match sets e beside the KOI k: the same transits when, over the search's
// span, e's and k's predicted midpoints drift apart by no more than k's
// duration from a start within half of it, as bls.Peaks judges one peak to
// resolve another, and otherwise the simplest alias bls.Alias finds.
func match(e ephemeris, k koi, s settings) (koiMatch, bool) {
	ke := k.ephemeris()

	cycles := math.Round((e.MidBTJD - ke.MidBTJD) / ke.PeriodDays)
	m := koiMatch{
		KOI:          k,
		PeriodDays:   e.PeriodDays - ke.PeriodDays,
		GridStepDays: e.PeriodDays * (s.PeriodRatio - 1),
		MidMinutes:   (e.MidBTJD - ke.MidBTJD - cycles*ke.PeriodDays) * 24 * 60,
		Cycles:       int(cycles),
	}

	spanDays := s.SpanDays
	duration := ke.DurationHours / 24
	drift := spanDays * math.Abs(e.PeriodDays-ke.PeriodDays) / ke.PeriodDays

	if math.Abs(m.MidMinutes)/(24*60) <= duration/2 && drift <= duration {
		m.Numerator, m.Denominator = 1, 1

		return m, true
	}

	var ok bool

	m.Numerator, m.Denominator, ok = bls.Alias(e.offsets(), ke.offsets(), unit.Days(spanDays))

	return m, ok
}
