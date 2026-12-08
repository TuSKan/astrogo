package main

import (
	"bytes"
	"compress/gzip"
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

	"github.com/apache/arrow-go/v18/arrow/array"

	"github.com/TuSKan/astrogo/fits"
)

var errTPF = errors.New("invalid Kepler target pixel file")

// targetPixels is one quarter of a Kepler long-cadence target pixel file:
// each pixel's calibrated flux and error at every exposure with a finite
// time and no quality flag, where the stamp lies on the CCD, and the
// stamp's WCS. Pixels are numbered row by row, k = row·Columns + column.
// CCDColumn and CCDRow are the CCD column and row of pixel (0, 0), the
// aperture image's CRVAL1P and CRVAL2P, and TargetRA and TargetDec the
// target's position in degrees, RA_OBJ and DEC_OBJ.
type targetPixels struct {
	File                  string
	KIC, Quarter, Channel int
	Rows, Columns         int
	CCDColumn, CCDRow     int
	TargetRA, TargetDec   float64

	wcs         *fits.WCS
	times       []float64
	flux, sigma [][]float64
}

// readTPF reads a target pixel file, gzipped or not.
func readTPF(path string) (targetPixels, error) {
	tp := targetPixels{File: filepath.Base(path)}

	raw, err := os.ReadFile(path)
	if err != nil {
		return tp, fmt.Errorf("read target pixel file: %w", err)
	}

	if bytes.HasPrefix(raw, []byte{0x1f, 0x8b}) {
		if raw, err = gunzip(raw); err != nil {
			return tp, fmt.Errorf("decompress %s: %w", tp.File, err)
		}
	}

	file, err := fits.Read(bytes.NewReader(raw))
	if err != nil {
		return tp, fmt.Errorf("decode %s: %w", tp.File, err)
	}

	for _, hdu := range file.HDUs {
		if table, ok := hdu.(*fits.BintableHDU); ok && table.Batch != nil {
			defer table.Batch.Release()
		}
	}

	if err := tp.read(file); err != nil {
		return tp, fmt.Errorf("%s: %w", tp.File, err)
	}

	return tp, nil
}

// gunzip decompresses a whole gzip stream, so its checksum is checked.
func gunzip(raw []byte) ([]byte, error) {
	z, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("read gzip header: %w", err)
	}

	out, err := io.ReadAll(z)
	if err != nil {
		return nil, fmt.Errorf("read gzip stream: %w", err)
	}

	if err := z.Close(); err != nil {
		return nil, fmt.Errorf("close gzip stream: %w", err)
	}

	return out, nil
}

func (tp *targetPixels) read(file *fits.File) error {
	if len(file.HDUs) < 3 {
		return fmt.Errorf("%w: expected a primary header, TARGETTABLES and APERTURE", errTPF)
	}

	primary := file.HDUs[0].Header()

	for key, want := range map[string]string{"TELESCOP": "Kepler", "OBSMODE": "long cadence"} {
		value, err := primary.GetString(key)
		if err != nil || strings.TrimSpace(value) != want {
			return fmt.Errorf("%w: %s: expected %s, got %q", errTPF, key, want, value)
		}
	}

	for _, v := range []struct {
		key string
		to  *int
	}{{"KEPLERID", &tp.KIC}, {"QUARTER", &tp.Quarter}, {"CHANNEL", &tp.Channel}} {
		x, err := primary.GetInt(v.key)
		if err != nil {
			return fmt.Errorf("read %s: %w", v.key, err)
		}

		*v.to = x
	}

	for _, v := range []struct {
		key string
		to  *float64
	}{{"RA_OBJ", &tp.TargetRA}, {"DEC_OBJ", &tp.TargetDec}} {
		x, err := primary.GetFloat(v.key)
		if err != nil || !finite(x) {
			return fmt.Errorf("%w: invalid %s", errTPF, v.key)
		}

		*v.to = x
	}

	table, ok := file.HDUs[1].(*fits.BintableHDU)
	if name, _ := file.HDUs[1].Header().GetString("EXTNAME"); !ok || strings.TrimSpace(name) != "TARGETTABLES" || table.Batch == nil {
		return fmt.Errorf("%w: the first extension is not the TARGETTABLES table", errTPF)
	}

	aperture := file.HDUs[2].Header()
	if name, _ := aperture.GetString("EXTNAME"); strings.TrimSpace(name) != "APERTURE" {
		return fmt.Errorf("%w: the second extension is not the APERTURE image", errTPF)
	}

	if err := tp.readAperture(aperture); err != nil {
		return err
	}

	return tp.readTable(table)
}

