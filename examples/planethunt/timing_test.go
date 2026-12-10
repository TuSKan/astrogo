package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"testing"

	"github.com/TuSKan/astrogo/timeseries/transit"
	"github.com/TuSKan/astrogo/unit"
)

func readFixture(t *testing.T, path string, dst any) {
	t.Helper()

	raw, err := os.ReadFile("testdata/" + path)
	if err != nil {
		t.Fatal(err)
	}

	if err = json.Unmarshal(raw, dst); err != nil {
		t.Fatal(err)
	}
}

func wasp4Timing(t *testing.T) (timingConfig, *transit.Template) {
	t.Helper()

	var cfg timingConfig
	readFixture(t, "wasp4-timing.json", &cfg)

	model, err := transit.NewTemplate(transit.Geometry{Period: unit.Days(cfg.PeriodDays), RadiusRatio: cfg.RadiusRatio,
		ScaledSemimajorAxis: cfg.ScaledSemimajorAxis, Impact: cfg.Impact, U1: cfg.U1, U2: cfg.U2})
	if err != nil {
		t.Fatal(err)
	}

	return cfg, model
}

// injected measures one simulated WASP-4 b transit the way the timing command
// does: a midpoint within ±5 minutes of the predicted one, a random depth and
// slope, white noise, optionally red noise with a 300 s correlation time, and
// 2.5% of exposures lost. The transit is injected with the exposure-averaged
// shape Fit itself uses, which the transit package checks against an
// independent integration of the stellar disk; what this measures is the
// noise, the detrending and the error estimate. Detrending masks around the
// predicted midpoint, so the truth reaches neither it nor the fit. A partial
// event loses its whole ingress.
func injected(t *testing.T, cfg timingConfig, model *transit.Template, cad int, red bool, seed uint64, partial bool) (transit.Measurement, float64) {
	t.Helper()

	const predicted = 1000.

	rng := rand.New(rand.NewPCG(seed, 12345))
	truth := (rng.Float64() - .5) * 600
	depth := .022 + .005*rng.Float64()
	noise := .006 * math.Sqrt(20/float64(cad))
	slope := (rng.Float64() - .5) * .00025
	ar := math.Exp(-float64(cad) / 300)
	state := rng.NormFloat64()
	phase := rng.Float64() * float64(cad)
	width := unit.Seconds(float64(cad))
	p := product{}

	for i := -7 * 3600; i < 7*3600; i += cad {
		sec := float64(i) + phase
		state = ar*state + math.Sqrt(1-ar*ar)*rng.NormFloat64()

		flux := 1 + slope*sec/3600 - depth*model.Shape(unit.Seconds(sec-truth), width) + noise*rng.NormFloat64()
		if red {
			flux += .0015 * state
		}

		if rng.Float64() < .025 || (partial && sec > truth-4400 && sec < truth-2000) {
			continue
		}

		p.Accepted = append(p.Accepted, sample{TimeBTJD: predicted + sec/86400, Flux: flux, Sigma: noise})
	}

	search := unit.Minutes(cfg.SearchMinutes)
	if err := p.detrend(transitMask(predicted, cfg.PeriodDays, (search + model.Duration()/2).Days())); err != nil {
		t.Fatal(err)
	}

	var rows []transit.Exposure

	for _, v := range p.Accepted {
		x := unit.Days(v.TimeBTJD - predicted)
		if x.Abs() < unit.Hours(cfg.WindowHours) {
			rows = append(rows, transit.Exposure{Offset: x, Width: width, Flux: v.Flux, Sigma: v.Sigma})
		}
	}

	m, err := model.Fit(rows, search)
	if err != nil {
		t.Fatal(err)
	}

	return m, truth
}

// timingSeed separates every cadence, noise group and stage, so the
// calibration and holdout trials of TestTimingCalibration never share a light
// curve.
func timingSeed(cad int, red bool, stage, i int) uint64 {
	seed := uint64(3000001 + stage*100000 + i + cad*500)
	if red {
		seed += 1000000
	}

	return seed
}

