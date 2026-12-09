package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/catalog/resolve"
	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/epoch"
)

var errArchiveDown = errors.New("archive down")

// fakeCone answers every cone search with its targets, or fails with err,
// recording the request.
type fakeCone struct {
	targets []resolve.Target
	err     error
	asked   []resolve.ConeRequest
}

func (*fakeCone) Capabilities() []resolve.Capability { return nil }

func (f *fakeCone) ConeSearch(_ context.Context, req resolve.ConeRequest) resolve.SeqIterator[resolve.Target] {
	f.asked = append(f.asked, req)

	return func(yield func(resolve.Target, error) bool) {
		if f.err != nil {
			yield(resolve.Target{}, f.err)

			return
		}

		for _, t := range f.targets {
			if !yield(t, nil) {
				return
			}
		}
	}
}

// sceneSource is a source of the fixture's sky: the KBONUS star, the
// target pixel files' target or a faint neighbor, at a 0-based pixel of the
// fixture stamp at BKJD 204, with a flux in e-/s spread over a Gaussian of
// 0.8 pixel. The star moves 200 mas a year north and dips by 2% in each
// transit of localizeEphemeris. It sits mid-stamp: the flux-weighted
// centroid test sees only the light within the stamp, so a star at an edge
// would shift it from where its light's centroid is, not from where it is.
type sceneSource struct {
	name   string
	x, y   float64
	flux   float64
	v      float64
	pmDec  float64
	ra, de float64
}

var localizeEphemeris = ephemeris{"given", 3.3, 201 + bkjdToBTJD, 3}

// sceneQuarters are the fixture quarters' first exposure, BKJD, and length
// in days.
var sceneQuarters = [][2]float64{{200, 11.5}, {213.5, 5.5}}

// j2016 is the epoch the fixture's Gaia positions hold at, JD 2457389.0.
var j2016 = epoch.FromJD(2457389, epoch.TDB)

// yearsFrom2016 is how many Julian years BKJD t is after j2016.
func yearsFrom2016(t float64) float64 { return (2454833 + t - 2457389) / 365.25 }

func newScene(t *testing.T) []sceneSource {
	t.Helper()

	tp, err := readTPF(writeTPF(t, newTPFFixture(1, constantRows(2))))
	if err != nil {
		t.Fatal(err)
	}

	scene := []sceneSource{
		{name: "Gaia DR3 2103792461826460288", x: 1.8, y: 1.4, flux: 4000, v: 17, pmDec: 200},
		{name: "Gaia DR3 2103792427466721792", x: 3.6, y: 2.6, flux: 8000, v: 15.5},
		{name: "Gaia DR3 2103792393102276480", x: 4.4, y: .4, flux: 600, v: 19.8},
	}

	for i, s := range scene {
		w, err := tp.wcs.PixelToWorld([]float64{s.x + 1, s.y + 1})
		if err != nil {
			t.Fatal(err)
		}

		// Back to J2016 from where the source is at BKJD 204.
		scene[i].ra, scene[i].de = w[0], w[1]-s.pmDec/3.6e6*yearsFrom2016(204)
	}

	return scene
}

// gaiaTargets is the scene as Gaia DR3 would answer it.
func gaiaTargets(scene []sceneSource) []resolve.Target {
	targets := make([]resolve.Target, len(scene))

	for i, s := range scene {
		targets[i] = resolve.Target{Designation: s.name, Coord: coord.NewICRS(angle.Deg(s.ra), angle.Deg(s.de)),
			PmDec: angle.Arcsec(s.pmDec / 1000), Epoch: j2016, VMag: s.v, HasVMag: true}
	}

	return targets
}

// gaussian is the share of a source's flux in a pixel offset by dx, dy.
func gaussian(dx, dy float64) float64 {
	const s = .8

	return math.Exp(-(dx*dx+dy*dy)/(2*s*s)) / (2 * math.Pi * s * s)
}

