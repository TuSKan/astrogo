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
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/TuSKan/astrogo/fits"
	"github.com/TuSKan/astrogo/fits/kepler"
)

// errKepler reports a KBONUS-BKG product that lacks what a command needs
// beyond the light curve, such as the star's position.
var errKepler = errors.New("invalid KBONUS-BKG product")

// bkjdToBTJD converts the Kepler barycentric day, BJD − 2454833, to the TESS
// one, BJD − 2457000, so both missions' reports share one time axis.
const bkjdToBTJD = 2454833 - 2457000

// keplerPeaks is how many ranked peaks a Kepler report lists per extraction.
// A long baseline retains thousands of distinct local maxima.
const keplerPeaks = 25

// quarter is one LIGHTCURVE_Qn table's metadata. Season is the spacecraft
// roll, which puts the star on the same pixels every fourth quarter.
// PSFFraction, Crowding and FluxFraction are the product's PSFFRAC, CROWDSAP
// and FLFRCSAP: the share of the star's PSF within the pixels, the share of
// the aperture's flux from the star, and the share of the star's flux within
// the aperture.
type quarter struct {
	Quarter, Season, Rows, Channel, Module, Output, AperturePixels int
	PSFFraction, Crowding, FluxFraction                            float64
}

// extraction is one flux measurement of every exposure: its flux and error
// columns, and the rows accepted from them and rejected.
type extraction struct {
	Name, FluxColumn, SigmaColumn string
	AcceptedRows                  int
	Rejected                      []rejection
	accepted                      []sample
}

// keplerProduct is one Kepler Bonus Background (KBONUS-BKG) light curve:
// a star in another target's pixels, measured by PSF fitting and through an
// aperture. Version, ProcessingVersion and SoftwareVersion are the primary
// header's HLSPVER, PROCVER and VERSION. RA and Dec are the star's catalog
// position in degrees, RA_OBJ and DEC_OBJ.
type keplerProduct struct {
	File, SHA256, GaiaID                        string
	KIC, OriginTarget                           int
	RA, Dec                                     *float64 `json:",omitempty"`
	Version, ProcessingVersion, SoftwareVersion string
	ExposureSeconds                             float64
	Quarters                                    []quarter
	PSF, Aperture                               extraction
}

// readKepler reads a KBONUS-BKG product through fits/kepler and applies the
// example's row rules to each extraction.
func readKepler(path string) (keplerProduct, error) {
	var p keplerProduct

	raw, err := os.ReadFile(path)
	if err != nil {
		return p, fmt.Errorf("read product: %w", err)
	}

	file, err := fits.Read(bytes.NewReader(raw))
	if err != nil {
		return p, fmt.Errorf("decode FITS: %w", err)
	}

	defer release(file)

	lc, err := kepler.ReadBonusLightCurve(file)
	if err != nil {
		return p, fmt.Errorf("read KBONUS-BKG light curve: %w", err)
	}

	p = keplerProduct{
		File: filepath.Base(path), SHA256: fmt.Sprintf("%x", sha256.Sum256(raw)), GaiaID: lc.GaiaID,
		KIC: lc.KeplerID, OriginTarget: lc.OriginTarget,
		Version: lc.Version, ProcessingVersion: lc.ProcessingVersion, SoftwareVersion: lc.SoftwareVersion,
		ExposureSeconds: lc.Exposure.Seconds(),
		PSF:             extraction{Name: "PSF", FluxColumn: "FLUX", SigmaColumn: "FLUX_ERR"},
		Aperture:        extraction{Name: "aperture", FluxColumn: "SAP_FLUX", SigmaColumn: "SAP_FLUX_ERR"},
	}

	if lc.RA != nil {
		ra, dec := lc.RA.Degrees(), lc.Dec.Degrees()
		p.RA, p.Dec = &ra, &dec
	}

	for _, q := range lc.Quarters {
		p.Quarters = append(p.Quarters, quarter{
			Quarter: q.Quarter, Season: q.Season, Rows: len(q.TimeOffsets), Channel: q.Channel, Module: q.Module, Output: q.Output,
			AperturePixels: q.AperturePixels, PSFFraction: q.PSFFraction, Crowding: q.Crowding, FluxFraction: q.FluxFraction,
		})

		p.PSF.read(q, q.PSF)
		p.Aperture.read(q, q.Aperture)
	}

	return p, nil
}

// read applies the same row rules to one extraction that readProduct applies
// to a TESS product, with the quarter recorded so rows stay identifiable.
func (x *extraction) read(q kepler.BonusQuarter, m kepler.Photometry) {
	for j, t := range q.TimeOffsets {
		f, sig, qual, cad := m.Flux[j], m.FluxSigma[j], q.Quality[j], q.Cadences[j]

		var reason string

		switch {
		case qual != 0:
			reason = fmt.Sprintf("quality mask %d", qual)
		case !finite(t.Days()):
			reason = "invalid time"
		case !finite(f):
			reason = "invalid flux"
		case !finite(sig) || sig <= 0:
			reason = "invalid uncertainty"
		case cad < 0:
			reason = "invalid cadence number"
		}

		if reason != "" {
			x.Rejected = append(x.Rejected, rejection{Quarter: q.Quarter, Row: j + 1, Reason: reason})
			continue
		}

		x.accepted = append(x.accepted, sample{Quarter: q.Quarter, Row: j + 1, Cadence: cad, TimeBTJD: t.Days() + bkjdToBTJD, Flux: f, Sigma: sig})
	}
}

