package kplr

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/fits"
	"github.com/TuSKan/astrogo/unit"
)

// ErrInvalidProduct reports a file that is not the product a reader reads, or
// one whose keywords or columns it cannot use, and a [PRF] that cannot serve a
// stamp.
var ErrInvalidProduct = errors.New("kplr: invalid product")

// bkjd is the BJD_TDB at which Kepler's barycentric day starts.
const bkjd = 2454833

// BonusLightCurve is a Kepler Bonus Background (KBONUS-BKG) light curve: one
// star, often in another target's pixels, measured in each quarter by fitting
// its PSF and through an aperture.
//
// KeplerID is KEPLERID, 0 for a star outside the Kepler Input Catalog, whose
// KEPLERID the file leaves blank and whose Gaia designation names it instead.
// OriginTarget, TPFORG, is the target whose pixels hold the star, 0 when the
// file does not say. GaiaID, GAIAID, is the star's Gaia designation, "" when
// the file does not say, and RA and Dec, RA_OBJ and
// DEC_OBJ, its catalog position, nil when the file does not give it. Version,
// ProcessingVersion and SoftwareVersion are HLSPVER, PROCVER and VERSION.
// Exposure, XPOSURE, is each exposure's length. Origin is BJD_TDB 2454833,
// from which every time is an offset. Quarters holds the LIGHTCURVE_Qn tables
// in file order.
type BonusLightCurve struct {
	KeplerID, OriginTarget                      int
	GaiaID                                      string
	RA, Dec                                     *angle.Angle
	Version, ProcessingVersion, SoftwareVersion string
	Exposure                                    unit.Duration
	Origin                                      epoch.Time
	Quarters                                    []BonusQuarter
}

// BonusQuarter is one LIGHTCURVE_Qn table of a [BonusLightCurve].
//
// Season is the spacecraft roll, which puts the star on the same pixels every
// fourth quarter. Channel, Module and Output place it on the focal plane, and
// AperturePixels, NPIXSAP, counts the aperture's pixels. PSFFraction, Crowding
// and FluxFraction are PSFFRAC, CROWDSAP and FLFRCSAP: the share of the star's
// PSF within the pixels, the share of the aperture's flux that comes from the
// star, and the share of the star's flux within the aperture.
//
// The rest are the table's columns, row by row. TimeOffsets, from TIME, are
// the exposures' midpoints since the light curve's Origin, NaN where the file
// has none. Cadences is CADENCENO, and Quality is SAP_QUALITY, Kepler's
// quality flags, 0 for a clean exposure.
type BonusQuarter struct {
	Quarter, Season, Channel, Module, Output, AperturePixels int
	PSFFraction, Crowding, FluxFraction                      float64
	TimeOffsets                                              []unit.Duration
	Cadences, Quality                                        []int
	PSF, Aperture                                            Photometry
}

// Photometry is one measurement's flux and its one-sigma error, in e-/s, row
// by row: FLUX and FLUX_ERR for the PSF fit, SAP_FLUX and SAP_FLUX_ERR for the
// aperture. A missing value is NaN.
type Photometry struct {
	Flux, FluxSigma []float64
}

