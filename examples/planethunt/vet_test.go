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
)

func TestPhase(t *testing.T) {
	e := ephemeris{PeriodDays: 8, MidBTJD: 100}

	for _, tc := range []struct{ t, want float64 }{
		{101, 1}, {99, -1}, {105, -3}, {104, -4}, {96, -4}, {109, 1}, {69, 1}, {131, -1},
	} {
		if got := phase(tc.t, e); got != tc.want {
			t.Errorf("phase(%g) = %g, want %g", tc.t, got, tc.want)
		}
	}
}

// The window is counted before the excluded rows go: twelve rows, two of
// them within the excluded transit, still make an event of ten.
func TestLocalEventsExcludesTheEphemeris(t *testing.T) {
	xs := []float64{100.26, 100.30, 100.39, 100.40, 100.405, 100.41, 100.49, 100.51, 100.59, 100.60, 100.61, 100.62}
	rows := make([]sample, len(xs))

	for i, x := range xs {
		rows[i] = sample{Quarter: 1, TimeBTJD: x, Flux: 1, Sigma: 1e-3}
		if x < 100.35 {
			rows[i].Flux = .9
		}
	}

	control := ephemeris{PeriodDays: 10, MidBTJD: 100.5, DurationHours: 2}
	excluded := ephemeris{PeriodDays: 10, MidBTJD: 100.3, DurationHours: 2}

	all := localEvents(rows, .005, control, nil)
	if len(all) != 1 || all[0].Before != 6 {
		t.Fatalf("without exclusion: %+v, want one event with six exposures before", all)
	}

	kept := localEvents(rows, .005, control, &excluded)
	if len(kept) != 1 || kept[0].Before != 4 || kept[0].InBox != 2 || kept[0].After != 4 || math.Abs(kept[0].Depth) > 1e-12 {
		t.Fatalf("with exclusion: %+v, want one flat event with four exposures before", kept)
	}
}

func TestCombineReportsItsEvidence(t *testing.T) {
	// Weights 4/9, 1/9, 4/9. The positive depths weigh 0.1 and 0.05, so the
	// first holds 2/3 of them. Dropping it leaves 80 ± max(89.4, 768), the
	// lowest of the three leave-one-out SNRs: 5/48.
	c := combine([]transitEvent{{Depth: 1000, DepthSigma: 100}, {Depth: 2000, DepthSigma: 200}, {Depth: -400, DepthSigma: 100}})
	if math.Abs(c.Depth-4400./9) > 1e-9 || c.SNR != c.Depth/c.Sigma || math.Abs(c.PositiveFraction-2./3) > 1e-15 ||
		math.Abs(c.MaxPositiveShare-2./3) > 1e-12 || c.MinLeaveOneOutSNR == nil || math.Abs(*c.MinLeaveOneOutSNR-5./48) > 1e-12 {
		t.Errorf("combined %+v, want 4400/9 with 2/3 positive, a 2/3 largest share and a 5/48 leave-one-out SNR", c)
	}

	if c := combine([]transitEvent{{Depth: -1000, DepthSigma: 100}}); c.MinLeaveOneOutSNR != nil || c.PositiveFraction != 0 || c.MaxPositiveShare != 0 || math.Abs(c.SNR+10) > 1e-12 {
		t.Errorf("one negative event combined to %+v, want no leave-one-out and nothing positive", c)
	}
}

func TestCycleParity(t *testing.T) {
	events := []transitEvent{{Cycle: -3}, {Cycle: -2}, {Cycle: -1}, {Cycle: 0}, {Cycle: 1}, {Cycle: 2}}

	var odd, even []int
	for _, e := range cycleParity(events, 1) {
		odd = append(odd, e.Cycle)
	}

	for _, e := range cycleParity(events, 0) {
		even = append(even, e.Cycle)
	}

	if !slices.Equal(odd, []int{-3, -1, 1}) || !slices.Equal(even, []int{-2, 0, 2}) {
		t.Errorf("odd %v, even %v", odd, even)
	}
}

