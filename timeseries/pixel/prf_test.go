package pixel

import (
	"errors"
	"math"
	"testing"
)

// gaussPRF is a circular Gaussian PRF of the given width on a stamp of rows ×
// columns pixels, integrating to 1, measured within reach pixels of the
// source along each axis and held at that edge beyond it, as FITPACK holds a
// spline at its grid's edge.
type gaussPRF struct {
	rows, columns int
	width, reach  float64
}

func (g gaussPRF) Template(at [2]float64) []float64 {
	out := make([]float64, g.rows*g.columns)

	for r := range g.rows {
		for c := range g.columns {
			dc := min(max(float64(c)-at[0], -g.reach), g.reach)
			dr := min(max(float64(r)-at[1], -g.reach), g.reach)
			out[r*g.columns+c] = math.Exp(-(dc*dc+dr*dr)/(2*g.width*g.width)) / (2 * math.Pi * g.width * g.width)
		}
	}

	return out
}

func (g gaussPRF) Extent() (lo, hi [2]float64) {
	return [2]float64{-g.reach, -g.reach}, [2]float64{g.reach, g.reach}
}

// funcPRF is a PRF made of two functions, for the cases gaussPRF cannot
// show.
type funcPRF struct {
	template func([2]float64) []float64
	lo, hi   [2]float64
}

func (f funcPRF) Template(at [2]float64) []float64 { return f.template(at) }
func (f funcPRF) Extent() (lo, hi [2]float64)      { return f.lo, f.hi }

// The scene is a stamp of 6 × 7 pixels with a PRF of width 0.8 pixel
// reaching 4 pixels, and four sources: one far off, the star the dip is on,
// a target beside it, and one beside the stamp, within the PRF's edge values
// but not its reach.
var (
	scenePRF     = gaussPRF{rows: 6, columns: 7, width: .8, reach: 4}
	sceneSources = [][2]float64{{30, 30}, {2.3, 2.6}, {4.1, 3.2}, {12, 2.6}}
)

// sceneImage is the difference image of a dip of 6 on the star, over a
// constant of 0.05, and the mean image of a star of 500 and a target of the
// given flux, over 40, both with the sources moved by z; pixel 9 is not
// valid.
func sceneImage(z [2]float64, target float64) DifferenceImage {
	ts := scenePRF.Template([2]float64{2.3 + z[0], 2.6 + z[1]})
	tt := scenePRF.Template([2]float64{4.1 + z[0], 3.2 + z[1]})
	img := DifferenceImage{Rows: 6, Columns: 7, Depth: make([]float64, 42), Sigma: make([]float64, 42),
		Mean: make([]float64, 42), PointNoise: make([]float64, 42), Valid: make([]bool, 42)}

	for k := range 42 {
		img.Mean[k], img.PointNoise[k] = 500*ts[k]+target*tt[k]+40, 2
		img.Depth[k], img.Sigma[k], img.Valid[k] = 6*ts[k]+.05, .5, k != 9
	}

	return img
}

// TestFitPRF: on images the PRF makes exactly, the offset is the one they
// were made with, whether the target anchors it or not; the star's fit leaves
// nothing; the target's does not; a source whose PRF reaches no valid pixel
// is not fitted, even one the PRF's edge values would fit; and the free fit
// finds the star.
func TestFitPRF(t *testing.T) {
	z := [2]float64{.21, -.13}

	for _, tc := range []struct {
		name    string
		anchors []int
		flux    float64
	}{{"star and target", []int{1, 2}, 900}, {"the star alone", []int{1}, 0}} {
		img := sceneImage(z, tc.flux)

		f, err := FitPRF(img, scenePRF, sceneSources, tc.anchors)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}

		if math.Abs(f.Offset[0]-z[0]) > 1e-7 || math.Abs(f.Offset[1]-z[1]) > 1e-7 {
			t.Errorf("%s: offset %v, want %v", tc.name, f.Offset, z)
		}

		if len(f.Sources) != len(sceneSources) || f.Sources[0] != nil || f.Sources[3] != nil {
			t.Fatalf("%s: sources %v, the first and last beyond the PRF's reach", tc.name, f.Sources)
		}

		ones := make([]float64, 42)
		for k := range ones {
			ones[k] = 1
		}

		beside := [2]float64{12 + f.Offset[0], 2.6 + f.Offset[1]}
		if _, ok := weightedFit([][]float64{scenePRF.Template(beside), ones}, img.Depth, img.Sigma, img.Valid); !ok {
			t.Errorf("%s: the source beside the stamp cannot be fitted, so its absence does not test the reach", tc.name)
		}

		star := f.Sources[1]
		if star == nil || star.Center != [2]float64{2.3 + f.Offset[0], 2.6 + f.Offset[1]} ||
			math.Abs(star.Amplitude-6) > 1e-7 || star.Chi2 > 1e-10 {
			t.Fatalf("%s: the star's fit %+v, want amplitude 6 and χ² 0 at its corrected place", tc.name, star)
		}

		// The amplitude's error is the first diagonal element of the inverse
		// of the normal matrix of the template and the constant, weighted
		// by Sigma, 0.5 at every valid pixel.
		var n [2][2]float64

		for k, v := range scenePRF.Template(star.Center) {
			if img.Valid[k] {
				n[0][0] += v * v / .25
				n[0][1] += v / .25
				n[1][1] += 1 / .25
			}
		}

		if want := math.Sqrt(n[1][1] / (n[0][0]*n[1][1] - n[0][1]*n[0][1])); math.Abs(star.AmplitudeSigma-want) > 1e-12*want {
			t.Errorf("%s: the star's amplitude error %.15g, want %.15g", tc.name, star.AmplitudeSigma, want)
		}

		if target := f.Sources[2]; target == nil || target.Chi2 < 10 {
			t.Errorf("%s: the target's fit %+v", tc.name, target)
		}

		if f.Free == nil || math.Abs(f.Free.Center[0]-2.3-z[0]) > 1e-6 || math.Abs(f.Free.Center[1]-2.6-z[1]) > 1e-6 ||
			math.Abs(f.Free.Amplitude-6) > 1e-6 {
			t.Errorf("%s: the free fit %+v, want the star", tc.name, f.Free)
		}
	}
}

// TestFitPRFOffsetBound: an offset beyond half a pixel stops at the bound.
func TestFitPRFOffsetBound(t *testing.T) {
	f, err := FitPRF(sceneImage([2]float64{.8, -.13}, 900), scenePRF, sceneSources, []int{1, 2})
	if err != nil || f.Offset[0] != .5 || math.Abs(f.Offset[1]) >= .5 {
		t.Errorf("an offset of 0.8 column: %v (%v), want 0.5 columns", f.Offset, err)
	}
}

// TestFitPRFWeightsTheMeanByPointNoise: on a mean image with noise and a
// point noise that differs from pixel to pixel, the offset minimizes the χ²
// weighted by PointNoise: a step of 10⁻³ pixel either way along either axis
// raises it.
func TestFitPRFWeightsTheMeanByPointNoise(t *testing.T) {
	img := sceneImage([2]float64{.21, -.13}, 900)
	for k := range img.Mean {
		img.Mean[k] += 3 * math.Sin(1.7*float64(k))
		img.PointNoise[k] = 2 + 38*float64(k%2)
	}

	f, err := FitPRF(img, scenePRF, sceneSources, []int{1, 2})
	if err != nil {
		t.Fatal(err)
	}

	ones := make([]float64, 42)
	for k := range ones {
		ones[k] = 1
	}

	chi2 := func(z [2]float64) float64 {
		star := scenePRF.Template([2]float64{2.3 + z[0], 2.6 + z[1]})
		target := scenePRF.Template([2]float64{4.1 + z[0], 3.2 + z[1]})

		fit, ok := weightedFit([][]float64{star, target, ones}, img.Mean, img.PointNoise, img.Valid)
		if !ok {
			t.Fatalf("the mean cannot be fitted at %v", z)
		}

		return fit.chi2
	}

	at := chi2(f.Offset)

	for _, d := range [][2]float64{{1e-3, 0}, {-1e-3, 0}, {0, 1e-3}, {0, -1e-3}} {
		if c := chi2([2]float64{f.Offset[0] + d[0], f.Offset[1] + d[1]}); c <= at {
			t.Errorf("χ² %.12g at the offset %v, and %.12g a step %v from it", at, f.Offset, c, d)
		}
	}
}

// TestFitPRFFreeBounds: the free fit ranges one and a half pixels beyond
// the stamp's edges, column and row −2 to Columns + 1 and Rows + 1, and stops
// at those bounds for a dip beyond them.
func TestFitPRFFreeBounds(t *testing.T) {
	for _, tc := range []struct {
		name      string
		star, dip [2]float64
		axis      int
		want      float64
	}{
		{"past the last column", [2]float64{6.4, 2.6}, [2]float64{8.6, 2.6}, 0, 8},
		{"before the first column", [2]float64{.4, 2.6}, [2]float64{-2.6, 2.6}, 0, -2},
		{"past the last row", [2]float64{3, 4.4}, [2]float64{3, 7.6}, 1, 7},
		{"before the first row", [2]float64{3, .4}, [2]float64{3, -2.6}, 1, -2},
	} {
		ts, td := scenePRF.Template(tc.star), scenePRF.Template(tc.dip)
		img := DifferenceImage{Rows: 6, Columns: 7, Depth: make([]float64, 42), Sigma: make([]float64, 42),
			Mean: make([]float64, 42), PointNoise: make([]float64, 42), Valid: make([]bool, 42)}

		for k := range 42 {
			img.Mean[k], img.PointNoise[k] = 500*ts[k]+40, 2
			img.Depth[k], img.Sigma[k], img.Valid[k] = 6*td[k]+.05, .5, true
		}

		f, err := FitPRF(img, scenePRF, [][2]float64{tc.star}, []int{0})
		if err != nil || f.Free == nil || f.Free.Center[tc.axis] != tc.want {
			t.Errorf("%s: the free fit %+v (%v), want it held at %v", tc.name, f.Free, err, tc.want)
		}
	}
}

// TestFitPRFFailures: a source whose template fails, by its length or by
// its independence from the constant, is not fitted, and neither stops the
// rest; an anchor whose template fails leaves no offset.
func TestFitPRFFailures(t *testing.T) {
	lo, hi := scenePRF.Extent()
	failing := funcPRF{lo: lo, hi: hi, template: func(at [2]float64) []float64 {
		switch {
		case at[0] > 5.5:
			return nil
		case at[1] > 4.5:
			return make([]float64, 42)
		default:
			return scenePRF.Template(at)
		}
	}}

	sources := [][2]float64{{2.3, 2.6}, {6.2, 2.6}, {3, 4.8}}

	f, err := FitPRF(sceneImage([2]float64{}, 0), failing, sources, []int{0})
	if err != nil {
		t.Fatal(err)
	}

	if f.Sources[0] == nil || f.Sources[1] != nil || f.Sources[2] != nil || f.Free == nil {
		t.Errorf("sources %v, free %v: want only the star and the free fit", f.Sources, f.Free)
	}

	if _, err := FitPRF(sceneImage([2]float64{}, 0), failing, sources, []int{0, 1}); !errors.Is(err, ErrNotMeasured) {
		t.Errorf("an anchor whose template fails: %v, want ErrNotMeasured", err)
	}
}

// TestFitPRFRefusals: each case is refused for its own reason, logged here.
func TestFitPRFRefusals(t *testing.T) {
	type input struct {
		img     DifferenceImage
		prf     PRF
		sources [][2]float64
		anchors []int
	}

	lo, hi := scenePRF.Extent()
	constant := funcPRF{lo: lo, hi: hi, template: func([2]float64) []float64 {
		out := make([]float64, 42)
		for k := range out {
			out[k] = .1
		}

		return out
	}}

	for _, tc := range []struct {
		name   string
		change func(*input)
		want   error
	}{
		{"no PRF", func(in *input) { in.prf = nil }, ErrInvalidInput},
		{"no rows", func(in *input) { in.img.Rows = 0 }, ErrInvalidInput},
		{"a short depth", func(in *input) { in.img.Depth = in.img.Depth[:41] }, ErrInvalidInput},
		{"a short flag list", func(in *input) { in.img.Valid = in.img.Valid[:41] }, ErrInvalidInput},
		{"a NaN depth", func(in *input) { in.img.Depth[3] = math.NaN() }, ErrInvalidInput},
		{"a NaN mean", func(in *input) { in.img.Mean[3] = math.NaN() }, ErrInvalidInput},
		{"a zero error", func(in *input) { in.img.Sigma[3] = 0 }, ErrInvalidInput},
		{"an infinite error", func(in *input) { in.img.Sigma[3] = math.Inf(1) }, ErrInvalidInput},
		{"a NaN point noise", func(in *input) { in.img.PointNoise[3] = math.NaN() }, ErrInvalidInput},
		{"an infinite point noise", func(in *input) { in.img.PointNoise[3] = math.Inf(1) }, ErrInvalidInput},
		{"a NaN source", func(in *input) { in.sources[0][1] = math.NaN() }, ErrInvalidInput},
		{"no anchor", func(in *input) { in.anchors = nil }, ErrInvalidInput},
		{"a negative anchor", func(in *input) { in.anchors = []int{-1} }, ErrInvalidInput},
		{"an anchor past the sources", func(in *input) { in.anchors = []int{4} }, ErrInvalidInput},
		{"an anchor given twice", func(in *input) { in.anchors = []int{1, 1} }, ErrInvalidInput},
		{"a short template", func(in *input) {
			in.prf = funcPRF{lo: lo, hi: hi, template: func([2]float64) []float64 { return make([]float64, 41) }}
		}, ErrInvalidInput},
		{"a NaN extent", func(in *input) {
			in.prf = funcPRF{lo: [2]float64{math.NaN(), -4}, hi: hi, template: scenePRF.Template}
		}, ErrInvalidInput},
		{"a reversed extent", func(in *input) { in.prf = funcPRF{lo: hi, hi: lo, template: scenePRF.Template} }, ErrInvalidInput},
		{"no valid pixel", func(in *input) { in.img.Valid = make([]bool, 42) }, ErrNotMeasured},
		{"a template the constant holds", func(in *input) { in.prf = constant }, ErrNotMeasured},
	} {
		in := input{img: sceneImage([2]float64{}, 900), prf: scenePRF, anchors: []int{1, 2},
			sources: [][2]float64{{30, 30}, {2.3, 2.6}, {4.1, 3.2}, {12, 2.6}}}
		tc.change(&in)

		_, err := FitPRF(in.img, in.prf, in.sources, in.anchors)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, err, tc.want)
		}

		t.Logf("%s: %v", tc.name, err)
	}
}

// TestFreeFit: the free fit finds the minimum, and is nil when it fails at
// the start or only in its last evaluation, at the minimum found.
func TestFreeFit(t *testing.T) {
	calls, failAt := 0, 0
	fitAt := func(at [2]float64) (*PositionFit, []float64, bool) {
		calls++
		if calls == failAt {
			return nil, nil, false
		}

		return &PositionFit{Center: at}, []float64{at[0] - 1, 2 * (at[1] + .5)}, true
	}

	lo, hi := [2]float64{-2, -2}, [2]float64{3, 3}

	fit := freeFit(fitAt, [2]float64{}, lo, hi)
	if fit == nil || math.Abs(fit.Center[0]-1) > 1e-9 || math.Abs(fit.Center[1]+.5) > 1e-9 {
		t.Fatalf("the free fit %+v, want its center at 1, −0.5", fit)
	}

	last := calls

	for _, n := range []int{1, last} {
		calls, failAt = 0, n
		if fit := freeFit(fitAt, [2]float64{}, lo, hi); fit != nil || calls != n {
			t.Errorf("an evaluation failing at call %d of %d: %+v after %d calls", n, last, fit, calls)
		}
	}
}

// TestReaches: a valid pixel's center at the extent's edge is reached, one
// just beyond is not, and an invalid pixel never is.
func TestReaches(t *testing.T) {
	img := DifferenceImage{Rows: 2, Columns: 3, Valid: []bool{true, true, true, false, false, false}}
	lo, hi := [2]float64{-1, -.5}, [2]float64{1, 1}

	for _, tc := range []struct {
		at   [2]float64
		want bool
	}{
		{[2]float64{3, 0}, true}, // pixel 2 alone, on lo's column edge
		{[2]float64{3.0001, 0}, false},
		{[2]float64{-1, 0}, true}, // pixel 0 alone, on hi's column edge
		{[2]float64{-1.0001, 0}, false},
		{[2]float64{1, -1}, true}, // row 0, on hi's row edge
		{[2]float64{1, -1.0001}, false},
		{[2]float64{1, .5}, true}, // row 0, on lo's row edge; row 1 is not valid
		{[2]float64{1, .5001}, false},
	} {
		if got := img.reaches(tc.at, lo, hi); got != tc.want {
			t.Errorf("a source at %v: reaches %v, want %v", tc.at, got, tc.want)
		}
	}
}
