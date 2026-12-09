package main

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/fits/kplr"
)

// tpfRow is one TARGETTABLES row in the fixture's column order: TIME,
// CADENCENO, QUALITY, then the stamp's flux and error images, row by row.
type tpfRow struct {
	Time             float64
	Cadence, Quality int32
	Flux, Err        [20]float32
}

// tpfFixture is a 5×4 long-cadence target pixel file. The header cards are
// kept apart so a test can change one before it is written.
type tpfFixture struct {
	primary, table, aperture [][2]string
	rows                     []tpfRow
	gzip                     bool
}

// The fixture stamp's WCS: a plain gnomonic projection with 3.98″ pixels,
// pixel (3, 2.5) at 285.906, 40.942, columns running east to west.
func newTPFFixture(quarter int, rows []tpfRow) tpfFixture {
	return tpfFixture{
		primary: [][2]string{{"SIMPLE", "T"}, {"BITPIX", "8"}, {"NAXIS", "0"}, {"EXTEND", "T"}, {"TELESCOP", "'Kepler'"},
			{"OBSMODE", "'long cadence'"}, {"KEPLERID", "5689116"}, {"QUARTER", strconv.Itoa(quarter)}, {"SEASON", "1"},
			{"CHANNEL", "6"}, {"MODULE", "3"}, {"OUTPUT", "2"}, {"RA_OBJ", "285.905"}, {"DEC_OBJ", "40.9425"}},
		table: [][2]string{{"EXTNAME", "'TARGETTABLES'"}, {"TIMEREF", "'SOLARSYSTEM'"}, {"TIMESYS", "'TDB'"}, {"BJDREFI", "2454833"},
			{"BJDREFF", "0.0"}, {"TIMEUNIT", "'d'"}, {"TIMEPIXR", "0.5"}, {"TIMEDEL", "0.02043359821692"},
			{"TTYPE1", "'TIME'"}, {"TFORM1", "'D'"}, {"TUNIT1", "'BJD - 2454833'"}, {"TTYPE2", "'CADENCENO'"}, {"TFORM2", "'J'"},
			{"TTYPE3", "'QUALITY'"}, {"TFORM3", "'J'"}, {"TTYPE4", "'FLUX'"}, {"TFORM4", "'20E'"}, {"TDIM4", "'(5,4)'"},
			{"TUNIT4", "'e-/s'"}, {"TTYPE5", "'FLUX_ERR'"}, {"TFORM5", "'20E'"}, {"TDIM5", "'(5,4)'"}, {"TUNIT5", "'e-/s'"}},
		aperture: [][2]string{{"EXTNAME", "'APERTURE'"}, {"CRVAL1P", "257"}, {"CRVAL2P", "340"}, {"CTYPE1", "'RA---TAN'"},
			{"CTYPE2", "'DEC--TAN'"}, {"CRPIX1", "3.0"}, {"CRPIX2", "2.5"}, {"CRVAL1", "285.906"}, {"CRVAL2", "40.942"},
			{"CDELT1", "-0.0011055555555556"}, {"CDELT2", "0.0011055555555556"}, {"CUNIT1", "'deg'"}, {"CUNIT2", "'deg'"}},
		rows: rows,
	}
}

// set replaces a card's value, or appends the card, and removes it for an
// empty value.
func set(cards [][2]string, key, value string) [][2]string {
	i := slices.IndexFunc(cards, func(c [2]string) bool { return c[0] == key })

	switch {
	case i < 0 && value != "":
		return append(cards, [2]string{key, value})
	case i >= 0 && value == "":
		return slices.Delete(cards, i, i+1)
	case i >= 0:
		cards[i][1] = value
	}

	return cards
}

// writeTPF encodes the fixture independently of the reader.
func writeTPF(t *testing.T, f tpfFixture) string {
	t.Helper()

	card := func(k, v string) string { return fmt.Sprintf("%-80s", fmt.Sprintf("%-8s= %s", k, v)) }
	header := func(fixed, extra [][2]string) string {
		cards := make([]string, 0, len(fixed)+len(extra)+1)
		for _, kv := range append(slices.Clone(fixed), extra...) {
			cards = append(cards, card(kv[0], kv[1]))
		}

		h := strings.Join(append(cards, fmt.Sprintf("%-80s", "END")), "")

		return h + strings.Repeat(" ", (2880-len(h)%2880)%2880)
	}
	pad := func(b *bytes.Buffer) { b.Write(make([]byte, (2880-b.Len()%2880)%2880)) }

	var data bytes.Buffer

	data.WriteString(header(nil, f.primary))
	data.WriteString(header([][2]string{{"XTENSION", "'BINTABLE'"}, {"BITPIX", "8"}, {"NAXIS", "2"}, {"NAXIS1", "176"},
		{"NAXIS2", strconv.Itoa(len(f.rows))}, {"PCOUNT", "0"}, {"GCOUNT", "1"}, {"TFIELDS", "5"}}, f.table))

	for _, row := range f.rows {
		if err := binary.Write(&data, binary.BigEndian, row); err != nil {
			t.Fatal(err)
		}
	}

	pad(&data)
	data.WriteString(header([][2]string{{"XTENSION", "'IMAGE'"}, {"BITPIX", "32"}, {"NAXIS", "2"}, {"NAXIS1", "5"},
		{"NAXIS2", "4"}, {"PCOUNT", "0"}, {"GCOUNT", "1"}}, f.aperture))

	for range 20 {
		if err := binary.Write(&data, binary.BigEndian, int32(1)); err != nil {
			t.Fatal(err)
		}
	}

	pad(&data)

	raw := data.Bytes()

	if f.gzip {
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

	path := filepath.Join(t.TempDir(), "kplr005689116_lpd-targ.fits")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}

	return path
}

