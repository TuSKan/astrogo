package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/catalog/resolve"
	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/timeseries/pixel"
	"github.com/TuSKan/astrogo/unit"
)

var errNeighbors = errors.New("gaia neighbors")

// neighborRadius is how far from the KBONUS star Gaia sources are sought:
// the radius within which Planethunt's validation scores every source.
// targetMatch is how near the target pixel file's own target position a
// Gaia source must be to be taken for it.
var neighborRadius, targetMatch = angle.Arcsec(30), angle.Arcsec(2)

// neighbor is a Gaia source within neighborRadius of the KBONUS star, the
// star included. SeparationArcsec is from the star, at the catalog's epoch.
// DeltaV is its V less the star's, and FluxRatio its V flux over the star's,
// where both have a V. Star marks the KBONUS star, by its GAIAID, and Target
// the Gaia source nearest the target pixel files' own target, within 2″.
// CentroidChi2 sums the centroid test over the quarters, and DeltaChi2 is
// that less the star's. PRFChi2 sums the source's PRF fit over the quarters
// the PRF was fitted in, where every one of them fitted it, and
// PRFDeltaChi2 is that less the star's.
type neighbor struct {
	Designation             string
	Star, Target            bool `json:",omitempty"`
	SeparationArcsec        float64
	V, DeltaV, FluxRatio    *float64 `json:",omitempty"`
	CentroidChi2, DeltaChi2 float64
	PRFChi2, PRFDeltaChi2   *float64 `json:",omitempty"`
	position                coord.ICRS
}

// sourcePixel is where a neighbor falls on a quarter's stamp, 0-based
// column and row, with its position moved to the quarter's median
// exposure time.
type sourcePixel struct {
	Designation string
	Pixel       [2]float64
}

// localizeQuarter is one target pixel file's quarter: the stamp, how many
// exposures it kept, where each neighbor falls on it, its difference image
// if it has two events, its centroid test if it has three, and its PRF fit
// if a PRF was given and it has a difference image.
type localizeQuarter struct {
	File                            string
	Quarter, Channel, Rows, Columns int
	CCDColumn, CCDRow, Exposures    int
	Sources                         []sourcePixel
	Difference                      *differenceImage `json:",omitempty"`
	Centroid                        *centroidShift   `json:",omitempty"`
	PRF                             *prfQuarter      `json:",omitempty"`
}

// localizeReport is the localization. NoShiftChi2 sums the centroid test
// against no shift at all over the quarters, with two degrees of freedom
// per quarter tested.
type localizeReport struct {
	Product                  keplerProduct
	Ephemeris                ephemeris
	Neighbors                []neighbor
	Quarters                 []localizeQuarter
	NoShiftChi2              float64
	CentroidDegreesOfFreedom int
}

// localizeCommand asks where a KBONUS-BKG star's transit is, in the target
// pixel files the star was extracted from, at a fixed ephemeris, as
// Planethunt does. Every file must hold the product's origin target, each
// quarter once.
//
// It seeks the Gaia sources around the star with gaia, measures each
// quarter's difference image, boxing each exposure with the product's
// XPOSURE, and runs the centroid test against every source. Given prf, it
// fits each difference image with the PRF of the stamp's module output.
func localizeCommand(ctx context.Context, gaia resolve.ConeSearcher, prf *prfLibrary, path string, e ephemeris, tpfs []string, out io.Writer) error {
	if err := e.check(); err != nil {
		return err
	}

	p, err := readKepler(path)
	if err != nil {
		return err
	}

	if p.RA == nil || p.Dec == nil || p.GaiaID == "" {
		return fmt.Errorf("%w: no RA_OBJ, DEC_OBJ and GAIAID to find the star by", errKepler)
	}

	pixels, err := readTargetPixels(p, tpfs)
	if err != nil {
		return err
	}

	neighbors, err := gaiaNeighbors(ctx, gaia, p, pixels[0])
	if err != nil {
		return err
	}

	r := localizeReport{Product: p, Ephemeris: e, Neighbors: neighbors}
	exposure := unit.Seconds(p.ExposureSeconds)

	for _, tp := range pixels {
		q, err := localizeQuarterOf(tp, neighbors, exposure, e, prf)
		if err != nil {
			return err
		}

		r.Quarters = append(r.Quarters, q)
	}

	r.score()

	if err := json.NewEncoder(out).Encode(r); err != nil {
		return fmt.Errorf("write localization report: %w", err)
	}

	return nil
}

