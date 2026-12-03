//go:build integration

package plan_test

import (
	"testing"

	eph "github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/internal/metrology"
	"github.com/TuSKan/astrogo/plan"
)

// TestBarycentricDelayOverAJPLKernelAgainstHorizons is
// TestBarycentricDelayAgainstHorizons with the Earth from JPL's DE440s, as
// the suite plan.ltt.delay_jpl: the whole delay over a JPL kernel against
// Horizons' DE441, 175 cases.
func TestBarycentricDelayOverAJPLKernelAgainstHorizons(t *testing.T) {
	ref := loadLTTReference(t)

	prov, err := eph.NewProvider(kernelContext(t), eph.Planets, "de440s")
	requireKernel(t, "DE440s provider", err)

	t.Cleanup(func() { _ = prov.Close() })

	delay := metrology.NewSuite("plan.ltt.delay_jpl", horizonsReference(ref), lttJPLDelayContract)

	for _, c := range lttCases(t, ref) {
		got, err := plan.BarycentricDelay(c.site, c.target, epoch.FromGo(c.observed), prov)
		if err != nil {
			t.Fatal(err)
		}

		delay.Add(metrology.Sample{Error: got.Seconds() - c.want, Label: c.label})
	}

	delay.Report(t)
}

// lttJPLDelayContract bounds the whole delay over DE440s, NAIF's extract of
// DE440, against DE441. The site's part keeps its contract, 1.46 µs, since
// plan's tests pin Earth orientation to zero as coord's do. The Earth adds
// DE440's position against DE441's: JPL gives the planets as agreeing within
// a meter over DE440's span and the Moon within about 10 m a century from
// now, and the Earth moves by 1/82.3 of the Moon's difference about their
// barycenter, so 1.12 m, 3.7 ns.
var lttJPLDelayContract = metrology.MustContract(1.5e-6, "s",
	"the site's part, 1.46 µs, and DE440's Earth against DE441's, within 1 m for the planets "+
		"and 10 m/82.3 for the Moon's share: 1.12 m, 3.7 ns",
	"JPL's DE440/DE441 export notes (ssd.jpl.nasa.gov/planets/eph_export.html); plan/barycentric_delay.go")
