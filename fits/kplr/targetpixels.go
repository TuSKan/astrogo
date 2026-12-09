package kplr

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/fits"
	"github.com/TuSKan/astrogo/unit"
)

// TargetPixels is a Kepler long-cadence target pixel file: one quarter of a
// stamp of CCD pixels around a target, each pixel's calibrated flux at every
// exposure.
//
// KeplerID, Quarter, Season, Channel, Module and Output are the primary
// header's KEPLERID, QUARTER, SEASON, CHANNEL, MODULE and OUTPUT. RA and Dec,
// RA_OBJ and DEC_OBJ, are the target's catalog position, nil when the file
// does not give it.
//
// The stamp is Rows × Columns pixels, the APERTURE image's NAXIS2 and NAXIS1.
// Its first pixel lies at CCD column CCDColumn and row CCDRow, the image's
// CRVAL1P and CRVAL2P, and WCS is the image's world coordinate system, whose
// pixel coordinates are 1-based as FITS numbers them.
//
// Origin is BJD_TDB 2454833, from which every time is an offset, and Cadence,
// TIMEDEL, is the spacing of the exposures. The rest are the TARGETTABLES
// table's columns, row by row. TimeOffsets, from TIME, are the exposures'
// midpoints since Origin, NaN where the file has none. Cadences is CADENCENO,
// and Quality is QUALITY, Kepler's quality flags, 0 for a clean exposure.
// Flux and FluxSigma, FLUX and FLUX_ERR, hold one image of the stamp per row:
// each pixel's flux and its one-sigma error in e-/s, row by row, the pixel in
// stamp row r and column c at r·Columns + c, NaN where a pixel has no value.
type TargetPixels struct {
	KeplerID, Quarter, Season, Channel, Module, Output int
	RA, Dec                                            *angle.Angle
	Rows, Columns, CCDColumn, CCDRow                   int
	WCS                                                *fits.WCS
	Origin                                             epoch.Time
	Cadence                                            unit.Duration
	TimeOffsets                                        []unit.Duration
	Cadences, Quality                                  []int
	Flux, FluxSigma                                    [][]float64
}

// ReadTargetPixels reads a Kepler long-cadence target pixel file from a file
// the caller has read.
//
// It refuses with [ErrInvalidProduct] a file whose primary header does not
// name Kepler and long cadence, or lacks KEPLERID, QUARTER, SEASON, CHANNEL,
// MODULE or OUTPUT, and a file without exactly one TARGETTABLES table and one
// APERTURE image. It refuses an APERTURE image that is not a two-dimensional
// stamp of at least one pixel or lacks CRVAL1P, CRVAL2P or a world coordinate
// system [fits.ExtractWCS] reads. It refuses a TARGETTABLES table whose times
// are not mid-exposure BJD_TDB days from 2454833 (TIMESYS TDB, TIMEREF
// SOLARSYSTEM, TIMEUNIT d, TIMEPIXR 0.5, no TIMEZERO offset, BJDREFI 2454833
// and BJDREFF 0), that gives no positive TIMEDEL, that lacks a column read
// here, whose TIME is not in BJD − 2454833 or whose fluxes are not in e-/s,
// whose CADENCENO or QUALITY holds a value that is not a 32-bit integer, or
// whose FLUX or FLUX_ERR does not hold the stamp's shape in each row (TDIMn
// columns first).
func ReadTargetPixels(f *fits.File) (*TargetPixels, error) {
	if len(f.HDUs) == 0 {
		return nil, fmt.Errorf("%w: no HDUs", ErrInvalidProduct)
	}

	tp := &TargetPixels{Origin: epoch.FromJD(bkjd, epoch.TDB)}
	if err := tp.readPrimary(f.HDUs[0].Header()); err != nil {
		return nil, err
	}

	var (
		table    *fits.BintableHDU
		aperture *fits.ImageHDU
	)

	for _, hdu := range f.HDUs[1:] {
		name, _ := hdu.Header().GetString("EXTNAME")

		switch strings.TrimSpace(name) {
		case "TARGETTABLES":
			t, ok := hdu.(*fits.BintableHDU)
			if !ok || table != nil {
				return nil, fmt.Errorf("%w: TARGETTABLES is not one binary table", ErrInvalidProduct)
			}

			table = t
		case "APERTURE":
			img, ok := hdu.(*fits.ImageHDU)
			if !ok || aperture != nil {
				return nil, fmt.Errorf("%w: APERTURE is not one image", ErrInvalidProduct)
			}

			aperture = img
		}
	}

	if table == nil || aperture == nil {
		return nil, fmt.Errorf("%w: no TARGETTABLES table or no APERTURE image", ErrInvalidProduct)
	}

	if err := tp.readAperture(aperture); err != nil {
		return nil, err
	}

	if err := tp.readTable(table); err != nil {
		return nil, err
	}

	return tp, nil
}

