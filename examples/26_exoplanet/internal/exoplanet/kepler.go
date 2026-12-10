package exoplanet

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"

	"github.com/TuSKan/astrogo/fits/kplr"
	"github.com/TuSKan/astrogo/remote"
)

// errKepler reports a KBONUS-BKG product that lacks what a step needs
// beyond the light curve, such as the star's position.
var errKepler = errors.New("invalid KBONUS-BKG product")

// bkjdToBTJD converts the Kepler barycentric day, BJD − 2454833, to the TESS
// one, BJD − 2457000, the time axis the example reports in.
const bkjdToBTJD = 2454833 - 2457000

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
	RA, Dec                                     *float64
	Version, ProcessingVersion, SoftwareVersion string
	ExposureSeconds                             float64
	Quarters                                    []quarter
	PSF, Aperture                               extraction
}

// bonusName is the KBONUS-BKG light curve of the star kic in MAST's archive:
// its zero-padded KIC under directories of the first four digits and of all
// nine.
func bonusName(kic int) string {
	return fmt.Sprintf("%04d/%09d/hlsp_kbonus-bkg_kepler_kepler_kic-%09d_kepler_v1.0_lc.fits", kic/100000, kic, kic)
}

// readKepler fetches the star's KBONUS-BKG product, reads it through
// fits/kplr and applies the example's row rules to each extraction.
func readKepler(ctx context.Context, kic int) (keplerProduct, error) {
	var p keplerProduct

	name := bonusName(kic)

	file, sum, err := fetchFITS(ctx, remote.KBONUSBKG, name)
	if err != nil {
		return p, err
	}

	lc, err := kplr.ReadBonusLightCurve(file)
	if err != nil {
		return p, fmt.Errorf("read KBONUS-BKG light curve: %w", err)
	}

	p = keplerProduct{
		File: path.Base(name), SHA256: sum, GaiaID: lc.GaiaID,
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

// read applies the row rules to one extraction, with the quarter recorded so
// rows stay identifiable.
func (x *extraction) read(q kplr.BonusQuarter, m kplr.Photometry) {
	for j, t := range q.TimeOffsets {
		if reason := rejectReason(q.Quality[j], t, m.Flux[j], m.FluxSigma[j], q.Cadences[j]); reason != "" {
			x.Rejected = append(x.Rejected, rejection{Quarter: q.Quarter, Row: j + 1, Reason: reason})
			continue
		}

		x.accepted = append(x.accepted, sample{Quarter: q.Quarter, Row: j + 1, Cadence: q.Cadences[j], TimeBTJD: t.Days() + bkjdToBTJD, Flux: m.Flux[j], Sigma: m.FluxSigma[j]})
	}
}

// detrended returns the extraction's rows in the quarters qs, each quarter
// detrended on its own, since each has its own aperture and flux scale, and
// the rows detrending rejected.
func (x extraction) detrended(qs []int) ([]sample, []rejection, error) {
	var (
		rows     []sample
		rejected []rejection
	)

	for _, q := range qs {
		kept, dropped, err := detrend(inQuarters(x.accepted, []int{q}))
		if err != nil {
			return nil, nil, fmt.Errorf("%s quarter %d: %w", x.Name, q, err)
		}

		rows, rejected = append(rows, kept...), append(rejected, dropped...)
	}

	return rows, rejected, nil
}

// usableQuarters lists in order the quarters with a PSF fraction of at least
// 0.5 and at least 300 accepted PSF rows.
func usableQuarters(p keplerProduct) []int {
	var usable []int

	for _, q := range p.Quarters {
		rows := len(inQuarters(p.PSF.accepted, []int{q.Quarter}))
		if q.PSFFraction >= .5 && rows >= 300 {
			usable = append(usable, q.Quarter)
		}
	}

	slices.Sort(usable)

	return usable
}

// splitQuarters returns the usable quarters to search and those held out:
// the last max(2, ⌈N/4⌉) of the N usable quarters, chosen before any
// search.
func splitQuarters(p keplerProduct) ([]int, []int, error) {
	usable := usableQuarters(p)

	n := max(2, (len(usable)+3)/4)
	if len(usable) <= n {
		return nil, nil, fmt.Errorf("%w: %d usable quarters leave none to search after holding out %d", errCoverage, len(usable), n)
	}

	return usable[:len(usable)-n], usable[len(usable)-n:], nil
}

func inQuarters(rows []sample, qs []int) []sample {
	return slices.DeleteFunc(slices.Clone(rows), func(r sample) bool { return !slices.Contains(qs, r.Quarter) })
}