// readAperture reads the stamp's shape, its place on the CCD and its WCS
// from the aperture image's header.
func (tp *targetPixels) readAperture(h *fits.Header) error {
	for _, v := range []struct {
		key string
		to  *int
	}{{"NAXIS1", &tp.Columns}, {"NAXIS2", &tp.Rows}, {"CRVAL1P", &tp.CCDColumn}, {"CRVAL2P", &tp.CCDRow}} {
		x, err := h.GetInt(v.key)
		if err != nil {
			return fmt.Errorf("read APERTURE %s: %w", v.key, err)
		}

		*v.to = x
	}

	if tp.Rows < 1 || tp.Columns < 1 {
		return fmt.Errorf("%w: an empty stamp", errTPF)
	}

	wcs, err := fits.ExtractWCS(h)
	if err != nil {
		return fmt.Errorf("read the stamp's WCS: %w", err)
	}

	tp.wcs = wcs

	return nil
}

// readTable reads the exposures with a finite time and no quality flag.
func (tp *targetPixels) readTable(table *fits.BintableHDU) error {
	units := map[string]string{"TIME": "BJD - 2454833", "FLUX": "e-/s", "FLUX_ERR": "e-/s"}
	for col, want := range units {
		u, err := table.ColumnUnit(col)
		if err != nil || u != want {
			return fmt.Errorf("%w: %s: expected unit %q, got %q", errTPF, col, want, u)
		}
	}

	times, err := table.GetFloatColumn("TIME")
	if err != nil {
		return fmt.Errorf("read column TIME: %w", err)
	}

	quality, err := table.GetFloatColumn("QUALITY")
	if err != nil {
		return fmt.Errorf("read column QUALITY: %w", err)
	}

	images := map[string][][]float64{}

	for _, name := range []string{"FLUX", "FLUX_ERR"} {
		images[name], err = tp.imageColumn(table, name)
		if err != nil {
			return err
		}
	}

	for i, t := range times {
		if finite(t) && quality[i] == 0 {
			tp.times = append(tp.times, t+bkjdToBTJD)
			tp.flux = append(tp.flux, images["FLUX"][i])
			tp.sigma = append(tp.sigma, images["FLUX_ERR"][i])
		}
	}

	if len(tp.times) == 0 {
		return fmt.Errorf("%w: no exposure without a quality flag", errTPF)
	}

	return nil
}

