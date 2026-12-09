package pixel

import (
	"errors"
	"math"
	"slices"
	"testing"

	"github.com/TuSKan/astrogo/timeseries/vet"
	"github.com/TuSKan/astrogo/unit"
)

// testEphemeris has a transit of 3 hours at day 201, every 3.3 days.
var testEphemeris = vet.Ephemeris{Period: unit.Days(3.3), Midpoint: unit.Days(201), Duration: unit.Hours(3)}

// exposureDays is a Kepler long-cadence exposure, in days.
const exposureDays = 1765.464 / 86400

// phaseDays is day t's offset in days from the nearest transit of e.
func phaseDays(t float64, e vet.Ephemeris) float64 {
	period, mid := e.Period.Days(), e.Midpoint.Days()

	m := math.Mod(t-mid+period/2, period)
	if m < 0 {
		m += period
	}

	return m - period/2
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

// testMedian is the median of xs, by sorting, independently of the package's.
func testMedian(xs []float64) float64 {
	s := slices.Clone(xs)
	slices.Sort(s)

	if m := len(s) / 2; len(s)%2 == 1 {
		return s[m]
	}

	return (s[len(s)/2-1] + s[len(s)/2]) / 2
}

// keep is the stamp's exposures whose day keep accepts.
func keep(s Stamp, keep func(day float64) bool) Stamp {
	out := Stamp{Rows: s.Rows, Columns: s.Columns}

	for i, t := range s.TimeOffsets {
		if keep(t.Days()) {
			out.TimeOffsets = append(out.TimeOffsets, t)
			out.Flux = append(out.Flux, s.Flux[i])
			out.FluxSigma = append(out.FluxSigma, s.FluxSigma[i])
		}
	}

	return out
}

// splitmix is a fixed sequence spread evenly over [−0.5, 0.5), SplitMix64's
// output scaled.
func splitmix(i uint64) float64 {
	z := (i + 1) * 0x9E3779B97F4A7C15
	z = (z ^ z>>30) * 0xBF58476D1CE4E5B9
	z = (z ^ z>>27) * 0x94D049BB133111EB
	z ^= z >> 31

	return float64(z>>11)/(1<<53) - .5
}

// TestRefusals runs every refusal through both measurements: each is refused
// for its own reason, which the error names.
func TestRefusals(t *testing.T) {
	good := boxStamp(8)
	exposure := unit.Days(exposureDays)

	edit := func(f func(s *Stamp)) Stamp {
		s := Stamp{Rows: good.Rows, Columns: good.Columns, TimeOffsets: slices.Clone(good.TimeOffsets)}
		for i := range good.Flux {
			s.Flux = append(s.Flux, slices.Clone(good.Flux[i]))
			s.FluxSigma = append(s.FluxSigma, slices.Clone(good.FluxSigma[i]))
		}

		f(&s)

		return s
	}

	ephemeris := func(f func(e *vet.Ephemeris)) vet.Ephemeris {
		e := testEphemeris
		f(&e)

		return e
	}

	for _, c := range []struct {
		name string
		s    Stamp
		e    vet.Ephemeris
	}{
		{"no rows", edit(func(s *Stamp) { s.Rows = 0 }), testEphemeris},
		{"negative columns", edit(func(s *Stamp) { s.Columns = -2 }), testEphemeris},
		{"a flux image short", edit(func(s *Stamp) { s.Flux = s.Flux[1:] }), testEphemeris},
		{"an error image short", edit(func(s *Stamp) { s.FluxSigma = s.FluxSigma[1:] }), testEphemeris},
		{"a NaN time", edit(func(s *Stamp) { s.TimeOffsets[5] = unit.Duration(math.NaN()) }), testEphemeris},
		{"an infinite time", edit(func(s *Stamp) { s.TimeOffsets[len(s.TimeOffsets)-1] = unit.Duration(math.Inf(1)) }), testEphemeris},
		{"times out of order", edit(func(s *Stamp) { s.TimeOffsets[3], s.TimeOffsets[4] = s.TimeOffsets[4], s.TimeOffsets[3] }), testEphemeris},
		{"a flux image of the wrong size", edit(func(s *Stamp) { s.Flux[7] = s.Flux[7][:1] }), testEphemeris},
		{"an error image of the wrong size", edit(func(s *Stamp) { s.FluxSigma[7] = append(s.FluxSigma[7], 1) }), testEphemeris},
		{"an infinite flux", edit(func(s *Stamp) { s.Flux[9][1] = math.Inf(-1) }), testEphemeris},
		{"an infinite error", edit(func(s *Stamp) { s.FluxSigma[9][0] = math.Inf(1) }), testEphemeris},
		{"no duration", good, ephemeris(func(e *vet.Ephemeris) { e.Duration = 0 })},
		{"a duration of 0.23 period", good, ephemeris(func(e *vet.Ephemeris) { e.Duration = .23 * e.Period })},
		{"a NaN period", good, ephemeris(func(e *vet.Ephemeris) { e.Period = unit.Duration(math.NaN()) })},
		{"an infinite period", good, ephemeris(func(e *vet.Ephemeris) { e.Period = unit.Duration(math.Inf(1)) })},
		{"a NaN midpoint", good, ephemeris(func(e *vet.Ephemeris) { e.Midpoint = unit.Duration(math.NaN()) })},
	} {
		_, errD := Difference(c.s, exposure, c.e)
		_, errC := Centroid(c.s, c.e, nil)

		for name, err := range map[string]error{"difference": errD, "centroid": errC} {
			if !errors.Is(err, ErrInvalidInput) {
				t.Errorf("%s: %s error %v, want ErrInvalidInput", c.name, name, err)
			} else {
				t.Logf("%s: %s: %v", c.name, name, err)
			}
		}
	}

	// A NaN flux or error is an unmeasured pixel, not an invalid stamp.
	nan := edit(func(s *Stamp) { s.Flux[9][1], s.FluxSigma[10][0] = math.NaN(), math.NaN() })
	if _, err := Difference(nan, exposure, testEphemeris); err != nil {
		t.Errorf("NaN flux and error: %v", err)
	}

	for _, x := range []unit.Duration{0, -exposure, unit.Duration(math.NaN()), unit.Duration(math.Inf(1))} {
		if _, err := Difference(good, x, testEphemeris); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("exposure %v: error %v, want ErrInvalidInput", x, err)
		} else {
			t.Logf("exposure %v: %v", x, err)
		}
	}

	stamp := centroidStamp(8, []float64{8, 10, 12})
	for _, at := range [][2]float64{{math.NaN(), 0}, {0, math.Inf(1)}} {
		if _, err := Centroid(stamp, testEphemeris, [][2]float64{{1, 1}, at}); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("a source at %v: error %v, want ErrInvalidInput", at, err)
		} else {
			t.Logf("a source at %v: %v", at, err)
		}
	}
}

func TestCycleOf(t *testing.T) {
	for _, c := range []struct {
		day  float64
		want int
	}{{201, 0}, {202.64, 0}, {202.66, 1}, {199.36, 0}, {199.34, -1}, {211, 3}} {
		if got := cycleOf(unit.Days(c.day), testEphemeris); got != c.want {
			t.Errorf("cycleOf(day %g) = %d, want %d", c.day, got, c.want)
		}
	}
}
