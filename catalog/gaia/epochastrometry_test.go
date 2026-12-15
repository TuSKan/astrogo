package gaia

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/catalog/resolve"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/internal/votable"
	"github.com/TuSKan/astrogo/remote"
)

// epochFixture holds Barnard's star's DR4 epoch astrometry as ESA's DataLink
// service served it on 2026-12-14, in BINARY2 and in TABLEDATA.
const epochFixture = "../../internal/votable/testdata/esa_epoch_astrometry/"

// barnardDR4 is Barnard's star's Gaia DR4 source ID.
const barnardDR4 = 4472832822427129472

// readEpochFixture parses one serialization of the fixture.
func readEpochFixture(t *testing.T, name string) *EpochAstrometry {
	t.Helper()

	f, err := os.Open(epochFixture + name)
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = f.Close() }()

	ea, err := parseEpochAstrometry(f)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}

	return ea
}

// near reports whether got is want to within a relative tolerance, a NaN
// matching only a NaN.
func near(got, want, rel float64) bool {
	if math.IsNaN(want) {
		return math.IsNaN(got)
	}

	return math.Abs(got-want) <= rel*math.Abs(want)
}

// TestEpochAstrometryReadsESAsProduct reads Barnard's star's DR4 epoch
// astrometry as the archive serves it, in BINARY2, and sets fields of its
// first, a null-holding and its last transit beside the values ESA wrote in
// the TABLEDATA copy, in each field's unit: milliarcseconds and degrees as
// angles, nanoseconds as seconds since J2010.0 in TCB. A float field is held
// to the float32 the product stores, a double to 1e-12.
func TestEpochAstrometryReadsESAsProduct(t *testing.T) {
	t.Parallel()

	const float32Rel, doubleRel = 1e-7, 1e-12

	ea := readEpochFixture(t, "binary2.xml")

	if ea.SourceID != barnardDR4 || ea.SolutionID != 2888461026632663040 {
		t.Errorf("source %d, solution %d; want %d and 2888461026632663040", ea.SourceID, ea.SolutionID, barnardDR4)
	}

	if !near(ea.RA.Degrees(), 269.448167362794, doubleRel) || !near(ea.Dec.Degrees(), 4.743738144628498, doubleRel) {
		t.Errorf("reference point (%.12f°, %.12f°), want (269.448167362794°, 4.743738144628498°)", ea.RA.Degrees(), ea.Dec.Degrees())
	}

	if ea.Origin.Scale() != epoch.TCB || ea.Origin.JD() != 2455197.5 {
		t.Errorf("Origin JD %v (%v), want J2010.0, 2455197.5, in TCB", ea.Origin.JD(), ea.Origin.Scale())
	}

	if len(ea.Transits) != 68 {
		t.Fatalf("%d transits, want 68", len(ea.Transits))
	}

	first := ea.Transits[0]

	for _, c := range []struct {
		name      string
		got, want float64
		rel       float64
	}{
		{"ExcessNoise (mas)", first.ExcessNoise.Arcseconds() * 1000, 0.08666119, float32Rel},
		{"BarycentricCorrection (s)", first.BarycentricCorrection.Seconds(), 203.530109, float32Rel},
		{"Zeta (°)", first.Zeta.Degrees(), -0.12040227, float32Rel},
		{"ParallaxFactorAL", first.ParallaxFactorAL, 0.58667636, float32Rel},
		{"ParallaxFactorAC", first.ParallaxFactorAC, 0.71196115, float32Rel},
		{"EffectiveWavenumber (1/µm)", first.EffectiveWavenumber, 1.2606357, float32Rel},
		{"EffectiveWavenumberError (1/µm)", first.EffectiveWavenumberError, 1.122331e-4, float32Rel},
		{"GMag", first.GMag, 8.1939745, float32Rel},
		{"ACRate (pix/s)", first.ACRate, 0.7995504, float32Rel},
		// The published nanoseconds, to the 30 ns the type keeps them.
		{"Times[0] (s)", first.Times[0].Seconds(), 230061217.895935710, 3e-8 / 230061217.9},
		{"ScanPositionAngles[0] (°)", first.ScanPositionAngles[0].Degrees(), 127.09682974503436, doubleRel},
		{"ColorFactorAL[1]", first.ColorFactorAL[1], 3.924654, float32Rel},
		{"ColorFactorAC[0]", first.ColorFactorAC[0], 8.951481, float32Rel},
		{"CentroidAL[0] (mas)", first.CentroidAL[0].Arcseconds() * 1000, 1777.5202553015988, doubleRel},
		{"CalculatedAC[0] (mas)", first.CalculatedAC[0].Arcseconds() * 1000, -1243.4415182999132, doubleRel},
		{"CentroidErrorAL[0] (mas)", first.CentroidErrorAL[0].Arcseconds() * 1000, 0.08521229, float32Rel},
		{"IPDErrorAL[0] (mas)", first.IPDErrorAL[0].Arcseconds() * 1000, 0.08520576, float32Rel},
		{"IPDErrorAC[0] (mas)", first.IPDErrorAC[0].Arcseconds() * 1000, 0.16836894, float32Rel},
		{"DistanceToLastChargeInjection[0] (pix)", first.DistanceToLastChargeInjection[0], math.NaN(), 0},
		{"DistanceToLastChargeInjection[1] (pix)", first.DistanceToLastChargeInjection[1], 1596.6177, float32Rel},
		{"SubPixel[0] (pix)", first.SubPixel[0], 0.8583069, float32Rel},
		{"Mu[9] (pix)", first.Mu[9], 1825, 0},
	} {
		if !near(c.got, c.want, c.rel) {
			t.Errorf("first transit's %s = %.12g, want %.12g", c.name, c.got, c.want)
		}
	}

	if first.ID != 69999322534139649 || first.AcquisitionFlags != 8512 || first.ProcessingFlags != 8756 ||
		first.GClass != 0 || first.Multipeak || first.Blended {
		t.Errorf("first transit's ID %d, flags %d and %d, g_class %d, multipeak %v, blended %v; "+
			"want 69999322534139649, 8512 and 8756, 0, false and false",
			first.ID, first.AcquisitionFlags, first.ProcessingFlags, first.GClass, first.Multipeak, first.Blended)
	}

	if want := []bool{false, true, true, true, true, true, true, true, true, true}; !slices.Equal(first.UsedAL, want) {
		t.Errorf("first transit's UsedAL %v, want %v", first.UsedAL, want)
	}

	if !slices.Equal(first.UsedAC, make([]bool, 10)) {
		t.Errorf("first transit's UsedAC %v, want ten false", first.UsedAC)
	}

	if want := []int{832, 8192, 0, 0, 0, 0, 0, 0, 0, 0}; !slices.Equal(first.CCDProcessingFlags, want) {
		t.Errorf("first transit's CCDProcessingFlags %v, want %v", first.CCDProcessingFlags, want)
	}

	if want := []int{12, 4, 4, 4, 4, 4, 4, 4, 4, 4}; !slices.Equal(first.Gates, want) {
		t.Errorf("first transit's Gates %v, want %v", first.Gates, want)
	}

	// Every transit has ten CCDs in each per-CCD field but the two across-scan
	// observations, which DR4 leaves empty.
	for i, tr := range ea.Transits {
		for name, n := range map[string]int{
			"Times": len(tr.Times), "ScanPositionAngles": len(tr.ScanPositionAngles),
			"ColorFactorAL": len(tr.ColorFactorAL), "ColorFactorAC": len(tr.ColorFactorAC),
			"CentroidAL": len(tr.CentroidAL), "CalculatedAC": len(tr.CalculatedAC),
			"CentroidErrorAL": len(tr.CentroidErrorAL), "IPDErrorAL": len(tr.IPDErrorAL),
			"IPDErrorAC": len(tr.IPDErrorAC), "UsedAL": len(tr.UsedAL), "UsedAC": len(tr.UsedAC),
			"CCDProcessingFlags": len(tr.CCDProcessingFlags), "Gates": len(tr.Gates),
			"DistanceToLastChargeInjection": len(tr.DistanceToLastChargeInjection),
			"SubPixel":                      len(tr.SubPixel), "Mu": len(tr.Mu),
		} {
			if n != 10 {
				t.Errorf("transit %d: %d %s, want 10", i, n, name)
			}
		}

		if len(tr.CentroidAC) != 0 || len(tr.CentroidErrorAC) != 0 {
			t.Errorf("transit %d: %d CentroidAC and %d CentroidErrorAC, want none", i, len(tr.CentroidAC), len(tr.CentroidErrorAC))
		}
	}

	// Transit 24 is one of four whose scalars the product leaves null.
	nulls := ea.Transits[24]
	if nulls.ID != 86956786985789290 || !math.IsNaN(nulls.BarycentricCorrection.Seconds()) ||
		!math.IsNaN(nulls.Zeta.Degrees()) || !math.IsNaN(nulls.ParallaxFactorAL) || !math.IsNaN(nulls.ParallaxFactorAC) ||
		!near(nulls.GMag, 8.1939745, float32Rel) {
		t.Errorf("transit 24: ID %d, correction %v, zeta %v, parallax factors %v and %v, G %v; "+
			"want 86956786985789290, four NaN and G 8.1939745",
			nulls.ID, nulls.BarycentricCorrection, nulls.Zeta, nulls.ParallaxFactorAL, nulls.ParallaxFactorAC, nulls.GMag)
	}

	last := ea.Transits[67]
	if last.ID != 40567779037975725 || !near(last.Times[9].Seconds(), 184074481.522977582, 3e-8/184074481.5) {
		t.Errorf("last transit: ID %d, last time %.9f s; want 40567779037975725 and 184074481.522977582 s",
			last.ID, last.Times[9].Seconds())
	}
}

