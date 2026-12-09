package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"testing"
)

// invert3 inverts a 3×3 matrix by its cofactors, refusing a singular one: the
// normal equations' solution TestWeightedFit checks the QR fit against.
func invert3(m [3][3]float64) ([3][3]float64, bool) {
	var inv [3][3]float64

	for i := range 3 {
		for j := range 3 {
			a, b := (j+1)%3, (j+2)%3
			c, d := (i+1)%3, (i+2)%3
			inv[i][j] = m[a][c]*m[b][d] - m[a][d]*m[b][c]
		}
	}

	det := m[0][0]*inv[0][0] + m[0][1]*inv[1][0] + m[0][2]*inv[2][0]
	if det == 0 || !finite(det) {
		return inv, false
	}

	for i := range 3 {
		for j := range 3 {
			inv[i][j] /= det
		}
	}

	return inv, true
}

func TestInvert3(t *testing.T) {
	m := [3][3]float64{{4, 7, 2}, {3, 6, 1}, {2, 5, 3}}

	inv, ok := invert3(m)
	if !ok {
		t.Fatal("a regular matrix was refused")
	}

	for i := range 3 {
		for j := range 3 {
			var s float64
			for k := range 3 {
				s += m[i][k] * inv[k][j]
			}

			want := 0.
			if i == j {
				want = 1
			}

			if math.Abs(s-want) > 1e-12 {
				t.Errorf("(M M⁻¹)[%d][%d] = %v, want %v", i, j, s, want)
			}
		}
	}

	if _, ok := invert3([3][3]float64{{1, 2, 3}, {2, 4, 6}, {1, 1, 1}}); ok {
		t.Error("a singular matrix was inverted")
	}
}

// TestWeightedFit: the QR fit is the weighted normal equations' solution,
// over the valid rows only, with their inverse for the covariance and the
// residuals as (model − data)/σ.
func TestWeightedFit(t *testing.T) {
	a := []float64{.1, .4, .35, .9, .2, .7, .05}
	b := []float64{1, -2, .5, 3, 0, 1.5, 9}
	data := []float64{2.1, -1.3, 1.7, 5.2, .4, 3.3, 100}
	sigma := []float64{.5, 1, 2, .7, 1.1, .9, 1}
	valid := []bool{true, true, true, true, true, true, false}
	ones := []float64{1, 1, 1, 1, 1, 1, 1}

	fit, ok := weightedFit([][]float64{a, b, ones}, data, sigma, valid)
	if !ok {
		t.Fatal("refused")
	}

	var normal [3][3]float64

	var rhs [3]float64

	for k := range 6 {
		w := 1 / (sigma[k] * sigma[k])
		x := [3]float64{a[k], b[k], 1}

		for i := range 3 {
			rhs[i] += w * x[i] * data[k]
			for j := range 3 {
				normal[i][j] += w * x[i] * x[j]
			}
		}
	}

	cov, _ := invert3(normal)

	var chi2 float64

	for i := range 3 {
		var beta float64
		for j := range 3 {
			beta += cov[i][j] * rhs[j]

			if math.Abs(fit.cov[i][j]-cov[i][j]) > 1e-12*math.Abs(cov[i][i]) {
				t.Errorf("cov[%d][%d] = %.15g, want %.15g", i, j, fit.cov[i][j], cov[i][j])
			}
		}

		if math.Abs(fit.beta[i]-beta) > 1e-12*max(1, math.Abs(beta)) {
			t.Errorf("beta[%d] = %.15g, want %.15g", i, fit.beta[i], beta)
		}
	}

	for k := range 6 {
		model := fit.beta[0]*a[k] + fit.beta[1]*b[k] + fit.beta[2]
		if want := (model - data[k]) / sigma[k]; math.Abs(fit.residuals[k]-want) > 1e-12 {
			t.Errorf("residual %d = %.15g, want %.15g", k, fit.residuals[k], want)
		}

		chi2 += fit.residuals[k] * fit.residuals[k]
	}

	if len(fit.residuals) != 6 || math.Abs(fit.chi2-chi2) > 1e-12*chi2 {
		t.Errorf("χ² = %v over %d residuals, want %v over 6", fit.chi2, len(fit.residuals), chi2)
	}

	for _, tc := range []struct {
		name    string
		columns [][]float64
		valid   []bool
	}{
		{"two rows for three columns", [][]float64{a, b, ones}, []bool{true, false, false, true, false, false, false}},
		{"proportional columns", [][]float64{a, {.2, .8, .7, 1.8, .4, 1.4, .1}, ones}, valid},
		{"a zero column", [][]float64{a, make([]float64, 7), ones}, valid},
	} {
		if _, ok := weightedFit(tc.columns, data, sigma, tc.valid); ok {
			t.Errorf("%s: fitted", tc.name)
		}
	}
}

