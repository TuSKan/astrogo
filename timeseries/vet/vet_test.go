package vet

import (
	"errors"
	"math"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/TuSKan/astrogo/timeseries"
	"github.com/TuSKan/astrogo/unit"
)

func TestPhase(t *testing.T) {
	e := timeseries.Ephemeris{Period: unit.Days(8), Midpoint: unit.Days(100)}

	for _, tc := range []struct{ t, want float64 }{
		{101, 1}, {99, -1}, {105, -3}, {104, -4}, {96, -4}, {109, 1}, {69, 1}, {131, -1},
	} {
		if got := phase(unit.Days(tc.t), e); got != unit.Days(tc.want) {
			t.Errorf("phase(%g d) = %v, want %g d", tc.t, got, tc.want)
		}
	}
}

// sampledOverlap is the fraction of an exposure centered at x that a dip of
// the given duration centered at zero covers, by sampling, independently of
// the fit's overlap formula.
func sampledOverlap(x, exposure, duration float64) float64 {
	const n = 10000

	in := 0

	for i := range n {
		if s := x - exposure/2 + exposure*(float64(i)+.5)/n; math.Abs(s) < duration/2 {
			in++
		}
	}

	return float64(in) / n
}

// splitAt puts the exposures after x in segment 2 and the rest in segment 1.
func splitAt(x float64) func(float64) int {
	return func(v float64) int {
		if v > x {
			return 2
		}

		return 1
	}
}

// curve is a light curve at days 100 + xs, in segment 1 unless segment says
// otherwise, of flux f(x) with errors 1e-3.
func curve(xs []float64, segment func(float64) int, f func(float64) float64) timeseries.LightCurve {
	var lc timeseries.LightCurve

	for _, x := range xs {
		s := 1
		if segment != nil {
			s = segment(x)
		}

		lc.TimeOffsets = append(lc.TimeOffsets, unit.Days(100+x))
		lc.Flux = append(lc.Flux, f(x))
		lc.FluxSigma = append(lc.FluxSigma, 1e-3)
		lc.Segments = append(lc.Segments, s)
	}

	return lc
}

// TestEventsSelectsAndFitsEvents: an event needs twelve measurements in its
// window, two in the box, two outside it and four on each flank, counted in
// the segment it is fitted in, though the twelve may span segments.
func TestEventsSelectsAndFitsEvents(t *testing.T) {
	before, after := []float64{-.2, -.18, -.16, -.14}, []float64{.14, .16, .18, .2}
	base := slices.Concat(before, []float64{-.01, .01}, after, []float64{-.07, .07})
	long := []float64{-.14, -.12, -.1, -.08, -.06, -.04, -.02, 0, .02, .04, .06, .08, .1, .12, .14}

	for _, tc := range []struct {
		name            string
		xs              []float64
		exposure, hours float64
		segment         func(x float64) int
		events          int
	}{
		{"two in the box, four on each side, twelve in the window", base, .02, 2, nil, 1},
		{"eleven in the window", base[:11], .02, 2, nil, 0},
		{"three before", slices.Concat(before[1:], []float64{-.01, .01}, after, []float64{-.07, .07, .065}), .02, 2, nil, 0},
		{"three after", slices.Concat(before, []float64{-.01, .01}, after[1:], []float64{-.07, .07, .065}), .02, 2, nil, 0},
		{"one in the box", slices.Concat(before, []float64{.01}, after, []float64{-.07, .07, .065}), .02, 2, nil, 0},
		{"exposures partly in the box count", slices.Concat(before, []float64{-.04, .04}, after, []float64{-.07, .07}), .02, 2, nil, 1},
		{"an event split between segments is fitted per segment", base, .02, 2, splitAt(0), 0},
		{"the twelve in the window may span segments", slices.Concat(before, []float64{-.01, .01}, after, []float64{.22, .24}), .02, 2, splitAt(.21), 1},
		{"an exposure longer than the box leaves nothing outside it", long, .3, 1.2, nil, 0},
	} {
		const depth, mid = 2e-3, 100.

		lc := curve(slices.Sorted(slices.Values(tc.xs)), tc.segment,
			func(x float64) float64 { return 1 + 3e-4*x - depth*sampledOverlap(x, tc.exposure, tc.hours/24) })

		events, err := Events(lc, unit.Days(tc.exposure), timeseries.Ephemeris{Period: unit.Days(10), Midpoint: unit.Days(mid), Duration: unit.Hours(tc.hours)})
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}

		if len(events) != tc.events {
			t.Errorf("%s: %d events %+v, want %d", tc.name, len(events), events, tc.events)

			continue
		}

		for _, e := range events {
			if math.Abs(e.Depth-depth) > 1e-3*depth || e.Cycle != 0 || e.Segment != 1 || e.Predicted != unit.Days(mid) ||
				e.Inflation != 1 || !(e.DepthSigma > 0) {
				t.Errorf("%s: %+v, want a %g deep event in cycle 0 of segment 1 at %g d, uninflated", tc.name, e, depth, mid)
			}
		}
	}
}

