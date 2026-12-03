package plan

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/coord"
	eph "github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/ephemeris/core"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/unit"
)

// horizonsLibration is one row of JPL Horizons' observer table for the Moon,
// in degrees at a TT Julian date: the sub-observer point's east longitude and
// latitude (quantity 14), the sub-solar point's (quantity 15) and the
// position angle of the Moon's north pole (quantity 17).
type horizonsLibration struct {
	jdTT                           float64
	obsLon, obsLat, sunLon, sunLat float64
	npAng                          float64
}

// The three tables below are Horizons' answers to its API (horizons.api,
// format=text, COMMAND='301', EPHEM_TYPE='OBSERVER', TIME_TYPE='TT', the
// dates as a TLIST, QUANTITIES='14,15,17', ANG_FORMAT='DEG',
// EXTRA_PREC='YES', CSV_FORMAT='YES'), fetched on 2026-12-03 and copied
// without change. Horizons computes them from DE441 in the Moon's
// mean-Earth/polar-axis frame (MOON_ME), east longitude positive.

// horizonsGeocentric is 2000–2020, the span over which NAIF compared the
// IAU's model with the DE421 frame, at a 251.37-day step that walks through
// every phase of the librations. CENTER='500@399'.
var horizonsGeocentric = []horizonsLibration{
	{2451545.000000, 5.026658, -6.720906, 242.190118, 0.619977, 16.8940},
	{2451796.370000, 0.748420, -0.211166, 55.910790, 1.277296, 349.5426},
	{2452047.740000, 355.828386, 6.657817, 234.857093, -1.025659, 336.1781},
	{2452299.110000, 352.945974, 2.181275, 49.518890, -0.944480, 352.2156},
	{2452550.480000, 353.758924, -6.186581, 222.801888, 1.340354, 19.5796},
	{2452801.850000, 357.538657, -2.612846, 40.833194, 0.553260, 17.6310},
	{2453053.220000, 2.039846, 6.103408, 217.227541, -1.473544, 349.3423},
	{2453304.590000, 5.384295, 2.687241, 29.598517, -0.051238, 338.2564},
	{2453555.960000, 4.237849, -5.755808, 207.101204, 1.553879, 356.1921},
	{2453807.330000, 1.146432, -4.011567, 24.340417, -0.373228, 19.3365},
	{2454058.700000, 357.190639, 4.596663, 196.939998, -1.402823, 18.2867},
	{2454310.070000, 355.028299, 5.249359, 13.117779, 0.898039, 353.5133},
	{2454561.440000, 354.630326, -3.544135, 191.396852, 1.146046, 337.8322},
	{2454812.810000, 358.948851, -5.479473, 4.365081, -1.197324, 352.6169},
	{2455064.180000, 2.942405, 3.560031, 179.343683, -0.743797, 19.4001},
	{2455315.550000, 5.029575, 5.623004, 358.054520, 1.409955, 18.0958},
	{2455566.920000, 4.056054, -2.831942, 171.944919, 0.363095, 350.4710},
	{2455818.290000, 1.216531, -6.271443, 345.822230, -1.587770, 336.0565},
	{2456069.660000, 357.113421, 1.063590, 164.377924, 0.127167, 351.7646},
	{2456321.030000, 355.064893, 6.565341, 339.597996, 1.519568, 19.0973},
	{2456572.400000, 356.171476, 0.095493, 152.430546, -0.673293, 20.5089},
	{2456823.770000, 359.667727, -6.580688, 330.658628, -1.300158, 350.6729},
	{2457075.140000, 4.345540, -0.083519, 146.936446, 0.954414, 335.3646},
	{2457326.510000, 7.090723, 6.700985, 319.579824, 0.984176, 357.7687},
	{2457577.880000, 5.637946, 1.012480, 136.599739, -1.305625, 23.0108},
	{2457829.250000, 1.383814, -6.428394, 314.327490, -0.675227, 17.5800},
	{2458080.620000, 357.290168, -3.000031, 126.661157, 1.529493, 349.7444},
	{2458331.990000, 353.965640, 5.574259, 302.918123, 0.094230, 335.6001},
	{2458583.360000, 354.304873, 4.188607, 121.021496, -1.528347, 354.0178},
	{2458834.730000, 358.200889, -5.229097, 294.414771, 0.364548, 21.7134},
}