// TestMinimize2: the minimum is found from afar on a curved valley, and on
// a bound, of one parameter or both, where the gradient pushes outward; a
// start outside the box is held to it, and an f that cannot be evaluated at
// the start is refused.
func TestMinimize2(t *testing.T) {
	wide := [2][2]float64{{-5, -5}, {5, 5}}
	half := [2][2]float64{{-.5, -.5}, {.5, .5}}

	for _, tc := range []struct {
		name   string
		f      func(x [2]float64) []float64
		start  [2]float64
		box    [2][2]float64
		want   [2]float64
		within float64
	}{
		{"Rosenbrock's valley", func(x [2]float64) []float64 { return []float64{10 * (x[1] - x[0]*x[0]), 1 - x[0]} },
			[2]float64{-1.2, 1}, wide, [2]float64{1, 1}, 1e-8},
		{"both bounds", func(x [2]float64) []float64 { return []float64{x[0] - 2, x[1] + 1} },
			[2]float64{}, half, [2]float64{.5, -.5}, 0},
		{"one bound", func(x [2]float64) []float64 { return []float64{x[0] - 2, x[1] - .1, x[0] * x[1]} },
			[2]float64{}, half, [2]float64{.5, .08}, 1e-10},
		{"a start outside", func(x [2]float64) []float64 { return []float64{x[0] + x[1], x[0] - x[1]} },
			[2]float64{3, -4}, half, [2]float64{}, 1e-10},
		{"a narrow valley across a bound", func(x [2]float64) []float64 { return []float64{x[0] - 2, (x[1] - 3*x[0]) / .001} },
			[2]float64{}, [2][2]float64{{-.5, -5}, {.5, 5}}, [2]float64{.5, 1.5}, 1e-10},
	} {
		got, ok := minimize2(func(x [2]float64) ([]float64, bool) { return tc.f(x), true }, tc.start, tc.box[0], tc.box[1])
		if !ok || math.Abs(got[0]-tc.want[0]) > tc.within || math.Abs(got[1]-tc.want[1]) > tc.within {
			t.Errorf("%s: %v (ok %v), want %v", tc.name, got, ok, tc.want)
		}
	}

	if _, ok := minimize2(func([2]float64) ([]float64, bool) { return nil, false }, [2]float64{}, half[0], half[1]); ok {
		t.Error("an f that cannot be evaluated was minimized")
	}
}

// gaussianFixture is a PRF file whose five images are the localize scene's
// PSF, a Gaussian of width 0.8 pixel, on a grid 0.1 pixel apart reaching 4
// pixels each way.
func gaussianFixture() prfFixture {
	return newPRFFixture(81, 81, [2]float64{.1, .1}, func(_ int, u, v float64) float64 { return gaussian(v, u) })
}