// TestEpochAstrometryReadsBothSerializationsAlike: the product read from
// TABLEDATA, whose booleans ESA spells F for a scalar and false inside an
// array, is the product read from BINARY2, field by field, every float to the
// float32 the product stores at its coarsest.
func TestEpochAstrometryReadsBothSerializationsAlike(t *testing.T) {
	t.Parallel()

	binary2, tabledata := readEpochFixture(t, "binary2.xml"), readEpochFixture(t, "tabledata.xml")

	for _, diff := range differences(reflect.ValueOf(*binary2), reflect.ValueOf(*tabledata), "EpochAstrometry", 1.2e-7) {
		t.Error(diff)
	}
}

// differences lists where a and b, values of one type, differ: an integer or
// boolean exactly, a float by more than rel relative to b, a NaN matching only
// a NaN, and an epoch.Time whole.
func differences(a, b reflect.Value, path string, rel float64) []string {
	if a.Type() == reflect.TypeFor[epoch.Time]() {
		if !reflect.DeepEqual(a.Interface(), b.Interface()) {
			return []string{fmt.Sprintf("%s: %v against %v", path, a.Interface(), b.Interface())}
		}

		return nil
	}

	var out []string

	switch k := a.Kind(); {
	case k == reflect.Struct:
		for i := range a.NumField() {
			out = append(out, differences(a.Field(i), b.Field(i), path+"."+a.Type().Field(i).Name, rel)...)
		}

	case k == reflect.Slice && a.Len() != b.Len():
		out = append(out, fmt.Sprintf("%s: %d elements against %d", path, a.Len(), b.Len()))

	case k == reflect.Slice:
		for i := range a.Len() {
			out = append(out, differences(a.Index(i), b.Index(i), fmt.Sprintf("%s[%d]", path, i), rel)...)
		}

	case k == reflect.Float64:
		if !near(a.Float(), b.Float(), rel) {
			out = append(out, fmt.Sprintf("%s: %.9g against %.9g", path, a.Float(), b.Float()))
		}

	case k == reflect.Int || k == reflect.Int64:
		if a.Int() != b.Int() {
			out = append(out, fmt.Sprintf("%s: %d against %d", path, a.Int(), b.Int()))
		}

	case k == reflect.Bool:
		if a.Bool() != b.Bool() {
			out = append(out, fmt.Sprintf("%s: %v against %v", path, a.Bool(), b.Bool()))
		}

	default:
		out = append(out, fmt.Sprintf("%s: a %s, which differences does not compare", path, k))
	}

	return out
}