// TestEventsWithoutSegments: a light curve that labels no segments is one
// segment, 0.
func TestEventsWithoutSegments(t *testing.T) {
	xs := []float64{-.2, -.18, -.16, -.14, -.07, -.01, .01, .07, .14, .16, .18, .2}
	lc := curve(xs, nil, func(x float64) float64 { return 1 - 2e-3*sampledOverlap(x, .02, 2./24) })
	lc.Segments = nil

	events, err := Events(lc, unit.Days(.02), timeseries.Ephemeris{Period: unit.Days(10), Midpoint: unit.Days(100), Duration: unit.Hours(2)})
	if err != nil || len(events) != 1 || events[0].Segment != 0 {
		t.Errorf("events %+v, err %v: want one, in segment 0", events, err)
	}
}

// TestEventsInflatesForMisfit: a curved baseline that the line cannot follow
// leaves residuals above the point-to-point scatter, and the depth error
// grows with them, here by a factor of about √3.
func TestEventsInflatesForMisfit(t *testing.T) {
	xs := []float64{-.2, -.18, -.16, -.14, -.07, -.01, .01, .07, .14, .16, .18, .2}
	lc := curve(xs, nil, func(x float64) float64 {
		return 1 + 1e-3*(x/.25)*(x/.25) - 2e-3*sampledOverlap(x, .02, 2./24)
	})

	for i := range lc.FluxSigma {
		lc.FluxSigma[i] = 1e-5
	}

	events, err := Events(lc, unit.Days(.02), timeseries.Ephemeris{Period: unit.Days(10), Midpoint: unit.Days(100), Duration: unit.Hours(2)})
	if err != nil || len(events) != 1 || events[0].Inflation < 2 {
		t.Errorf("events %+v, err %v: want one, its variance inflated at least twofold", events, err)
	}
}

// TestEventsExcludesTheEphemeris: the window is counted before the excluded
// measurements go, so twelve, two of them within the excluded transit, still
// make an event of ten.
func TestEventsExcludesTheEphemeris(t *testing.T) {
	xs := []float64{.26, .30, .39, .40, .405, .41, .49, .51, .59, .60, .61, .62}
	lc := curve(xs, nil, func(x float64) float64 {
		if x < .35 {
			return .9
		}

		return 1
	})

	control := timeseries.Ephemeris{Period: unit.Days(10), Midpoint: unit.Days(100.5), Duration: unit.Hours(2)}
	excluded := timeseries.Ephemeris{Period: unit.Days(10), Midpoint: unit.Days(100.3), Duration: unit.Hours(2)}

	all := events(lc, unit.Days(.005), control, nil)
	if len(all) != 1 || all[0].Before != 6 {
		t.Fatalf("without exclusion: %+v, want one event with six exposures before", all)
	}

	kept := events(lc, unit.Days(.005), control, &excluded)
	if len(kept) != 1 || kept[0].Before != 4 || kept[0].InBox != 2 || kept[0].After != 4 || math.Abs(kept[0].Depth) > 1e-12 {
		t.Fatalf("with exclusion: %+v, want one flat event with four exposures before", kept)
	}
}

