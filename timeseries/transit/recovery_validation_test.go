//go:build validation

package transit

import (
	"fmt"
	"math"
	"math/rand/v2"
	"testing"

	"github.com/TuSKan/astrogo/internal/metrology"
	"github.com/TuSKan/astrogo/unit"
)

// Injection and recovery: whether Sigma is an honest one-sigma error, which
// no comparison with another program can show. Each trial puts a transit at a
// random midpoint in noise of known statistics, fits it blind, and records
// the miss in units of the Sigma the fit reported. If Sigma is right the
// standardized misses are unit normal: 68.3% within 1, 95% within 1.96.
//
// Correlated noise is the case that matters. It is drawn as a first-order
// autoregressive process on a 10 s grid and averaged over each exposure, as
// the detector averages it, with its correlation time set against the
// ingress τ: a third of it for WASP-4 b, all of it for a long-ingress
// planet, where noise correlated over most of an hour moves ingress and
// egress together.

type regime struct {
	name    string
	g       Geometry
	depth   float64 // the injected central deficit
	cadence float64 // seconds, each exposure as long
	white   float64 // per-exposure white noise
	red     float64 // standard deviation of the correlated process, before exposure averaging
	corr    float64 // its correlation time, seconds
	window  float64 // the fitted exposures span ±window seconds
	search  float64 // the midpoint search, ± seconds
}

func recoveryRegimes(t *testing.T) []regime {
	t.Helper()

	wasp4 := modelCases()[0].g
	// Ingress 46.6 min, first to fourth contact 4.16 h.
	long := Geometry{Period: unit.Days(30), RadiusRatio: .08, ScaledSemimajorAxis: 40, Impact: .8, U1: .4, U2: .25}

	out := make([]regime, 0, 12)

	for _, cad := range []float64{20, 120, 600, 1800} {
		// Photon-limited scaling from 6000 ppm in 20 s.
		white := .006 * math.Sqrt(20/cad)
		out = append(out,
			regime{fmt.Sprintf("WASP-4 b, %g s, white", cad), wasp4, .025, cad, white, 0, 0, 5 * 3600, 2700},
			regime{fmt.Sprintf("WASP-4 b, %g s, correlated", cad), wasp4, .025, cad, white, .0015, 350, 5 * 3600, 2700})
	}

	for _, cad := range []float64{120, 1800} {
		white := .002 * math.Sqrt(120/cad)
		out = append(out,
			regime{fmt.Sprintf("long ingress, %g s, white", cad), long, .007, cad, white, 0, 0, 7 * 3600, 3600},
			regime{fmt.Sprintf("long ingress, %g s, correlated", cad), long, .007, cad, white, .0008, 2800, 7 * 3600, 3600})
	}

	return out
}

// inject builds one trial's exposures and returns them with the true
// midpoint. The trial is reproducible from seed.
func (r regime) inject(m *Template, seed uint64) ([]Exposure, float64) {
	rng := rand.New(rand.NewPCG(seed, 0x7472616e73697400))
	truth := (rng.Float64()*2 - 1) * r.search / 3
	slope := (rng.Float64()*2 - 1) * 2e-7
	phase := rng.Float64() * r.cadence

	const fine = 10.

	// The correlated process on the fine grid, started from its stationary
	// distribution.
	n := int(2*(r.window+r.cadence)/fine) + 2
	process := make([]float64, n)
	ar := math.Exp(-fine / max(r.corr, fine))

	state := rng.NormFloat64()
	for i := range process {
		state = ar*state + math.Sqrt(1-ar*ar)*rng.NormFloat64()
		process[i] = r.red * state
	}

	var rows []Exposure

	for off := -r.window + phase; off <= r.window; off += r.cadence {
		white := r.white * rng.NormFloat64()
		if rng.Float64() < .025 {
			continue
		}

		red := 0.

		if r.red > 0 {
			lo := int((off - r.cadence/2 + r.window + r.cadence) / fine)
			hi := int((off + r.cadence/2 + r.window + r.cadence) / fine)

			for i := lo; i < hi; i++ {
				red += process[i]
			}

			red /= float64(max(1, hi-lo))
		}

		flux := 1 + slope*off - r.depth*m.average(off-truth, r.cadence) + white + red
		rows = append(rows, Exposure{Offset: unit.Seconds(off), Width: unit.Seconds(r.cadence), Flux: flux, Sigma: r.white})
	}

	return rows, truth
}