// sceneRows renders the scene from BKJD start for days, with noise of 1
// e-/s, at each source's position at that time. Pixel 19 is missing from
// every fifth exposure, the twelfth is flagged and the thirteenth has no
// time.
func sceneRows(t *testing.T, scene []sceneSource, start, days float64, seed uint64) []tpfRow {
	t.Helper()

	rng := rand.New(rand.NewPCG(seed, 11))
	exposure := 1765.464 / 86400

	var rows []tpfRow

	for i, tm := 0, start; tm < start+days; i, tm = i+1, tm+exposure {
		row := tpfRow{Time: tm}

		for k := range 20 {
			f := 100.0

			for j, s := range scene {
				y := s.y + s.pmDec/3.6e6*(yearsFrom2016(tm)-yearsFrom2016(204))/(3.98/3600)
				share := s.flux * gaussian(float64(k%5)-s.x, float64(k/5)-y)

				if j == 0 {
					share *= 1 - .02*boxFraction(phase(tm+bkjdToBTJD, localizeEphemeris), 3./24, exposure)
				}

				f += share
			}

			row.Flux[k], row.Err[k] = float32(f+rng.NormFloat64()), 1
		}

		if i%5 == 0 {
			row.Flux[19] = float32(math.NaN())
		}

		rows = append(rows, row)
	}

	rows[11].Quality = 2048
	rows[12].Time = math.NaN()

	return rows
}

// sceneTPF is a quarter of the scene, whose header places its target half
// an arcsecond north of the scene's, as the KIC places a star near, not at,
// its Gaia position.
func sceneTPF(scene []sceneSource, quarter int, rows []tpfRow) tpfFixture {
	f := newTPFFixture(quarter, rows)
	f.primary = set(f.primary, "RA_OBJ", fmt.Sprint(scene[1].ra))
	f.primary = set(f.primary, "DEC_OBJ", fmt.Sprint(scene[1].de+.5/3600))

	return f
}

func localizeKBONUS(t *testing.T, scene []sceneSource, extra ...[2]string) string {
	t.Helper()

	primary := append(kbonusPrimary(), [2]string{"RA_OBJ", fmt.Sprint(scene[0].ra)}, [2]string{"DEC_OBJ", fmt.Sprint(scene[0].de)})

	return writeKBONUS(t, append(primary, extra...), "BJD - 2454833", kbonusFixture()...)
}

func runLocalize(t *testing.T, gaia *fakeCone, path string, tpfs ...string) localizeReport {
	t.Helper()

	var out bytes.Buffer
	if err := localizeCommand(context.Background(), gaia, nil, path, localizeEphemeris, tpfs, &out); err != nil {
		t.Fatal(err)
	}

	var r localizeReport
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatal(err)
	}

	return r
}

// decodedImage reads a difference image back with its NaN pixels, which
// JSON carries as null.
type decodedImage struct {
	Cycles            []int
	Difference, Sigma []*float64
	Valid             []bool
	ValidPixels       int
}