// readTargetPixels reads the target pixel files, in quarter order, each of
// which must hold the product's origin target, and no quarter twice.
func readTargetPixels(p keplerProduct, names []string) ([]targetPixels, error) {
	pixels := make([]targetPixels, 0, len(names))

	for _, name := range names {
		tp, err := readTPF(name)
		if err != nil {
			return nil, err
		}

		if tp.KIC != p.OriginTarget {
			return nil, fmt.Errorf("%w: %s holds KIC %d, not the product's origin target %d", errTPF, tp.File, tp.KIC, p.OriginTarget)
		}

		if slices.ContainsFunc(pixels, func(o targetPixels) bool { return o.Quarter == tp.Quarter }) {
			return nil, fmt.Errorf("%w: quarter %d given twice", errTPF, tp.Quarter)
		}

		pixels = append(pixels, tp)
	}

	slices.SortFunc(pixels, func(a, b targetPixels) int { return cmp.Compare(a.Quarter, b.Quarter) })

	return pixels, nil
}

// gaiaNeighbors seeks the Gaia sources within neighborRadius of the star,
// nearest first, and finds the star among them by its designation and the
// target by its position.
func gaiaNeighbors(ctx context.Context, gaia resolve.ConeSearcher, p keplerProduct, tp targetPixels) ([]neighbor, error) {
	center := coord.NewICRS(angle.Deg(*p.RA), angle.Deg(*p.Dec))

	var found []resolve.Target

	var failed error

	gaia.ConeSearch(ctx, resolve.ConeRequest{Center: center, Radius: neighborRadius, Limit: 100})(func(t resolve.Target, err error) bool {
		if err != nil {
			failed = err

			return false
		}

		found = append(found, t)

		return true
	})

	if failed != nil {
		return nil, fmt.Errorf("%w: %w", errNeighbors, failed)
	}

	star := slices.IndexFunc(found, func(t resolve.Target) bool { return t.Designation == p.GaiaID })
	if star < 0 {
		return nil, fmt.Errorf("%w: %s is not among the %d sources within %.0f″ of the star", errNeighbors, p.GaiaID, len(found), neighborRadius.Arcseconds())
	}

	targetAt := coord.NewICRS(tp.TargetRA, tp.TargetDec)
	target, nearest := -1, targetMatch.Degrees()
	neighbors := make([]neighbor, len(found))

	for i, t := range found {
		n := neighbor{Designation: t.Designation, Star: i == star,
			SeparationArcsec: coord.Separation(t.Coord, found[star].Coord).Arcseconds(),
			position:         coord.NewICRSWithKinematics(t.Coord.RA(), t.Coord.Dec(), t.PmRA, t.PmDec, t.Parallax, unit.Velocity(0), t.Epoch)}

		if t.HasVMag {
			v := t.VMag
			n.V = &v

			if found[star].HasVMag {
				dv := v - found[star].VMag
				ratio := math.Pow(10, -.4*dv)
				n.DeltaV, n.FluxRatio = &dv, &ratio
			}
		}

		if d := coord.Separation(t.Coord, targetAt).Degrees(); d <= nearest {
			target, nearest = i, d
		}

		neighbors[i] = n
	}

	if target >= 0 {
		neighbors[target].Target = true
	}

	return neighbors, nil
}