// imageColumn reads a column holding one image of the stamp per row, as
// float64 with NaN for an undefined pixel. Its TDIMn must be the aperture
// image's shape, columns first.
func (tp *targetPixels) imageColumn(table *fits.BintableHDU, name string) ([][]float64, error) {
	h := table.Header()

	fields, err := h.GetInt("TFIELDS")
	if err != nil {
		return nil, fmt.Errorf("read TFIELDS: %w", err)
	}

	index := -1

	for i := 1; i <= fields; i++ {
		if s, err := h.GetString("TTYPE" + strconv.Itoa(i)); err == nil && strings.TrimSpace(s) == name {
			index = i

			break
		}
	}

	if index < 0 || index > int(table.Batch.NumCols()) {
		return nil, fmt.Errorf("%w: no %s column", errTPF, name)
	}

	want := fmt.Sprintf("(%d,%d)", tp.Columns, tp.Rows)
	if dim, err := h.GetString("TDIM" + strconv.Itoa(index)); err != nil || strings.ReplaceAll(dim, " ", "") != want {
		return nil, fmt.Errorf("%w: %s: expected TDIM %s, got %q", errTPF, name, want, dim)
	}

	list, ok := table.Batch.Column(index - 1).(*array.FixedSizeList)
	if !ok {
		return nil, fmt.Errorf("%w: %s is not a vector column", errTPF, name)
	}

	values, ok := list.ListValues().(*array.Float32)
	if !ok {
		return nil, fmt.Errorf("%w: %s holds %s, not 32-bit floats", errTPF, name, list.ListValues().DataType())
	}

	pixels := tp.Rows * tp.Columns
	out := make([][]float64, list.Len())

	for i := range out {
		start, end := list.ValueOffsets(i)
		if int(end-start) != pixels {
			return nil, fmt.Errorf("%w: %s holds %d pixels per row, not %d", errTPF, name, end-start, pixels)
		}

		image := make([]float64, pixels)
		for k := range image {
			if j := int(start) + k; list.IsNull(i) || values.IsNull(j) {
				image[k] = math.NaN()
			} else {
				image[k] = float64(values.Value(j))
			}
		}

		out[i] = image
	}

	return out, nil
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

// pixelValues is one value per pixel, row by row. It encodes in JSON with
// null for a pixel that has no value.
type pixelValues []float64

func (v pixelValues) MarshalJSON() ([]byte, error) {
	values := make([]*float64, len(v))

	for k := range v {
		if finite(v[k]) {
			values[k] = &v[k]
		}
	}

	b, err := json.Marshal(values)
	if err != nil {
		return nil, fmt.Errorf("encode pixel values: %w", err)
	}

	return b, nil
}

func nanPixels(n int) pixelValues {
	v := make(pixelValues, n)
	for k := range v {
		v[k] = math.NaN()
	}

	return v
}

// differenceImage is one quarter's transit depth in each pixel, as
// Planethunt measures it. Each predicted transit is fitted pixel by pixel,
// and the events are combined by inverse variance. Sigma is the larger of
// the formal error and the cluster-robust one.
//
// Mean is each pixel's median flux, and PointNoise its median error, at
// least 1 e-/s. Valid marks a pixel measured in more than 90% of the
// exposures that has a finite depth and a positive error.
type differenceImage struct {
	Cycles                              []int
	Difference, Sigma, Mean, PointNoise pixelValues
	Valid                               []bool
	ValidPixels                         int
	EventDepths, EventSigmas            []pixelValues
}

// differenceImageOf fits each predicted transit with at least 15 exposures
// within 0.4 day of its midpoint, two of them overlapping the box and four
// each more than a duration before and after it. In each pixel measured in
// more than 90% of the exposures, it fits the event's finite exposures with
// a positive error, if there are at least 12, with [boxDepth]: a line over
// the window plus the box, each error raised to the pixel's point-to-point
// scatter, 1.4826·MAD of successive differences over √2. A quarter needs two
// events.
func differenceImageOf(tp targetPixels, exposure float64, e ephemeris) (differenceImage, bool) {
	period, epoch, duration := e.PeriodDays, e.MidBTJD, e.DurationHours/24
	pixels := tp.Rows * tp.Columns

	usable := make([]bool, pixels)

	for k := range usable {
		measured := 0

		for _, image := range tp.flux {
			if finite(image[k]) {
				measured++
			}
		}

		usable[k] = float64(measured) > .9*float64(len(tp.flux))
	}

	var cycles []int

	for _, t := range tp.times {
		if n := int(math.RoundToEven((t - epoch) / period)); !slices.Contains(cycles, n) {
			cycles = append(cycles, n)
		}
	}

	slices.Sort(cycles)

	var img differenceImage

	for _, n := range cycles {
		depth, sigma, ok := tp.pixelEvent(usable, exposure, epoch+float64(n)*period, duration)
		if !ok {
			continue
		}

		img.Cycles = append(img.Cycles, n)
		img.EventDepths = append(img.EventDepths, depth)
		img.EventSigmas = append(img.EventSigmas, sigma)
	}

	if len(img.Cycles) < 2 {
		return img, false
	}

	img.combine(usable)
	img.Mean, img.PointNoise = nanPixels(pixels), nanPixels(pixels)

	for k := range pixels {
		var flux, sigma []float64

		for i, image := range tp.flux {
			if !math.IsNaN(image[k]) {
				flux = append(flux, image[k])
			}

			if !math.IsNaN(tp.sigma[i][k]) {
				sigma = append(sigma, tp.sigma[i][k])
			}
		}

		if len(flux) > 0 {
			img.Mean[k] = median(flux)
		}

		if len(sigma) > 0 {
			img.PointNoise[k] = max(median(sigma), 1)
		}
	}

	return img, true
}

// pixelEvent fits one predicted transit in each usable pixel.
func (tp *targetPixels) pixelEvent(usable []bool, exposure, center, duration float64) (depth, sigma pixelValues, ok bool) {
	var rows []int

	var x, box []float64

	inBox, before, after := 0, 0, 0

	for i, t := range tp.times {
		d := t - center
		if math.Abs(d) >= .4 {
			continue
		}

		b := max(0, min(d+exposure/2, duration/2)-max(d-exposure/2, -duration/2)) / exposure

		rows, x, box = append(rows, i), append(x, d), append(box, b)

		if b > 0 {
			inBox++
		}

		if d < -duration {
			before++
		} else if d > duration {
			after++
		}
	}

	if len(rows) < 15 || inBox < 2 || before < 4 || after < 4 {
		return nil, nil, false
	}

	depth, sigma = nanPixels(len(usable)), nanPixels(len(usable))

	for k, use := range usable {
		if !use {
			continue
		}

		var xs, bs, ys, es []float64

		for j, i := range rows {
			if y, s := tp.flux[i][k], tp.sigma[i][k]; finite(y) && finite(s) && s > 0 {
				xs, bs, ys, es = append(xs, x[j]), append(bs, box[j]), append(ys, y), append(es, s)
			}
		}

		if len(ys) < 12 {
			continue
		}

		diffs := make([]float64, len(ys)-1)
		for j := range diffs {
			diffs[j] = ys[j+1] - ys[j]
		}

		if d, s, _, fitted := boxDepth(xs, bs, ys, es, mad(diffs)/math.Sqrt2, .4); fitted {
			depth[k], sigma[k] = d, s
		}
	}

	return depth, sigma, true
}

// combine weights each pixel's events by inverse variance. The robust error
// treats the events as independent clusters and divides by N − 1 for all N
// events, as Planethunt does, including those that did not measure the
// pixel.
func (img *differenceImage) combine(usable []bool) {
	pixels := len(usable)
	img.Difference, img.Sigma = nanPixels(pixels), nanPixels(pixels)
	img.Valid = make([]bool, pixels)
	n := float64(len(img.EventDepths))

	for k := range pixels {
		var sw, swd float64

		for e, depths := range img.EventDepths {
			if s := img.EventSigmas[e][k]; !math.IsNaN(depths[k]) && !math.IsNaN(s) {
				w := 1 / (s * s)
				sw += w
				swd += w * depths[k]
			}
		}

		mu := swd / sw

		var spread float64

		for e, depths := range img.EventDepths {
			if s := img.EventSigmas[e][k]; !math.IsNaN(depths[k]) && !math.IsNaN(s) {
				a := (depths[k] - mu) * (1 / (s * s)) / sw
				spread += a * a
			}
		}

		sigma := max(math.Sqrt(1/sw), math.Sqrt(spread*n/(n-1)))
		img.Difference[k], img.Sigma[k] = mu, sigma

		img.Valid[k] = usable[k] && finite(mu) && finite(sigma) && sigma > 0
		if img.Valid[k] {
			img.ValidPixels++
		}
	}
}
