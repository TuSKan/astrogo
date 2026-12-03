package plan

import (
	"fmt"
	"math"

	"github.com/TuSKan/astrogo/angle"
	eph "github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/vector"
)

// Libration is how the Moon is turned toward an observer at one instant, and
// where the Sun lights it.
type Libration struct {
	// Longitude and Latitude are the selenographic longitude, east positive,
	// in (−180°, 180°], and latitude of the point at the center of the Moon's
	// disc: the librations in longitude and in latitude. A positive longitude
	// brings the Moon's east limb into view, a positive latitude its north
	// pole.
	Longitude, Latitude angle.Angle

	// PositionAngle is the position angle of the Moon's north pole on the
	// sky, from the direction of Earth's true pole of date through east, in
	// [0°, 360°).
	PositionAngle angle.Angle

	// Colongitude is the Sun's selenographic colongitude, 90° less the
	// longitude of the sub-solar point, in [0°, 360°): the longitude of the
	// morning terminator, counted westward. It is near 0° at first quarter,
	// 90° at full Moon, 180° at last quarter and 270° at new Moon.
	// SubsolarLatitude is the sub-solar point's latitude.
	Colongitude, SubsolarLatitude angle.Angle
}

// MoonLibration returns the Moon's libration at t as seen from site, or from
// the geocenter when site is nil, with the position angle of its axis and
// where the Sun lights it. prov supplies the positions; nil is
// [eph.Default].
//
// The geocentric libration is the one almanacs tabulate. A site sees the
// Moon from up to an Earth radius away, which subtends about 0.95° at the
// Moon, so its libration differs from the geocenter's by up to that much:
// the diurnal libration. Unlike the constraints, which refuse a nil site,
// MoonLibration takes nil to mean the geocenter.
//
// The Moon's orientation is the IAU's (Archinal et al. 2011, Table 2, as
// NAIF's pck00011 carries it), a trigonometric approximation to the Moon's
// mean-Earth/polar-axis frame, so the libration is the total one, optical
// and physical. NAIF puts the approximation within 0.0051° of the DE421
// frame, and 0.0024° on average, over 2000–2020.
//
// Each field is the quantity JPL Horizons tabulates, taken as Horizons takes
// it, with the Moon turned as it was when its light left it, at t less the
// light time. The disc's center is the point under the astrometric
// direction, corrected for the light time but not for aberration (Horizons'
// quantity 14). The position angle is measured at the Moon's apparent place
// (quantity 17). The Sun stands where its light reaches the Moon from, about
// 20″ from its geometric direction by the Moon's motion about it (quantity
// 15). With [eph.Default], whose Moon is within 10″ of DE440, every field is
// within 0.0078° of Horizons (docs/VALIDATION.md).
func MoonLibration(t epoch.Time, site *Site, prov eph.Provider) (Libration, error) {
	if prov == nil {
		prov = eph.Default()
	}

	obs := eph.Geocenter()

	if site != nil {
		ctx, err := siteContext(t, site)
		if err != nil {
			return Libration{}, fmt.Errorf("plan: libration: %w", err)
		}

		obs = eph.Site(ctx)
	}

	in := eph.At(prov, t)

	sun, err := in.Geometric(eph.Sun, eph.SolarSystemBarycenter)
	if err != nil {
		return Libration{}, fmt.Errorf("plan: libration: the Sun about the barycenter: %w", err)
	}

	moon, err := in.Geometric(eph.Moon, eph.SolarSystemBarycenter)
	if err != nil {
		return Libration{}, fmt.Errorf("plan: libration: the Moon about the barycenter: %w", err)
	}

	astrometric, err := in.Astrometric(eph.Moon, obs)
	if err != nil {
		return Libration{}, fmt.Errorf("plan: libration: the Moon: %w", err)
	}

	apparent, err := in.Apparent(eph.Moon, obs)
	if err != nil {
		return Libration{}, fmt.Errorf("plan: libration: the Moon's apparent place: %w", err)
	}

	jd1, jd2 := t.TDB().JDParts()
	frame := moonFrameAt((jd1 - 2451545.0) + jd2 - astrometric.Pos.Norm()/lightAUPerDay)

	lon, lat := frame.subPoint(astrometric.Pos.MulScalar(-1))

	// Sunlight reaches the Moon, in the Moon's own frame, from the Sun's
	// direction plus the Moon's velocity over c: aberration to first order,
	// whose second order is 10⁻⁸ rad.
	sunlight := sun.Pos.Sub(moon.Pos).Unit().Add(moon.Vel.DivScalar(lightAUPerDay))
	sunLon, sunLat := frame.subPoint(sunlight)

	return Libration{
		Longitude:        angle.Deg(lon).Wrap180(),
		Latitude:         angle.Deg(lat),
		PositionAngle:    positionAngleOnSky(frame.pole, apparent.Pos, truePole(t)),
		Colongitude:      angle.Deg(90 - sunLon).Wrap360(),
		SubsolarLatitude: angle.Deg(sunLat),
	}, nil
}

