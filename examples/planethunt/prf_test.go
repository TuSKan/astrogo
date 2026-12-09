package main

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// TestBicubicReproducesBicubics: an interpolating spline with FITPACK's
// knots holds every cubic polynomial, so on a grid of a bicubic it is that
// bicubic everywhere on the grid, between the knots and on them.
func TestBicubicReproducesBicubics(t *testing.T) {
	rows := []float64{0, .3, 1.1, 1.5, 2.6, 3, 4.2}
	cols := []float64{-2, -1.2, -.1, .4, 1.9}
	p := func(u, v float64) float64 {
		return (1 + 2*u - .5*u*u + .25*u*u*u) * (3 - v + .7*v*v - .1*v*v*v)
	}

	values := make([]float64, 0, len(rows)*len(cols))
	for _, u := range rows {
		for _, v := range cols {
			values = append(values, p(u, v))
		}
	}

	s, err := newBicubic(rows, cols, values)
	if err != nil {
		t.Fatal(err)
	}

	for u := 0.0; u <= 4.2; u += .07 {
		for v := -2.0; v <= 1.9; v += .13 {
			if got, want := s.at(u, v), p(u, v); math.Abs(got-want) > 1e-12*max(1, math.Abs(want)) {
				t.Errorf("at %.2f, %.2f: %.15g, want %.15g", u, v, got, want)
			}
		}
	}

	for _, u := range rows {
		for _, v := range cols {
			if got, want := s.at(u, v), p(u, v); math.Abs(got-want) > 1e-12*max(1, math.Abs(want)) {
				t.Errorf("at grid point %g, %g: %.15g, want %.15g", u, v, got, want)
			}
		}
	}
}

// TestBicubicMatchesFITPACK: on a surface no cubic holds, the spline is
// SciPy's RectBivariateSpline, FITPACK's regrid with smoothing 0, which
// SciPy 1.17.0 gave as below, three of the points held to the grid's edge.
// Another choice of end conditions would interpolate the same values and
// differ between them.
func TestBicubicMatchesFITPACK(t *testing.T) {
	rows := []float64{0, .3, 1.1, 1.5, 2.6, 3, 4.2}
	cols := []float64{-2, -1.2, -.1, .4, 1.9}

	values := make([]float64, 0, len(rows)*len(cols))
	for _, u := range rows {
		for _, v := range cols {
			values = append(values, math.Exp(-((u-1.3)*(u-1.3)+(v+.2)*(v+.2)))+.1*u*v)
		}
	}

	s, err := newBicubic(rows, cols, values)
	if err != nil {
		t.Fatal(err)
	}

	if want := []float64{0, 0, 0, 0, 1.1, 1.5, 2.6, 4.2, 4.2, 4.2, 4.2}; !slices.Equal(s.rows.t, want) {
		t.Errorf("row knots %v, want FITPACK's %v", s.rows.t, want)
	}

	for _, tc := range []struct{ u, v, want float64 }{
		{.7, -.5, 0.6040359767176949},
		{2.9, 1, 0.29854555045163145},
		{4, -1.9, -0.7589868970920494},
		{1.5, -.1, 0.936229424500714},
		{.15, 1.5, -0.018501975513400926},
		{-1, 0, 0.17786533947165492},
		{5, 3, 0.7980027061056124},
		{2, -3, -0.3748698521606571},
	} {
		if got := s.at(tc.u, tc.v); math.Abs(got-tc.want) > 1e-14 {
			t.Errorf("at %g, %g: %.17g, want FITPACK's %.17g", tc.u, tc.v, got, tc.want)
		}
	}
}

func TestBicubicRefusals(t *testing.T) {
	grid := []float64{0, 1, 2, 3}
	sixteen := make([]float64, 16)

	for _, tc := range []struct {
		name             string
		rows, cols, vals []float64
	}{
		{"three points", []float64{0, 1, 2}, grid, make([]float64, 12)},
		{"a repeated point", []float64{0, 1, 1, 3}, grid, sixteen},
		{"a decreasing grid", grid, []float64{3, 2, 1, 0}, sixteen},
		{"a NaN grid point", []float64{0, 1, math.NaN(), 3}, grid, sixteen},
		{"too few values", grid, grid, make([]float64, 15)},
		{"an infinite value", grid, grid, append(make([]float64, 15), math.Inf(1))},
	} {
		if _, err := newBicubic(tc.rows, tc.cols, tc.vals); !errors.Is(err, errPRF) {
			t.Errorf("%s: %v, want errPRF", tc.name, err)
		}
	}

	b := newBand(2, 1, 1)
	*b.at(0, 1), *b.at(1, 0), *b.at(1, 1) = 1, 1, 1

	if b.factor() {
		t.Error("a zero pivot was factored")
	}
}

