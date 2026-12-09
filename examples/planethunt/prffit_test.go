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

// gaussianFixture is a PRF file whose five images are the localize scene's
// PSF, a Gaussian of width 0.8 pixel, on a grid 0.1 pixel apart reaching 4
// pixels each way.
func gaussianFixture() prfFixture {
	return newPRFFixture(81, 81, [2]float64{.1, .1}, func(_ int, u, v float64) float64 { return gaussian(v, u) })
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