// constantRows are n exposures 0.02 day apart from BKJD 200, every pixel at
// 100 + its number with an error of 2, except a NaN in pixel 7 of the
// second.
func constantRows(n int) []tpfRow {
	rows := make([]tpfRow, n)

	for i := range rows {
		rows[i].Time = 200 + .02*float64(i)
		for k := range 20 {
			rows[i].Flux[k], rows[i].Err[k] = float32(100+k), 2
		}
	}

	rows[1].Flux[7] = float32(math.NaN())

	return rows
}

func TestReadTPF(t *testing.T) {
	rows := constantRows(6)
	rows[2].Quality = 16
	rows[4].Time = math.NaN()

	for _, zipped := range []bool{false, true} {
		f := newTPFFixture(3, rows)
		f.gzip = zipped

		tp, err := readTPF(writeTPF(t, f))
		if err != nil {
			t.Fatalf("gzip %v: %v", zipped, err)
		}

		if tp.KIC != 5689116 || tp.Quarter != 3 || tp.Channel != 6 || tp.Rows != 4 || tp.Columns != 5 ||
			tp.CCDColumn != 257 || tp.CCDRow != 340 || tp.TargetRA != angle.Deg(285.905) || tp.TargetDec != angle.Deg(40.9425) {
			t.Fatalf("gzip %v: header = %+v", zipped, tp)
		}

		// The flagged and the timeless exposures go; BTJD = BKJD − 2167.
		s := tp.stamp
		want := []float64{rows[0].Time - 2167, rows[1].Time - 2167, rows[3].Time - 2167, rows[5].Time - 2167}

		if s.Rows != 4 || s.Columns != 5 || len(s.TimeOffsets) != len(want) {
			t.Fatalf("gzip %v: a stamp of %d × %d with %d exposures, want 4 × 5 with %d", zipped, s.Rows, s.Columns, len(s.TimeOffsets), len(want))
		}

		for i, w := range want {
			if math.Abs(s.TimeOffsets[i].Days()-w) > 1e-12 {
				t.Fatalf("gzip %v: exposure %d at BTJD %.15g, want %.15g", zipped, i, s.TimeOffsets[i].Days(), w)
			}
		}

		if s.Flux[0][19] != 119 || s.FluxSigma[0][19] != 2 || !math.IsNaN(s.Flux[1][7]) || s.Flux[1][8] != 108 || s.Flux[2][0] != 100 {
			t.Fatalf("gzip %v: images = %v / %v", zipped, s.Flux[:3], s.FluxSigma[0])
		}

		// The reference pixel, 1-based (3, 2.5), is 0-based (2, 1.5), and a
		// pixel west in RA is a column higher.
		p, err := tp.pixel(285.906, 40.942)
		if err != nil || math.Abs(p[0]-2) > 1e-9 || math.Abs(p[1]-1.5) > 1e-9 {
			t.Fatalf("gzip %v: reference pixel = %v (%v), want [2 1.5]", zipped, p, err)
		}

		if p, _ := tp.pixel(285.906-3.98/3600/math.Cos(40.942*math.Pi/180), 40.942); math.Abs(p[0]-3) > 1e-4 || math.Abs(p[1]-1.5) > 1e-4 {
			t.Fatalf("gzip %v: one pixel west = %v, want [3 1.5]", zipped, p)
		}
	}
}

// TestReadTPFRefusesWhatItCannotRead: what the localize command needs is
// refused here, and what fits/kplr refuses comes back as its error.
func TestReadTPFRefusesWhatItCannotRead(t *testing.T) {
	for _, c := range []struct {
		name string
		edit func(*tpfFixture)
		want error
	}{
		{"short cadence", func(f *tpfFixture) { f.primary = set(f.primary, "OBSMODE", "'short cadence'") }, kplr.ErrInvalidProduct},
		{"transposed image", func(f *tpfFixture) { f.table = set(f.table, "TDIM4", "'(4,5)'") }, kplr.ErrInvalidProduct},
		{"no RA_OBJ", func(f *tpfFixture) { f.primary = set(f.primary, "RA_OBJ", "") }, errTPF},
		{"every exposure flagged", func(f *tpfFixture) {
			for i := range f.rows {
				f.rows[i].Quality = 1
			}
		}, errTPF},
	} {
		f := newTPFFixture(3, constantRows(4))
		c.edit(&f)

		if _, err := readTPF(writeTPF(t, f)); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}

	if _, err := readTPF(filepath.Join(t.TempDir(), "missing.fits")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing file: %v", err)
	}

	bad := filepath.Join(t.TempDir(), "bad.fits.gz")
	if err := os.WriteFile(bad, []byte{0x1f, 0x8b, 0, 0}, 0600); err != nil {
		t.Fatal(err)
	}

	if _, err := readTPF(bad); err == nil || !strings.Contains(err.Error(), "decompress") {
		t.Errorf("corrupt gzip: %v", err)
	}
}

func TestPixelValuesEncodeNull(t *testing.T) {
	b, err := json.Marshal(pixelValues{1, math.NaN(), math.Inf(-1), -.5, 1e-300})
	if err != nil || string(b) != "[1,null,null,-0.5,1e-300]" {
		t.Fatalf("encoded %s (%v)", b, err)
	}

	if b, err := json.Marshal(pixelValues{}); err != nil || string(b) != "[]" {
		t.Fatalf("empty encoded %s (%v)", b, err)
	}
}