// prfFixture is a PRF file's header cards and five images, each on a grid
// of rows × cols. It is written independently of the reader.
type prfFixture struct {
	primary    [][2]string
	images     [5][][2]string
	values     [5][]float32
	rows, cols int
}

// prfCorners are the five CCD positions the Kepler PRF files' images were
// measured at.
var prfCorners = [5][2]float64{{11.99, 19.99}, {11.99, 1042.99}, {1110.99, 1042.99}, {1110.99, 19.99}, {549.49, 511.49}}

// newPRFFixture is module 3's output 2 with five images on a grid of
// rows × cols, step[0] columns and step[1] rows apart, image k's grid
// point i, j holding value(k, u, v) at u rows and v columns from the
// grid's center.
func newPRFFixture(rows, cols int, step [2]float64, value func(k int, u, v float64) float64) prfFixture {
	f := prfFixture{primary: [][2]string{{"MODULE", "3"}, {"OUTPUT", "2"}, {"CHANNEL", "6"}}, rows: rows, cols: cols}

	for k := range f.images {
		f.images[k] = [][2]string{{"CRVAL1P", fmt.Sprint(prfCorners[k][0])}, {"CRVAL2P", fmt.Sprint(prfCorners[k][1])},
			{"CDELT1P", fmt.Sprint(step[0])}, {"CDELT2P", fmt.Sprint(step[1])}}
		f.values[k] = make([]float32, rows*cols)

		for i := range rows {
			for j := range cols {
				u, v := (float64(i)+.5-float64(rows)/2)*step[1], (float64(j)+.5-float64(cols)/2)*step[0]
				f.values[k][i*cols+j] = float32(value(k, u, v))
			}
		}
	}

	return f
}

// fitsHeader is the cards as a FITS header, padded to a block.
func fitsHeader(cards [][2]string) string {
	var b strings.Builder

	for _, kv := range cards {
		fmt.Fprintf(&b, "%-80s", fmt.Sprintf("%-8s= %s", kv[0], kv[1]))
	}

	fmt.Fprintf(&b, "%-80s", "END")

	return b.String() + strings.Repeat(" ", (2880-b.Len()%2880)%2880)
}

// writePRF writes the fixture into dir as module 3's output 2, gzipped if
// asked.
func writePRF(t *testing.T, dir string, f prfFixture, gzipped bool) {
	t.Helper()

	var data bytes.Buffer

	data.WriteString(fitsHeader(append([][2]string{{"SIMPLE", "T"}, {"BITPIX", "8"}, {"NAXIS", "0"}, {"EXTEND", "T"}}, f.primary...)))

	for k := range f.images {
		data.WriteString(fitsHeader(append([][2]string{{"XTENSION", "'IMAGE'"}, {"BITPIX", "-32"}, {"NAXIS", "2"},
			{"NAXIS1", strconv.Itoa(f.cols)}, {"NAXIS2", strconv.Itoa(f.rows)}, {"PCOUNT", "0"}, {"GCOUNT", "1"}}, f.images[k]...)))

		if err := binary.Write(&data, binary.BigEndian, f.values[k]); err != nil {
			t.Fatal(err)
		}

		data.Write(make([]byte, (2880-data.Len()%2880)%2880))
	}

	raw := data.Bytes()

	if gzipped {
		var z bytes.Buffer

		w := gzip.NewWriter(&z)
		if _, err := w.Write(raw); err != nil {
			t.Fatal(err)
		}

		if err := w.Close(); err != nil {
			t.Fatal(err)
		}

		raw = z.Bytes()
	}

	if err := os.WriteFile(filepath.Join(dir, prfName(3, 2)), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// fixtureCalibration is the fixture as readPRF would read it, its images
// step apart, without a file.
func fixtureCalibration(f prfFixture, step [2]float64) *prfCalibration {
	c := &prfCalibration{File: prfName(3, 2), Module: 3, Output: 2, Channel: 6, Rows: f.rows, Columns: f.cols, Step: step}

	for k := range c.images {
		c.images[k] = prfImage{column: prfCorners[k][0], row: prfCorners[k][1], values: make([]float64, len(f.values[k]))}
		for i, v := range f.values[k] {
			c.images[k].values[i] = float64(v)
		}
	}

	return c
}

// skewedPRF is image k a Gaussian of width 0.6 + 0.1k pixel moved 0.1k
// pixel along the columns, so that no two images, and neither axis, look
// alike.
func skewedPRF(k int, u, v float64) float64 {
	s := .6 + .1*float64(k)
	v -= .1 * float64(k)

	return math.Exp(-(u*u + v*v) / (2 * s * s))
}

// TestReadPRF: the file of the stamp's module and output is read, gzipped
// or not, with its five images' places and their common grid.
func TestReadPRF(t *testing.T) {
	for _, gzipped := range []bool{false, true} {
		dir := t.TempDir()
		f := newPRFFixture(41, 51, [2]float64{.2, .25}, skewedPRF)
		writePRF(t, dir, f, gzipped)

		c, err := readPRF(dir, 3, 2, 6)
		if err != nil {
			t.Fatal(err)
		}

		if c.File != "kplr03.2_2011265_prf.fits" || c.Rows != 41 || c.Columns != 51 || c.Step != [2]float64{.2, .25} {
			t.Errorf("gzipped %v: %+v", gzipped, c)
		}

		for k, img := range c.images {
			if img.column != prfCorners[k][0] || img.row != prfCorners[k][1] || len(img.values) != 41*51 ||
				img.values[20*51+25+k] != float64(f.values[k][20*51+25+k]) {
				t.Errorf("gzipped %v: image %d at %g, %g", gzipped, k, img.column, img.row)
			}
		}
	}
}

func TestReadPRFRefusals(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*prfFixture)
	}{
		{"another module", func(f *prfFixture) { f.primary[0][1] = "4" }},
		{"no CHANNEL", func(f *prfFixture) { f.primary = f.primary[:2] }},
		{"no CRVAL2P", func(f *prfFixture) { f.images[3] = slices.Delete(f.images[3], 1, 2) }},
		{"a zero step", func(f *prfFixture) { f.images[0][2][1] = "0" }},
		{"another step", func(f *prfFixture) { f.images[4][3][1] = "0.3" }},
		{"a NaN pixel", func(f *prfFixture) { f.values[2][7] = float32(math.NaN()) }},
	} {
		dir := t.TempDir()
		f := newPRFFixture(9, 11, [2]float64{.5, .5}, skewedPRF)
		tc.change(&f)
		writePRF(t, dir, f, false)

		if _, err := readPRF(dir, 3, 2, 6); !errors.Is(err, errPRF) {
			t.Errorf("%s: %v, want errPRF", tc.name, err)
		}
	}

	if _, err := readPRF(t.TempDir(), 3, 2, 6); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("no file: %v", err)
	}

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, prfName(3, 2)), []byte(fitsHeader([][2]string{{"SIMPLE", "T"}, {"BITPIX", "8"},
		{"NAXIS", "0"}, {"MODULE", "3"}, {"OUTPUT", "2"}, {"CHANNEL", "6"}})), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := readPRF(dir, 3, 2, 6); !errors.Is(err, errPRF) {
		t.Errorf("no images: %v", err)
	}
}