func TestCombine(t *testing.T) {
	if Combine(nil) != nil {
		t.Error("no events combined to a depth")
	}

	// Weights 4/9, 1/9 and 4/9 give 4000/3; the white error is 200/3 and the
	// cluster error √(3/2 · 24e6/729) = 6000/27.
	c := Combine([]Event{{Depth: 1000, DepthSigma: 100}, {Depth: 2000, DepthSigma: 200}, {Depth: 1500, DepthSigma: 100}})
	if c.Events != 3 || math.Abs(c.Depth-4000./3) > 1e-9 || math.Abs(c.WhiteSigma-200./3) > 1e-9 ||
		math.Abs(c.ClusterSigma-6000./27) > 1e-9 || c.Sigma != c.ClusterSigma {
		t.Errorf("combined %+v, want 4000/3 ± max(200/3, 6000/27)", c)
	}

	if c := Combine([]Event{{Depth: 1000, DepthSigma: 100}}); c.Depth != 1000 || c.ClusterSigma != 100 || c.Sigma != 100 {
		t.Errorf("one event combined to %+v, want its own depth and error", c)
	}

	// Weights 4/9, 1/9, 4/9. The positive depths weigh 0.1 and 0.05, so the
	// first holds 2/3 of them. Dropping it leaves 80 ± max(89.4, 768), the
	// lowest of the three leave-one-out SNRs: 5/48.
	c = Combine([]Event{{Depth: 1000, DepthSigma: 100}, {Depth: 2000, DepthSigma: 200}, {Depth: -400, DepthSigma: 100}})
	if math.Abs(c.Depth-4400./9) > 1e-9 || c.SNR != c.Depth/c.Sigma || math.Abs(c.PositiveFraction-2./3) > 1e-15 ||
		math.Abs(c.MaxPositiveShare-2./3) > 1e-12 || c.MinLeaveOneOutSNR == nil || math.Abs(*c.MinLeaveOneOutSNR-5./48) > 1e-12 {
		t.Errorf("combined %+v, want 4400/9 with 2/3 positive, a 2/3 largest share and a 5/48 leave-one-out SNR", c)
	}

	if c := Combine([]Event{{Depth: -1000, DepthSigma: 100}}); c.MinLeaveOneOutSNR != nil || c.PositiveFraction != 0 ||
		c.MaxPositiveShare != 0 || math.Abs(c.SNR+10) > 1e-12 {
		t.Errorf("one negative event combined to %+v, want no leave-one-out and nothing positive", c)
	}
}