func TestDepthRatioOf(t *testing.T) {
	psf, aperture := &combinedDepth{Depth: 1, Sigma: .2}, &combinedDepth{Depth: .5, Sigma: .1}

	if r := depthRatioOf(aperture, psf); r == nil || r.Ratio != .5 || math.Abs(r.Sigma-math.Sqrt(.02)) > 1e-15 {
		t.Errorf("ratio %+v, want 0.5 ± hypot(0.1, 0.5 × 0.2)", r)
	}

	if r := depthRatioOf(&combinedDepth{Depth: 0, Sigma: .1}, psf); r == nil || r.Ratio != 0 || math.Abs(r.Sigma-.1) > 1e-15 {
		t.Errorf("a flat aperture: %+v, want 0 ± 0.1", r)
	}

	for _, tc := range [][2]*combinedDepth{{nil, psf}, {aperture, nil}, {aperture, {Depth: 0, Sigma: 1}}} {
		if r := depthRatioOf(tc[0], tc[1]); r != nil {
			t.Errorf("ratio of %+v to %+v = %+v, want none", tc[0], tc[1], r)
		}
	}
}

// The rank counts the transit and the controls at least as deep as it, a
// tie included: with depths 1 to 10 and a transit 8 deep, (1 + 3)/(1 + 10).
// Their scatter is 1.4826 times their median absolute deviation, 2.5.
func TestPhaseControlsRank(t *testing.T) {
	controls := func(depths ...float64) phaseControls {
		var c phaseControls
		for _, d := range depths {
			c.Measurements = append(c.Measurements, phaseControl{combinedDepth: combinedDepth{Depth: d}})
		}

		return c
	}

	c := controls(1, 2, 3, 4, 5, 6, 7, 8, 9, 10)
	c.rank(&combinedDepth{Depth: 8})

	if c.Rank == nil || *c.Rank != 4./11 || c.DepthScatter == nil || math.Abs(*c.DepthScatter-1.4826*2.5) > 1e-12 ||
		c.DepthOverScatter == nil || math.Abs(*c.DepthOverScatter-8/(1.4826*2.5)) > 1e-12 {
		t.Errorf("rank %v, scatter %v, depth over scatter %v: want 4/11, 3.7065 and 2.158", c.Rank, c.DepthScatter, c.DepthOverScatter)
	}

	deepest := controls(1, 2, 3, 4, 5, 6, 7, 8, 9, 10)
	if deepest.rank(&combinedDepth{Depth: 10.5}); deepest.Rank == nil || *deepest.Rank != 1./11 {
		t.Errorf("a transit deeper than every control ranks %v, want 1/11", deepest.Rank)
	}

	flat := controls(1, 1, 1, 1, 1, 1, 1, 1, 1, 1)
	if flat.rank(&combinedDepth{Depth: 2}); flat.Rank == nil || flat.DepthScatter == nil || *flat.DepthScatter != 0 || flat.DepthOverScatter != nil {
		t.Errorf("controls of one depth: rank %v, scatter %v, depth over scatter %v: want a rank, no scatter and no ratio",
			flat.Rank, flat.DepthScatter, flat.DepthOverScatter)
	}

	for _, c := range []struct {
		name     string
		controls phaseControls
		primary  *combinedDepth
	}{{"nine controls", controls(1, 2, 3, 4, 5, 6, 7, 8, 9), &combinedDepth{Depth: 8}}, {"no transit depth", controls(1, 2, 3, 4, 5, 6, 7, 8, 9, 10), nil}} {
		if c.controls.rank(c.primary); c.controls.Rank != nil || c.controls.DepthScatter != nil || c.controls.DepthOverScatter != nil {
			t.Errorf("%s: ranked %+v", c.name, c.controls)
		}
	}
}