// horizonsBeyond is 2021–2035, past the span NAIF compared, at a 501.13-day
// step. CENTER='500@399'.
var horizonsBeyond = []horizonsLibration{
	{2459215.500000, 354.763145, -4.623518, 332.951978, -0.566806, 14.6378},
	{2459716.630000, 358.463218, 1.980109, 345.281177, 0.093386, 7.2808},
	{2460217.760000, 4.462002, 0.760640, 352.850942, 0.473069, 339.1897},
	{2460718.890000, 4.629740, -3.986049, 6.776370, -0.890295, 17.8276},
	{2461220.020000, 0.490013, 6.295180, 16.581210, 1.324544, 4.6650},
	{2461721.150000, 355.054252, -6.270405, 25.653404, -1.536229, 337.8340},
	{2462222.280000, 353.329743, 4.192538, 39.865698, 1.519446, 16.9112},
	{2462723.410000, 0.577432, -1.825605, 47.777458, -1.374881, 1.4125},
	{2463224.540000, 6.402289, -1.014412, 59.308625, 1.109282, 339.7750},
	{2463725.670000, 3.151823, 4.562320, 72.063911, -0.723173, 23.0241},
}

// horizonsMaunaKea is seen from Mauna Kea, 204.5319° east, 19.8207° north and
// 4.2 km above the ellipsoid, at a 631.71-day step from 2000. CENTER=
// 'coord@399', COORD_TYPE='GEODETIC', SITE_COORD='-155.4681,19.8207,4.2'.
var horizonsMaunaKea = []horizonsLibration{
	{2451545.041700, 5.891467, -6.648523, 241.682467, 0.619209, 16.4688},
	{2452176.751700, 6.668543, 0.365809, 98.616788, 1.548494, 358.8099},
	{2452808.461700, 6.047393, 6.389805, 320.231753, 0.767506, 342.8424},
	{2453440.171700, 4.992211, 3.913727, 180.309936, -0.837897, 337.9020},
	{2454071.881700, 0.726441, -4.496325, 36.456808, -1.504029, 341.0994},
	{2454703.591700, 359.026611, -5.441248, 255.222113, -0.395557, 353.1416},
	{2455335.301700, 358.921749, 2.063918, 116.770588, 1.123407, 10.5730},
	{2455967.011700, 356.561711, 6.873571, 335.670181, 1.429838, 22.1102},
	{2456598.721700, 354.237041, 2.276124, 191.852007, 0.038421, 23.4374},
	{2457230.431700, 354.211297, -5.841128, 51.682552, -1.364340, 10.4366},
	{2457862.141700, 354.722100, -3.829533, 273.407866, -1.326613, 350.4789},
	{2458493.851700, 356.155186, 4.277063, 130.539851, 0.211015, 337.0234},
}

// mustMaunaKea is the site of horizonsMaunaKea.
func mustMaunaKea(t *testing.T) *Site {
	t.Helper()

	site, err := NewSite("Mauna Kea", angle.LatDeg(19.8207), angle.LonDeg(-155.4681), unit.Meters(4200))
	if err != nil {
		t.Fatal(err)
	}

	return site
}

// librationResidual is the largest difference from Horizons, in degrees, of
// each of a Libration's fields over a table.
type librationResidual struct {
	lon, lat, colongitude, subsolarLat, positionAngle float64
}

// offBy is how far got is from want degrees, the short way round.
func offBy(got angle.Angle, want float64) float64 {
	return math.Abs((got - angle.Deg(want)).Wrap180().Degrees())
}

// librationResiduals compares MoonLibration from site (nil for the
// geocenter) with every row of rows.
func librationResiduals(t *testing.T, rows []horizonsLibration, site *Site) librationResidual {
	t.Helper()

	var worst librationResidual

	for _, row := range rows {
		got, err := MoonLibration(epoch.FromJD(row.jdTT, epoch.TT), site, nil)
		if err != nil {
			t.Fatalf("JD %.6f TT: %v", row.jdTT, err)
		}

		worst.lon = math.Max(worst.lon, offBy(got.Longitude, row.obsLon))
		worst.lat = math.Max(worst.lat, offBy(got.Latitude, row.obsLat))
		worst.colongitude = math.Max(worst.colongitude, offBy(got.Colongitude, 90-row.sunLon))
		worst.subsolarLat = math.Max(worst.subsolarLat, offBy(got.SubsolarLatitude, row.sunLat))
		worst.positionAngle = math.Max(worst.positionAngle, offBy(got.PositionAngle, row.npAng))
	}

	return worst
}

// librationBound is how far, in degrees, MoonLibration may be from Horizons:
// the sum of its two approximations. NAIF puts the IAU's rotation model
// within 0.0051° of the DE421 frame over 2000–2020. The default provider's
// Moon, SOFA's Moon98, is within 18.1 km of DE440 over 1972–2100
// (docs/VALIDATION.md), 9.7″ at the Moon's distance, which turns the face it
// shows by as much, 0.0027°, and the Sun's direction from it by a
// four-hundredth of that.
const librationBound = 0.0051 + 0.0027