// detrend normalizes each quarter on its own, since each has its own
// aperture and flux scale, and numbers segments across the whole product.
func (x *extraction) detrend() {
	rows := x.accepted
	x.accepted = nil
	segments := 0

	for _, q := range quarterOrder(rows) {
		part := product{Accepted: slices.DeleteFunc(slices.Clone(rows), func(r sample) bool { return r.Quarter != q })}
		part.detrend(nil)

		last := 0
		for i := range part.Accepted {
			last = max(last, part.Accepted[i].Segment)
			part.Accepted[i].Segment += segments
		}

		segments += last

		x.Rejected = append(x.Rejected, part.Rejected...)
		x.accepted = append(x.accepted, part.Accepted...)
	}

	x.AcceptedRows = len(x.accepted)
}

func quarterOrder(rows []sample) []int {
	var qs []int

	for _, r := range rows {
		if !slices.Contains(qs, r.Quarter) {
			qs = append(qs, r.Quarter)
		}
	}

	slices.Sort(qs)

	return qs
}

// periodMatch places a reported period, or an alias ratio of it, among the
// ranked peaks after the search. A peak matches within half a unit of the
// reported value's last decimal place, scaled by the ratio, plus half the
// period grid's local spacing.
type periodMatch struct {
	ratio

	TargetDays, ToleranceDays float64
	OutsideGrid               bool `json:",omitempty"`
	Rank                      int  `json:",omitempty"`
	OffsetDays                float64
	Peak                      *peak `json:",omitempty"`
	OtherRanks                []int `json:",omitempty"`
}

type reportedPeriod struct {
	Days, PrecisionDays float64
	// Matches holds the period itself first, then each alias ratio whose
	// best match is among the listed peaks.
	Matches []periodMatch
	// Nearest is the retained peak closest to the reported period, given
	// when no peak matches the period itself.
	NearestRank int   `json:",omitempty"`
	Nearest     *peak `json:",omitempty"`
}

// locate searches every ranked peak; listed is how many the report shows.
// Within the reported rounding, nearly every alias ratio matches some peak
// ranked in the hundreds, so an alias is reported only when it ranks among
// the listed peaks.
func locate(reported, precision float64, cfg settings, ranked []peak, listed int) reportedPeriod {
	r := reportedPeriod{Days: reported, PrecisionDays: precision}

	for k, q := range append([]ratio{{1, 1}}, aliasRatios()...) {
		target := q.of(reported)
		m := periodMatch{ratio: q, TargetDays: target, ToleranceDays: q.of(precision) + target*(cfg.PeriodRatio-1)/2}
		m.OutsideGrid = target+m.ToleranceDays < cfg.MinPeriodDays || target-m.ToleranceDays > cfg.MaxPeriodDays

		for i, p := range ranked {
			if math.Abs(p.PeriodDays-target) > m.ToleranceDays {
				continue
			}

			if m.Peak == nil {
				m.Rank, m.OffsetDays, m.Peak = i+1, p.PeriodDays-target, &ranked[i]
			} else {
				m.OtherRanks = append(m.OtherRanks, i+1)
			}
		}

		if k == 0 || (m.Peak != nil && m.Rank <= listed) {
			r.Matches = append(r.Matches, m)
		}
	}

	if r.Matches[0].Peak == nil {
		for i, p := range ranked {
			if r.Nearest == nil || math.Abs(p.PeriodDays-reported) < math.Abs(r.Nearest.PeriodDays-reported) {
				r.NearestRank, r.Nearest = i+1, &ranked[i]
			}
		}
	}

	return r
}

// parsePeriod reads a reported period in days written as a plain decimal and
// returns it with half a unit of its last decimal place, the rounding it can
// hide: 13.77 gives 0.005.
func parsePeriod(s string) (float64, float64, error) {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || strings.ContainsAny(s, "eEinIN+") || !finite(v) || v <= 0 {
		return 0, 0, fmt.Errorf("%w: the reported period must be a positive decimal number of days", errUsage)
	}

	decimals := 0
	if _, frac, ok := strings.Cut(s, "."); ok {
		decimals = len(frac)
	}

	return v, .5 * math.Pow(10, -float64(decimals)), nil
}

type keplerSearch struct {
	Extraction string
	Search     settings
	Peaks      []peak
	Reported   *reportedPeriod `json:",omitempty"`
}

type keplerReport struct {
	Product  keplerProduct
	Searches []keplerSearch
}

func keplerCommand(path, reported string, out io.Writer) error {
	var period, precision float64

	if reported != "" {
		var err error
		if period, precision, err = parsePeriod(reported); err != nil {
			return err
		}
	}

	p, err := readKepler(path)
	if err != nil {
		return err
	}

	r := keplerReport{Product: p}

	for _, x := range []*extraction{&r.Product.PSF, &r.Product.Aperture} {
		x.detrend()

		cfg, ranked, err := search(x.accepted)
		if err != nil {
			return fmt.Errorf("%s extraction: %w", x.Name, err)
		}

		s := keplerSearch{Extraction: x.Name, Search: cfg, Peaks: ranked[:min(len(ranked), keplerPeaks)]}
		labelAliases(s.Peaks, cfg.SpanDays)

		if reported != "" {
			found := locate(period, precision, cfg, ranked, len(s.Peaks))
			s.Reported = &found
		}

		r.Searches = append(r.Searches, s)
	}

	if err := json.NewEncoder(out).Encode(r); err != nil {
		return fmt.Errorf("write Kepler report: %w", err)
	}

	return nil
}
