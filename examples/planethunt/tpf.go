package main

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/fits"
	"github.com/TuSKan/astrogo/fits/kplr"
	"github.com/TuSKan/astrogo/timeseries/pixel"
	"github.com/TuSKan/astrogo/unit"
)

// errTPF reports a target pixel file that lacks what localization needs.
var errTPF = errors.New("invalid Kepler target pixel file")

// targetPixels is one quarter of a Kepler long-cadence target pixel file, as
// fits/kplr reads it: the stamp's pixels at every exposure with a finite time
// and no quality flag, their times as offsets from BTJD 0, where the stamp
// lies on the CCD, and the stamp's WCS. Pixels are numbered row by row, k =
// row·Columns + column. CCDColumn and CCDRow are the CCD column and row of
// pixel (0, 0), the aperture image's CRVAL1P and CRVAL2P, and TargetRA and
// TargetDec the target's position, RA_OBJ and DEC_OBJ. Module and Output are
// the CCD output the stamp was read from, MODULE and OUTPUT.
type targetPixels struct {
	File                  string
	KIC, Quarter, Channel int
	Module, Output        int
	Rows, Columns         int
	CCDColumn, CCDRow     int
	TargetRA, TargetDec   angle.Angle

	wcs     *fits.WCS
	stamp   pixel.Stamp
	product *kplr.TargetPixels
}

// readTPF reads a target pixel file, gzipped or not.
func readTPF(path string) (targetPixels, error) {
	tp := targetPixels{File: filepath.Base(path)}

	file, _, err := readFITS(path)
	if err != nil {
		return tp, err
	}

	pixels, err := kplr.ReadTargetPixels(file)
	if err != nil {
		return tp, fmt.Errorf("%s: %w", tp.File, err)
	}

	if err := tp.read(pixels); err != nil {
		return tp, fmt.Errorf("%s: %w", tp.File, err)
	}

	return tp, nil
}

// read keeps the exposures with a finite time and no quality flag, their
// times moved to BTJD's origin. Localization needs the target's position.
func (tp *targetPixels) read(px *kplr.TargetPixels) error {
	if px.RA == nil || px.Dec == nil {
		return fmt.Errorf("%w: no RA_OBJ and DEC_OBJ", errTPF)
	}

	tp.KIC, tp.Quarter, tp.Channel, tp.Module, tp.Output = px.KeplerID, px.Quarter, px.Channel, px.Module, px.Output
	tp.Rows, tp.Columns, tp.CCDColumn, tp.CCDRow = px.Rows, px.Columns, px.CCDColumn, px.CCDRow
	tp.TargetRA, tp.TargetDec, tp.wcs, tp.product = *px.RA, *px.Dec, px.WCS, px
	tp.stamp = pixel.Stamp{Rows: px.Rows, Columns: px.Columns}

	for i, t := range px.TimeOffsets {
		if finite(float64(t)) && px.Quality[i] == 0 {
			tp.stamp.TimeOffsets = append(tp.stamp.TimeOffsets, t+unit.Days(bkjdToBTJD))
			tp.stamp.Flux = append(tp.stamp.Flux, px.Flux[i])
			tp.stamp.FluxSigma = append(tp.stamp.FluxSigma, px.FluxSigma[i])
		}
	}

	if len(tp.stamp.TimeOffsets) == 0 {
		return fmt.Errorf("%w: no exposure without a quality flag", errTPF)
	}

	return nil
}

// pixel returns the 0-based column and row of a position in degrees, as
// Astropy's all_world2pix gives them with origin 0.
func (tp *targetPixels) pixel(ra, dec float64) ([2]float64, error) {
	p, err := tp.wcs.WorldToPixel([]float64{ra, dec})
	if err != nil {
		return [2]float64{}, fmt.Errorf("place %.6f %.6f on %s: %w", ra, dec, tp.File, err)
	}

	return [2]float64{p[0] - 1, p[1] - 1}, nil
}
