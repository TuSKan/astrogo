package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/TuSKan/astrogo/timeseries/vet"
)

func TestDepthRatioOf(t *testing.T) {
	psf, aperture := &vet.Combined{Depth: 1, Sigma: .2}, &vet.Combined{Depth: .5, Sigma: .1}

	if r := depthRatioOf(aperture, psf); r == nil || r.Ratio != .5 || math.Abs(r.Sigma-math.Sqrt(.02)) > 1e-15 {
		t.Errorf("ratio %+v, want 0.5 ± hypot(0.1, 0.5 × 0.2)", r)
	}

	if r := depthRatioOf(&vet.Combined{Depth: 0, Sigma: .1}, psf); r == nil || r.Ratio != 0 || math.Abs(r.Sigma-.1) > 1e-15 {
		t.Errorf("a flat aperture: %+v, want 0 ± 0.1", r)
	}

	for _, tc := range [][2]*vet.Combined{{nil, psf}, {aperture, nil}, {aperture, {Depth: 0, Sigma: 1}}} {
		if r := depthRatioOf(tc[0], tc[1]); r != nil {
			t.Errorf("ratio of %+v to %+v = %+v, want none", tc[0], tc[1], r)
		}
	}
}

// vetTables is eight 8-day quarters, two of each season, holding a 3-hour
// dip every 3.3 days, 1% deep on odd cycles and even deep on even ones, and
// a secondary eclipse at phase 0.5. The PSF flux is the star's alone; the
// aperture holds 0.91 of it, its FLFRCSAP, beside half as much again from
// other stars, so an on-target dip is 0.91/1.41 as deep there.
func vetTables(even, secondary float64, seed uint64) []kbonusTable {
	rng := rand.New(rand.NewPCG(seed, 7))
	exposure := 1765.464 / 86400
	tables := make([]kbonusTable, 0, 8)

	for q := range 8 {
		start := 200 + 9*float64(q)
		table := kbonusTable{name: fmt.Sprintf("LIGHTCURVE_Q%d", q+1), cards: quarterCards(q + 1)}
		scale := 1000 * float64(q%3+1)

		for i, tm := 0, start; tm < start+8; i, tm = i+1, tm+exposure {
			depth := even
			if int(math.Round((tm-201)/3.3))&1 == 1 {
				depth = .01
			}

			dip := depth*boxFraction(math.Remainder(tm-201, 3.3), 3./24) +
				secondary*boxFraction(math.Remainder(tm-201-1.65, 3.3), 3./24)

			table.rows = append(table.rows, kbonusRow{Time: tm, Cadence: int32(10000*(q+1) + i),
				Flux: scale * (1 - dip + 1e-3*rng.NormFloat64()), FluxErr: scale * 1e-3,
				SAPFlux: scale * (.91*(1-dip) + .5 + 1e-3*rng.NormFloat64()), SAPErr: scale * 1e-3})
		}

		tables = append(tables, table)
	}

	return tables
}

func runVet(t *testing.T, path string, e ephemeris) vetReport {
	t.Helper()

	var out bytes.Buffer
	if err := vetCommand(path, e, &out); err != nil {
		t.Fatal(err)
	}

	var r vetReport
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatal(err)
	}

	return r
}

