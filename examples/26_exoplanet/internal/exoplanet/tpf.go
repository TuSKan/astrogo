package exoplanet

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/fits"
	"github.com/TuSKan/astrogo/fits/kplr"
	"github.com/TuSKan/astrogo/remote"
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

// longCadence lists, by quarter, the timestamps in the names of Kepler's
// long-cadence target pixel files, which every target of a quarter shares.
// Quarter 4 has two: module 3 failed during it, on 2010 January 9, and a
// target it held has a shorter file of its own.
var longCadence = [...][]string{
	{"2009131105131"}, {"2009166043257"}, {"2009259160929"}, {"2009350155506"},
	{"2010078095331", "2010009091648"}, {"2010174085026"}, {"2010265121752"}, {"2010355172524"},
	{"2011073133259"}, {"2011177032512"}, {"2011271113734"}, {"2012004120508"},
	{"2012088054726"}, {"2012179063303"}, {"2012277125453"}, {"2013011073258"},
	{"2013098041711"}, {"2013131215648"},
}

// tpfName is the long-cadence target pixel file of target kic with the
// quarter's timestamp in MAST's archive, laid out as bonusName is.
func tpfName(kic int, timestamp string) string {
	return fmt.Sprintf("%04d/%09d/kplr%09d-%s_lpd-targ.fits.gz", kic/100000, kic, kic, timestamp)
}

// readTPF fetches and reads target kic's long-cadence target pixel file of
// quarter q, trying each of the quarter's names in turn.
func readTPF(ctx context.Context, kic, q int) (targetPixels, error) {
	if q < 0 || q >= len(longCadence) {
		return targetPixels{}, fmt.Errorf("%w: Kepler has no quarter %d", errTPF, q)
	}

	var missing []error

	for _, timestamp := range longCadence[q] {
		name := tpfName(kic, timestamp)

		file, _, err := fetchFITS(ctx, remote.KeplerTargetPixels, name)
		if errors.Is(err, fs.ErrNotExist) {
			missing = append(missing, err)

			continue
		}

		tp := targetPixels{File: path.Base(name)}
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

	return targetPixels{}, fmt.Errorf("%w: no quarter-%d file of KIC %d: %w", errTPF, q, kic, errors.Join(missing...))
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