func TestLocalizeCommand(t *testing.T) {
	scene := newScene(t)
	gaia := &fakeCone{targets: gaiaTargets(scene)}

	// Quarter 2 is given first, gzipped; quarter 1 holds four transits
	// (BKJD 201, 204.3, 207.6, 210.9), quarter 2 two (214.2, 217.5).
	q2 := sceneTPF(scene, 2, sceneRows(t, scene, sceneQuarters[1][0], sceneQuarters[1][1], 2))
	q2.gzip = true
	q1 := sceneTPF(scene, 1, sceneRows(t, scene, sceneQuarters[0][0], sceneQuarters[0][1], 1))

	var out bytes.Buffer
	if err := localizeCommand(context.Background(), gaia, nil, localizeKBONUS(t, scene), localizeEphemeris,
		[]string{writeTPF(t, q2), writeTPF(t, q1)}, &out); err != nil {
		t.Fatal(err)
	}

	var r localizeReport
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatal(err)
	}

	// The cone is the star's KBONUS position, 30″.
	if len(gaia.asked) != 1 || gaia.asked[0].Radius.Arcseconds() != 30 ||
		coord.Separation(gaia.asked[0].Center, coord.NewICRS(angle.Deg(scene[0].ra), angle.Deg(scene[0].de))).Arcseconds() > 1e-9 {
		t.Fatalf("cone requests = %+v", gaia.asked)
	}

	if len(r.Quarters) != 2 || r.Quarters[0].Quarter != 1 || r.Quarters[1].Quarter != 2 {
		t.Fatalf("quarters out of order: %+v", r.Quarters)
	}

	// The flagged and the timeless exposures are dropped.
	if want := len(q1.rows) - 2; r.Quarters[0].Exposures != want {
		t.Errorf("quarter 1 kept %d exposures, want %d", r.Quarters[0].Exposures, want)
	}

	checkNeighbors(t, scene, r.Neighbors)
	checkSourcePixels(t, scene, r.Quarters)

	var images struct {
		Quarters []struct{ Difference decodedImage }
	}
	if err := json.Unmarshal(out.Bytes(), &images); err != nil {
		t.Fatal(err)
	}

	for i, cycles := range [][]int{{0, 1, 2, 3}, {4, 5}} {
		checkDifference(t, scene, r.Quarters[i].Quarter, images.Quarters[i].Difference, cycles)
	}

	// Quarter 2's two transits make no centroid test. Quarter 1's sums the
	// 19 pixels measured in every exposure and points at the star.
	if r.Quarters[1].Centroid != nil {
		t.Errorf("quarter 2 has a centroid test from two transits: %+v", r.Quarters[1].Centroid)
	}

	c := r.Quarters[0].Centroid
	if c == nil || c.Events != 4 || c.Pixels != 19 || r.CentroidDegreesOfFreedom != 2 || r.NoShiftChi2 != c.NoShiftChi2 {
		t.Fatalf("quarter 1 centroid = %+v, report dof %d", c, r.CentroidDegreesOfFreedom)
	}

	// The summed flux dips by the star's 2% of its share of the stamp.
	if math.Abs(c.Depth-.02*sceneShare(scene, 0)) > 4*c.DepthSigma {
		t.Errorf("summed depth %g ± %g, want %g", c.Depth, c.DepthSigma, .02*sceneShare(scene, 0))
	}

	for i, s := range c.Sources {
		if s.Name != scene[i].name || r.Neighbors[i].CentroidChi2 != s.Chi2 {
			t.Errorf("centroid source %d = %+v, neighbor χ² %g", i, s, r.Neighbors[i].CentroidChi2)
		}
	}

	if n := r.Neighbors; n[0].CentroidChi2 > 15 || n[1].DeltaChi2 < 50 || n[2].DeltaChi2 < 50 || r.NoShiftChi2 < 50 {
		t.Errorf("centroid χ²: star %g, target Δ %g, faint Δ %g, no shift %g",
			n[0].CentroidChi2, n[1].DeltaChi2, n[2].DeltaChi2, r.NoShiftChi2)
	}
}

// sceneShare is source j's share of the flux out of transit in pixels 0
// to 18, background included, the pixels the centroid test sums.
func sceneShare(scene []sceneSource, j int) float64 {
	var own, total float64

	for k := range 19 {
		total += 100

		for i, s := range scene {
			f := s.flux * gaussian(float64(k%5)-s.x, float64(k/5)-s.y)
			total += f

			if i == j {
				own += f
			}
		}
	}

	return own / total
}