// minimalEpochProduct is a DR4 epoch-astrometry product of one transit over
// two CCDs, every field Transit reads declared, written by hand so its values
// convert to round numbers.
const minimalEpochProduct = `<?xml version="1.0" encoding="UTF-8"?>
<VOTABLE version="1.4"><RESOURCE type="results"><TABLE>
<PARAM arraysize="8" datatype="char" name="release" value="Gaia DR4"/>
<PARAM datatype="long" name="source_id" value="7"/>
<PARAM datatype="long" name="solution_id" value="8"/>
<PARAM datatype="double" name="ra0" unit="deg" value="10"/>
<PARAM datatype="double" name="dec0" unit="deg" value="-20"/>
<FIELD datatype="long" name="transit_id"/>
<FIELD datatype="float" name="agis_source_excess_noise" unit="mas"/>
<FIELD arraysize="*" datatype="long" name="obs_time_tcb" unit="ns"/>
<FIELD datatype="float" name="obs_time_bary_corr" unit="ns"/>
<FIELD arraysize="*" datatype="double" name="scan_pos_angle" unit="deg"/>
<FIELD datatype="float" name="zeta" unit="deg"/>
<FIELD datatype="float" name="parallax_factor_al"/>
<FIELD datatype="float" name="parallax_factor_ac"/>
<FIELD arraysize="*" datatype="float" name="colour_factor_al"/>
<FIELD arraysize="*" datatype="float" name="colour_factor_ac"/>
<FIELD datatype="float" name="nu_eff_used_in_astrometry" unit="1 / um"/>
<FIELD datatype="float" name="nu_eff_error" unit="1 / um"/>
<FIELD arraysize="*" datatype="double" name="centroid_pos_al" unit="mas"/>
<FIELD arraysize="*" datatype="double" name="centroid_pos_ac" unit="mas"/>
<FIELD arraysize="*" datatype="double" name="calculated_pos_ac" unit="mas"/>
<FIELD arraysize="*" datatype="float" name="centroid_pos_error_al" unit="mas"/>
<FIELD arraysize="*" datatype="float" name="centroid_pos_error_ac" unit="mas"/>
<FIELD arraysize="*" datatype="boolean" name="used_by_agis_al"/>
<FIELD arraysize="*" datatype="boolean" name="used_by_agis_ac"/>
<FIELD datatype="short" name="transit_acq_flags"/>
<FIELD datatype="short" name="transit_proc_flags"/>
<FIELD arraysize="*" datatype="short" name="ccd_proc_flags"/>
<FIELD datatype="boolean" name="multipeak"/>
<FIELD datatype="boolean" name="blended"/>
<FIELD arraysize="*" datatype="float" name="ipd_error_al" unit="mas"/>
<FIELD arraysize="*" datatype="float" name="ipd_error_ac" unit="mas"/>
<FIELD datatype="float" name="g_mag" unit="mag"/>
<FIELD datatype="short" name="g_class"/>
<FIELD arraysize="*" datatype="short" name="gates"/>
<FIELD arraysize="*" datatype="float" name="source_dist_to_last_ci" unit="pix"/>
<FIELD datatype="float" name="ac_rate" unit="pix / s"/>
<FIELD arraysize="*" datatype="float" name="sub_pixel_coord" unit="pix"/>
<FIELD arraysize="*" datatype="float" name="mu" unit="pix"/>
<DATA><TABLEDATA><TR>
<TD>1</TD><TD>0.5</TD><TD>1000000000 2000000001</TD><TD>1.5E9</TD><TD>90 180</TD><TD>0.5</TD><TD>0.25</TD><TD>-0.25</TD>
<TD>1 2</TD><TD>3 4</TD><TD>1.5</TD><TD>0.01</TD><TD>1000 2000</TD><TD></TD><TD>-500 -1500</TD><TD>0.5 0.25</TD><TD></TD>
<TD>F T</TD><TD>false false</TD><TD>1</TD><TD>2</TD><TD>3 4</TD><TD>T</TD><TD>F</TD><TD>0.5 0.25</TD><TD>NaN NaN</TD>
<TD>12.5</TD><TD>1</TD><TD>4 12</TD><TD>NaN 10</TD><TD>0.5</TD><TD>0.25 0.75</TD><TD>100 101</TD>
</TR></TABLEDATA></DATA></TABLE></RESOURCE></VOTABLE>`

