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
	"strconv"
	"strings"
	"testing"

	"github.com/TuSKan/astrogo/fits/kplr"
)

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
	f := prfFixture{primary: [][2]string{{"MODULE", "3"}, {"OUTPUT", "2"}, {"CHANNEL", "6"}, {"TELESCOP", "'Kepler'"}}, rows: rows, cols: cols}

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

// skewedPRF is image k a Gaussian of width 0.6 + 0.1k pixel moved 0.1k
// pixel along the columns, so that no two images, and neither axis, look
// alike.
func skewedPRF(k int, u, v float64) float64 {
	s := .6 + .1*float64(k)
	v -= .1 * float64(k)

	return math.Exp(-(u*u + v*v) / (2 * s * s))
}

// TestPRFLibrary: the file of the stamp's module and output is read, gzipped
// or not, and read once; fits/kplr refuses it for a stamp on another output,
// and refuses a file it cannot read; a missing file fails.
func TestPRFLibrary(t *testing.T) {
	stamp := func(channel int) targetPixels {
		return targetPixels{Module: 3, Output: 2, product: &kplr.TargetPixels{Module: 3, Output: 2, Channel: channel,
			CCDColumn: 257, CCDRow: 340, Columns: 7, Rows: 6}}
	}

	for _, gzipped := range []bool{false, true} {
		dir := t.TempDir()
		writePRF(t, dir, newPRFFixture(41, 51, [2]float64{.2, .25}, skewedPRF), gzipped)

		l := newPRFLibrary(dir)

		s, name, err := l.forStamp(stamp(6))
		if err != nil || name != "kplr03.2_2011265_prf.fits" {
			t.Fatalf("gzipped %v: %s: %v", gzipped, name, err)
		}

		if lo, hi := s.Extent(); lo != [2]float64{-5, -5} || hi != [2]float64{5, 5} || len(s.Template([2]float64{3, 2.5})) != 42 {
			t.Errorf("gzipped %v: a PRF reaching %v to %v", gzipped, lo, hi)
		}

		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}

		if _, _, err := l.forStamp(stamp(6)); err != nil {
			t.Errorf("gzipped %v: the file was read again: %v", gzipped, err)
		}

		if _, _, err := l.forStamp(stamp(7)); !errors.Is(err, kplr.ErrInvalidProduct) {
			t.Errorf("gzipped %v: a stamp on another channel: %v", gzipped, err)
		}
	}

	dir := t.TempDir()
	f := newPRFFixture(9, 11, [2]float64{.5, .5}, skewedPRF)
	f.values[2][7] = float32(math.NaN())
	writePRF(t, dir, f, false)

	if _, _, err := newPRFLibrary(dir).forStamp(stamp(6)); !errors.Is(err, kplr.ErrInvalidProduct) {
		t.Errorf("a NaN sample: %v", err)
	}

	if _, _, err := newPRFLibrary(t.TempDir()).forStamp(stamp(6)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("no file: %v", err)
	}
}