func checkNeighbors(t *testing.T, scene []sceneSource, got []neighbor) {
	t.Helper()

	if len(got) != len(scene) {
		t.Fatalf("%d neighbors, want %d", len(got), len(scene))
	}

	star := coord.NewICRS(angle.Deg(scene[0].ra), angle.Deg(scene[0].de))

	for i, s := range scene {
		n := got[i]
		sep := coord.Separation(coord.NewICRS(angle.Deg(s.ra), angle.Deg(s.de)), star).Arcseconds()
		dv := s.v - scene[0].v

		if n.Designation != s.name || n.Star != (i == 0) || n.Target != (i == 1) || math.Abs(n.SeparationArcsec-sep) > 1e-9 ||
			n.V == nil || *n.V != s.v || n.DeltaV == nil || math.Abs(*n.DeltaV-dv) > 1e-12 ||
			n.FluxRatio == nil || math.Abs(*n.FluxRatio-math.Pow(10, -.4*dv)) > 1e-12 {
			t.Errorf("neighbor %d = %+v, want %s, %.4g″, ΔV %g", i, n, s.name, sep, dv)
		}

		if want := n.CentroidChi2 - got[0].CentroidChi2; n.DeltaChi2 != want {
			t.Errorf("neighbor %d Δχ² = %g, want %g", i, n.DeltaChi2, want)
		}
	}
}

// checkSourcePixels: each source is placed where it is at its quarter's
// median exposure time, the star 200 mas a year north of its J2016
// position.
func checkSourcePixels(t *testing.T, scene []sceneSource, quarters []localizeQuarter) {
	t.Helper()

	for _, q := range quarters {
		start, days := sceneQuarters[q.Quarter-1][0], sceneQuarters[q.Quarter-1][1]

		// The median of the kept exposures, the 12th and 13th dropped.
		var times []float64

		for i, tm := 0, start; tm < start+days; i, tm = i+1, tm+1765.464/86400 {
			if i != 11 && i != 12 {
				times = append(times, tm)
			}
		}

		at := median(times)

		for i, s := range scene {
			y := s.y + s.pmDec/3.6e6*(yearsFrom2016(at)-yearsFrom2016(204))/(3.98/3600)
			if p := q.Sources[i].Pixel; q.Sources[i].Designation != s.name || math.Abs(p[0]-s.x) > 1e-4 || math.Abs(p[1]-y) > 1e-4 {
				t.Errorf("quarter %d: %s at %v, want [%.5f %.5f]", q.Quarter, q.Sources[i].Designation, p, s.x, y)
			}
		}
	}
}

// checkDifference: each pixel's depth is the star's 2% of its share of
// the pixel, and it is deepest in the star's own pixel, column 2, row 1.
// Pixel 19, missing from a fifth of the exposures, has none.
func checkDifference(t *testing.T, scene []sceneSource, quarter int, img decodedImage, cycles []int) {
	t.Helper()

	if !slices.Equal(img.Cycles, cycles) {
		t.Errorf("quarter %d: cycles %v, want %v", quarter, img.Cycles, cycles)
	}

	if img.Valid[19] || img.Difference[19] != nil || img.ValidPixels != 19 {
		t.Errorf("quarter %d: pixel 19 valid %v, difference %v, %d valid pixels", quarter, img.Valid[19], img.Difference[19], img.ValidPixels)
	}

	best, deepest := -1, 0.0

	for k := range 19 {
		want := .02 * scene[0].flux * gaussian(float64(k%5)-scene[0].x, float64(k/5)-scene[0].y)
		d, s := *img.Difference[k], *img.Sigma[k]

		if math.Abs(d-want) > 5*s {
			t.Errorf("quarter %d pixel %d: depth %g ± %g, want %g", quarter, k, d, s, want)
		}

		if d > deepest {
			best, deepest = k, d
		}
	}

	if best != 7 {
		t.Errorf("quarter %d: deepest in pixel %d, want 7", quarter, best)
	}
}