func TestRecoveredMidpointsMatchTheirErrors(t *testing.T) {
	t.Parallel()

	const trials = 200

	contract := metrology.MustContract(5, "σ",
		"with Sigma an honest one-sigma error, a miss beyond 5σ has probability 5.7e-7 per transit, so one "+
			"in a few hundred trials says Sigma is too small",
		"the unit normal distribution")
	suites := map[bool]*metrology.Suite{}

	for _, correlated := range []bool{false, true} {
		kind := "white"
		if correlated {
			kind = "correlated"
		}

		suites[correlated] = metrology.NewSuite("timeseries.transit.recovery."+kind, metrology.Reference{
			Kind:   metrology.KindInvariant,
			Name:   "injected transits in " + kind + " noise",
			Source: "the injected midpoint, which the fit never sees",
		}, contract)
	}

	for ri, r := range recoveryRegimes(t) {
		m, err := NewTemplate(r.g)
		if err != nil {
			t.Fatalf("%s: %v", r.name, err)
		}

		var within1, within196, measured int

		for i := range trials {
			rows, truth := r.inject(m, uint64(1000*ri+i))

			got, err := m.Fit(rows, unit.Seconds(r.search))
			if err != nil {
				t.Fatalf("%s, trial %d: %v", r.name, i, err)
			}

			// Every injected transit is far above the detection limits, so
			// only the random gaps may withhold one, by leaving less than half
			// of an ingress, egress or baseline sampled.
			if got.Status == InsufficientCoverage {
				continue
			}

			if got.Status != Measured {
				t.Errorf("%s, trial %d: %v, coverage %+v", r.name, i, got.Status, got.Coverage)
				continue
			}

			measured++
			z := (got.Offset.Seconds() - truth) / got.Sigma.Seconds()

			if math.Abs(z) <= 1 {
				within1++
			}

			if math.Abs(z) <= 1.96 {
				within196++
			}

			suites[r.red > 0].Add(metrology.Sample{Error: z, Label: r.name,
				Context: fmt.Sprintf("trial %d: miss %.2f s, Sigma %.2f s", i, got.Offset.Seconds()-truth, got.Sigma.Seconds())})
		}

		t.Logf("%s: %d of %d measured, %d within 1σ, %d within 1.96σ", r.name, measured, trials, within1, within196)

		// One 1800 s exposure is longer than half an ingress, so a gap
		// withholds a few of those trials; at most one in ten is expected.
		if measured < trials*9/10 {
			t.Errorf("%s: only %d of %d injected transits measured", r.name, measured, trials)
		}

		// In white noise Sigma is exact in expectation, and the fit's own
		// variance is one of the estimates it takes the largest of, so the
		// coverage must reach the unit normal's less three binomial standard
		// deviations. In correlated noise the estimate has fewer degrees of
		// freedom, as many as the window holds independent stretches of the
		// noise, and its scatter thickens the tails: those regimes are
		// recorded in the suite rather than held to a normal's coverage.
		if r.red > 0 {
			continue
		}

		for _, c := range []struct{ inside, p float64 }{{float64(within1), .6827}, {float64(within196), .95}} {
			n := float64(measured)
			if c.inside < n*c.p-3*math.Sqrt(n*c.p*(1-c.p)) {
				t.Errorf("%s: %g of %g within the %.1f%% interval: Sigma is too small", r.name, c.inside, n, 100*c.p)
			}
		}
	}

	suites[false].Report(t)
	suites[true].Report(t)
}
