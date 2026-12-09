package main

import (
	"bytes"
	"cmp"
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
)

// tpfRow is one TARGETTABLES row in the fixture's column order: TIME,
// QUALITY, then the stamp's flux and error images, row by row.
type tpfRow struct {
	Time      float64
	Quality   int32
	Flux, Err [20]float32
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
			{"OBSMODE", "'long cadence'"}, {"KEPLERID", "5689116"}, {"QUARTER", strconv.Itoa(quarter)}, {"CHANNEL", "6"},
			{"MODULE", "3"}, {"OUTPUT", "2"}, {"RA_OBJ", "285.905"}, {"DEC_OBJ", "40.9425"}},
		table: [][2]string{{"EXTNAME", "'TARGETTABLES'"}, {"TTYPE1", "'TIME'"}, {"TFORM1", "'D'"}, {"TUNIT1", "'BJD - 2454833'"},
			{"TTYPE2", "'QUALITY'"}, {"TFORM2", "'J'"}, {"TTYPE3", "'FLUX'"}, {"TFORM3", "'20E'"}, {"TDIM3", "'(5,4)'"},
			{"TUNIT3", "'e-/s'"}, {"TTYPE4", "'FLUX_ERR'"}, {"TFORM4", "'20E'"}, {"TDIM4", "'(5,4)'"}, {"TUNIT4", "'e-/s'"}},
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
	data.WriteString(header([][2]string{{"XTENSION", "'BINTABLE'"}, {"BITPIX", "8"}, {"NAXIS", "2"}, {"NAXIS1", "172"},
		{"NAXIS2", strconv.Itoa(len(f.rows))}, {"PCOUNT", "0"}, {"GCOUNT", "1"}, {"TFIELDS", "4"}}, f.table))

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
			tp.CCDColumn != 257 || tp.CCDRow != 340 || tp.TargetRA != 285.905 || tp.TargetDec != 40.9425 {
			t.Fatalf("gzip %v: header = %+v", zipped, tp)
		}

		// The flagged and the timeless exposures go; BTJD = BKJD − 2167.
		want := []float64{rows[0].Time - 2167, rows[1].Time - 2167, rows[3].Time - 2167, rows[5].Time - 2167}
		if !slices.Equal(tp.times, want) {
			t.Fatalf("gzip %v: times = %v, want %v", zipped, tp.times, want)
		}

		if tp.flux[0][19] != 119 || tp.sigma[0][19] != 2 || !math.IsNaN(tp.flux[1][7]) || tp.flux[1][8] != 108 || tp.flux[2][0] != 100 {
			t.Fatalf("gzip %v: images = %v / %v", zipped, tp.flux[:3], tp.sigma[0])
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

func TestReadTPFRefusesWhatItCannotRead(t *testing.T) {
	for _, c := range []struct {
		name string
		edit func(*tpfFixture)
	}{
		{"not Kepler", func(f *tpfFixture) { f.primary = set(f.primary, "TELESCOP", "'TESS'") }},
		{"short cadence", func(f *tpfFixture) { f.primary = set(f.primary, "OBSMODE", "'short cadence'") }},
		{"no QUARTER", func(f *tpfFixture) { f.primary = set(f.primary, "QUARTER", "") }},
		{"no MODULE", func(f *tpfFixture) { f.primary = set(f.primary, "MODULE", "") }},
		{"no RA_OBJ", func(f *tpfFixture) { f.primary = set(f.primary, "RA_OBJ", "") }},
		{"another table", func(f *tpfFixture) { f.table = set(f.table, "EXTNAME", "'LIGHTCURVE'") }},
		{"another image", func(f *tpfFixture) { f.aperture = set(f.aperture, "EXTNAME", "'MASK'") }},
		{"no CCD column", func(f *tpfFixture) { f.aperture = set(f.aperture, "CRVAL1P", "") }},
		{"no WCS", func(f *tpfFixture) { f.aperture = set(f.aperture, "CTYPE1", "'RA---XXX'") }},
		{"time in days", func(f *tpfFixture) { f.table = set(f.table, "TUNIT1", "'d'") }},
		{"flux in counts", func(f *tpfFixture) { f.table = set(f.table, "TUNIT3", "'count'") }},
		{"no FLUX_ERR", func(f *tpfFixture) { f.table = set(f.table, "TTYPE4", "'ERR'") }},
		{"transposed image", func(f *tpfFixture) { f.table = set(f.table, "TDIM3", "'(4,5)'") }},
		{"integer image", func(f *tpfFixture) { f.table = set(f.table, "TFORM3", "'20J'") }},
		{"every exposure flagged", func(f *tpfFixture) {
			for i := range f.rows {
				f.rows[i].Quality = 1
			}
		}},
	} {
		f := newTPFFixture(3, constantRows(4))
		c.edit(&f)

		if _, err := readTPF(writeTPF(t, f)); err == nil {
			t.Errorf("%s: read without an error", c.name)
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

// TestCombinePixels works three events by hand. Pixel 0: depths 1 and 3,
// errors 1 and 2, so weights 1 and 1/4, a mean of 1.4 and a formal error of
// √0.8, larger than the robust √(0.2048·3/2) = 0.55. Pixel 1: depths 1 and 3
// with error 1 and a third event missing it, a mean of 2 and a formal error
// of √0.5; the robust one counts all three events, √(0.5·3/2) = 0.866, where
// counting two would give 1. Pixel 2 is measured but not usable.
func TestCombinePixels(t *testing.T) {
	nan := math.NaN()
	img := differenceImage{
		EventDepths: []pixelValues{{1, 1, 5}, {3, 3, 5}, {nan, nan, 5}},
		EventSigmas: []pixelValues{{1, 1, 1}, {2, 1, 1}, {nan, nan, 1}},
	}

	img.combine([]bool{true, true, false})

	for k, want := range [][2]float64{{1.4, math.Sqrt(.8)}, {2, math.Sqrt(.75)}, {5, math.Sqrt(1. / 3)}} {
		if math.Abs(img.Difference[k]-want[0]) > 1e-12 || math.Abs(img.Sigma[k]-want[1]) > 1e-12 {
			t.Errorf("pixel %d: %g ± %g, want %g ± %g", k, img.Difference[k], img.Sigma[k], want[0], want[1])
		}
	}

	if !slices.Equal(img.Valid, []bool{true, true, false}) || img.ValidPixels != 2 {
		t.Errorf("valid = %v (%d)", img.Valid, img.ValidPixels)
	}

	// A pixel no event measured has no depth.
	img = differenceImage{EventDepths: []pixelValues{{nan}, {nan}}, EventSigmas: []pixelValues{{nan}, {nan}}}
	if img.combine([]bool{true}); !math.IsNaN(img.Difference[0]) || img.Valid[0] || img.ValidPixels != 0 {
		t.Errorf("unmeasured pixel: %g, valid %v", img.Difference[0], img.Valid[0])
	}
}

// boxRows are exposures of a 1×2 stamp from BKJD 200 for days, pixel 0
// dipping by 7 e-/s in each transit of e and pixel 1 flat, both on a
// slope, with an error of 1.
func boxRows(days float64, e ephemeris) targetPixels {
	const depth = 7

	exposure := 1765.464 / 86400
	tp := targetPixels{Rows: 1, Columns: 2}

	for t := 200.0; t < 200+days; t += exposure {
		btjd := t + bkjdToBTJD
		dip := depth * boxFraction(phase(btjd, e), e.DurationHours/24, exposure)
		tp.times = append(tp.times, btjd)
		tp.flux = append(tp.flux, []float64{1000 + 2*(t-200) - dip, 500 + (t - 200)})
		tp.sigma = append(tp.sigma, []float64{1, 1})
	}

	return tp
}

func TestDifferenceImageOf(t *testing.T) {
	e := ephemeris{"given", 3.3, 201 + bkjdToBTJD, 3}
	exposure := 1765.464 / 86400

	img, ok := differenceImageOf(boxRows(8, e), exposure, e)
	if !ok || !slices.Equal(img.Cycles, []int{0, 1, 2}) {
		t.Fatalf("cycles = %v (%v), want [0 1 2]", img.Cycles, ok)
	}

	// Noiseless, each event recovers the dip, to the test box's 1e-4, and
	// the flat pixel nothing; the line takes the slope.
	for i := range img.Cycles {
		if d := img.EventDepths[i]; math.Abs(d[0]-7) > 1e-3 || math.Abs(d[1]) > 1e-9 {
			t.Errorf("event %d: depths %v, want [7 0]", i, d)
		}
	}

	if math.Abs(img.Difference[0]-7) > 1e-3 || math.Abs(img.Difference[1]) > 1e-9 || img.ValidPixels != 2 {
		t.Errorf("difference = %v, valid %v", img.Difference, img.Valid)
	}

	if img.Mean[1] != median(func() []float64 {
		rows := boxRows(8, e).flux
		v := make([]float64, 0, len(rows))

		for _, f := range rows {
			v = append(v, f[1])
		}

		return v
	}()) || img.PointNoise[0] != 1 {
		t.Errorf("mean %v, point noise %v", img.Mean, img.PointNoise)
	}

	// A transit at the start of the data has too few exposures before it:
	// from BKJD 200.95 the first event at 201 is skipped.
	tp := boxRows(8, e)
	tp.times, tp.flux, tp.sigma = tp.times[47:], tp.flux[47:], tp.sigma[47:]

	if img, ok := differenceImageOf(tp, exposure, e); !ok || !slices.Equal(img.Cycles, []int{1, 2}) {
		t.Errorf("late start: cycles %v (%v), want [1 2]", img.Cycles, ok)
	}

	// One event is not a quarter.
	if _, ok := differenceImageOf(boxRows(3, e), exposure, e); ok {
		t.Error("one event made a difference image")
	}

	// Noise its errors understate raises a pixel's error, through the noise
	// floor or the fit's χ²: pixel 1's alternating noise at least doubles
	// it, where an error of 1 is honest for pixel 0.
	tp = boxRows(8, e)
	for i := range tp.flux {
		tp.flux[i][1] += 2 * float64(i%2*2-1)
	}

	img, _ = differenceImageOf(tp, exposure, e)
	if img.Sigma[1] < 1.5*img.Sigma[0] {
		t.Errorf("noisy pixel's error %g is not above the quiet one's %g", img.Sigma[1], img.Sigma[0])
	}
}

// keepRows keeps the exposures keep accepts, by BKJD.
func keepRows(tp targetPixels, keep func(bkjd float64) bool) targetPixels {
	out := targetPixels{Rows: tp.Rows, Columns: tp.Columns}

	for i, btjd := range tp.times {
		if keep(btjd - bkjdToBTJD) {
			out.times = append(out.times, btjd)
			out.flux = append(out.flux, tp.flux[i])
			out.sigma = append(out.sigma, tp.sigma[i])
		}
	}

	return out
}

// TestDifferenceImageEventBounds holds each event rule at its bound, on the
// transit at BKJD 204.3: at least 15 exposures within 0.4 day of the
// midpoint, two overlapping the box, and four each more than a duration
// before and after it.
func TestDifferenceImageEventBounds(t *testing.T) {
	e := ephemeris{"given", 3.3, 201 + bkjdToBTJD, 3}
	exposure := 1765.464 / 86400
	full := boxRows(8, e)

	// window keeps, of the 40 exposures within 0.4 day of the second
	// transit, the first box of the 7 overlapping the box, the first between
	// of the 5 outside it but within a duration of the midpoint, and the
	// first before and after of the 14 more than a duration before and
	// after it.
	window := func(box, between, before, after int) targetPixels {
		var inBox, near, early, late int

		return keepRows(full, func(t float64) bool {
			switch x := t - 204.3; {
			case math.Abs(x) >= .4:
				return true
			case math.Abs(x) < (3./24+exposure)/2:
				inBox++

				return inBox <= box
			case x < -3./24:
				early++

				return early <= before
			case x > 3./24:
				late++

				return late <= after
			default:
				near++

				return near <= between
			}
		})
	}

	for _, c := range []struct {
		name                        string
		box, between, before, after int
		want                        []int
	}{
		{"the whole window", 7, 5, 14, 14, []int{0, 1, 2}},
		{"15 in the window", 7, 0, 4, 4, []int{0, 1, 2}},
		{"14 in the window", 6, 0, 4, 4, []int{0, 2}},
		{"2 in the box", 2, 5, 14, 14, []int{0, 1, 2}},
		{"1 in the box", 1, 5, 14, 14, []int{0, 2}},
		{"4 before", 7, 5, 4, 14, []int{0, 1, 2}},
		{"3 before", 7, 5, 3, 14, []int{0, 2}},
		{"4 after", 7, 5, 14, 4, []int{0, 1, 2}},
		{"3 after", 7, 5, 14, 3, []int{0, 2}},
	} {
		img, _ := differenceImageOf(window(c.box, c.between, c.before, c.after), exposure, e)
		if !slices.Equal(img.Cycles, c.want) {
			t.Errorf("%s: cycles %v, want %v", c.name, img.Cycles, c.want)
		}
	}

	// An exposure 0.4 day or more from the midpoint is outside the window:
	// one just beyond it, a thousand e-/s high, leaves the depth alone.
	tp := boxRows(8, e)
	for i, btjd := range tp.times {
		if x := btjd - bkjdToBTJD - 204.3; x >= .4 && x < .4+exposure {
			tp.flux[i][0] += 1000
		}
	}

	if img, _ := differenceImageOf(tp, exposure, e); math.Abs(img.EventDepths[1][0]-7) > 1e-3 {
		t.Errorf("an outlier beyond the window moved the depth to %g", img.EventDepths[1][0])
	}
}

// splitmix is a fixed sequence spread evenly over [−0.5, 0.5), SplitMix64's
// output scaled.
func splitmix(i uint64) float64 {
	z := (i + 1) * 0x9E3779B97F4A7C15
	z = (z ^ z>>30) * 0xBF58476D1CE4E5B9
	z = (z ^ z>>27) * 0x94D049BB133111EB
	z ^= z >> 31

	return float64(z>>11)/(1<<53) - .5
}

// TestDifferenceImageNoiseFloor: each error is raised to the scatter of the
// window's successive differences, 1.4826 times their median absolute
// deviation, over √2, and an error above that is kept. Pixel 1 carries
// anticorrelated noise, whose successive differences scatter more than the
// noise about the fit, so the fit's χ² never inflates an error and the
// floor alone sets it.
func TestDifferenceImageNoiseFloor(t *testing.T) {
	e := ephemeris{"given", 3.3, 201 + bkjdToBTJD, 3}
	exposure := 1765.464 / 86400

	noisy := func(sigma float64) targetPixels {
		tp := boxRows(8, e)
		for i := range tp.flux {
			tp.flux[i][1] += 4 * (splitmix(uint64(i)+1) - splitmix(uint64(i)))
			tp.sigma[i] = []float64{1, sigma}
		}

		return tp
	}

	floored, _ := differenceImageOf(noisy(1e-6), exposure, e)
	kept, _ := differenceImageOf(noisy(100), exposure, e)
	tp := noisy(1)

	for j, n := range floored.Cycles {
		var window []float64

		for i, btjd := range tp.times {
			if math.Abs(btjd-bkjdToBTJD-(201+3.3*float64(n))) < .4 {
				window = append(window, tp.flux[i][1])
			}
		}

		diffs := make([]float64, len(window)-1)
		for i := range diffs {
			diffs[i] = window[i+1] - window[i]
		}

		floor := mad(diffs) / math.Sqrt2
		if got := floored.EventSigmas[j][1] / kept.EventSigmas[j][1]; math.Abs(got-floor/100) > 1e-9*floor/100 {
			t.Errorf("event %d: floored over kept error %g, want the floor %g over 100", n, got, floor)
		}
	}
}

// TestDifferenceImagePixelEvents: a pixel needs 12 measured exposures in an
// event's window. Pixel 1, missing from the 28 of the 40 around the second
// transit farthest from its midpoint, is measured there; missing from 29,
// it is not, though it stays usable, measured in 363 of the 392 exposures.
func TestDifferenceImagePixelEvents(t *testing.T) {
	e := ephemeris{"given", 3.3, 201 + bkjdToBTJD, 3}
	exposure := 1765.464 / 86400

	for missing, measured := range map[int]bool{28: true, 29: false} {
		tp := boxRows(8, e)

		var window []int

		for i, btjd := range tp.times {
			if math.Abs(btjd-bkjdToBTJD-204.3) < .4 {
				window = append(window, i)
			}
		}

		slices.SortFunc(window, func(a, b int) int {
			return cmp.Compare(math.Abs(tp.times[b]-bkjdToBTJD-204.3), math.Abs(tp.times[a]-bkjdToBTJD-204.3))
		})

		for _, i := range window[:missing] {
			tp.flux[i][1] = math.NaN()
		}

		img, _ := differenceImageOf(tp, exposure, e)
		if got := !math.IsNaN(img.EventDepths[1][1]); got != measured || !img.Valid[1] {
			t.Errorf("missing from %d: measured %v, valid %v; want measured %v", missing, got, img.Valid[1], measured)
		}
	}
}

// TestDifferenceImageScreensPixels: a pixel missing from more than a tenth
// of the exposures is not fitted, and one measured enough but missing from
// an event's window is fitted where it has twelve exposures.
func TestDifferenceImageScreensPixels(t *testing.T) {
	e := ephemeris{"given", 3.3, 201 + bkjdToBTJD, 3}
	exposure := 1765.464 / 86400

	tp := boxRows(8, e)
	for i := range tp.flux {
		if i%9 == 0 {
			tp.flux[i][1] = math.NaN()
		}
	}

	img, _ := differenceImageOf(tp, exposure, e)
	if img.Valid[1] || !math.IsNaN(img.Difference[1]) || !img.Valid[0] {
		t.Errorf("a pixel missing from 1 in 9 exposures: valid %v, difference %v", img.Valid, img.Difference)
	}

	// Its median flux is over the exposures that measured it.
	var measured []float64

	for _, f := range tp.flux {
		if !math.IsNaN(f[1]) {
			measured = append(measured, f[1])
		}
	}

	if img.Mean[1] != median(measured) {
		t.Errorf("mean of a pixel with gaps = %g, want %g", img.Mean[1], median(measured))
	}

	// The point noise is the median error, at least 1 e-/s.
	tp = boxRows(8, e)
	for i := range tp.sigma {
		tp.sigma[i] = []float64{2, .5}
	}

	if img, _ := differenceImageOf(tp, exposure, e); img.PointNoise[0] != 2 || img.PointNoise[1] != 1 {
		t.Errorf("point noise %v, want [2 1]", img.PointNoise)
	}

	// Pixel 1 has only 11 finite exposures with a positive error within
	// 0.4 day of the second transit, at BKJD 204.3.
	tp = boxRows(8, e)

	kept := 0

	for i, btjd := range tp.times {
		if math.Abs(btjd-bkjdToBTJD-204.3) < .4 {
			if kept++; kept > 11 {
				tp.sigma[i][1] = 0
			}
		}
	}

	img, _ = differenceImageOf(tp, exposure, e)
	if !math.IsNaN(img.EventDepths[1][1]) || math.IsNaN(img.EventDepths[0][1]) || !img.Valid[1] {
		t.Errorf("event depths %v, valid %v", img.EventDepths, img.Valid)
	}
}
