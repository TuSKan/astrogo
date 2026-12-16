// Package tess reads the TESS mission's products from FITS: the light curves
// that the Science Processing Operations Center (SPOC) extracts for the stars
// of each sector.
//
// A reader takes a [fits.File] the caller has read, so the caller chooses how
// the bytes arrive: from disk, decompressed, or over the network. It returns
// every row as the file stores it, a missing value as NaN, and leaves to the
// caller which rows to use and how to detrend them, as timeseries.Detrend
// does. The caller also releases the Arrow batches of the file's tables when
// done with the file. catalog/mast lists a star's light curves, and
// remote.GetFile fetches each from remote.TESSTargets.
//
// Times are [unit.Duration] offsets from the product's Origin, its BJD_TDB
// reference, so a light curve goes straight into the timeseries packages.
package tess

import (
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/fits"
	"github.com/TuSKan/astrogo/unit"
)

// ErrInvalidProduct reports a file that is not the product a reader reads, or
// one whose keywords or columns it cannot use.
var ErrInvalidProduct = errors.New("tess: invalid product")

// btjd is the BJD_TDB from which SPOC products count their times.
const btjd = 2457000

// LightCurve is a SPOC light curve: one TESS Input Catalog star in one
// sector.
//
// TIC is TICID and Sector is SECTOR. DataRelease and ProcessingVersion are
// DATA_REL and PROCVER, to which the archive's release notes are keyed,
// including the reprocessing that moved early sectors' timestamps by up to
// 2 s. Origin is the LIGHTCURVE table's BJD_TDB reference, BJDREFI + BJDREFF,
// 2457000, and Cadence, TIMEDEL, the time from one exposure to the next.
//
// The rest are the table's columns, row by row. TimeOffsets, from TIME, are
// the exposures' midpoints since Origin, NaN where the file has none.
// Cadences is CADENCENO, and Quality is QUALITY, the SPOC quality flags, 0 for
// a clean exposure. Flux and FluxSigma are PDCSAP_FLUX and PDCSAP_FLUX_ERR,
// the systematics-corrected flux and its one-sigma error, in e-/s, NaN where
// the file has none.
type LightCurve struct {
	TIC, Sector, DataRelease int
	ProcessingVersion        string
	Origin                   epoch.Time
	Cadence                  unit.Duration
	TimeOffsets              []unit.Duration
	Cadences, Quality        []int
	Flux, FluxSigma          []float64
}

// ReadLightCurve reads a SPOC light curve from a file the caller has read.
//
// It refuses with [ErrInvalidProduct] a file whose primary header does not
// name TESS or lacks TICID, SECTOR, DATA_REL or PROCVER, and a file with no
// LIGHTCURVE table or more than one. It refuses a LIGHTCURVE table whose
// times are not mid-exposure BJD_TDB days from 2457000 (TIMESYS TDB, TIMEREF
// SOLARSYSTEM, TIMEUNIT d, TIMEPIXR 0.5, no TIMEZERO offset, BJDREFI 2457000
// and BJDREFF 0), that gives no positive TIMEDEL, that lacks a column read
// here, whose TIME is not in BJD − 2457000 days or whose fluxes are not in
// e-/s, or whose CADENCENO or QUALITY holds a value that is not a 32-bit
// integer.
func ReadLightCurve(f *fits.File) (*LightCurve, error) {
	if len(f.HDUs) == 0 {
		return nil, fmt.Errorf("%w: no HDUs", ErrInvalidProduct)
	}

	lc := &LightCurve{Origin: epoch.FromJD(btjd, epoch.TDB)}
	if err := lc.readPrimary(f.HDUs[0].Header()); err != nil {
		return nil, err
	}

	var table *fits.BintableHDU

	for _, hdu := range f.HDUs {
		t, ok := hdu.(*fits.BintableHDU)
		if !ok {
			continue
		}

		if name, _ := t.Header().GetString("EXTNAME"); strings.TrimSpace(name) != "LIGHTCURVE" {
			continue
		}

		if table != nil {
			return nil, fmt.Errorf("%w: more than one LIGHTCURVE table", ErrInvalidProduct)
		}

		table = t
	}

	if table == nil {
		return nil, fmt.Errorf("%w: no LIGHTCURVE table", ErrInvalidProduct)
	}

	if err := lc.readTable(table); err != nil {
		return nil, err
	}

	return lc, nil
}