// ReadBonusLightCurve reads a KBONUS-BKG light curve from a file the caller
// has read. Tables other than the LIGHTCURVE_Qn ones, such as the stitched
// light curve and the aperture images, are skipped.
//
// It refuses with [ErrInvalidProduct] a file whose primary header does not
// name Kepler, KBONUS-BKG and the TDB time scale, lacks KEPLERID, leaves it
// blank without naming the star in GAIAID, lacks HLSPVER, PROCVER or VERSION,
// or gives no positive XPOSURE, and a file with no
// LIGHTCURVE_Qn table. It refuses a table whose QUARTER disagrees with its
// name or repeats another's, that lacks a keyword or column read here, whose
// TIME is not in BJD − 2454833 or whose fluxes are not in e-/s, or whose
// CADENCENO or SAP_QUALITY holds a value that is not a 32-bit integer.
func ReadBonusLightCurve(f *fits.File) (*BonusLightCurve, error) {
	if len(f.HDUs) == 0 {
		return nil, fmt.Errorf("%w: no HDUs", ErrInvalidProduct)
	}

	lc := &BonusLightCurve{Origin: epoch.FromJD(bkjd, epoch.TDB)}
	if err := lc.readPrimary(f.HDUs[0].Header()); err != nil {
		return nil, err
	}

	for _, hdu := range f.HDUs[1:] {
		table, ok := hdu.(*fits.BintableHDU)
		if !ok {
			continue
		}

		name, _ := table.Header().GetString("EXTNAME")

		n, found := strings.CutPrefix(strings.TrimSpace(name), "LIGHTCURVE_Q")
		if !found {
			continue
		}

		q, err := strconv.Atoi(n)
		if err != nil {
			return nil, fmt.Errorf("%w: extension %q", ErrInvalidProduct, name)
		}

		if err := lc.readQuarter(table, q); err != nil {
			return nil, fmt.Errorf("quarter %d: %w", q, err)
		}
	}

	if len(lc.Quarters) == 0 {
		return nil, fmt.Errorf("%w: no LIGHTCURVE_Qn tables", ErrInvalidProduct)
	}

	return lc, nil
}

// outsideKIC reports whether h is the primary header of a star outside the
// Kepler Input Catalog: KBONUS-BKG leaves its KEPLERID blank and names it by
// its Gaia designation in GAIAID.
func outsideKIC(h *fits.Header) bool {
	id, idErr := h.GetString("KEPLERID")
	gaia, gaiaErr := h.GetString("GAIAID")

	return idErr == nil && strings.TrimSpace(id) == "" && gaiaErr == nil && strings.TrimSpace(gaia) != ""
}

func (lc *BonusLightCurve) readPrimary(h *fits.Header) error {
	for _, kv := range [][2]string{{"TELESCOP", "Kepler"}, {"HLSPID", "KBONUS-BKG"}, {"TIMESYS", "TDB"}} {
		value, err := h.GetString(kv[0])
		if err != nil || strings.TrimSpace(value) != kv[1] {
			return fmt.Errorf("%w: %s: expected %s, got %q", ErrInvalidProduct, kv[0], kv[1], value)
		}
	}

	var err error
	if lc.KeplerID, err = h.GetInt("KEPLERID"); err != nil && !outsideKIC(h) {
		return fmt.Errorf("%w: KEPLERID: %w", ErrInvalidProduct, err)
	}

	exposure, err := h.GetFloat("XPOSURE")
	if err != nil {
		return fmt.Errorf("%w: XPOSURE: %w", ErrInvalidProduct, err)
	}

	if !(exposure > 0) || math.IsInf(exposure, 0) {
		return fmt.Errorf("%w: XPOSURE %v is not a positive time", ErrInvalidProduct, exposure)
	}

	lc.Exposure = unit.Seconds(exposure)

	for _, v := range []struct {
		key string
		to  *string
	}{{"HLSPVER", &lc.Version}, {"PROCVER", &lc.ProcessingVersion}, {"VERSION", &lc.SoftwareVersion}} {
		s, err := h.GetString(v.key)
		if err != nil {
			return fmt.Errorf("%w: %s: %w", ErrInvalidProduct, v.key, err)
		}

		*v.to = strings.TrimSpace(s)
	}

	// The star's identity, position and origin are not needed to use the
	// light curve, so a file without them still reads.
	if s, err := h.GetString("GAIAID"); err == nil {
		lc.GaiaID = strings.TrimSpace(s)
	}

	if v, err := h.GetInt("TPFORG"); err == nil {
		lc.OriginTarget = v
	}

	ra, raErr := h.GetFloat("RA_OBJ")
	dec, decErr := h.GetFloat("DEC_OBJ")

	if raErr == nil && decErr == nil && finite(ra) && finite(dec) {
		r, d := angle.Deg(ra), angle.Deg(dec)
		lc.RA, lc.Dec = &r, &d
	}

	return nil
}