// TestForStampBlendsTheImages: the PRF for a stamp is the five images, each
// over its distance from the stamp's center, at least 10⁻⁶ pixel, scaled to
// integrate to 1, and a source's template at whole pixels from it is that
// blend at the grid points there, rows along CDELT2P and columns along
// CDELT1P.
func TestForStampBlendsTheImages(t *testing.T) {
	c := fixtureCalibration(newPRFFixture(41, 51, [2]float64{.2, .25}, skewedPRF), [2]float64{.2, .25})

	for _, tc := range []struct {
		name      string
		ccd, size [2]int
		fifth     [2]float64
	}{
		{"a stamp near the first corner", [2]int{257, 340}, [2]int{5, 4}, prfCorners[4]},
		{"a stamp near the fifth image", [2]int{546, 509}, [2]int{7, 5}, prfCorners[4]},
		{"a stamp centered on the fifth image", [2]int{546, 509}, [2]int{7, 5}, [2]float64{549.5, 511.5}},
	} {
		c.images[4].column, c.images[4].row = tc.fifth[0], tc.fifth[1]
		corners := prfCorners
		corners[4] = tc.fifth

		tp := targetPixels{CCDColumn: tc.ccd[0], CCDRow: tc.ccd[1], Columns: tc.size[0], Rows: tc.size[1]}

		p, err := c.forStamp(tp)
		if err != nil {
			t.Fatal(err)
		}

		column, row := float64(tc.ccd[0])+float64(tc.size[0])/2, float64(tc.ccd[1])+float64(tc.size[1])/2
		blend := make([]float64, 41*51)

		var total float64

		for k, img := range c.images {
			w := 1 / max(math.Hypot(column-corners[k][0], row-corners[k][1]), 1e-6)
			for i, v := range img.values {
				blend[i] += w * v
			}
		}

		for _, v := range blend {
			total += v * .2 * .25
		}

		template := p.template(2, 1)

		for r := range tc.size[1] {
			for col := range tc.size[0] {
				want := blend[(20+4*(r-1))*51+25+5*(col-2)] / total
				if got := template[r*tc.size[0]+col]; math.Abs(got-want) > 1e-12*want {
					t.Errorf("%s: pixel %d, %d is %.15g, want %.15g", tc.name, r, col, got, want)
				}
			}
		}
	}
}