// TestEpochAstrometryReadsAMinimalProduct reads minimalEpochProduct, the
// fuzz target's seed, whose values convert to round numbers: whole seconds
// from nanoseconds, arcseconds from milliarcseconds, NaN kept inside an array,
// and each boolean spelling.
func TestEpochAstrometryReadsAMinimalProduct(t *testing.T) {
	t.Parallel()

	ea, err := parseEpochAstrometry(strings.NewReader(minimalEpochProduct))
	if err != nil {
		t.Fatal(err)
	}

	if ea.SourceID != 7 || ea.SolutionID != 8 || ea.RA.Degrees() != 10 || !near(ea.Dec.Degrees(), -20, 1e-15) || len(ea.Transits) != 1 {
		t.Fatalf("source %d, solution %d, (%v°, %v°), %d transits; want 7, 8, (10°, -20°) and one",
			ea.SourceID, ea.SolutionID, ea.RA.Degrees(), ea.Dec.Degrees(), len(ea.Transits))
	}

	tr := ea.Transits[0]

	if tr.Times[0].Seconds() != 1 || tr.Times[1].Seconds() != 2.000000001 || tr.BarycentricCorrection.Seconds() != 1.5 {
		t.Errorf("Times %v and correction %v, want 1 s and 2.000000001 s, and 1.5 s", tr.Times, tr.BarycentricCorrection)
	}

	if !near(tr.ExcessNoise.Arcseconds(), 0.0005, 1e-15) || !near(tr.CentroidAL[1].Arcseconds(), 2, 1e-15) ||
		!near(tr.CalculatedAC[0].Arcseconds(), -0.5, 1e-15) || !near(tr.ScanPositionAngles[1].Degrees(), 180, 1e-15) {
		t.Errorf("excess noise %v″, CentroidAL[1] %v″, CalculatedAC[0] %v″, scan angle %v°; want 0.0005, 2, -0.5 and 180",
			tr.ExcessNoise.Arcseconds(), tr.CentroidAL[1].Arcseconds(), tr.CalculatedAC[0].Arcseconds(), tr.ScanPositionAngles[1].Degrees())
	}

	if !slices.Equal(tr.UsedAL, []bool{false, true}) || !slices.Equal(tr.UsedAC, []bool{false, false}) || !tr.Multipeak || tr.Blended {
		t.Errorf("UsedAL %v, UsedAC %v, multipeak %v, blended %v; want [false true], [false false], true and false",
			tr.UsedAL, tr.UsedAC, tr.Multipeak, tr.Blended)
	}

	if !math.IsNaN(tr.IPDErrorAC[0].Radians()) || !math.IsNaN(tr.DistanceToLastChargeInjection[0]) || tr.DistanceToLastChargeInjection[1] != 10 {
		t.Errorf("IPDErrorAC %v, DistanceToLastChargeInjection %v; want NaN, and NaN then 10", tr.IPDErrorAC, tr.DistanceToLastChargeInjection)
	}

	if len(tr.CentroidAC) != 0 || !slices.Equal(tr.Gates, []int{4, 12}) || !slices.Equal(tr.CCDProcessingFlags, []int{3, 4}) {
		t.Errorf("CentroidAC %v, Gates %v, CCDProcessingFlags %v; want none, [4 12] and [3 4]", tr.CentroidAC, tr.Gates, tr.CCDProcessingFlags)
	}
}