func (lc *BonusLightCurve) readQuarter(table *fits.BintableHDU, q int) error {
	h := table.Header()

	if v, err := h.GetInt("QUARTER"); err != nil || v != q {
		return fmt.Errorf("%w: QUARTER does not match the extension name", ErrInvalidProduct)
	}

	if slices.ContainsFunc(lc.Quarters, func(o BonusQuarter) bool { return o.Quarter == q }) {
		return fmt.Errorf("%w: repeated quarter", ErrInvalidProduct)
	}

	bq := BonusQuarter{Quarter: q}

	for _, v := range []struct {
		key string
		to  *float64
	}{{"PSFFRAC", &bq.PSFFraction}, {"CROWDSAP", &bq.Crowding}, {"FLFRCSAP", &bq.FluxFraction}} {
		x, err := h.GetFloat(v.key)
		if err != nil {
			return fmt.Errorf("%w: %s: %w", ErrInvalidProduct, v.key, err)
		}

		if !finite(x) {
			return fmt.Errorf("%w: %s is %v", ErrInvalidProduct, v.key, x)
		}

		*v.to = x
	}

	for _, v := range []struct {
		key string
		to  *int
	}{{"SEASON", &bq.Season}, {"CHANNEL", &bq.Channel}, {"MODULE", &bq.Module}, {"OUTPUT", &bq.Output}, {"NPIXSAP", &bq.AperturePixels}} {
		x, err := h.GetInt(v.key)
		if err != nil {
			return fmt.Errorf("%w: %s: %w", ErrInvalidProduct, v.key, err)
		}

		*v.to = x
	}

	days, err := column(table, "TIME", "BJD - 2454833")
	if err != nil {
		return err
	}

	bq.TimeOffsets = make([]unit.Duration, len(days))
	for i, t := range days {
		bq.TimeOffsets[i] = unit.Days(t)
	}

	if bq.Cadences, err = integers(table, "CADENCENO"); err != nil {
		return err
	}

	if bq.Quality, err = integers(table, "SAP_QUALITY"); err != nil {
		return err
	}

	for _, v := range []struct {
		to   *[]float64
		name string
	}{
		{&bq.PSF.Flux, "FLUX"}, {&bq.PSF.FluxSigma, "FLUX_ERR"},
		{&bq.Aperture.Flux, "SAP_FLUX"}, {&bq.Aperture.FluxSigma, "SAP_FLUX_ERR"},
	} {
		if *v.to, err = column(table, v.name, "e-/s"); err != nil {
			return err
		}
	}

	lc.Quarters = append(lc.Quarters, bq)

	return nil
}

// column reads a column whose unit must be want, refusing a missing column or
// another unit.
func column(table *fits.BintableHDU, name, want string) ([]float64, error) {
	u, err := table.ColumnUnit(name)
	if err != nil {
		return nil, fmt.Errorf("%w: column %s: %w", ErrInvalidProduct, name, err)
	}

	if u != want {
		return nil, fmt.Errorf("%w: %s: expected unit %q, got %q", ErrInvalidProduct, name, want, u)
	}

	return floats(table, name)
}

// floats reads a column, refusing a missing one as an invalid product.
func floats(table *fits.BintableHDU, name string) ([]float64, error) {
	col, err := table.GetFloatColumn(name)
	if err != nil {
		return nil, fmt.Errorf("%w: column %s: %w", ErrInvalidProduct, name, err)
	}

	return col, nil
}

// integers reads a column of 32-bit integers, refusing a value that is not
// one.
func integers(table *fits.BintableHDU, name string) ([]int, error) {
	col, err := floats(table, name)
	if err != nil {
		return nil, err
	}

	out := make([]int, len(col))

	for i, v := range col {
		if !(v >= math.MinInt32 && v <= math.MaxInt32) || math.Trunc(v) != v {
			return nil, fmt.Errorf("%w: column %s row %d holds %v, not a 32-bit integer", ErrInvalidProduct, name, i+1, v)
		}

		out[i] = int(v)
	}

	return out, nil
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }
