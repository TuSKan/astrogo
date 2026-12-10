package main

import (
	"strings"
	"testing"

	"github.com/TuSKan/astrogo/timeseries/pixel"
	"github.com/TuSKan/astrogo/timeseries/vet"
)

func TestQuarterList(t *testing.T) {
	for _, tc := range []struct {
		quarters []int
		want     string
	}{
		{nil, "none"},
		{[]int{7}, "7"},
		{[]int{2, 3}, "2-3"},
		{[]int{16, 1, 2, 3, 4, 6, 7, 8, 10, 11, 12, 14, 15}, "1-4, 6-8, 10-12, 14-16"},
		{[]int{1, 3, 5}, "1, 3, 5"},
	} {
		if got := quarterList(tc.quarters); got != tc.want {
			t.Errorf("quarterList(%v) = %q, want %q", tc.quarters, got, tc.want)
		}
	}

	qs := []int{3, 1, 2}
	if quarterList(qs); qs[0] != 3 {
		t.Errorf("quarterList sorted its input: %v", qs)
	}
}

func TestRejected(t *testing.T) {
	if got := rejected(nil); got != "" {
		t.Errorf("no rejections: %q", got)
	}

	rs := []rejection{{1, 1, rejectQuality}, {1, 2, rejectFlux}, {2, 1, rejectQuality}, {2, 5, rejectQuality}}
	if got, want := rejected(rs), "; rejected 3 for a quality flag, 1 for an invalid flux"; got != want {
		t.Errorf("rejected = %q, want %q", got, want)
	}
}

func TestDeepestHolds(t *testing.T) {
	// Pixel 4, column 1 of row 1 on a 3-column stamp, is the deepest valid
	// one; pixel 5 is deeper but not valid.
	d := pixel.DifferenceImage{Rows: 2, Columns: 3, Depth: []float64{1, 2, 3, 0, 9, 99}, Valid: []bool{true, true, true, true, true, false}}
	star, target, other := neighbor{Star: true}, neighbor{Target: true}, neighbor{}

	for _, tc := range []struct {
		name      string
		places    []sourcePixel
		neighbors []neighbor
		want      string
	}{
		{"the star", []sourcePixel{{Pixel: [2]float64{.6, 1.4}}}, []neighbor{star}, "the star"},
		{"the star over the target", []sourcePixel{{Pixel: [2]float64{1, 1}}, {Pixel: [2]float64{1.2, .8}}}, []neighbor{target, star}, "the star"},
		{"the target over another", []sourcePixel{{Pixel: [2]float64{1, 1}}, {Pixel: [2]float64{1, 1}}}, []neighbor{other, target}, "the target"},
		{"another source", []sourcePixel{{Pixel: [2]float64{0, 0}}, {Pixel: [2]float64{1.4, 1.4}}}, []neighbor{star, other}, "another source"},
		{"no source", []sourcePixel{{Pixel: [2]float64{1.6, 1}}}, []neighbor{star}, "no source"},
	} {
		if got := deepestHolds(d, tc.places, tc.neighbors); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}

	if got := deepestHolds(pixel.DifferenceImage{Rows: 1, Columns: 1, Depth: []float64{1}, Valid: []bool{false}}, nil, nil); got != "-" {
		t.Errorf("no valid pixel: %q, want -", got)
	}
}

func TestCombinedAndControls(t *testing.T) {
	if got := combined(nil, true); got != "no events" {
		t.Errorf("nil combination: %q", got)
	}

	c := &vet.Combined{Events: 22, Depth: 1.9289e-3, Sigma: 1.587e-4, WhiteSigma: 1.295e-4, ClusterSigma: 1.587e-4, SNR: 12.16}
	if got, want := combined(c, true), "22 events, depth 1928.9 ± 158.7 ppm, SNR 12.2 (white error 129.5, cluster error 158.7)"; got != want {
		t.Errorf("combined = %q, want %q", got, want)
	}

	if got, want := combined(c, false), "22 events, depth 1928.9 ± 158.7 ppm, SNR 12.2"; got != want {
		t.Errorf("combined without errors = %q, want %q", got, want)
	}

	scatter, over, rank := 8.56e-5, 25.3, 1./21
	measured := vet.PhaseControls{Offsets: 20, DepthScatter: &scatter, DepthOverScatter: &over, Rank: &rank, Measurements: make([]vet.PhaseControl, 20)}

	if got, want := controls(measured), "20 phase controls of 20 offsets: scatter 85.6 ppm, depth 25.3 times it, rank 1/21"; got != want {
		t.Errorf("controls = %q, want %q", got, want)
	}

	if got, want := controls(vet.PhaseControls{Offsets: 16, Measurements: make([]vet.PhaseControl, 4)}), "4 phase controls of 16 offsets"; got != want {
		t.Errorf("unranked controls = %q, want %q", got, want)
	}
}

func TestRowfTrimsTrailingBlanks(t *testing.T) {
	var b strings.Builder

	rowf(&b, "  %4d  %s", 1, "")
	rowf(&b, "%s", "x")

	if got := b.String(); got != "     1\nx\n" {
		t.Errorf("rows %q", got)
	}
}