// TestMoonLibrationAgreesWithHorizons holds MoonLibration to JPL Horizons,
// which computes the same quantities from DE441 and the Moon's frame on it,
// within librationBound. Measured, the worst field is 0.0044° from Horizons
// over 2000–2020 and 0.0032° over 2021–2035, past the span NAIF compared.
func TestMoonLibrationAgreesWithHorizons(t *testing.T) {
	const bound = librationBound

	tests := []struct {
		name string
		rows []horizonsLibration
		site *Site
	}{
		{"geocentric 2000-2020", horizonsGeocentric, nil},
		{"geocentric 2021-2035", horizonsBeyond, nil},
		{"Mauna Kea", horizonsMaunaKea, mustMaunaKea(t)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			worst := librationResiduals(t, tt.rows, tt.site)

			t.Logf("worst over %d rows: longitude %.5f°, latitude %.5f°, colongitude %.5f°, sub-solar latitude %.5f°, position angle %.5f°",
				len(tt.rows), worst.lon, worst.lat, worst.colongitude, worst.subsolarLat, worst.positionAngle)

			for _, f := range []struct {
				name  string
				worst float64
			}{
				{"longitude", worst.lon},
				{"latitude", worst.lat},
				{"colongitude", worst.colongitude},
				{"sub-solar latitude", worst.subsolarLat},
				{"position angle", worst.positionAngle},
			} {
				if f.worst > bound {
					t.Errorf("%s is %.5f° from Horizons, beyond %.4f°", f.name, f.worst, bound)
				}
			}
		})
	}
}

// TestMoonLibrationSeesTheDiurnalLibration: the site is not decoration. The
// geocentric libration at horizonsMaunaKea's dates misses its rows by far
// more than librationBound, since Mauna Kea sees the Moon from up to an Earth
// radius off the line to the geocenter, while the site's own libration meets
// them (TestMoonLibrationAgreesWithHorizons).
func TestMoonLibrationSeesTheDiurnalLibration(t *testing.T) {
	worst := librationResiduals(t, horizonsMaunaKea, nil)
	shift := math.Max(worst.lon, worst.lat)

	t.Logf("the geocentric libration is up to %.3f° from Mauna Kea's", shift)

	if shift < 0.5 {
		t.Errorf("the geocentric libration is within %.3f° of Mauna Kea's rows; the diurnal libration reaches 0.95°", shift)
	}
}

// TestMoonLibrationNilProviderIsTheDefault: nil is eph.Default, exactly.
func TestMoonLibrationNilProviderIsTheDefault(t *testing.T) {
	tm := epoch.Date(2026, time.December, 3, 12, 0, 0, 0, time.UTC)

	withNil, err := MoonLibration(tm, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	withDefault, err := MoonLibration(tm, nil, eph.Default())
	if err != nil {
		t.Fatal(err)
	}

	if withNil != withDefault {
		t.Errorf("MoonLibration(nil provider) = %+v, want exactly MoonLibration(eph.Default()) = %+v", withNil, withDefault)
	}
}

// TestMoonLibrationStaysInItsRanges samples 2026 every 7.3 hours, which
// steps through the month, the day and the Moon's whole range of librations,
// from the geocenter and from Mauna Kea. Each field stays in the interval
// its doc states, and the librations within what the Moon's orbit allows:
// 8.2° in longitude and 7.0° in latitude seen from the geocenter, and up to
// 0.95° more seen from the surface; the sub-solar latitude within the 1.54°
// the Moon's equator is tilted to the ecliptic, plus 0.1° for the Moon's
// orbit about the Earth. Measured over 2026, the geocentric librations reach
// 7.94° and 6.86°, and the sub-solar latitude 1.59°.
func TestMoonLibrationStaysInItsRanges(t *testing.T) {
	start := epoch.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)

	for _, site := range []*Site{nil, mustMaunaKea(t)} {
		diurnal := 0.0
		if site != nil {
			diurnal = 0.95
		}

		var maxLon, maxLat, maxSubsolar float64

		for i := range 1200 {
			tm := start.Add(unit.Hours(7.3 * float64(i)))

			got, err := MoonLibration(tm, site, nil)
			if err != nil {
				t.Fatal(err)
			}

			lon, lat := got.Longitude.Degrees(), got.Latitude.Degrees()
			pa, col := got.PositionAngle.Degrees(), got.Colongitude.Degrees()

			maxLon = math.Max(maxLon, math.Abs(lon))
			maxLat = math.Max(maxLat, math.Abs(lat))
			maxSubsolar = math.Max(maxSubsolar, math.Abs(got.SubsolarLatitude.Degrees()))

			switch {
			case lon <= -180 || lon > 180, math.Abs(lon) > 8.2+diurnal:
				t.Fatalf("%v: longitude %.4f°", tm, lon)
			case math.Abs(lat) > 7.0+diurnal:
				t.Fatalf("%v: latitude %.4f°", tm, lat)
			case pa < 0 || pa >= 360:
				t.Fatalf("%v: position angle %.4f°", tm, pa)
			case col < 0 || col >= 360:
				t.Fatalf("%v: colongitude %.4f°", tm, col)
			case math.Abs(got.SubsolarLatitude.Degrees()) > 1.54+0.1:
				t.Fatalf("%v: sub-solar latitude %.4f°", tm, got.SubsolarLatitude.Degrees())
			}
		}

		t.Logf("site %v: largest longitude %.3f°, latitude %.3f°, sub-solar latitude %.3f°", site != nil, maxLon, maxLat, maxSubsolar)
	}
}

