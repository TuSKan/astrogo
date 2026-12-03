package coord

import (
	"math"
	"math/big"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/atmosphere"
	"github.com/TuSKan/astrogo/constants"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/unit"
	"github.com/TuSKan/astrogo/vector"
)

// termsContext is a Context at the geocenter's longitude and latitude zero, on
// the ellipsoid, at when.
func termsContext(t *testing.T, when time.Time) *Context {
	t.Helper()

	site, err := NewGeodetic(angle.LatDeg(0), angle.LonDeg(0), unit.Meters(0))
	if err != nil {
		t.Fatal(err)
	}

	ctx, err := NewContext(epoch.FromGo(when), site, atmosphere.Refraction{Pressure: 0})
	if err != nil {
		t.Fatal(err)
	}

	return ctx
}

// barnardsStar is Barnard's star as SIMBAD gives it (CfA mirror, 2026-12-03):
// position, proper motion and parallax from Gaia EDR3 (2020yCat.1350....0G)
// at J2000.0, and the radial velocity of 2018MNRAS.475.1960F.
func barnardsStar() ICRS {
	return NewICRSWithKinematics(angle.Deg(269.4520769586187), angle.Deg(4.693364966576667),
		angle.Arcsec(-0.801551), angle.Arcsec(10.362394), angle.Arcsec(0.5469759),
		unit.KmPerSec(-110.11), epoch.J2000())
}