func TestLocalizeRefusals(t *testing.T) {
	scene := newScene(t)
	tpf := writeTPF(t, sceneTPF(scene, 1, sceneRows(t, scene, 200, 11.5, 1)))
	path := localizeKBONUS(t, scene)

	run := func(gaia *fakeCone, kbonus string, e ephemeris, tpfs ...string) error {
		return localizeCommand(context.Background(), gaia, nil, kbonus, e, tpfs, &bytes.Buffer{})
	}

	gaia := &fakeCone{targets: gaiaTargets(scene)}
	if err := run(gaia, path, ephemeris{"given", 3.3, 201 + bkjdToBTJD, 24}, tpf); !errors.Is(err, errUsage) {
		t.Errorf("a duration over 0.23 of the period: %v", err)
	}

	if err := run(gaia, writeKBONUS(t, kbonusPrimary(), "BJD - 2454833", kbonusFixture()...), localizeEphemeris, tpf); !errors.Is(err, errKepler) {
		t.Errorf("a product with no position: %v", err)
	}

	other := sceneTPF(scene, 1, sceneRows(t, scene, 200, 11.5, 1))
	other.primary = set(other.primary, "KEPLERID", "5689163")

	if err := run(gaia, path, localizeEphemeris, writeTPF(t, other)); !errors.Is(err, errTPF) || !strings.Contains(err.Error(), "5689163") {
		t.Errorf("another target's pixels: %v", err)
	}

	if err := run(gaia, path, localizeEphemeris, tpf, tpf); !errors.Is(err, errTPF) || !strings.Contains(err.Error(), "twice") {
		t.Errorf("a quarter given twice: %v", err)
	}

	if err := run(gaia, path, localizeEphemeris, filepath.Join(t.TempDir(), "missing.fits")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing target pixel file: %v", err)
	}

	if err := run(&fakeCone{err: errArchiveDown}, path, localizeEphemeris, tpf); !errors.Is(err, errNeighbors) || !errors.Is(err, errArchiveDown) {
		t.Errorf("a failed cone search: %v", err)
	}

	if err := run(&fakeCone{targets: gaiaTargets(scene[1:])}, path, localizeEphemeris, tpf); !errors.Is(err, errNeighbors) ||
		!strings.Contains(err.Error(), "Gaia DR3 2103792461826460288 is not among the 2 sources") {
		t.Errorf("a cone without the star: %v", err)
	}

	// Without a source within 2″ of the target's position no neighbor is
	// the target, and one without a V has no contrast.
	far := gaiaTargets(scene)
	far[1].Coord = coord.NewICRS(angle.Deg(scene[1].ra), angle.Deg(scene[1].de+3./3600))
	far[2].HasVMag = false

	r := runLocalize(t, &fakeCone{targets: far}, path, tpf)
	if slices.ContainsFunc(r.Neighbors, func(n neighbor) bool { return n.Target }) || r.Neighbors[2].V != nil || r.Neighbors[2].DeltaV != nil {
		t.Errorf("neighbors = %+v", r.Neighbors)
	}
}

func TestLocalizeUsage(t *testing.T) {
	if err := command([]string{"localize", "a.fits", "3.3", "x", "3", "b.fits"}); !errors.Is(err, errUsage) || !strings.Contains(err.Error(), `ephemeris value "x"`) {
		t.Errorf("unparsable midpoint: %v", err)
	}

	if err := command([]string{"localize", "a.fits", "3.3", "201", "3"}); !errors.Is(err, errUsage) {
		t.Errorf("no target pixel file: %v", err)
	}

	if err := command([]string{"localize", "-prf"}); !errors.Is(err, errUsage) {
		t.Errorf("-prf without a directory: %v", err)
	}

	if err := command([]string{"localize", "-psf", "dir", "a.fits", "3.3", "201", "3", "b.fits"}); !errors.Is(err, errUsage) {
		t.Errorf("an unknown flag: %v", err)
	}

	missing := filepath.Join(t.TempDir(), "missing.fits")
	if err := command([]string{"localize", missing, "3.3", "201", "3", missing}); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing product: %v", err)
	}

	if err := command([]string{"localize", "-prf", t.TempDir(), missing, "3.3", "201", "3", missing}); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing product with a PRF: %v", err)
	}
}