// TestColongitudeFollowsThePhases: the morning terminator crosses the center
// of the disc at first quarter, the colongitude near 0°, and stands at 90°
// at full Moon, 180° at last quarter and 270° at new Moon, off by no more
// than the libration in longitude, 8°, and what the Moon's latitude makes of
// the phases' ecliptic elongation: measured over 2026, 7.8°. The phases come from MoonPhases, which shares
// nothing with the Moon's frame, so this pins the colongitude's sign and
// origin where the Horizons comparison takes them from its own definition.
func TestColongitudeFollowsThePhases(t *testing.T) {
	w := Window{
		Start: epoch.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC),
		End:   epoch.Date(2027, time.January, 1, 0, 0, 0, 0, time.UTC),
	}

	phases, err := MoonPhases(w, nil)
	if err != nil {
		t.Fatal(err)
	}

	want := map[MoonPhase]float64{PhaseFirstQuarter: 0, PhaseFullMoon: 90, PhaseLastQuarter: 180, PhaseNewMoon: 270}
	worst := 0.0

	for _, ev := range phases {
		got, err := MoonLibration(ev.Time, nil, nil)
		if err != nil {
			t.Fatal(err)
		}

		off := offBy(got.Colongitude, want[ev.Phase])
		worst = math.Max(worst, off)

		if off > 9 {
			t.Errorf("%v at %v: colongitude %.2f°, want within 9° of %.0f°", ev.Phase, ev.Time, got.Colongitude.Degrees(), want[ev.Phase])
		}
	}

	t.Logf("%d phases, the colongitude at most %.2f° from the phase's", len(phases), worst)

	if len(phases) < 48 {
		t.Fatalf("MoonPhases found %d phases in 2026, want at least 48", len(phases))
	}
}

var errFailAfter = errors.New("libration test: provider failed")

// failAfter answers its first n Locate calls from Provider and fails every
// one after.
type failAfter struct {
	eph.Provider

	n int
}

func (p *failAfter) Locate(id eph.ID, t epoch.Time) (core.State, error) {
	if p.n == 0 {
		return core.State{}, errFailAfter
	}

	p.n--

	st, err := p.Provider.Locate(id, t)
	if err != nil {
		return core.State{}, fmt.Errorf("failAfter: %w", err)
	}

	return st, nil
}

// TestMoonLibrationReturnsEveryProviderError fails the provider at each of
// its calls in turn, until MoonLibration makes no more: each failure is
// returned, wrapped, and every one of MoonLibration's own wrappings is met.
func TestMoonLibrationReturnsEveryProviderError(t *testing.T) {
	tm := epoch.Date(2026, time.December, 3, 12, 0, 0, 0, time.UTC)
	seen := map[string]bool{}

	for n := 0; ; n++ {
		if n > 1000 {
			t.Fatal("MoonLibration still failing after 1000 provider calls")
		}

		_, err := MoonLibration(tm, mustMaunaKea(t), &failAfter{Provider: eph.Default(), n: n})
		if err == nil {
			break
		}

		if !errors.Is(err, errFailAfter) {
			t.Fatalf("after %d calls: %v, want errFailAfter wrapped", n, err)
		}

		for _, wrap := range []string{
			"plan: libration: the Moon: ",
			"plan: libration: the Moon's apparent place: ",
			"plan: libration: the Moon about the barycenter: ",
			"plan: libration: the Sun about the barycenter: ",
		} {
			if strings.HasPrefix(err.Error(), wrap) {
				seen[wrap] = true
			}
		}
	}

	if len(seen) != 4 {
		t.Errorf("met %d of MoonLibration's 4 error wrappings: %v", len(seen), seen)
	}
}

// TestMoonLibrationReturnsTheSiteError: a site that cannot be placed at t is
// an error, here an instant that is not finite.
func TestMoonLibrationReturnsTheSiteError(t *testing.T) {
	_, err := MoonLibration(epoch.FromJD(math.NaN(), epoch.TT), mustMaunaKea(t), nil)
	if !errors.Is(err, coord.ErrNotFinite) {
		t.Errorf("MoonLibration at NaN from a site: %v, want coord.ErrNotFinite", err)
	}
}
