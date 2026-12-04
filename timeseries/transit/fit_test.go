package transit

import (
	"errors"
	"math"
	"sync"
	"testing"

	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/unit"
)

// wasp4 is WASP-4 b's template: first to fourth contact 7814 s, ingress
// 1048 s.
func wasp4(t *testing.T) *Template {
	t.Helper()

	m, err := NewTemplate(modelCases()[0].g)
	if err != nil {
		t.Fatal(err)
	}

	return m
}

// lightCurve samples a transit centered at shift seconds, on a sloping
// baseline, every cadence seconds over ±half, each exposure cadence long.
// noise, if not nil, adds to each exposure's flux.
func lightCurve(m *Template, cadence, half, shift, depth, sigma float64, noise func(off float64) float64) []Exposure {
	var rows []Exposure

	for off := -half; off <= half; off += cadence {
		flux := 1 + 1e-7*off - depth*m.average(off-shift, cadence)
		if noise != nil {
			flux += noise(off)
		}

		rows = append(rows, Exposure{Offset: unit.Seconds(off), Width: unit.Seconds(cadence), Flux: flux, Sigma: sigma})
	}

	return rows
}

func TestFitRecoversNoiselessMidpoint(t *testing.T) {
	t.Parallel()

	m := wasp4(t)

	got, err := m.Fit(lightCurve(m, 120, 18000, 83, .025, .001, nil), unit.Minutes(45))
	if err != nil || got.Status != Measured {
		t.Fatalf("Fit returned %+v, %v", got, err)
	}

	if math.Abs(got.Offset.Seconds()-83) > 1e-3 || math.Abs(got.Depth-.025) > 1e-9 || !(got.Sigma > 0) || got.ChiSquare > 1e-6 {
		t.Errorf("midpoint %v ± %v, depth %g, χ² %g; want 83 s and 0.025", got.Offset, got.Sigma, got.Depth, got.ChiSquare)
	}

	if got.Coverage != (Coverage{1, 1, 1, 1}) || got.Samples != 301 {
		t.Errorf("coverage %+v from %d exposures, want full coverage from 301", got.Coverage, got.Samples)
	}
}