// moonFrame is the Moon's body-fixed frame on the ICRF's axes: its north pole,
// the ascending node of its equator on the ICRF equator, the direction 90°
// east of the node along its equator, and the angle of its prime meridian
// east of the node, in degrees.
type moonFrame struct {
	pole, node, east vector.Vec3
	w                float64
}

// subPoint returns the selenographic longitude, east positive, and latitude,
// in degrees, of the point on the Moon under the direction dir from its
// center.
func (f moonFrame) subPoint(dir vector.Vec3) (lon, lat float64) {
	u := dir.Unit()

	lon = math.Atan2(u.Dot(f.east), u.Dot(f.node))*180/math.Pi - f.w
	lat = math.Asin(math.Max(-1, math.Min(1, u.Dot(f.pole)))) * 180 / math.Pi

	return lon, lat
}

// moonFrameAt is the Moon's frame d days (TDB) after J2000.0, by the IAU's
// rotation elements: the pole's right ascension α₀ and declination δ₀ in the
// ICRF, and the prime meridian's angle W, each a polynomial in time and a
// series in the thirteen Earth–Moon arguments E1–E13.
//
// The coefficients are NAIF's pck00011 entries BODY301_POLE_RA,
// BODY301_POLE_DEC, BODY301_PM, BODY301_NUT_PREC_RA, _DEC and _PM, and the
// arguments the degrees-per-day constants its comments give for
// BODY3_NUT_PREC_ANGLES: the IAU 2009 values (Archinal et al. 2011, Table 2),
// which the 2015 report left in place. The series are sines in α₀ and W and
// cosines in δ₀, as the PCK's convention has them.
func moonFrameAt(d float64) moonFrame {
	const deg = math.Pi / 180

	cent := d / 36525

	ra := 269.9949 + 0.0031*cent
	dec := 66.5392 + 0.0130*cent
	w := 38.3213 + 13.17635815*d - 1.4e-12*d*d

	for i, e := range moonArguments {
		s, c := math.Sincos((e[0] + e[1]*d) * deg)

		ra += moonPoleRA[i] * s
		dec += moonPoleDec[i] * c
		w += moonMeridian[i] * s
	}

	sinRA, cosRA := math.Sincos(ra * deg)
	sinDec, cosDec := math.Sincos(dec * deg)

	return moonFrame{
		pole: vector.Vec3{X: cosDec * cosRA, Y: cosDec * sinRA, Z: sinDec},
		node: vector.Vec3{X: -sinRA, Y: cosRA},
		east: vector.Vec3{X: -sinDec * cosRA, Y: -sinDec * sinRA, Z: cosDec},
		w:    w,
	}
}

// moonArguments are E1–E13, each a degrees-at-J2000 and degrees-per-day pair.
var moonArguments = [13][2]float64{
	{125.045, -0.0529921},
	{250.089, -0.1059842},
	{260.008, 13.0120009},
	{176.625, 13.3407154},
	{357.529, 0.9856003},
	{311.589, 26.4057084},
	{134.963, 13.0649930},
	{276.617, 0.3287146},
	{34.226, 1.7484877},
	{15.134, -0.1589763},
	{119.743, 0.0036096},
	{239.961, 0.1643573},
	{25.053, 12.9590088},
}

// moonPoleRA, moonPoleDec and moonMeridian are the series coefficients of α₀,
// δ₀ and W on E1–E13, in degrees.
var (
	moonPoleRA = [13]float64{
		-3.8787, -0.1204, 0.0700, -0.0172,
		0.0, 0.0072, 0.0, 0.0,
		0.0, -0.0052, 0.0, 0.0,
		0.0043,
	}
	moonPoleDec = [13]float64{
		1.5419, 0.0239, -0.0278, 0.0068,
		0.0, -0.0029, 0.0009, 0.0,
		0.0, 0.0008, 0.0, 0.0,
		-0.0009,
	}
	moonMeridian = [13]float64{
		3.5610, 0.1208, -0.0642, 0.0158,
		0.0252, -0.0066, -0.0047, -0.0046,
		0.0028, 0.0052, 0.0040, 0.0019,
		-0.0044,
	}
)

// positionAngleOnSky is the position angle of the direction axis, projected on
// the sky where target lies, from the direction of north through east, north
// being the pole given. It is in [0°, 360°).
func positionAngleOnSky(axis, target, north vector.Vec3) angle.Angle {
	m := target.Unit()
	east := north.Cross(m).Unit()
	up := m.Cross(east)

	return angle.Rad(math.Atan2(axis.Dot(east), axis.Dot(up))).Wrap360()
}