// TestPRFQuarterOfRecoversTheSources: on images the PRF makes exactly, the
// offset is the one the median image was made with, the star's fit leaves
// nothing, the target's does not, a source whose PRF reaches no valid pixel
// is not fitted, even one the PRF's edge values beyond its grid would fit,
// and the free fit finds the star; an offset beyond half a pixel stops at
// the bound.
func TestPRFQuarterOfRecoversTheSources(t *testing.T) {
	p, err := fixtureCalibration(gaussianFixture(), [2]float64{.1, .1}).forStamp(
		targetPixels{CCDColumn: 257, CCDRow: 340, Columns: 7, Rows: 6})
	if err != nil {
		t.Fatal(err)
	}

	sources := []sourcePixel{{"far", [2]float64{30, 30}}, {"star", [2]float64{2.3, 2.6}}, {"target", [2]float64{4.1, 3.2}},
		{"beside", [2]float64{12, 2.6}}}

	scene := func(z [2]float64, target float64) differenceImage {
		ts := p.template(2.3+z[0], 2.6+z[1])
		tt := p.template(4.1+z[0], 3.2+z[1])
		img := differenceImage{Mean: make(pixelValues, 42), PointNoise: make(pixelValues, 42), Difference: make(pixelValues, 42), Sigma: make(pixelValues, 42),
			Valid: make([]bool, 42)}

		for k := range 42 {
			img.Mean[k], img.PointNoise[k] = 500*ts[k]+target*tt[k]+40, 2
			img.Difference[k], img.Sigma[k], img.Valid[k] = 6*ts[k]+.05, .5, k != 9
		}

		return img
	}

	z := [2]float64{.21, -.13}

	for _, tc := range []struct {
		name   string
		target int
		flux   float64
	}{{"star and target", 2, 900}, {"no target", -1, 0}, {"the star the target", 1, 0}} {
		q, ok := prfQuarterOf(p, scene(z, tc.flux), sources, 1, tc.target)
		if !ok {
			t.Fatalf("%s: refused", tc.name)
		}

		if math.Abs(q.Offset[0]-z[0]) > 1e-7 || math.Abs(q.Offset[1]-z[1]) > 1e-7 {
			t.Errorf("%s: offset %v, want %v", tc.name, q.Offset, z)
		}

		for _, i := range []int{0, 3} {
			if q.Sources[i].Fit != nil || q.Sources[i].Designation != sources[i].Designation {
				t.Errorf("%s: %+v, beyond the PRF's reach", tc.name, q.Sources[i])
			}
		}

		if s := q.Sources[1].Fit; s == nil || math.Abs(s.Amplitude-6) > 1e-7 || s.Chi2 > 1e-10 || s.AmplitudeError <= 0 {
			t.Errorf("%s: the star's fit %+v, want amplitude 6 and χ² 0", tc.name, s)
		}

		if s := q.Sources[2].Fit; s == nil || s.Chi2 < 10 {
			t.Errorf("%s: the target's fit %+v", tc.name, s)
		}

		if q.Free == nil || math.Abs(q.Free.Center[0]-2.3-z[0]) > 1e-6 || math.Abs(q.Free.Center[1]-2.6-z[1]) > 1e-6 ||
			math.Hypot(q.Free.FromStar[0], q.Free.FromStar[1]) > 1e-6 || math.Abs(q.Free.Fit.Amplitude-6) > 1e-6 {
			t.Errorf("%s: free fit %+v", tc.name, q.Free)
		}
	}

	q, ok := prfQuarterOf(p, scene([2]float64{.8, -.13}, 900), sources, 1, 2)
	if !ok || q.Offset[0] != .5 || math.Abs(q.Offset[1]) >= .5 {
		t.Errorf("an offset of 0.8 column: %v (ok %v), want 0.5 columns", q.Offset, ok)
	}
}