// TestTimingRecovery runs three trials per cadence and noise group as a smoke
// test; TestTimingCalibration, under the validation tag, runs the 640 trials
// the calibration factors come from.
func TestTimingRecovery(t *testing.T) {
	t.Parallel()

	cfg, model := wasp4Timing(t)

	for _, cad := range []int{20, 120} {
		for _, red := range []bool{false, true} {
			t.Run(fmt.Sprintf("cad%d/red%t", cad, red), func(t *testing.T) {
				t.Parallel()

				for i := range 3 {
					m, truth := injected(t, cfg, model, cad, red, timingSeed(cad, red, 0, i), false)
					if m.Status != transit.Measured {
						t.Fatalf("trial %d: injected transit not measured: %s", i, m.Status)
					}

					if delta := m.Offset.Seconds() - truth; !(m.Sigma > 0) || math.Abs(delta) > 5*m.Sigma.Seconds() {
						t.Errorf("trial %d: offset error %.3f s, sigma %.3f s", i, delta, m.Sigma.Seconds())
					}
				}

				if m, _ := injected(t, cfg, model, cad, red, 832103, true); m.Status != transit.InsufficientCoverage {
					t.Errorf("an event without its ingress: %s, want %s", m.Status, transit.InsufficientCoverage)
				}
			})
		}
	}
}

func TestTimingCommand(t *testing.T) {
	var p product

	path := testProduct(t, "TDB")

	var err error

	p, err = readProduct(path)
	if err != nil {
		t.Fatal(err)
	}

	var cfg timingConfig
	readFixture(t, "wasp4-timing.json", &cfg)
	cfg.TIC = p.TIC
	// Past the detrending mask, which would leave the first rows no baseline,
	// yet near enough that they fall in cycle zero's window.
	cfg.EpochBTJD = p.Accepted[0].TimeBTJD + .15

	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}

	config := t.TempDir() + "/timing.json"
	if err = os.WriteFile(config, raw, 0600); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if err = timingCommand(config, path, &buf); err != nil {
		t.Fatal(err)
	}

	var r timingReport
	if err = json.Unmarshal(buf.Bytes(), &r); err != nil || len(r.Events) == 0 || r.ConfigSHA256 == "" || r.ProductSHA256 != p.SHA256 {
		t.Fatalf("report %s, err %v", buf.Bytes(), err)
	}

	if r.DataRelease != 5 || r.ProcessingVersion != "spoc-3.3.37-20181207" {
		t.Errorf("report provenance %d %q, want the product's DATA_REL and PROCVER", r.DataRelease, r.ProcessingVersion)
	}

	if len(r.Events) == 0 || r.Events[0].Cycle != 0 || r.Events[0].Samples != 6 {
		t.Fatalf("sparse fixture events %+v, want cycle zero first, holding the six unmasked rows", r.Events)
	}

	for _, e := range r.Events {
		if e.Status != transit.InsufficientCoverage.String() || e.MidBTJD != nil {
			t.Errorf("sparse fixture cycle %d: status %q, midpoint %v; want insufficient coverage", e.Cycle, e.Status, e.MidBTJD)
		}
	}

	cfg.TIC++
	if _, err = timeProduct(p, cfg); err == nil {
		t.Fatal("accepted incorrect target")
	}
}

func TestKnownMidpointThroughFITS(t *testing.T) {
	t.Parallel()

	cfg, model := wasp4Timing(t)
	cfg.TIC = 123

	const shift = 60

	var rows [][5]float64

	for i := -150; i <= 150; i++ {
		seconds := 120 * float64(i)
		flux := 1 - .025*model.Shape(unit.Seconds(seconds-shift), unit.Seconds(120))
		rows = append(rows, [5]float64{.001, 0, cfg.EpochBTJD + seconds/86400, float64(i + 150), flux})
	}

	path := writeSPOC(t, "TDB", 120./86400, rows)

	buf, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}

	config := t.TempDir() + "/profile.json"
	if err = os.WriteFile(config, buf, 0600); err != nil {
		t.Fatal(err)
	}

	var output bytes.Buffer
	if err = timingCommand(config, path, &output); err != nil {
		t.Fatal(err)
	}

	var report timingReport
	if err = json.Unmarshal(output.Bytes(), &report); err != nil {
		t.Fatal(err)
	}

	if len(report.Events) != 1 {
		t.Fatal("wrong number of transit windows")
	}

	e := report.Events[0]
	if e.Status != transit.Measured.String() || e.Cycle != 0 || e.MidBTJD == nil || e.Half95Seconds == nil || e.Half68Seconds == nil || *e.Half95Seconds <= *e.Half68Seconds || math.Abs((*e.MidBTJD-cfg.EpochBTJD)*86400-shift) > .1 {
		t.Fatalf("incorrect FITS midpoint or calibrated intervals: %+v", e)
	}

	if c := e.Coverage; min(c.PreBaseline, c.Ingress, c.Egress, c.PostBaseline) < 1-1e-9 {
		t.Errorf("coverage %+v, want every region fully sampled", c)
	}
}