// TestBarycentricShiftIsEquation28 holds the correction to Wright & Eastman's
// (2014) Eq. 28 as they write it, a product of the observer's factors and the
// star's ratio less the two small terms,
//
//	z_B = (1+shift)(1+β⊕·ρ̂)(1+β_s·r̂₀)/(1+β_s·ρ̂) − 1 − z_LT − z_SD,
//
// evaluated at 256 bits from the same terms, so a sign slipped in the
// expansion the code evaluates instead shows here. Barnard's star in 2026
// makes every term large: z_LT is 1.5e-10, which a wrong sign doubles.
func TestBarycentricShiftIsEquation28(t *testing.T) {
	t.Parallel()

	ctx := termsContext(t, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	star := barnardsStar()

	got, err := ctx.barycentricShift(star)
	if err != nil {
		t.Fatal(err)
	}

	shift, err := ctx.ObserverFrameShift()
	if err != nil {
		t.Fatal(err)
	}

	rho, q, zLT := ctx.lineOfSight(star)
	zSD := ctx.shapiroShift(rho)
	a := vector.V3(ctx.astrom.V[0], ctx.astrom.V[1], ctx.astrom.V[2]).Dot(rho)

	const prec = 256

	one := new(big.Float).SetPrec(prec).SetInt64(1)
	factor := func(x float64) *big.Float {
		return new(big.Float).SetPrec(prec).Add(one, new(big.Float).SetPrec(prec).SetFloat64(x))
	}

	want := factor(shift)
	want.Mul(want, factor(a))
	want.Mul(want, factor(q))
	want.Sub(want, one)
	want.Sub(want, new(big.Float).SetPrec(prec).SetFloat64(zLT))
	want.Sub(want, new(big.Float).SetPrec(prec).SetFloat64(zSD))

	w, _ := want.Float64()

	if zLT > -1e-10 {
		t.Fatalf("test setup: z_LT is %g, want about -1.5e-10 for Barnard's star", zLT)
	}

	t.Logf("z_B %.17g, the product %.17g: %.2g apart", got, w, got-w)

	// The expansion rounds at a few units in the last place of its largest
	// term, a ~1e-4, so 1e-20 each; 1e-18 leaves room for a fused multiply-add
	// rounding differently, and is still 1e8 times under z_LT.
	if math.Abs(got-w) > 1e-18 {
		t.Errorf("z_B %.17g, Eq. 28 as a product gives %.17g", got, w)
	}
}

// TestLineOfSightTakesTheBarycentricArrivalTime: the star is placed where it
// was when the light now arriving reaches the barycenter. That is later than
// the observer's moment when the observer is nearer the star than the
// barycenter is, by the observer's offset toward the star over c. Here the
// star lies along the observer's own offset, so the delay is the whole of it,
// about 499 s, and a fictitious 1000″/yr proper motion moves the star 77
// nanoradians in that time.
func TestLineOfSightTakesTheBarycentricArrivalTime(t *testing.T) {
	t.Parallel()

	ctx := termsContext(t, time.Date(2026, 3, 20, 0, 0, 0, 0, time.UTC))

	observer := vector.V3(ctx.astrom.Eb[0], ctx.astrom.Eb[1], ctx.astrom.Eb[2])
	toward := ICRSFromUnitVector(observer)

	// No parallax, so the line of sight is the direction moved by the proper
	// motion and nothing else.
	star := NewICRSWithKinematics(toward.RA(), toward.Dec(), 0, angle.Arcsec(1000), 0, 0, epoch.J2000())
	rho, q, zLT := ctx.lineOfSight(star)

	if q != 0 || zLT != 0 {
		t.Errorf("a star with no parallax got q %g and z_LT %g, want neither", q, zLT)
	}

	now1, now2 := ctx.t.TT().JDParts()
	j1, j2 := epoch.J2000().TT().JDParts()
	years := ((now1 - j1) + (now2 - j2)) / 365.25

	delaySeconds := observer.Norm() * constants.IAU.AstronomicalUnit.Value / constants.SI2019.SpeedOfLight.Value
	if delaySeconds < 490 || delaySeconds > 505 {
		t.Fatalf("test setup: the observer is %.1f light-seconds from the barycenter, want about 499", delaySeconds)
	}

	r0hat := star.ToUnitVector()
	north := vector.V3(-math.Sin(star.Dec().Radians())*math.Cos(star.RA().Radians()),
		-math.Sin(star.Dec().Radians())*math.Sin(star.RA().Radians()), math.Cos(star.Dec().Radians()))
	mu := north.MulScalar(angle.Arcsec(1000).Radians())

	at := func(seconds float64) vector.Vec3 {
		return r0hat.Add(mu.MulScalar(years + seconds/(365.25*86400))).Unit()
	}

	if off := angleBetween(rho, at(delaySeconds)); off > 1e-12 {
		t.Errorf("line of sight is %.3g rad from the star at the barycentric arrival time", off)
	}

	if off := angleBetween(rho, at(0)); off < 7e-8 {
		t.Errorf("line of sight is only %.3g rad from the star at the observer's own moment; "+
			"the delay moves it 77 nanoradians", off)
	}
}

// angleBetween is the angle between two unit vectors, in radians, accurate at
// small angles where an arccosine is not.
func angleBetween(a, b vector.Vec3) float64 {
	return 2 * math.Asin(a.Sub(b).Norm()/2)
}

// TestStarMotionTermsOfBarnardsStar checks the two terms the star's own
// motion adds against the closed forms Wright & Eastman (2014) derive them
// from, for the star where they are largest.
//
// The ratio refers the radial velocity to the star's catalog direction, so
// it takes out the secular acceleration, v_t·μ per year: 4.54 m/s/yr here,
// 122 m/s over the 26.9 years since J2000.0. It differs from that product by
// the terms the closed form drops: the parallax's turn of the line of sight,
// μ·x, 0.24 m/s, the second order in μ·Δt, 0.1 m/s, and the ratio's
// denominator, 0.05 m/s.
//
// z_LT is their Eq. 18, v_r·v_t·μ·Δt/c², −4.5 cm/s.
func TestStarMotionTermsOfBarnardsStar(t *testing.T) {
	t.Parallel()

	ctx := termsContext(t, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	star := barnardsStar()

	_, q, zLT := ctx.lineOfSight(star)

	cKmS := constants.SI2019.SpeedOfLight.Value / 1e3
	kmPerAU := constants.IAU.AstronomicalUnit.Value / 1e3
	yearSeconds := 365.25 * 86400

	mu := math.Hypot(star.PmRA().Radians(), star.PmDec().Radians()) // rad/yr
	tangential := mu * (1 / star.Parallax().Radians()) * kmPerAU / yearSeconds
	years := (ctx.t.TT().JD() - epoch.J2000().TT().JD()) / 365.25

	rate := tangential * mu // km/s per year
	if rate*1e3 < 4.5 || rate*1e3 > 4.6 {
		t.Errorf("secular acceleration %.3f m/s/yr; the documentation gives 4.5", rate*1e3)
	}

	want := -rate * years
	if diff := q*cKmS - want; math.Abs(diff)*1e3 > 0.5 {
		t.Errorf("ratio term %.4f m/s, the secular acceleration %.4f m/s over %.2f years: %.3f m/s apart, "+
			"past the 0.5 m/s the dropped terms reach", q*cKmS*1e3, want*1e3, years, diff*1e3)
	}

	wantLT := star.RV().KmPerSec() * tangential * mu * years / (cKmS * cKmS)
	if math.Abs(zLT-wantLT) > 1e-3*math.Abs(wantLT) {
		t.Errorf("z_LT %.4g, Eq. 18 gives %.4g", zLT, wantLT)
	}

	if got := zLT * cKmS * 1e3; got > -0.044 || got < -0.046 {
		t.Errorf("z_LT is %.4f m/s; the documentation gives 4.5 cm/s", got)
	}

	t.Logf("Barnard's star at %.2f years: ratio %.3f m/s against %.3f m/s of secular acceleration; z_LT %.4f m/s",
		years, q*cKmS*1e3, want*1e3, zLT*cKmS*1e3)
}

// TestProperMotionTurnsTheProjectionOfBarnardsStar: over 2026, its proper
// motion since J2000.0 moves the projection of the observer's velocity by up
// to 19 m/s, as the documentation gives it. The 280″ it has moved is
// 1.36e-3 rad, which would be 40 m/s of Earth's 29.8 km/s, but the motion is
// nearly due north and Earth's velocity lies in the ecliptic, so only part of
// it ever projects.
func TestProperMotionTurnsTheProjectionOfBarnardsStar(t *testing.T) {
	t.Parallel()

	star := barnardsStar()
	r0hat := star.ToUnitVector()
	c := constants.SI2019.SpeedOfLight.Value

	var largest float64

	for day := 0; day < 365; day += 5 {
		ctx := termsContext(t, time.Date(2026, 1, 1+day, 0, 0, 0, 0, time.UTC))
		rho, _, _ := ctx.lineOfSight(star)
		beta := vector.V3(ctx.astrom.V[0], ctx.astrom.V[1], ctx.astrom.V[2])

		largest = max(largest, math.Abs(beta.Dot(rho.Sub(r0hat)))*c)
	}

	t.Logf("largest change in the projection over 2026: %.2f m/s", largest)

	if largest < 18 || largest >= 20 {
		t.Errorf("proper motion moves the projection by %.2f m/s at most; the documentation gives up to 19", largest)
	}
}

// TestShapiroShiftIsTheDelaysDerivative: shapiroShift is the rate at which
// the Shapiro delay, −(2GM☉/c³)·ln(1 + ĥ·ρ̂), changes as the observer moves,
// here differenced over a minute for a direction 2° from the Sun. It uses
// the observer's barycentric velocity where the delay turns with the
// heliocentric one; the Sun's barycentric velocity, under 16 m/s, is 5e-4
// of Earth's.
func TestShapiroShiftIsTheDelaysDerivative(t *testing.T) {
	t.Parallel()

	when := time.Date(2026, 1, 3, 12, 0, 0, 0, time.UTC)
	ctx := termsContext(t, when)

	fromSun := vector.V3(ctx.astrom.Eh[0], ctx.astrom.Eh[1], ctx.astrom.Eh[2])
	beta := vector.V3(ctx.astrom.V[0], ctx.astrom.V[1], ctx.astrom.V[2])
	across := beta.Sub(fromSun.MulScalar(beta.Dot(fromSun))).Unit()

	// 2° from the Sun's direction, toward where the observer is heading.
	rho := fromSun.MulScalar(-math.Cos(2 * math.Pi / 180)).Add(across.MulScalar(math.Sin(2 * math.Pi / 180)))

	c := constants.SI2019.SpeedOfLight.Value
	scale := 2 * constants.Ephemeris.SunGravitationalParameter.Value / (c * c * c)

	delay := func(at time.Time) float64 {
		h := termsContext(t, at).astrom.Eh

		return -scale * math.Log(1+vector.V3(h[0], h[1], h[2]).Dot(rho))
	}

	const half = 30 * time.Second

	rate := (delay(when.Add(half)) - delay(when.Add(-half))) / (2 * half.Seconds())
	got := ctx.shapiroShift(rho)

	t.Logf("2° from the Sun: shapiroShift %.6g (%.4f m/s), the delay's rate %.6g", got, got*c, rate)

	if math.Abs(got-rate) > 1e-3*math.Abs(rate) {
		t.Errorf("shapiroShift %.6g, the delay changes at %.6g", got, rate)
	}
}

// TestShapiroShiftAt18DegreesFromTheSun: for a target 18° from the Sun, as
// near as one can be at night, the Shapiro term stays under the 4 mm/s the
// documentation gives, near perihelion, where it is largest.
func TestShapiroShiftAt18DegreesFromTheSun(t *testing.T) {
	t.Parallel()

	ctx := termsContext(t, time.Date(2026, 1, 3, 12, 0, 0, 0, time.UTC))

	toSun := vector.V3(-ctx.astrom.Eh[0], -ctx.astrom.Eh[1], -ctx.astrom.Eh[2])
	east := vector.V3(0, 0, 1).Cross(toSun).Unit()
	north := toSun.Cross(east)

	c := constants.SI2019.SpeedOfLight.Value
	elongation := 18 * math.Pi / 180

	var largest float64

	for deg := range 360 {
		around := float64(deg) * math.Pi / 180
		ring := east.MulScalar(math.Cos(around)).Add(north.MulScalar(math.Sin(around)))
		rho := toSun.MulScalar(math.Cos(elongation)).Add(ring.MulScalar(math.Sin(elongation)))

		largest = max(largest, math.Abs(ctx.shapiroShift(rho))*c)
	}

	t.Logf("Shapiro term 18° from the Sun at perihelion: at most %.4f m/s", largest)

	if largest >= 0.004 || largest < 0.003 {
		t.Errorf("Shapiro term reaches %.4f m/s 18° from the Sun; the documentation gives under 4 mm/s", largest)
	}
}

// TestKinematicsWithoutMotionAreAFixedDirection: a star whose kinematics
// record no proper motion and no parallax, a radial velocity alone, is
// corrected exactly as the bare direction is, and a zero epoch is J2000.0.
func TestKinematicsWithoutMotionAreAFixedDirection(t *testing.T) {
	t.Parallel()

	ctx := termsContext(t, time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC))
	ra, dec := angle.Deg(120), angle.Deg(-30)

	bare, err := ctx.BarycentricRadialVelocity(NewICRS(ra, dec), unit.KmPerSec(12))
	if err != nil {
		t.Fatal(err)
	}

	still := NewICRSWithKinematics(ra, dec, 0, 0, 0, unit.KmPerSec(12), epoch.FromJD(2457389.0, epoch.TT))

	got, err := ctx.BarycentricRadialVelocity(still, unit.KmPerSec(12))
	if err != nil {
		t.Fatal(err)
	}

	if got != bare {
		t.Errorf("a star with no motion: %v, the bare direction %v", got, bare)
	}

	moving := func(at epoch.Time) unit.Velocity {
		star := NewICRSWithKinematics(ra, dec, angle.Arcsec(0.5), angle.Arcsec(-0.3), angle.Arcsec(0.1), 0, at)

		v, err := ctx.BarycentricRadialVelocity(star, unit.KmPerSec(12))
		if err != nil {
			t.Fatal(err)
		}

		return v
	}

	if zero, j2000 := moving(epoch.Time{}), moving(epoch.J2000()); zero != j2000 {
		t.Errorf("a zero epoch gives %v, J2000.0 %v", zero, j2000)
	}
}

// TestShapiroShiftThroughTheSunsCenter: a line of sight straight through the
// Sun's center, where the derivative is zero over zero, is given no Shapiro
// term rather than a NaN.
func TestShapiroShiftThroughTheSunsCenter(t *testing.T) {
	t.Parallel()

	ctx := termsContext(t, time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC))
	ctx.astrom.Eh = [3]float64{1, 0, 0}

	if got := ctx.shapiroShift(vector.V3(-1, 0, 0)); got != 0 {
		t.Errorf("through the Sun's center: %g, want 0", got)
	}
}