// TestEpochAstrometryRefusesWhatItCannotRead: a product for another release,
// one missing a field or a PARAM read here, one whose reference point is no
// position, and one holding a value that is not its field's kind are
// ErrInvalidProduct. Each case is ESA's own TABLEDATA copy with one change.
func TestEpochAstrometryRefusesWhatItCannotRead(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(epochFixture + "tabledata.xml")
	if err != nil {
		t.Fatal(err)
	}

	doc := string(raw)

	for _, c := range []struct{ name, old, new string }{
		{"another release", `name="release" ucd="meta.version" value="Gaia DR4"`, `name="release" ucd="meta.version" value="Gaia DR3"`},
		// A float field, which would otherwise read as null in every row.
		{"a field missing", `name="zeta"`, `name="zetta"`},
		{"no source_id PARAM", `name="source_id"`, `name="source"`},
		{"no solution_id PARAM", `name="solution_id"`, `name="solution"`},
		{"a reference point that is not a number", `value="269.448167362794"`, `value="NaN"`},
		{"a reference point beyond the pole", `value="4.743738144628498"`, `value="94.743738144628498"`},
		{"a float that is not a number", `<TD>0.08666119</TD>`, `<TD>lots</TD>`},
		{"an integer flag that is not an integer", `<TD>8512</TD>`, `<TD>8512.5</TD>`},
		{"a null integer flag", `<TD>8512</TD>`, `<TD></TD>`},
		{"a boolean that is not one", `<TD>F</TD>`, `<TD>maybe</TD>`},
		{"a boolean inside an array that is not one", `<TD>false true `, `<TD>false yes `},
		{"a time that is not whole nanoseconds", `<TD>230061217895935710 `, `<TD>230061217895935710.5 `},
	} {
		if !strings.Contains(doc, c.old) {
			t.Fatalf("%s: the fixture does not hold %q", c.name, c.old)
		}

		_, err := parseEpochAstrometry(strings.NewReader(strings.Replace(doc, c.old, c.new, 1)))
		if !errors.Is(err, ErrInvalidProduct) {
			t.Errorf("%s: %v, want ErrInvalidProduct", c.name, err)
		}
	}

	if _, err := parseEpochAstrometry(strings.NewReader("<html><body>SERVICE ERROR</body></html>")); err == nil {
		t.Error("a web page read as a product")
	}
}