// Each status Fit reports, from a light curve built to fail exactly that
// rule and pass the ones applied before it.
func TestFitStatuses(t *testing.T) {
	t.Parallel()

	m := wasp4(t)
	outer := m.Duration().Seconds() / 2
	search := unit.Minutes(45)

	tooFew := lightCurve(m, 120, 18000, 0, .025, .001, nil)[140:147]

	// More than half of the post-transit baseline missing.
	var gap []Exposure

	for _, r := range lightCurve(m, 120, 18000, 0, .025, .001, nil) {
		if off := r.Offset.Seconds(); off < outer+600 || off > 2*outer {
			gap = append(gap, r)
		}
	}

	// Exposures beyond the reach of a transit at any trial midpoint.
	var far []Exposure

	for _, r := range lightCurve(m, 120, 18000, 0, .025, .001, nil) {
		if math.Abs(r.Offset.Seconds()) > search.Seconds()+outer+60 {
			far = append(far, r)
		}
	}

	// Exposures ending 1.7 h before the midpoint, as at a sector's mid-orbit
	// gap: no trial transit is sampled, so neither a dip nor its absence
	// can be judged.
	var gapped []Exposure

	for _, r := range lightCurve(m, 120, 18000, 0, .025, .001, nil) {
		if r.Offset.Seconds() <= -6120 {
			gapped = append(gapped, r)
		}
	}

	// One-minute exposures whose post-transit baseline is 51.3% sampled about
	// the best grid trial, at 0, and 49.8% about the refined midpoint, 57 s
	// later.
	var edge []Exposure

	for _, r := range lightCurve(m, 60, 18000, 57, .025, .001, nil) {
		if off := r.Offset.Seconds(); off <= 5880 || off >= 8000 {
			edge = append(edge, r)
		}
	}

	// Every third exposure: about a third of every interval sampled.
	var third []Exposure

	for i, r := range lightCurve(m, 120, 18000, 0, .025, .001, nil) {
		if i%3 == 0 {
			third = append(third, r)
		}
	}

	// Two transits farther apart than one lasts, both inside a ±2.5 h search.
	double := lightCurve(m, 120, 18000, -6000, .02, .001, nil)
	for i, r := range lightCurve(m, 120, 18000, 6000, .02, .001, nil) {
		double[i].Flux += r.Flux - 1 - 1e-7*r.Offset.Seconds()
	}

	for _, c := range []struct {
		name   string
		rows   []Exposure
		search unit.Duration
		want   Status
	}{
		{"no exposures", nil, search, InsufficientCoverage},
		{"seven exposures", tooFew, search, InsufficientCoverage},
		{"no exposure a trial transit overlaps", far, search, InsufficientCoverage},
		{"transit in a data gap", gapped, search, InsufficientCoverage},
		{"a third of each interval sampled", third, search, InsufficientCoverage},
		{"post-transit gap", gap, search, InsufficientCoverage},
		{"baseline short about the refined midpoint", edge, search, InsufficientCoverage},
		{"brightening", lightCurve(m, 120, 18000, 0, -.01, .001, nil), search, NoDip},
		{"transit beyond the search", lightCurve(m, 120, 18000, 3000, .025, .001, nil), search, SearchBoundary},
		{"two dips 3.3 hours apart", double, unit.Hours(2.5), AmbiguousMidpoint},
		{"depth below five sigma", lightCurve(m, 120, 18000, 0, .001, .01, nil), search, WeakDepth},
		// A 49 s error at 40 s from center, in a ±60 s search.
		{"interval past the search", lightCurve(m, 120, 18000, 40, .025, .005, nil), unit.Seconds(60), UnconstrainedInterval},
	} {
		got, err := m.Fit(c.rows, c.search)
		if err != nil || got.Status != c.want {
			t.Errorf("%s: got %v (%+v), error %v; want %v", c.name, got.Status, got, err, c.want)
			continue
		}

		if got.Offset != 0 || got.Sigma != 0 || got.Depth != 0 || got.DepthSigma != 0 || got.ChiSquare != 0 || got.Samples != len(c.rows) {
			t.Errorf("%s: an unmeasured result carries a measurement: %+v", c.name, got)
		}

		switch cov := got.Coverage; c.name {
		case "post-transit gap":
			if !(cov.PostBaseline < .5 && cov.PreBaseline == 1 && cov.Ingress == 1 && cov.Egress == 1) {
				t.Errorf("%s: coverage %+v, want only the post-transit baseline short", c.name, cov)
			}
		case "baseline short about the refined midpoint":
			if !(math.Abs(cov.PostBaseline-.498) < .001 && cov.PreBaseline == 1 && cov.Ingress == 1 && cov.Egress == 1) {
				t.Errorf("%s: coverage %+v, want the refined midpoint's, its post-transit baseline 49.8%% sampled", c.name, cov)
			}
		case "a third of each interval sampled":
			if l := cov.least(); l < .25 || l > .4 {
				t.Errorf("%s: coverage %+v, want about a third in the least-sampled interval", c.name, cov)
			}
		case "transit in a data gap":
			// The earliest trial comes closest: its pre-transit baseline and
			// half its ingress are sampled.
			if cov.PreBaseline != 1 || math.Abs(cov.Ingress-547./1048) > .01 || cov.Egress != 0 || cov.PostBaseline != 0 {
				t.Errorf("%s: coverage %+v, want the earliest trial's", c.name, cov)
			}
		}
	}
}

// Sparse sampling leaves the correlated-noise estimates without data: fewer
// than twelve baseline exposures, or exposures longer than the transit. A fit
// must still measure the midpoint, with Sigma from what remains.
func TestFitSparseSampling(t *testing.T) {
	t.Parallel()

	// First to fourth contact 1689 s, ingress 107 s: a 7.2 h orbit of an M
	// dwarf, shorter than one 30-minute exposure.
	short, err := NewTemplate(Geometry{Period: unit.Hours(7.2), RadiusRatio: .05, ScaledSemimajorAxis: 4.57, Impact: .5, U1: .4, U2: .25})
	if err != nil {
		t.Fatal(err)
	}

	m := wasp4(t)

	for _, c := range []struct {
		name string
		m    *Template
		rows []Exposure
	}{
		{"eight baseline exposures", m, lightCurve(m, 1800, 10800, 300, .025, .0005, nil)},
		{"exposures longer than the transit", short, lightCurve(short, 1800, 9000, 300, .003, .00002, nil)},
	} {
		got, err := c.m.Fit(c.rows, unit.Minutes(30))
		if err != nil || got.Status != Measured {
			t.Errorf("%s: %v (%+v), error %v; want measured", c.name, got.Status, got, err)
			continue
		}

		if s := got.Sigma.Seconds(); !(s > 0) || math.IsInf(s, 0) || math.Abs(got.Offset.Seconds()-300) > s {
			t.Errorf("%s: offset %v, sigma %v; want 300 s within one sigma", c.name, got.Offset, got.Sigma)
		}
	}
}