// TestScorePRF: a neighbor's PRF χ² sums the quarters the PRF was fitted in
// and is absent where one of them did not fit it; the deltas are from the
// star, wherever it is in the list; without a fitted quarter there are none.
func TestScorePRF(t *testing.T) {
	fit := func(chi2 float64) *prfFit { return &prfFit{Chi2: chi2} }
	r := localizeReport{
		Neighbors: []neighbor{{Designation: "a"}, {Designation: "star", Star: true}, {Designation: "c"}},
		Quarters: []localizeQuarter{
			{PRF: &prfQuarter{Sources: []prfSource{{"a", fit(30)}, {"star", fit(10)}, {"c", fit(50)}}}},
			{},
			{PRF: &prfQuarter{Sources: []prfSource{{"a", fit(31)}, {"star", fit(12)}, {"c", nil}}}},
		},
	}

	r.score()

	want := []struct{ chi2, delta *float64 }{{new(61.0), new(39.0)}, {new(22.0), new(0.0)}, {nil, nil}}

	for i, n := range r.Neighbors {
		if !samePtr(n.PRFChi2, want[i].chi2) || !samePtr(n.PRFDeltaChi2, want[i].delta) {
			t.Errorf("%s: χ² %v Δχ² %v", n.Designation, deref(n.PRFChi2), deref(n.PRFDeltaChi2))
		}
	}

	r = localizeReport{Neighbors: []neighbor{{Designation: "star", Star: true}}, Quarters: []localizeQuarter{{}}}
	r.score()

	if r.Neighbors[0].PRFChi2 != nil || r.Neighbors[0].PRFDeltaChi2 != nil {
		t.Errorf("no PRF quarter: %v %v", deref(r.Neighbors[0].PRFChi2), deref(r.Neighbors[0].PRFDeltaChi2))
	}
}

func samePtr(a, b *float64) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }

func deref(p *float64) any {
	if p == nil {
		return nil
	}

	return *p
}

// TestLocalizeFitsThePRF: given the scene's own PSF as the PRF, every
// quarter with a difference image is fitted from module 3's output 2 file:
// the stamp's WCS needs almost no offset, the star's PRF fits the dip of
// 2% of its 4000 e⁻/s, the target's fits it far worse, and the free fit
// lands on the star. Without the file the command fails.
func TestLocalizeFitsThePRF(t *testing.T) {
	scene := newScene(t)
	gaia := &fakeCone{targets: gaiaTargets(scene)}
	tpfs := []string{
		writeTPF(t, sceneTPF(scene, 1, sceneRows(t, scene, sceneQuarters[0][0], sceneQuarters[0][1], 1))),
		writeTPF(t, sceneTPF(scene, 2, sceneRows(t, scene, sceneQuarters[1][0], sceneQuarters[1][1], 2))),
	}
	kbonus := localizeKBONUS(t, scene)

	dir := t.TempDir()
	writePRF(t, dir, gaussianFixture(), false)

	var out bytes.Buffer
	if err := localizeCommand(context.Background(), gaia, newPRFLibrary(dir), kbonus, localizeEphemeris, tpfs, &out); err != nil {
		t.Fatal(err)
	}

	var r localizeReport
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatal(err)
	}

	for _, q := range r.Quarters {
		p := q.PRF
		if p == nil || p.File != "kplr03.2_2011265_prf.fits" || len(p.Sources) != len(scene) {
			t.Fatalf("quarter %d: %+v", q.Quarter, p)
		}

		if math.Abs(p.Offset[0]) > .05 || math.Abs(p.Offset[1]) > .05 {
			t.Errorf("quarter %d: offset %v", q.Quarter, p.Offset)
		}

		if s := p.Sources[0].Fit; s == nil || math.Abs(s.Amplitude-80) > 4*s.AmplitudeError {
			t.Errorf("quarter %d: the star's fit %+v, want an amplitude of 80", q.Quarter, s)
		}

		if p.Free == nil || math.Hypot(p.Free.FromStar[0], p.Free.FromStar[1]) > .1 {
			t.Errorf("quarter %d: the free fit %+v", q.Quarter, p.Free)
		}
	}

	if star, target := r.Neighbors[0], r.Neighbors[1]; star.PRFDeltaChi2 == nil || *star.PRFDeltaChi2 != 0 ||
		target.PRFDeltaChi2 == nil || *target.PRFDeltaChi2 < 100 {
		t.Errorf("the star's Δχ² %v, the target's %v", deref(star.PRFDeltaChi2), deref(target.PRFDeltaChi2))
	}

	err := localizeCommand(context.Background(), gaia, newPRFLibrary(t.TempDir()), kbonus, localizeEphemeris, tpfs, &out)
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("no PRF file: %v", err)
	}
}
