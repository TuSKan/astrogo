package coord_test

import (
	"errors"
	"fmt"
	"math"
	"testing"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/atmosphere"
	"github.com/TuSKan/astrogo/constants"
	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/internal/gofaext"
	"github.com/TuSKan/astrogo/unit"
)

// wrightEastmanTauCeti is Wright & Eastman (2014, PASP 126, 838), Table 2:
// the barycentric correction z_B of τ Ceti seen from CTIO, at five instants
// in February 2000, as their algorithm computes it. It agrees with TEMPO's
// to 3 × 10⁻¹² (under 1 mm/s), which is the comparison the table was published
// for.
//
// The inputs are theirs, from the TEMPO2 parameter file the paper prints:
// RA 01:44:05.1275, Dec −15:56:22.4006, proper motion −1721.05 and 854.16
// mas/yr, parallax 273.96 mas, no radial velocity, at POSEPOCH MJD 48348.5625;
// and the observatory at ITRF 1814985.3, −5213916.8, −3187738.1 m.
var wrightEastmanTauCeti = []struct {
	jdUTC float64 // minus 2400000
	zB    float64
}{
	{51581.00000000000000, -0.00007942788026},
	{51581.92064076615497, -0.00007925377301},
	{51582.84128153184429, -0.00007911673949},
	{51583.76192229799926, -0.00007887624877},
	{51584.68256306368858, -0.00007841065780},
}

// february2000EOP is the IERS's Earth orientation over the five instants, from
// its finals2000A series (Bulletin A columns, MJD 51580 to 51585): polar
// motion in arcseconds and UT1−UTC in seconds, a row a day at 0h UTC, read
// linearly between them as the IERS tabulates them for.
var february2000EOP = []struct{ mjd, xp, yp, dut1 float64 }{
	{51580, 0.060024, 0.372794, 0.3254875},
	{51581, 0.061103, 0.372405, 0.3246905},
	{51582, 0.062281, 0.372141, 0.3237227},
	{51583, 0.063588, 0.371993, 0.3225948},
	{51584, 0.064857, 0.371750, 0.3213703},
	{51585, 0.065847, 0.371323, 0.3201523},
}

// errOutsideFebruary2000 is february2000's answer for an instant its rows do
// not cover.
var errOutsideFebruary2000 = errors.New("outside the February 2000 rows")

// february2000 is february2000EOP as an Earth orientation model.
type february2000 struct{}

func (february2000) EOP(mjd float64) (epoch.EOP, error) {
	rows := february2000EOP
	i := int(mjd - rows[0].mjd)

	if i < 0 || i >= len(rows)-1 {
		return epoch.EOP{}, fmt.Errorf("MJD %.3f: %w", mjd, errOutsideFebruary2000)
	}

	f := mjd - rows[i].mjd
	lerp := func(a, b float64) float64 { return a + f*(b-a) }

	return epoch.EOP{
		DUT1: lerp(rows[i].dut1, rows[i+1].dut1),
		XP:   angle.Arcsec(lerp(rows[i].xp, rows[i+1].xp)).Radians(),
		YP:   angle.Arcsec(lerp(rows[i].yp, rows[i+1].yp)).Radians(),
	}, nil
}

// wrightEastmanTolerance is in m/s: epv00's barycentric velocity differs from
// DE405's, which the paper used, by up to 4.9 mm/s, by SOFA's own comparison.
// The Earth orientation is the IERS's, so its rotation is right to a few
// micrometers per second.
const wrightEastmanTolerance = 0.005

// TestBarycentricRadialVelocityAgainstWrightEastman holds the correction for a
// star with kinematics to Wright & Eastman's own values. Over the 8.9 years
// since the catalog epoch, τ Ceti's 1.9″/yr proper motion turns the line of
// sight by 17″, and its 33 km/s across the sky turns 2.7 m/s of its velocity
// onto the line of sight. A correction without those is meters per second
// from theirs, which the test also checks, so that it cannot pass by
// comparing a fixed direction.
func TestBarycentricRadialVelocityAgainstWrightEastman(t *testing.T) {
	// Not parallel: the Earth orientation model is the process's.
	keepEOP(t)
	epoch.RegisterModel(february2000{})

	wgs84 := constants.WGS84
	lon, lat, height, status := gofaext.Gc2gde(wgs84.SemiMajorAxis.Value, constants.Derived.WGS84Flattening.Value,
		[3]float64{1814985.3, -5213916.8, -3187738.1})

	if status != 0 {
		t.Fatalf("Gc2gde: status %d", status)
	}

	ctio, err := coord.NewGeodetic(angle.Latitude{Angle: angle.Rad(lat)}, angle.Longitude{Angle: angle.Rad(lon)},
		unit.Meters(height))
	if err != nil {
		t.Fatal(err)
	}

	ra := angle.Arcsec(15 * (1*3600 + 44*60 + 5.1275))
	dec := angle.Arcsec(-(15*3600 + 56*60 + 22.4006))
	posEpoch := epoch.FromJDParts(2400000.5, 48348.5625, epoch.TT)

	tauCeti := coord.NewICRSWithKinematics(ra, dec,
		angle.Arcsec(-1.72105), angle.Arcsec(0.85416), angle.Arcsec(0.27396), 0, posEpoch)
	direction := coord.NewICRS(ra, dec)

	cMS := constants.SI2019.SpeedOfLight.Value

	var worst, fixedNearest float64

	fixedNearest = math.Inf(1)

	for _, row := range wrightEastmanTauCeti {
		ctx, err := coord.NewContext(epoch.FromJDParts(2400000, row.jdUTC, epoch.UTC), ctio,
			atmosphere.Refraction{Pressure: 0})
		if err != nil {
			t.Fatal(err)
		}

		got, err := ctx.BarycentricRadialVelocity(tauCeti, 0)
		if err != nil {
			t.Fatal(err)
		}

		fixed, err := ctx.BarycentricRadialVelocity(direction, 0)
		if err != nil {
			t.Fatal(err)
		}

		want := row.zB * cMS
		diff := got.KmPerSec()*1e3 - want

		t.Logf("JD %.8f: %.4f m/s, Wright & Eastman %.4f m/s, %+.4f m/s; a fixed direction %+.3f m/s",
			2400000+row.jdUTC, got.KmPerSec()*1e3, want, diff, fixed.KmPerSec()*1e3-want)

		worst = max(worst, math.Abs(diff))
		fixedNearest = min(fixedNearest, math.Abs(fixed.KmPerSec()*1e3-want))
	}

	if worst > wrightEastmanTolerance {
		t.Errorf("τ Ceti's correction is %.4f m/s from Wright & Eastman's at worst, past the %.3f m/s "+
			"epv00 allows", worst, wrightEastmanTolerance)
	}

	// The terms the star's motion adds are what this compares: without them
	// the correction must miss by far more than the tolerance.
	if fixedNearest < 1 {
		t.Errorf("τ Ceti as a fixed direction comes within %.4f m/s of Wright & Eastman's, "+
			"so the table cannot tell whether its motion is applied", fixedNearest)
	}
}