func TestFitRejectsInvalidInput(t *testing.T) {
	t.Parallel()

	m := wasp4(t)
	valid := lightCurve(m, 120, 18000, 0, .025, .001, nil)

	edit := func(change func([]Exposure)) []Exposure {
		rows := append([]Exposure(nil), valid...)
		change(rows)

		return rows
	}

	// A planet whose 30-day orbit allows a ±14-day search, with a 2.3-minute
	// ingress that would need 140,000 trials to resolve.
	long, err := NewTemplate(Geometry{Period: unit.Days(30), RadiusRatio: .005, ScaledSemimajorAxis: 30, Impact: 0, U1: .4, U2: .2})
	if err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		name   string
		m      *Template
		rows   []Exposure
		search unit.Duration
	}{
		{"nil template", nil, valid, unit.Minutes(45)},
		{"zero template", &Template{}, valid, unit.Minutes(45)},
		{"zero search", m, valid, 0},
		{"NaN search", m, valid, unit.Seconds(math.NaN())},
		{"search reaching the next transit", m, valid, unit.Hours(16)},
		{"search too fine to grid", long, valid, unit.Days(14)},
		{"unsorted", m, edit(func(r []Exposure) { r[5].Offset, r[6].Offset = r[6].Offset, r[5].Offset }), unit.Minutes(45)},
		{"repeated offset", m, edit(func(r []Exposure) { r[6].Offset = r[5].Offset }), unit.Minutes(45)},
		{"NaN flux", m, edit(func(r []Exposure) { r[3].Flux = math.NaN() }), unit.Minutes(45)},
		{"zero width", m, edit(func(r []Exposure) { r[3].Width = 0 }), unit.Minutes(45)},
		{"zero sigma", m, edit(func(r []Exposure) { r[3].Sigma = 0 }), unit.Minutes(45)},
		{"infinite sigma", m, edit(func(r []Exposure) { r[3].Sigma = math.Inf(1) }), unit.Minutes(45)},
		// Offsets whose squares overflow.
		{"unrepresentable baseline", m, []Exposure{
			{Offset: unit.Seconds(-1e200), Width: unit.Seconds(1), Flux: 1, Sigma: 1},
			{Offset: unit.Seconds(1e200), Width: unit.Seconds(1), Flux: 1, Sigma: 1},
		}, unit.Minutes(45)},
		// Errors whose squares underflow, so χ² cannot be expressed in them.
		{"unrepresentable chi square", m, edit(func(r []Exposure) {
			for i := range r {
				r[i].Sigma = 1e-200
				r[i].Flux += 1e-4 * math.Sin(float64(i))
			}
		}), unit.Minutes(45)},
	} {
		got, err := c.m.Fit(c.rows, c.search)
		if !errors.Is(err, ErrInvalidInput) || got != (Measurement{}) {
			t.Errorf("%s: got %+v, %v; want ErrInvalidInput", c.name, got, err)
		}
	}
}

func TestStatusString(t *testing.T) {
	t.Parallel()

	for s, want := range map[Status]string{
		0:                         "Status(0)",
		Measured:                  "measured",
		InsufficientCoverage:      "insufficient coverage",
		NoDip:                     "no dip",
		SearchBoundary:            "search boundary",
		AmbiguousMidpoint:         "ambiguous midpoint",
		WeakDepth:                 "weak depth",
		UnconstrainedInterval:     "unconstrained interval",
		UnconstrainedInterval + 1: "Status(8)",
	} {
		if got := s.String(); got != want {
			t.Errorf("Status %d: %q, want %q", uint8(s), got, want)
		}
	}
}

func TestMidpointKeepsTDBSubsecondPrecision(t *testing.T) {
	t.Parallel()

	seed := epoch.FromJDParts(2457000, 1355.125, epoch.TDB)
	result := Measurement{Status: Measured, Offset: unit.Seconds(.125)}

	got, ok := result.Midpoint(seed)
	if !ok || math.Abs(got.Sub(seed).Seconds()-.125) > 1e-7 {
		t.Fatalf("midpoint %v, %v: lost sub-second barycentric precision", got, ok)
	}

	if _, ok = result.Midpoint(seed.UTC()); ok {
		t.Error("accepted a UTC seed")
	}

	if _, ok = (Measurement{Status: WeakDepth}).Midpoint(seed); ok {
		t.Error("an unmeasured result gave a midpoint")
	}

	if _, ok = result.Midpoint(epoch.FromJDParts(math.Inf(1), 0, epoch.TDB)); ok {
		t.Error("accepted an infinite seed")
	}
}

// One Template serves concurrent fits; run under -race.
func TestConcurrentFitsShareATemplate(t *testing.T) {
	t.Parallel()

	m := wasp4(t)
	rows := lightCurve(m, 120, 18000, 83, .025, .001, func(off float64) float64 { return 5e-4 * math.Sin(off/97) })

	want, err := m.Fit(rows, unit.Minutes(45))
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup

	results := make([]Measurement, 8)
	for i := range results {
		wg.Go(func() { results[i], _ = m.Fit(rows, unit.Minutes(45)) })
	}

	wg.Wait()

	for i, got := range results {
		if got != want {
			t.Errorf("fit %d: %+v, want %+v", i, got, want)
		}
	}
}