// serveEpochProduct points remote.GaiaDataLink at a server that answers every
// request with body, and returns a function giving the last request's query.
func serveEpochProduct(t *testing.T, body []byte) func() url.Values {
	t.Helper()

	return serveEpochAnswers(t, func(w http.ResponseWriter) { _, _ = w.Write(body) })
}

// serveEpochAnswers points remote.GaiaDataLink at a server that answers every
// request with answer, and returns a function giving the last request's
// query.
func serveEpochAnswers(t *testing.T, answer func(http.ResponseWriter)) func() url.Values {
	t.Helper()

	var (
		mu   sync.Mutex
		last url.Values
	)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		last = r.URL.Query()
		mu.Unlock()

		answer(w)
	}))
	t.Cleanup(server.Close)

	scope := remote.Capture(remote.GaiaDataLink)
	t.Cleanup(scope.Restore)

	if err := remote.SetURL(remote.GaiaDataLink, server.URL); err != nil {
		t.Fatalf("SetURL: %v", err)
	}

	return func() url.Values {
		mu.Lock()
		defer mu.Unlock()

		return last
	}
}

// TestFetchEpochAstrometryAsksForTheSource: the request names the source as
// a DR4 DataLink ID, asks for its epoch astrometry linked by source, and asks
// for "votable", which ESA answers in BINARY2; the answer is the product.
func TestFetchEpochAstrometryAsksForTheSource(t *testing.T) {
	raw, err := os.ReadFile(epochFixture + "binary2.xml")
	if err != nil {
		t.Fatal(err)
	}

	query := serveEpochProduct(t, raw)

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	ea, err := FetchEpochAstrometry(ctx, barnardDR4)
	if err != nil {
		t.Fatal(err)
	}

	if ea.SourceID != barnardDR4 || len(ea.Transits) != 68 {
		t.Errorf("source %d with %d transits, want %d with 68", ea.SourceID, len(ea.Transits), barnardDR4)
	}

	q := query()
	for name, want := range map[string]string{
		"ID":                "Gaia DR4 4472832822427129472",
		"RETRIEVAL_TYPE":    "EPOCH_ASTROMETRY",
		"LINKING_PARAMETER": "SOURCE_ID",
		"FORMAT":            "votable",
	} {
		if got := q.Get(name); got != want {
			t.Errorf("request's %s = %q, want %q", name, got, want)
		}
	}
}