func TestCycleParity(t *testing.T) {
	events := []Event{{Cycle: -3}, {Cycle: -2}, {Cycle: -1}, {Cycle: 0}, {Cycle: 1}, {Cycle: 2}}

	odd, even := make([]int, 0, len(events)), make([]int, 0, len(events))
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

// TestPhaseControlsRank: the rank counts the transit and the controls at
// least as deep as it, a tie included: with depths 1 to 10 and a transit 8
// deep, (1 + 3)/(1 + 10). Their scatter is 1.4826 times their median absolute
// deviation, 2.5.
func TestPhaseControlsRank(t *testing.T) {
	controls := func(depths ...float64) PhaseControls {
		var c PhaseControls
		for _, d := range depths {
			c.Measurements = append(c.Measurements, PhaseControl{Depth: d})
		}

		return c
	}

	c := controls(1, 2, 3, 4, 5, 6, 7, 8, 9, 10)
	c.rank(&Combined{Depth: 8})

	if c.Rank == nil || *c.Rank != 4./11 || c.DepthScatter == nil || math.Abs(*c.DepthScatter-1.4826*2.5) > 1e-12 ||
		c.DepthOverScatter == nil || math.Abs(*c.DepthOverScatter-8/(1.4826*2.5)) > 1e-12 {
		t.Errorf("rank %v, scatter %v, depth over scatter %v: want 4/11, 3.7065 and 2.158", c.Rank, c.DepthScatter, c.DepthOverScatter)
	}

	deepest := controls(1, 2, 3, 4, 5, 6, 7, 8, 9, 10)
	if deepest.rank(&Combined{Depth: 10.5}); deepest.Rank == nil || *deepest.Rank != 1./11 {
		t.Errorf("a transit deeper than every control ranks %v, want 1/11", deepest.Rank)
	}

	flat := controls(1, 1, 1, 1, 1, 1, 1, 1, 1, 1)
	if flat.rank(&Combined{Depth: 2}); flat.Rank == nil || flat.DepthScatter == nil || *flat.DepthScatter != 0 || flat.DepthOverScatter != nil {
		t.Errorf("controls of one depth: rank %v, scatter %v, depth over scatter %v: want a rank, no scatter and no ratio",
			flat.Rank, flat.DepthScatter, flat.DepthOverScatter)
	}

	for _, c := range []struct {
		name     string
		controls PhaseControls
		primary  *Combined
	}{
		{"nine controls", controls(1, 2, 3, 4, 5, 6, 7, 8, 9), &Combined{Depth: 8}},
		{"no transit depth", controls(1, 2, 3, 4, 5, 6, 7, 8, 9, 10), nil},
	} {
		if c.controls.rank(c.primary); c.controls.Rank != nil || c.controls.DepthScatter != nil || c.controls.DepthOverScatter != nil {
			t.Errorf("%s: ranked %+v", c.name, c.controls)
		}
	}
}

// TestFlags: each flag is raised past its bound and not at it.
func TestFlags(t *testing.T) {
	ranked := PhaseControls{Rank: new(.05)}
	good := func() Report {
		return Report{
			Primary:      &Combined{Events: 3, SNR: 5, MaxPositiveShare: .5},
			OddEvenSigma: new(3.0),
			Secondary:    &Combined{Events: 3, SNR: 3},
			Controls:     ranked,
		}
	}

	for _, tc := range []struct {
		name string
		edit func(*Report)
		want []Flag
	}{
		{"every bound met exactly", func(*Report) {}, []Flag{}},
		{"two events", func(r *Report) { r.Primary.Events = 2 }, []Flag{FewerThanThreeEvents}},
		{"one event dominates", func(r *Report) { r.Primary.MaxPositiveShare = .51 }, []Flag{SingleEventDominance}},
		{"weak", func(r *Report) { r.Primary.SNR = 4.9 }, []Flag{WeakLocalDepth}},
		{"odd and even differ", func(r *Report) { r.OddEvenSigma = new(3.1) }, []Flag{OddEvenDiscrepancy}},
		{"a secondary", func(r *Report) { r.Secondary.SNR = 3.1 }, []Flag{SecondaryDimming}},
		{"no odd or no even cycle", func(r *Report) { r.OddEvenSigma = nil }, []Flag{OddEvenUnavailable}},
		{"no secondary", func(r *Report) { r.Secondary = nil }, []Flag{SecondaryUnavailable}},
		{"too few controls", func(r *Report) { r.Controls = PhaseControls{} }, []Flag{PhaseControlsUnavailable}},
		{"nothing fitted", func(r *Report) { *r = Report{} },
			[]Flag{FewerThanThreeEvents, LocalFitUnavailable, OddEvenUnavailable, SecondaryUnavailable, PhaseControlsUnavailable}},
	} {
		r := good()
		tc.edit(&r)

		if got := r.flags(); !slices.Equal(got, tc.want) {
			t.Errorf("%s: flags %q, want %q", tc.name, got, tc.want)
		}
	}
}

// synthetic is eight 8-day segments a day apart at Kepler's long cadence,
// holding a 3-hour dip every 3.3 days, 1% deep on odd cycles and even deep on
// even ones, and an eclipse secondary deep at phase 0.5, with white noise of
// 0.1% and errors that say so.
func synthetic(even, secondary float64) (timeseries.LightCurve, unit.Duration, timeseries.Ephemeris) {
	rng := rand.New(rand.NewPCG(11, 7))
	exposure := 1765.464 / 86400

	var lc timeseries.LightCurve

	for s := range 8 {
		start := 200 + 9*float64(s)

		for tm := start; tm < start+8; tm += exposure {
			depth := even
			if int(math.Round((tm-201)/3.3))&1 == 1 {
				depth = .01
			}

			dip := depth*sampledOverlap(math.Remainder(tm-201, 3.3), exposure, 3./24) +
				secondary*sampledOverlap(math.Remainder(tm-201-1.65, 3.3), exposure, 3./24)

			lc.TimeOffsets = append(lc.TimeOffsets, unit.Days(tm))
			lc.Flux = append(lc.Flux, 1-dip+1e-3*rng.NormFloat64())
			lc.FluxSigma = append(lc.FluxSigma, 1e-3)
			lc.Segments = append(lc.Segments, s+1)
		}
	}

	return lc, unit.Days(exposure), timeseries.Ephemeris{Period: unit.Days(3.3), Midpoint: unit.Days(201), Duration: unit.Hours(3)}
}

// TestVet: a clean transit raises no flag and ranks above every control;
// odd and even cycles of different depths raise the odd-even flag, and a
// secondary eclipse the secondary one. Of 24 phase controls, the four nearest
// the transit and the four nearest phase 0.5 fall within max(0.06, 2D/P),
// 0.0758, and are not tried.
func TestVet(t *testing.T) {
	lc, exposure, e := synthetic(.01, 0)

	r, err := Vet(lc, exposure, e, 24)
	if err != nil {
		t.Fatal(err)
	}

	if r.Primary == nil || math.Abs(r.Primary.Depth-.01) > 4*r.Primary.Sigma || len(r.Flags) != 0 || r.Controls.Offsets != 16 ||
		r.Controls.Rank == nil || *r.Controls.Rank != 1/float64(1+len(r.Controls.Measurements)) {
		t.Errorf("a clean transit: primary %+v, flags %q, %d offsets, rank %v: want 0.01, no flags, 16 offsets and the top rank",
			r.Primary, r.Flags, r.Controls.Offsets, r.Controls.Rank)
	}

	if r.Primary != nil && r.Primary.Events != len(r.Events) {
		t.Errorf("the primary combines %d events of %d", r.Primary.Events, len(r.Events))
	}

	lc, exposure, e = synthetic(.005, 0)
	if r, err = Vet(lc, exposure, e, 24); err != nil || !slices.Contains(r.Flags, OddEvenDiscrepancy) {
		t.Errorf("odd 1%% and even 0.5%%: flags %q, err %v, want an odd-even discrepancy", r.Flags, err)
	}

	lc, exposure, e = synthetic(.01, .003)
	if r, err = Vet(lc, exposure, e, 24); err != nil || !slices.Contains(r.Flags, SecondaryDimming) || slices.Contains(r.Flags, OddEvenDiscrepancy) {
		t.Errorf("a 0.3%% secondary: flags %q, err %v, want secondary dimming alone", r.Flags, err)
	}

	lc, exposure, e = synthetic(.01, 0)
	if r, err = Vet(lc, exposure, e, 0); err != nil || r.Controls.Offsets != 0 || !slices.Equal(r.Flags, []Flag{PhaseControlsUnavailable}) {
		t.Errorf("no controls: %d offsets, flags %q, err %v, want none tried and the controls flagged", r.Controls.Offsets, r.Flags, err)
	}
}

func TestRefusals(t *testing.T) {
	good, exposure, e := synthetic(.01, 0)

	for _, tc := range []struct {
		name     string
		edit     func(*timeseries.LightCurve, *unit.Duration, *timeseries.Ephemeris)
		controls int
	}{
		{"a flux missing", func(lc *timeseries.LightCurve, _ *unit.Duration, _ *timeseries.Ephemeris) { lc.Flux = lc.Flux[1:] }, 24},
		{"an error missing", func(lc *timeseries.LightCurve, _ *unit.Duration, _ *timeseries.Ephemeris) {
			lc.FluxSigma = lc.FluxSigma[1:]
		}, 24},
		{"a segment missing", func(lc *timeseries.LightCurve, _ *unit.Duration, _ *timeseries.Ephemeris) {
			lc.Segments = lc.Segments[1:]
		}, 24},
		{"times out of order", func(lc *timeseries.LightCurve, _ *unit.Duration, _ *timeseries.Ephemeris) {
			lc.TimeOffsets[3], lc.TimeOffsets[4] = lc.TimeOffsets[4], lc.TimeOffsets[3]
		}, 24},
		{"a flux that is NaN", func(lc *timeseries.LightCurve, _ *unit.Duration, _ *timeseries.Ephemeris) { lc.Flux[7] = math.NaN() }, 24},
		{"an infinite time", func(lc *timeseries.LightCurve, _ *unit.Duration, _ *timeseries.Ephemeris) {
			lc.TimeOffsets[len(lc.TimeOffsets)-1] = unit.Duration(math.Inf(1))
		}, 24},
		{"no exposure", func(_ *timeseries.LightCurve, x *unit.Duration, _ *timeseries.Ephemeris) { *x = 0 }, 24},
		{"no duration", func(_ *timeseries.LightCurve, _ *unit.Duration, e *timeseries.Ephemeris) { e.Duration = 0 }, 24},
		{"a duration of 0.23 period", func(_ *timeseries.LightCurve, _ *unit.Duration, e *timeseries.Ephemeris) { e.Duration = .23 * e.Period }, 24},
		{"a NaN period", func(_ *timeseries.LightCurve, _ *unit.Duration, e *timeseries.Ephemeris) {
			e.Period = unit.Duration(math.NaN())
		}, 24},
		{"a NaN midpoint", func(_ *timeseries.LightCurve, _ *unit.Duration, e *timeseries.Ephemeris) {
			e.Midpoint = unit.Duration(math.NaN())
		}, 24},
		{"negative controls", func(*timeseries.LightCurve, *unit.Duration, *timeseries.Ephemeris) {}, -1},
	} {
		lc := timeseries.LightCurve{
			TimeOffsets: slices.Clone(good.TimeOffsets), Flux: slices.Clone(good.Flux),
			FluxSigma: slices.Clone(good.FluxSigma), Segments: slices.Clone(good.Segments),
		}
		x, eph := exposure, e
		tc.edit(&lc, &x, &eph)

		if _, err := Vet(lc, x, eph, tc.controls); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: Vet: %v, want ErrInvalidInput", tc.name, err)
		}

		if tc.controls >= 0 {
			if _, err := Events(lc, x, eph); !errors.Is(err, ErrInvalidInput) {
				t.Errorf("%s: Events: %v, want ErrInvalidInput", tc.name, err)
			}
		}
	}
}