func TestVetFlags(t *testing.T) {
	ptr := func(v float64) *float64 { return &v }
	ranked := phaseControls{Rank: ptr(.05)}
	good := func() vetExtraction {
		return vetExtraction{
			Primary:      &combinedDepth{Events: 3, SNR: 5, MaxPositiveShare: .5},
			OddEvenSigma: ptr(3),
			Secondary:    &combinedDepth{Events: 3, SNR: 3},
			Controls:     ranked,
		}
	}

	for _, tc := range []struct {
		name string
		edit func(*vetExtraction)
		want []string
	}{
		{"every bound met exactly", func(*vetExtraction) {}, []string{}},
		{"two events", func(v *vetExtraction) { v.Primary.Events = 2 }, []string{"fewer_than_three_usable_events"}},
		{"one event dominates", func(v *vetExtraction) { v.Primary.MaxPositiveShare = .51 }, []string{"single_event_dominance"}},
		{"weak", func(v *vetExtraction) { v.Primary.SNR = 4.9 }, []string{"weak_local_depth"}},
		{"odd and even differ", func(v *vetExtraction) { v.OddEvenSigma = ptr(3.1) }, []string{"odd_even_discrepancy"}},
		{"a secondary", func(v *vetExtraction) { v.Secondary.SNR = 3.1 }, []string{"secondary_dimming"}},
		{"no odd or no even cycle", func(v *vetExtraction) { v.OddEvenSigma = nil }, []string{"odd_even_unavailable"}},
		{"no secondary", func(v *vetExtraction) { v.Secondary = nil }, []string{"secondary_unavailable"}},
		{"too few controls", func(v *vetExtraction) { v.Controls = phaseControls{} }, []string{"phase_controls_unavailable"}},
		{"nothing fitted", func(v *vetExtraction) { *v = vetExtraction{} },
			[]string{"fewer_than_three_usable_events", "local_fit_unavailable", "odd_even_unavailable", "secondary_unavailable", "phase_controls_unavailable"}},
	} {
		v := good()
		tc.edit(&v)

		if got := vetFlags(v); !slices.Equal(got, tc.want) {
			t.Errorf("%s: flags %q, want %q", tc.name, got, tc.want)
		}
	}
}

// vetTables is eight 8-day quarters, two of each season, holding a 3-hour
// dip every 3.3 days, odd cycles odd deep and even ones even deep, and a
// secondary eclipse at phase 0.5. The PSF flux is the star's alone; the
// aperture holds 0.91 of it, its FLFRCSAP, beside half as much again from
// other stars, so an on-target dip is 0.91/1.41 as deep there.
func vetTables(odd, even, secondary float64, seed uint64) []kbonusTable {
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
				depth = odd
			}

			dip := depth*boxFraction(math.Remainder(tm-201, 3.3), 3./24, exposure) +
				secondary*boxFraction(math.Remainder(tm-201-1.65, 3.3), 3./24, exposure)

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

	planet := runVet(t, writeKBONUS(t, kbonusPrimary(), "BJD - 2454833", vetTables(.01, .01, 0, 11)...), e)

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
	binary := runVet(t, writeKBONUS(t, kbonusPrimary(), "BJD - 2454833", vetTables(.01, .005, .003, 12)...), e)
	for _, v := range binary.Extractions {
		if !slices.Contains(v.Flags, "odd_even_discrepancy") || !slices.Contains(v.Flags, "secondary_dimming") {
			t.Errorf("binary, %s: flags %q, want the odd/even and secondary flags", v.Extraction, v.Flags)
		}
	}

	if odd, even := binary.Extractions[0].Odd, binary.Extractions[0].Even; odd == nil || even == nil ||
		math.Abs(odd.Depth-.01) > 4*odd.Sigma || math.Abs(even.Depth-.005) > 4*even.Sigma {
		t.Errorf("binary odd %+v, even %+v, want 1%% and 0.5%%", odd, even)
	}

	// One quarter holds three transits, so some offsets find fewer than
	// three events, and those are no control.
	short := runVet(t, writeKBONUS(t, kbonusPrimary(), "BJD - 2454833", vetTables(.01, .01, 0, 11)[:1]...), e).Extractions[0]
	if short.Primary == nil || short.Primary.Events != 3 || short.Controls.Offsets != 16 || len(short.Controls.Measurements) >= 10 ||
		!slices.Equal(short.Flags, []string{"phase_controls_unavailable"}) {
		t.Errorf("one quarter: primary %+v, %d controls of %d offsets, flags %q: want three events and too few controls to rank",
			short.Primary, len(short.Controls.Measurements), short.Controls.Offsets, short.Flags)
	}

	for _, m := range short.Controls.Measurements {
		if m.Events < 3 {
			t.Errorf("one quarter: control %+v holds under three events", m)
		}
	}

	path := writeKBONUS(t, kbonusPrimary(), "BJD - 2454833", vetTables(.01, .01, 0, 11)...)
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