// TestFetchEpochAstrometryReportsASourceWithNone: the archive answers a
// source it holds no product for with an empty body, which is
// resolve.ErrNotFound.
func TestFetchEpochAstrometryReportsASourceWithNone(t *testing.T) {
	serveEpochProduct(t, nil)

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	if _, err := FetchEpochAstrometry(ctx, 4472832130942575872); !errors.Is(err, resolve.ErrNotFound) {
		t.Errorf("%v, want resolve.ErrNotFound", err)
	}
}

// TestFetchEpochAstrometryRefusesAnotherSourcesProduct: a product for a source
// other than the one asked for is ErrInvalidProduct, not that source's
// astrometry.
func TestFetchEpochAstrometryRefusesAnotherSourcesProduct(t *testing.T) {
	raw, err := os.ReadFile(epochFixture + "binary2.xml")
	if err != nil {
		t.Fatal(err)
	}

	serveEpochProduct(t, raw)

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	if _, err := FetchEpochAstrometry(ctx, 1); !errors.Is(err, ErrInvalidProduct) {
		t.Errorf("%v, want ErrInvalidProduct", err)
	}
}

// TestFetchEpochAstrometryReportsWhatWentWrong: the archive refusing the
// request, an answer cut off part way, and a web page in place of a product
// are each an error, none of them resolve.ErrNotFound, and each says which:
// the archive's status, the cut, and the page not being a VOTable.
func TestFetchEpochAstrometryReportsWhatWentWrong(t *testing.T) {
	raw, err := os.ReadFile(epochFixture + "binary2.xml")
	if err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		name   string
		answer func(http.ResponseWriter)
		check  func(error) bool
	}{
		{"a refusal", func(w http.ResponseWriter) {
			http.Error(w, "Invalid ID", http.StatusBadRequest)
		}, func(err error) bool {
			var status *remote.HTTPError

			return errors.As(err, &status) && status.HTTPStatus() == http.StatusBadRequest
		}},
		{"a cut answer", func(w http.ResponseWriter) {
			// Declaring the whole product and sending half of it, the
			// server closes the connection when the handler returns.
			w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
			_, _ = w.Write(raw[:len(raw)/2])
		}, func(err error) bool { return errors.Is(err, io.ErrUnexpectedEOF) }},
		{"a web page", func(w http.ResponseWriter) {
			_, _ = io.WriteString(w, "<html><body>SERVICE ERROR - 500</body></html>")
		}, func(err error) bool { return errors.Is(err, votable.ErrNotVOTable) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			serveEpochAnswers(t, c.answer)

			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()

			_, err := FetchEpochAstrometry(ctx, barnardDR4)
			if !c.check(err) || errors.Is(err, resolve.ErrNotFound) {
				t.Errorf("%v", err)
			}
		})
	}
}