func (tp *TargetPixels) readPrimary(h *fits.Header) error {
	for _, kv := range [][2]string{{"TELESCOP", "Kepler"}, {"OBSMODE", "long cadence"}} {
		value, err := h.GetString(kv[0])
		if err != nil || strings.TrimSpace(value) != kv[1] {
			return fmt.Errorf("%w: %s: expected %s, got %q", ErrInvalidProduct, kv[0], kv[1], value)
		}
	}

	for _, v := range []struct {
		key string
		to  *int
	}{
		{"KEPLERID", &tp.KeplerID}, {"QUARTER", &tp.Quarter}, {"SEASON", &tp.Season},
		{"CHANNEL", &tp.Channel}, {"MODULE", &tp.Module}, {"OUTPUT", &tp.Output},
	} {
		x, err := h.GetInt(v.key)
		if err != nil {
			return fmt.Errorf("%w: %s: %w", ErrInvalidProduct, v.key, err)
		}

		*v.to = x
	}

	// The target's position is not needed to use the pixels, so a file
	// without it still reads.
	ra, raErr := h.GetFloat("RA_OBJ")
	dec, decErr := h.GetFloat("DEC_OBJ")

	if raErr == nil && decErr == nil && finite(ra) && finite(dec) {
		r, d := angle.Deg(ra), angle.Deg(dec)
		tp.RA, tp.Dec = &r, &d
	}

	return nil
}

// readAperture reads the stamp's shape, its place on the CCD and its WCS from
// the aperture image.
func (tp *TargetPixels) readAperture(img *fits.ImageHDU) error {
	if len(img.Axes) != 2 || img.Axes[0] < 1 || img.Axes[1] < 1 {
		return fmt.Errorf("%w: APERTURE is not a two-dimensional stamp: axes %v", ErrInvalidProduct, img.Axes)
	}

	// Axes runs slowest first, so the rows come first.
	tp.Rows, tp.Columns = int(img.Axes[0]), int(img.Axes[1])
	h := img.Header()

	for _, v := range []struct {
		key string
		to  *int
	}{{"CRVAL1P", &tp.CCDColumn}, {"CRVAL2P", &tp.CCDRow}} {
		x, err := h.GetInt(v.key)
		if err != nil {
			return fmt.Errorf("%w: APERTURE %s: %w", ErrInvalidProduct, v.key, err)
		}

		*v.to = x
	}

	wcs, err := fits.ExtractWCS(h)
	if err != nil {
		return fmt.Errorf("%w: APERTURE WCS: %w", ErrInvalidProduct, err)
	}

	tp.WCS = wcs

	return nil
}

func (tp *TargetPixels) readTable(table *fits.BintableHDU) error {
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

	if iErr != nil || fracErr != nil || i != bkjd || frac != 0 {
		return fmt.Errorf("%w: BJDREFI and BJDREFF: expected 2454833 and 0, got %d and %v", ErrInvalidProduct, i, frac)
	}

	cadence, err := h.GetFloat("TIMEDEL")
	if err != nil {
		return fmt.Errorf("%w: TIMEDEL: %w", ErrInvalidProduct, err)
	}

	if !(cadence > 0) || math.IsInf(cadence, 0) {
		return fmt.Errorf("%w: TIMEDEL %v is not a positive time", ErrInvalidProduct, cadence)
	}

	tp.Cadence = unit.Days(cadence)

	days, err := column(table, "TIME", "BJD - 2454833")
	if err != nil {
		return err
	}

	tp.TimeOffsets = make([]unit.Duration, len(days))
	for i, t := range days {
		tp.TimeOffsets[i] = unit.Days(t)
	}

	if tp.Cadences, err = integers(table, "CADENCENO"); err != nil {
		return err
	}

	if tp.Quality, err = integers(table, "QUALITY"); err != nil {
		return err
	}

	if tp.Flux, err = tp.images(table, "FLUX"); err != nil {
		return err
	}

	tp.FluxSigma, err = tp.images(table, "FLUX_ERR")

	return err
}

// images reads a column holding one image of the stamp per row, in e-/s. Its
// TDIMn must be the stamp's shape, columns first, and each row must hold one
// value per pixel.
func (tp *TargetPixels) images(table *fits.BintableHDU, name string) ([][]float64, error) {
	u, err := table.ColumnUnit(name)
	if err != nil {
		return nil, fmt.Errorf("%w: column %s: %w", ErrInvalidProduct, name, err)
	}

	if u != "e-/s" {
		return nil, fmt.Errorf("%w: %s: expected unit %q, got %q", ErrInvalidProduct, name, "e-/s", u)
	}

	want := fmt.Sprintf("(%d,%d)", tp.Columns, tp.Rows)
	if got := tdim(table.Header(), name); got != want {
		return nil, fmt.Errorf("%w: %s: expected TDIM %s, got %q", ErrInvalidProduct, name, want, got)
	}

	rows, err := table.GetFloatVectorColumn(name)
	if err != nil {
		return nil, fmt.Errorf("%w: column %s: %w", ErrInvalidProduct, name, err)
	}

	for i, row := range rows {
		if len(row) != tp.Rows*tp.Columns {
			return nil, fmt.Errorf("%w: %s row %d holds %d values for %d pixels", ErrInvalidProduct, name, i+1, len(row), tp.Rows*tp.Columns)
		}
	}

	return rows, nil
}

// tdim is the TDIMn of the column named name, without blanks, or "" when the
// header gives none. The name matches as the fits package matches a column's:
// exactly if a column has that name, else without regard to case.
func tdim(h *fits.Header, name string) string {
	fields, _ := h.GetInt("TFIELDS")
	match := 0

	for _, exact := range []bool{true, false} {
		for i := 1; i <= fields && match == 0; i++ {
			s, err := h.GetString("TTYPE" + strconv.Itoa(i))
			if s = strings.TrimSpace(s); err == nil && (s == name || !exact && strings.EqualFold(s, name)) {
				match = i
			}
		}
	}

	d, _ := h.GetString("TDIM" + strconv.Itoa(match))

	return strings.ReplaceAll(d, " ", "")
}
