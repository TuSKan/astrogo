package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"testing"

	"github.com/TuSKan/astrogo/timeseries/transit"
	"github.com/TuSKan/astrogo/unit"
)

type referenceShape struct {
	Step     float64 `json:"step_seconds"`
	Cadences map[string][]float64
}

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

func injected(t *testing.T, model *transit.Template, shape []float64, step float64, cad int, red bool, seed uint64, partial bool) (transit.Measurement, float64) {
	t.Helper()

	rng := rand.New(rand.NewPCG(seed, 12345))
	truth := (rng.Float64() - .5) * 600
	depth := .022 + .005*rng.Float64()
	noise := .006 * math.Sqrt(20/float64(cad))
	slope := (rng.Float64() - .5) * .00025
	ar := math.Exp(-float64(cad) / 300)
	state := rng.NormFloat64()
	phase := rng.Float64() * float64(cad)
	p := product{}

	for i := -7 * 3600; i < 7*3600; i += cad {
		sec := float64(i) + phase
		pos := math.Abs(sec-truth) / step
		j := int(pos)

		signal := 0.
		if j+1 < len(shape) {
			signal = shape[j] + (pos-float64(j))*(shape[j+1]-shape[j])
		}

		state = ar*state + math.Sqrt(1-ar*ar)*rng.NormFloat64()

		flux := 1 + slope*sec/3600 - depth*signal + noise*rng.NormFloat64()
		if red {
			flux += .0015 * state
		}

		if rng.Float64() < .025 || (partial && sec > truth-4400 && sec < truth-2000) {
			continue
		}

		p.Accepted = append(p.Accepted, sample{TimeBTJD: 1000 + sec/86400, Flux: flux, Sigma: noise})
	}

	p.detrend()

	var rows []transit.Exposure

	for _, v := range p.Accepted {
		x := unit.Days(v.TimeBTJD - 1000)
		if x.Abs() < unit.Hours(5) {
			rows = append(rows, transit.Exposure{Offset: x, Width: unit.Seconds(float64(cad)), Flux: v.Flux, Sigma: v.Sigma})
		}
	}

	m, err := model.Fit(rows, unit.Minutes(45))
	if err != nil {
		t.Fatal(err)
	}

	return m, truth
}

// Full score uses disjoint seeds for calibration and holdout; truth never enters the fitter.
func TestTimingRecovery(t *testing.T) {
	t.Parallel()

	var cfg timingConfig
	readFixture(t, "wasp4-timing.json", &cfg)

	var ref referenceShape
	readFixture(t, "timing_reference.json", &ref)

	model, err := transit.NewTemplate(transit.Geometry{Period: unit.Days(cfg.PeriodDays), RadiusRatio: cfg.RadiusRatio,
		ScaledSemimajorAxis: cfg.ScaledSemimajorAxis, Impact: cfg.Impact, U1: cfg.U1, U2: cfg.U2})
	if err != nil {
		t.Fatal(err)
	}

	full := os.Getenv("PLANETHUNT_TIMING_VALIDATION") == "1"

	for _, cad := range []int{20, 120} {
		shape := ref.Cadences[strconv.Itoa(cad)]
		if len(shape) < 2000 {
			t.Fatal("incomplete independent reference")
		}

		for _, red := range []bool{false, true} {
			t.Run(fmt.Sprintf("cad%d/red%t", cad, red), func(t *testing.T) {
				t.Parallel()

				n := 3
				if full {
					n = 80
				}

				var (
					train          []float64
					hits68, hits95 int
					cal            intervalCalibration
				)

				for _, c := range cfg.Calibration {
					if c.CadenceSeconds == float64(cad) {
						cal = c
					}
				}

				for stage := range 2 {
					for i := range n {
						seed := uint64(3000001 + stage*100000 + i + cad*500)
						if red {
							seed += 1000000
						}

						m, truth := injected(t, model, shape, ref.Step, cad, red, seed, false)
						if m.Status != transit.Measured {
							t.Errorf("missed injected transit: %s", m.Status)
							continue
						}

						delta := m.Offset.Seconds() - truth

						ratio := math.Abs(delta) / m.Sigma.Seconds()
						if stage == 0 {
							train = append(train, ratio)
						} else {
							if ratio <= cal.Factor68 {
								hits68++
							}

							if ratio <= cal.Factor95 {
								hits95++
							}
						}

						if full {
							t.Logf("SCORE %d %d %t %d %.6f %.6f", stage, cad, red, i, delta, m.Sigma.Seconds())
						}

						if !(m.Sigma > 0) || math.Abs(delta) > 8*m.Sigma.Seconds() {
							t.Errorf("offset %.3f, sigma %.3f", delta, m.Sigma.Seconds())
						}
					}
				}

				if full && len(train) == 80 {
					slices.Sort(train)
					// 90% upper order statistics for the 68.27th and 95th percentiles.
					if cal.Factor68 < train[60] || cal.Factor95 < train[78] {
						t.Fatal("profile narrower than calibration fixture")
					}

					t.Logf("holdout: %d/%d inside 68%%, %d/%d inside 95%%", hits68, n, hits95, n)

					if hits68 < 49 || hits95 < 71 {
						t.Fatal("undercoverage on blind timing fixture")
					}
				}

				m, _ := injected(t, model, shape, ref.Step, cad, red, 832103, true)
				if m.Status == transit.Measured {
					t.Fatal("missing ingress was accepted")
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
	cfg.EpochBTJD = p.Accepted[0].TimeBTJD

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

	for _, e := range r.Events {
		if e.MidBTJD != nil {
			t.Fatal("sparse fixture produced a midpoint")
		}
	}

	cfg.TIC++
	if _, err = timeProduct(p, cfg); err == nil {
		t.Fatal("accepted incorrect target")
	}
}

func TestKnownMidpointThroughFITS(t *testing.T) {
	t.Parallel()

	var cfg timingConfig
	readFixture(t, "wasp4-timing.json", &cfg)
	cfg.TIC = 123

	var truth referenceShape
	readFixture(t, "timing_reference.json", &truth)

	const shift = 60

	var rows [][5]float64

	for i := -150; i <= 150; i++ {
		seconds := 120 * i
		j := int(math.Abs(float64(seconds-shift)) / truth.Step)

		flux := 1.
		if j < len(truth.Cadences["120"]) {
			flux -= .025 * truth.Cadences["120"][j]
		}

		rows = append(rows, [5]float64{.001, 0, cfg.EpochBTJD + float64(seconds)/86400, float64(i + 150), flux})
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
	if e.Status != transit.Measured || e.Cycle != 0 || e.MidBTJD == nil || e.Half95Seconds == nil || e.Half68Seconds == nil || *e.Half95Seconds <= *e.Half68Seconds || math.Abs((*e.MidBTJD-cfg.EpochBTJD)*86400-shift) > .1 {
		t.Fatalf("incorrect FITS midpoint or calibrated intervals: %+v", e)
	}
}