func TestVetCommand(t *testing.T) {
	e := ephemeris{"given", 3.3, 201 + bkjdToBTJD, 3}
	onTarget := .91 / 1.41

	planet := runVet(t, writeKBONUS(t, kbonusPrimary(), "BJD - 2454833", vetTables(.01, 0, 11)...), e)

	if !slices.Equal(planet.UsableQuarters, []int{1, 2, 3, 4, 5, 6, 7, 8}) || len(planet.Extractions) != 2 ||
		planet.Extractions[0].Extraction != "PSF" || planet.Extractions[1].Extraction != "aperture" {
		t.Fatalf("usable %v, extractions %d", planet.UsableQuarters, len(planet.Extractions))
	}

	psf := planet.Extractions[0]
	if p := psf.Primary; p == nil || math.Abs(p.Depth-.01) > 4*p.Sigma || p.Events < 15 {
		t.Errorf("PSF primary %+v, want 1%% deep over the eight quarters' transits", p)
	}

	if len(psf.Flags) != 0 || psf.OddEvenSigma == nil || *psf.OddEvenSigma > 3 || psf.Secondary == nil || math.Abs(psf.Secondary.SNR) > 3 {
		t.Errorf("PSF flags %q, odd/even %v σ, secondary %+v: want a clean planet-like signal", psf.Flags, psf.OddEvenSigma, psf.Secondary)
	}

	// 2D/P = 0.076 sets the guard, so 16 of the 24 offsets are tried. None
	// is as deep as the transit.
	c := psf.Controls
	if c.Offsets != 16 || len(c.Measurements) < 10 || c.Rank == nil || *c.Rank != 1/float64(1+len(c.Measurements)) || c.DepthOverScatter == nil || *c.DepthOverScatter < 10 {
		t.Errorf("controls: %d offsets, %d measured, rank %v, depth over scatter %v", c.Offsets, len(c.Measurements), c.Rank, c.DepthOverScatter)
	}

	for _, m := range c.Measurements {
		if g := max(.06, 2*3./24/3.3); math.Min(m.Phase, 1-m.Phase) <= g || math.Abs(m.Phase-.5) <= g || m.Events < 3 {
			t.Errorf("control %+v inside the guard or under three events", m)
		}
	}

	if r := planet.ApertureToPSF; r == nil || math.Abs(r.Ratio-onTarget) > 4*r.Sigma {
		t.Errorf("aperture to PSF %+v, want %g, an on-target dip", r, onTarget)
	}

	if len(planet.Quarters) != 8 {
		t.Fatalf("%d quarters compared, want 8", len(planet.Quarters))
	}

	for i, q := range planet.Quarters {
		if q.Quarter != i+1 || q.Season != (i+3)%4 || math.Abs(q.OnTargetRatio-onTarget) > .01 {
			t.Errorf("quarter %+v, want quarter %d, season %d, on-target ratio %g", q, i+1, (i+3)%4, onTarget)
		}

		if r := q.ApertureToPSF; r == nil || math.Abs(r.Ratio-q.OnTargetRatio) > 4*r.Sigma {
			t.Errorf("quarter %d: aperture to PSF %+v, want %g", q.Quarter, r, q.OnTargetRatio)
		}
	}

	if len(planet.Seasons) != 4 {
		t.Fatalf("%d seasons, want 4", len(planet.Seasons))
	}

	for s, season := range planet.Seasons {
		if season.Season != s || !slices.Equal(season.Quarters, []int{(s+1)%4 + 1, (s+1)%4 + 5}) || season.PSF == nil || season.Aperture == nil {
			t.Errorf("season %+v, want season %d of quarters %d and %d", season, s, (s+1)%4+1, (s+1)%4+5)
		}
	}

	// An eclipsing binary: unequal eclipses on alternate cycles, and a
	// secondary between them.
	binary := runVet(t, writeKBONUS(t, kbonusPrimary(), "BJD - 2454833", vetTables(.005, .003, 12)...), e)
	for _, v := range binary.Extractions {
		if !slices.Contains(v.Flags, vet.OddEvenDiscrepancy) || !slices.Contains(v.Flags, vet.SecondaryDimming) {
			t.Errorf("binary, %s: flags %q, want the odd/even and secondary flags", v.Extraction, v.Flags)
		}
	}

	if odd, even := binary.Extractions[0].Odd, binary.Extractions[0].Even; odd == nil || even == nil ||
		math.Abs(odd.Depth-.01) > 4*odd.Sigma || math.Abs(even.Depth-.005) > 4*even.Sigma {
		t.Errorf("binary odd %+v, even %+v, want 1%% and 0.5%%", odd, even)
	}

	// One quarter holds three transits, so some offsets find fewer than
	// three events, and those are no control.
	short := runVet(t, writeKBONUS(t, kbonusPrimary(), "BJD - 2454833", vetTables(.01, 0, 11)[:1]...), e).Extractions[0]
	if short.Primary == nil || short.Primary.Events != 3 || short.Controls.Offsets != 16 || len(short.Controls.Measurements) >= 10 ||
		!slices.Equal(short.Flags, []vet.Flag{vet.PhaseControlsUnavailable}) {
		t.Errorf("one quarter: primary %+v, %d controls of %d offsets, flags %q: want three events and too few controls to rank",
			short.Primary, len(short.Controls.Measurements), short.Controls.Offsets, short.Flags)
	}

	for _, m := range short.Controls.Measurements {
		if m.Events < 3 {
			t.Errorf("one quarter: control %+v holds under three events", m)
		}
	}

	path := writeKBONUS(t, kbonusPrimary(), "BJD - 2454833", vetTables(.01, 0, 11)...)
	for _, bad := range []ephemeris{{"given", 3.3, e.MidBTJD, 0}, {"given", 3.3, e.MidBTJD, .23 * 3.3 * 24}, {"given", math.NaN(), e.MidBTJD, 3}} {
		if err := vetCommand(path, bad, io.Discard); !errors.Is(err, errUsage) {
			t.Errorf("ephemeris %+v: %v, want a usage error", bad, err)
		}
	}

	if err := command([]string{"vet", path, "3.3", "x", "3"}); !errors.Is(err, errUsage) || !strings.Contains(err.Error(), `ephemeris value "x"`) {
		t.Errorf("an unparsable midpoint: %v, want a usage error naming it", err)
	}

	if err := command([]string{"vet", path}); !errors.Is(err, errUsage) {
		t.Errorf("no ephemeris: %v, want a usage error", err)
	}

	// Two quarters too short for the 300-row screen leave nothing to vet.
	if err := vetCommand(writeKBONUS(t, kbonusPrimary(), "BJD - 2454833", kbonusFixture()...), e, io.Discard); !errors.Is(err, errCoverage) {
		t.Errorf("no usable quarter: %v, want a coverage error", err)
	}
}