func TestCombineLeaveOneOutCancellationAndNaN(t *testing.T) {
	cases := []struct {
		name   string
		events []Event
	}{
		{
			name: "two events",
			events: []Event{
				{Depth: 2e-3, DepthSigma: 1e-4},
				{Depth: 1e-3, DepthSigma: 2e-4},
			},
		},
		{
			name: "with NaN depth",
			events: []Event{
				{Depth: 1.0e-3, DepthSigma: 1e-4},
				{Depth: math.NaN(), DepthSigma: 1e-4},
				{Depth: 1.2e-3, DepthSigma: 1e-4},
				{Depth: 0.9e-3, DepthSigma: 1e-4},
			},
		},
		{
			name: "extreme outlier cancellation fallback",
			events: []Event{
				{Depth: 1.0, DepthSigma: 1e-3},
				{Depth: 1.000e-3, DepthSigma: 1e-3},
				{Depth: 1.001e-3, DepthSigma: 1e-3},
				{Depth: 0.999e-3, DepthSigma: 1e-3},
			},
		},
	}

	for _, tc := range cases {
		got := Combine(tc.events)
		if got == nil || got.MinLeaveOneOutSNR == nil {
			t.Fatalf("%s: MinLeaveOneOutSNR is nil", tc.name)
		}

		want := math.Inf(1)

		for j := range tc.events {
			d, white, cluster := weightedDepth(slices.Delete(slices.Clone(tc.events), j, j+1))
			want = min(want, d/max(white, cluster))
		}

		if math.Abs(*got.MinLeaveOneOutSNR-want) > 1e-13*math.Abs(want) {
			t.Errorf("%s: MinLeaveOneOutSNR = %.16g, want %.16g", tc.name, *got.MinLeaveOneOutSNR, want)
		}
	}
}