// localizeQuarterOf places the neighbors on one quarter's stamp, at its
// median exposure time, and measures the quarter with timeseries/pixel, and
// with prf if it is given. A quarter with too few events for a measurement
// goes without it.
func localizeQuarterOf(tp targetPixels, neighbors []neighbor, exposure unit.Duration, e ephemeris, prf *prfLibrary) (localizeQuarter, error) {
	q := localizeQuarter{File: tp.File, Quarter: tp.Quarter, Channel: tp.Channel, Rows: tp.Rows, Columns: tp.Columns,
		CCDColumn: tp.CCDColumn, CCDRow: tp.CCDRow, Exposures: len(tp.stamp.TimeOffsets)}

	days := make([]float64, len(tp.stamp.TimeOffsets))
	for i, t := range tp.stamp.TimeOffsets {
		days[i] = t.Days()
	}

	when := epoch.FromJDParts(2457000, median(days), epoch.TDB)
	places := make([][2]float64, 0, len(neighbors))

	for _, n := range neighbors {
		moved, err := coord.PropagateEpoch(n.position, when)
		if err != nil {
			return q, fmt.Errorf("move %s to quarter %d: %w", n.Designation, tp.Quarter, err)
		}

		at, err := tp.pixel(moved.RA().Degrees(), moved.Dec().Degrees())
		if err != nil {
			return q, err
		}

		q.Sources = append(q.Sources, sourcePixel{n.Designation, at})
		places = append(places, at)
	}

	d, err := pixel.Difference(tp.stamp, exposure, vetEphemeris(e))
	if err == nil {
		q.Difference = reportDifference(d)
	} else if !errors.Is(err, pixel.ErrNotMeasured) {
		return q, fmt.Errorf("quarter %d: %w", tp.Quarter, err)
	}

	c, err := pixel.Centroid(tp.stamp, vetEphemeris(e), places)
	if err == nil {
		q.Centroid = reportCentroid(c, q.Sources)
	} else if !errors.Is(err, pixel.ErrNotMeasured) {
		return q, fmt.Errorf("quarter %d: %w", tp.Quarter, err)
	}

	if prf != nil && q.Difference != nil {
		p, file, err := prf.forStamp(tp)
		if err != nil {
			return q, fmt.Errorf("quarter %d: %w", tp.Quarter, err)
		}

		star := slices.IndexFunc(neighbors, func(n neighbor) bool { return n.Star })
		target := slices.IndexFunc(neighbors, func(n neighbor) bool { return n.Target })

		anchors := []int{star}
		if target >= 0 && target != star {
			anchors = append(anchors, target)
		}

		f, err := pixel.FitPRF(d, p, places, anchors)
		if err == nil {
			q.PRF = reportPRF(f, file, q.Sources, star)
		} else if !errors.Is(err, pixel.ErrNotMeasured) {
			return q, fmt.Errorf("quarter %d: %w", tp.Quarter, err)
		}
	}

	return q, nil
}

// score sums each neighbor's centroid test over the quarters.
func (r *localizeReport) score() {
	star := 0

	for i := range r.Neighbors {
		for _, q := range r.Quarters {
			if q.Centroid != nil {
				r.Neighbors[i].CentroidChi2 += q.Centroid.Sources[i].Chi2
			}
		}

		if r.Neighbors[i].Star {
			star = i
		}
	}

	for i := range r.Neighbors {
		r.Neighbors[i].DeltaChi2 = r.Neighbors[i].CentroidChi2 - r.Neighbors[star].CentroidChi2
	}

	for _, q := range r.Quarters {
		if q.Centroid != nil {
			r.NoShiftChi2 += q.Centroid.NoShiftChi2
			r.CentroidDegreesOfFreedom += 2
		}
	}

	r.scorePRF(star)
}

// scorePRF sums each neighbor's PRF fit over the quarters the PRF was fitted
// in, for the neighbors every one of them fitted.
func (r *localizeReport) scorePRF(star int) {
	fitted := 0

	for i := range r.Neighbors {
		var sum float64

		every := true

		for _, q := range r.Quarters {
			if q.PRF == nil {
				continue
			}

			if fit := q.PRF.Sources[i].Fit; fit != nil {
				sum += fit.Chi2
			} else {
				every = false
			}
		}

		if every {
			r.Neighbors[i].PRFChi2 = &sum
		}
	}

	for _, q := range r.Quarters {
		if q.PRF != nil {
			fitted++
		}
	}

	if fitted == 0 || r.Neighbors[star].PRFChi2 == nil {
		for i := range r.Neighbors {
			r.Neighbors[i].PRFChi2 = nil
		}

		return
	}

	for i := range r.Neighbors {
		if chi2 := r.Neighbors[i].PRFChi2; chi2 != nil {
			delta := *chi2 - *r.Neighbors[star].PRFChi2
			r.Neighbors[i].PRFDeltaChi2 = &delta
		}
	}
}