func (lc *LightCurve) readPrimary(h *fits.Header) error {
	if scope, err := h.GetString("TELESCOP"); err != nil || strings.TrimSpace(scope) != "TESS" {
		return fmt.Errorf("%w: TELESCOP: expected TESS, got %q", ErrInvalidProduct, scope)
	}

	for _, v := range []struct {
		key string
		to  *int
	}{{"TICID", &lc.TIC}, {"SECTOR", &lc.Sector}, {"DATA_REL", &lc.DataRelease}} {
		x, err := h.GetInt(v.key)
		if err != nil {
			return fmt.Errorf("%w: %s: %w", ErrInvalidProduct, v.key, err)
		}

		*v.to = x
	}

	version, err := h.GetString("PROCVER")
	if err != nil {
		return fmt.Errorf("%w: PROCVER: %w", ErrInvalidProduct, err)
	}

	lc.ProcessingVersion = strings.TrimSpace(version)

	return nil
}

func (lc *LightCurve) readTable(table *fits.BintableHDU) error {
	h := table.Header()

	for _, kv := range [][2]string{{"TIMESYS", "TDB"}, {"TIMEREF", "SOLARSYSTEM"}, {"TIMEUNIT", "d"}} {
		value, err := h.GetString(kv[0])
		if err != nil || strings.TrimSpace(value) != kv[1] {
			return fmt.Errorf("%w: %s: expected %s, got %q", ErrInvalidProduct, kv[0], kv[1], value)
		}
	}

	if mid, err := h.GetFloat("TIMEPIXR"); err != nil || mid != .5 {
		return fmt.Errorf("%w: TIMEPIXR: expected mid-exposure timestamps, 0.5, got %v", ErrInvalidProduct, mid)
	}

	if zero, err := h.GetFloat("TIMEZERO"); !errors.Is(err, fits.ErrKeyNotFound) && (err != nil || zero != 0) {
		return fmt.Errorf("%w: TIMEZERO: an offset of %v is not supported", ErrInvalidProduct, zero)
	}

	i, iErr := h.GetInt("BJDREFI")
	frac, fracErr := h.GetFloat("BJDREFF")

	if iErr != nil || fracErr != nil || i != btjd || frac != 0 {
		return fmt.Errorf("%w: BJDREFI and BJDREFF: expected 2457000 and 0, got %d and %v", ErrInvalidProduct, i, frac)
	}

	cadence, err := h.GetFloat("TIMEDEL")
	if err != nil {
		return fmt.Errorf("%w: TIMEDEL: %w", ErrInvalidProduct, err)
	}

	if !(cadence > 0) || math.IsInf(cadence, 0) {
		return fmt.Errorf("%w: TIMEDEL %v is not a positive time", ErrInvalidProduct, cadence)
	}

	lc.Cadence = unit.Days(cadence)

	days, err := column(table, "TIME", "BJD - 2457000, days")
	if err != nil {
		return err
	}

	lc.TimeOffsets = make([]unit.Duration, len(days))
	for i, t := range days {
		lc.TimeOffsets[i] = unit.Days(t)
	}

	if lc.Cadences, err = integers(table, "CADENCENO"); err != nil {
		return err
	}

	if lc.Quality, err = integers(table, "QUALITY"); err != nil {
		return err
	}

	if lc.Flux, err = column(table, "PDCSAP_FLUX", "e-/s"); err != nil {
		return err
	}

	lc.FluxSigma, err = column(table, "PDCSAP_FLUX_ERR", "e-/s")

	return err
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
