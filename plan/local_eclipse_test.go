package plan_test

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/angle"
	eph "github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/plan"
	"github.com/TuSKan/astrogo/unit"
)

// usnoLocalCase is the U.S. Naval Observatory's answer for one solar
// eclipse at one site: its Astronomical Applications API 4.0.1,
// eclipses/solar/date, asked with the date, the coordinates and the height
// given here.
type usnoLocalCase struct {
	label       string
	year, month int
	lat, lon    float64 // degrees, east positive
	height      float64 // meters
	description string
	deltaT      float64 // seconds: the TT − UT USNO computed with
	magnitude   float64
	obscuration string
	local       []usnoLocalPhenomenon
}

// usnoLocalPhenomenon is one row of USNO's local_data: what happens, the day and
// the UT time, and the Sun's altitude and azimuth with the position and
// vertex angles of the point of contact, in degrees, usnoNoValue where USNO gives
// none.
type usnoLocalPhenomenon struct {
	phenomenon      string
	day             int
	time            string
	alt, az, pa, va float64
}

var usnoNoValue = math.NaN()

// usnoLocalCases are USNO's answers, fetched on 2026-12-03 and copied as
// USNO printed them. Its API answered nothing after 2026, an internal server
// error for every later date tried, so the cases end there.
var usnoLocalCases = []usnoLocalCase{
	{
		label: "Dallas", year: 2024, month: 4, lat: 32.78, lon: -96.8, height: 150,
		description: "Sun in Total Eclipse at this Location", deltaT: 72.8,
		magnitude: 1.015, obscuration: "100.0%",
		local: []usnoLocalPhenomenon{
			{"Eclipse Begins", 8, "17:23:14.7", 60.6, 145.3, 226.2, 255.4},
			{"Totality Begins", 8, "18:40:38.0", 64.7, 186.9, 18.8, 13.4},
			{"Maximum Eclipse", 8, "18:42:33.0", 64.6, 188.0, usnoNoValue, usnoNoValue},
			{"Totality Ends", 8, "18:44:29.9", 64.6, 189.1, 255.8, 248.5},
			{"Eclipse Ends", 8, "20:02:35.6", 56.8, 226.0, 49.2, 11.8},
		},
	},
	{
		label: "New York", year: 2024, month: 4, lat: 40.71, lon: -74.01, height: 10,
		description: "Sun in Partial Eclipse at this Location", deltaT: 72.8,
		magnitude: 0.911, obscuration: "89.9%",
		local: []usnoLocalPhenomenon{
			{"Eclipse Begins", 8, "18:10:31.8", 53.1, 211.1, 238.9, 215.8},
			{"Maximum Eclipse", 8, "19:25:29.7", 43.4, 235.1, usnoNoValue, usnoNoValue},
			{"Eclipse Ends", 8, "20:36:19.1", 31.4, 251.3, 49.6, 3.2},
		},
	},
	{
		label: "Albuquerque", year: 2023, month: 10, lat: 35.08, lon: -106.65, height: 1520,
		description: "Sun in Annular Eclipse at this Location", deltaT: 72.5,
		magnitude: 0.970, obscuration: "89.7%",
		local: []usnoLocalPhenomenon{
			{"Eclipse Begins", 14, "15:13:11.7", 22.6, 118.8, 310.9, 357.4},
			{"Annularity Begins", 14, "16:34:30.1", 35.8, 136.2, 139.4, 174.5},
			{"Maximum Eclipse", 14, "16:36:52.7", 36.1, 136.8, usnoNoValue, usnoNoValue},
			{"Annularity Ends", 14, "16:39:17.1", 36.5, 137.4, 305.9, 340.1},
			{"Eclipse Ends", 14, "18:09:22.3", 45.5, 164.7, 133.9, 146.8},
		},
	},
	{
		label: "Nashville", year: 2017, month: 8, lat: 36.16, lon: -86.78, height: 180,
		description: "Sun in Total Eclipse at this Location", deltaT: 69.4,
		magnitude: 1.005, obscuration: "100.0%",
		local: []usnoLocalPhenomenon{
			{"Eclipse Begins", 21, "16:58:30.9", 63.1, 151.1, 293.7, 317.3},
			{"Totality Begins", 21, "18:27:24.4", 64.3, 201.4, 158.1, 140.7},
			{"Maximum Eclipse", 21, "18:28:22.3", 64.2, 201.9, usnoNoValue, usnoNoValue},
			{"Totality Ends", 21, "18:29:21.8", 64.1, 202.5, 250.2, 232.0},
			{"Eclipse Ends", 21, "19:54:00.9", 53.0, 236.8, 114.0, 70.4},
		},
	},
	{
		label: "Burgos", year: 2026, month: 8, lat: 42.34, lon: -3.7, height: 860,
		description: "Sun in Total Eclipse at this Location", deltaT: 74.0,
		magnitude: 1.014, obscuration: "100.0%",
		local: []usnoLocalPhenomenon{
			{"Eclipse Begins", 12, "17:33:19.7", 18.4, 273.5, 298.9, 249.1},
			{"Totality Begins", 12, "18:28:20.8", 8.4, 282.4, 107.6, 59.3},
			{"Maximum Eclipse", 12, "18:29:13.1", 8.2, 282.6, usnoNoValue, usnoNoValue},
			{"Totality Ends", 12, "18:30:07.2", 8.0, 282.7, 308.3, 260.1},
			{"Sunset", 12, "19:20", usnoNoValue, 291.0, usnoNoValue, usnoNoValue},
		},
	},
	{
		label: "Lisbon", year: 2026, month: 8, lat: 38.72, lon: -9.14, height: 50,
		description: "Sun in Partial Eclipse at this Location", deltaT: 74.0,
		magnitude: 0.950, obscuration: "94.5%",
		local: []usnoLocalPhenomenon{
			{"Eclipse Begins", 12, "17:39:16.0", 21.2, 272.3, 303.8, 250.0},
			{"Maximum Eclipse", 12, "18:36:03.8", 10.2, 280.8, usnoNoValue, usnoNoValue},
			{"Eclipse Ends", 12, "19:29:04.1", 0.2, 288.9, 113.9, 64.1},
		},
	},
	{
		label: "Reykjavik", year: 2026, month: 8, lat: 64.15, lon: -21.94, height: 20,
		description: "Sun in Total Eclipse at this Location", deltaT: 74.0,
		magnitude: 1.002, obscuration: "100.0%",
		local: []usnoLocalPhenomenon{
			{"Eclipse Begins", 12, "16:47:09.5", 30.6, 237.4, 298.2, 275.9},
			{"Totality Begins", 12, "17:48:10.8", 24.6, 252.6, 56.6, 31.1},
			{"Maximum Eclipse", 12, "17:48:42.0", 24.5, 252.7, usnoNoValue, usnoNoValue},
			{"Totality Ends", 12, "17:49:15.0", 24.4, 252.9, 0.9, 335.4},
			{"Eclipse Ends", 12, "18:47:34.0", 18.2, 266.4, 119.1, 92.4},
		},
	},
	{
		label: "Toronto", year: 2021, month: 6, lat: 43.65, lon: -79.38, height: 80,
		description: "Sun in Partial Eclipse at this Location", deltaT: 71.4,
		magnitude: 0.861, obscuration: "80.1%",
		local: []usnoLocalPhenomenon{
			{"Sunrise", 10, "09:36", usnoNoValue, 56.3, usnoNoValue, usnoNoValue},
			{"Maximum Eclipse", 10, "09:39:57.6", -0.2, 57.0, usnoNoValue, usnoNoValue},
			{"Eclipse Ends", 10, "10:37:54.9", 9.0, 66.7, 67.6, 113.7},
		},
	},
	{
		label: "Moscow", year: 2022, month: 10, lat: 55.75, lon: 37.62, height: 150,
		description: "Sun in Partial Eclipse at this Location", deltaT: 72.0,
		magnitude: 0.709, obscuration: "63.3%",
		local: []usnoLocalPhenomenon{
			{"Eclipse Begins", 25, "09:24:36.4", 22.1, 182.9, 320.3, 318.8},
			{"Maximum Eclipse", 25, "10:38:50.1", 19.8, 202.2, usnoNoValue, usnoNoValue},
			{"Eclipse Ends", 25, "11:51:25.4", 14.5, 219.9, 104.5, 83.0},
		},
	},
	{
		label: "Exmouth", year: 2023, month: 4, lat: -21.93, lon: 114.13, height: 10,
		description: "Sun in Total Eclipse at this Location", deltaT: 72.3,
		magnitude: 1.003, obscuration: "100.0%",
		local: []usnoLocalPhenomenon{
			{"Eclipse Begins", 20, "02:04:29.2", 42.5, 48.9, 225.9, 0.3},
			{"Totality Begins", 20, "03:29:45.0", 54.2, 22.5, 17.5, 175.9},
			{"Maximum Eclipse", 20, "03:30:12.5", 54.3, 22.3, usnoNoValue, usnoNoValue},
			{"Totality Ends", 20, "03:30:42.2", 54.3, 22.1, 252.9, 51.7},
			{"Eclipse Ends", 20, "05:02:28.6", 55.2, 342.6, 46.1, 242.1},
		},
	},
	{
		label: "La Serena", year: 2019, month: 7, lat: -29.9, lon: -71.25, height: 30,
		description: "Sun in Total Eclipse at this Location", deltaT: 70.4,
		magnitude: 1.009, obscuration: "100.0%",
		local: []usnoLocalPhenomenon{
			{"Eclipse Begins", 2, "19:22:34.0", 25.5, 320.7, 278.1, 134.5},
			{"Totality Begins", 2, "20:38:11.8", 13.7, 307.2, 127.7, 356.2},
			{"Maximum Eclipse", 2, "20:39:19.6", 13.5, 307.0, usnoNoValue, usnoNoValue},
			{"Totality Ends", 2, "20:40:29.0", 13.3, 306.8, 248.7, 117.6},
			{"Eclipse Ends", 2, "21:46:34.9", 1.2, 297.5, 98.0, 334.5},
		},
	},
	{
		label: "Longyearbyen", year: 2015, month: 3, lat: 78.22, lon: 15.65, height: 10,
		description: "Sun in Total Eclipse at this Location", deltaT: 68.1,
		magnitude: 1.018, obscuration: "100.0%",
		local: []usnoLocalPhenomenon{
			{"Eclipse Begins", 20, "09:11:53.2", 10.1, 151.2, 250.7, 256.3},
			{"Totality Begins", 20, "10:10:42.2", 11.2, 166.2, 80.0, 82.8},
			{"Maximum Eclipse", 20, "10:11:55.7", 11.3, 166.5, usnoNoValue, usnoNoValue},
			{"Totality Ends", 20, "10:13:11.2", 11.3, 166.8, 240.8, 243.5},
			{"Eclipse Ends", 20, "11:12:20.2", 11.6, 181.9, 70.2, 69.8},
		},
	},
}

// earthRotationDegPerSecond is the Earth's rotation angle gained per second
// of UT1, 360° per sidereal day.
const earthRotationDegPerSecond = 360 / 86164.0905

// usnoResiduals are the largest differences from USNO over the fixture: the
// contacts' instants and the maximum's in seconds, the Sun's altitude and
// azimuth in degrees, the position and vertex angles of the first and last
// contacts and of the second and third in degrees, and the magnitude and
// obscuration. midTotality is not a difference from USNO but how far, in
// seconds, the maximum lies from midway between its own second and third
// contacts.
type usnoResiduals struct {
	time, maxTime          float64
	alt, az                float64
	outerPA, outerVA       float64
	innerPA, innerVA       float64
	magnitude, obscuration float64
	midTotality            float64
}

// within fails t for every residual past its bound.
func (r usnoResiduals) within(t *testing.T, bound usnoResiduals) {
	t.Helper()

	for _, q := range []struct {
		name       string
		got, bound float64
	}{
		{"contact time (s)", r.time, bound.time},
		{"maximum time (s)", r.maxTime, bound.maxTime},
		{"altitude (°)", r.alt, bound.alt},
		{"azimuth (°)", r.az, bound.az},
		{"first and last contacts' position angle (°)", r.outerPA, bound.outerPA},
		{"first and last contacts' vertex angle (°)", r.outerVA, bound.outerVA},
		{"second and third contacts' position angle (°)", r.innerPA, bound.innerPA},
		{"second and third contacts' vertex angle (°)", r.innerVA, bound.innerVA},
		{"magnitude", r.magnitude, bound.magnitude},
		{"obscuration", r.obscuration, bound.obscuration},
		{"maximum from mid-totality (s)", r.midTotality, bound.midTotality},
	} {
		if q.got > q.bound {
			t.Errorf("%s: %.4g from USNO, bound %.4g", q.name, q.got, q.bound)
		}
	}
}

// usnoLocalContact is the contact of got that USNO's phenomenon names, whether
// it names one, sunrise and sunset not being contacts, and whether that is a
// second or third contact.
func usnoLocalContact(got plan.LocalSolarEclipse, phenomenon string) (c *plan.EclipseContact, ok, inner bool) {
	switch phenomenon {
	case "Eclipse Begins":
		return &got.C1, true, false
	case "Totality Begins", "Annularity Begins":
		return got.C2, true, true
	case "Maximum Eclipse":
		return &got.Maximum, true, false
	case "Totality Ends", "Annularity Ends":
		return got.C3, true, true
	case "Eclipse Ends":
		return &got.C4, true, false
	}

	return nil, false, false
}

// usnoLocalUTC is the UT instant USNO printed for p, read as UTC.
func usnoLocalUTC(t *testing.T, row usnoLocalCase, p usnoLocalPhenomenon) epoch.Time {
	t.Helper()

	clock, err := time.Parse("15:04:05", p.time)
	if err != nil {
		t.Fatalf("%s: %s at %q: %v", row.label, p.phenomenon, p.time, err)
	}

	return epoch.FromGo(time.Date(row.year, time.Month(row.month), p.day,
		clock.Hour(), clock.Minute(), clock.Second(), clock.Nanosecond(), time.UTC))
}

// angleDiffDeg is a − b in degrees, wrapped into [−180, 180).
func angleDiffDeg(a, b float64) float64 {
	return math.Mod(math.Mod(a-b+180, 360)+360, 360) - 180
}

// parallacticDeg is the parallactic angle of a body at azimuth az and
// altitude alt seen from geodetic latitude lat, all in degrees, from the
// astronomical triangle's four-parts formula: positive west of the meridian.
func parallacticDeg(az, alt, lat float64) float64 {
	a, h, phi := az*math.Pi/180, alt*math.Pi/180, lat*math.Pi/180

	return -math.Atan2(math.Sin(a), math.Cos(h)*math.Tan(phi)-math.Sin(h)*math.Cos(a)) * 180 / math.Pi
}

// compareWithUSNO runs LocalSolarEclipses over prov at every site of the
// fixture and returns its largest differences from USNO, failing t where an
// eclipse, its kind or a contact USNO lists is missing, or a vertex angle is
// not the position angle less the parallactic angle of the Sun's altitude and
// azimuth.
//
// USNO computed with its own predicted ΔT, which differs from this build's by
// seconds: a site sees at one TT what a site turned by the Earth's rotation in
// that difference sees under the other ΔT, so each site is moved east by it
// and the instants compared in TT.
//
// USNO puts an annular eclipse's second and third contacts on the Sun's limb
// opposite the Moon's center, where the Moon's limb is farthest inside it,
// and LocalSolarEclipses where the two limbs touch, toward the Moon's center:
// 180° apart in position angle, which the comparison adds back.
func compareWithUSNO(t *testing.T, prov eph.Provider) usnoResiduals {
	t.Helper()

	var worst usnoResiduals

	for _, row := range usnoLocalCases {
		var maxUTC epoch.Time

		for _, p := range row.local {
			if p.phenomenon == "Maximum Eclipse" {
				maxUTC = usnoLocalUTC(t, row, p)
			}
		}

		ours := epoch.DeltaT(maxUTC).Seconds()
		lon := row.lon + earthRotationDegPerSecond*(ours-row.deltaT)

		site, err := plan.NewSite(row.label, angle.LatDeg(row.lat), angle.LonDeg(lon), unit.Meters(row.height))
		if err != nil {
			t.Fatal(err)
		}

		w := plan.Window{Start: maxUTC.Add(unit.Hours(-6)), End: maxUTC.Add(unit.Hours(6))}

		got, err := plan.LocalSolarEclipses(w, site, prov)
		if err != nil {
			t.Fatalf("%s: %v", row.label, err)
		}

		if len(got) != 1 {
			t.Fatalf("%s %d: %d eclipses, want 1", row.label, row.year, len(got))
		}

		e := got[0]

		wantKind := plan.EclipsePartial

		switch {
		case strings.Contains(row.description, "Total"):
			wantKind = plan.EclipseTotal
		case strings.Contains(row.description, "Annular"):
			wantKind = plan.EclipseAnnular
		}

		if e.Kind != wantKind {
			t.Errorf("%s %d: kind %v, USNO %q", row.label, row.year, e.Kind, row.description)
		}

		if e.C2 != nil && e.C3 != nil {
			mid := e.C2.Time.Add(unit.Seconds(e.C3.Time.Sub(e.C2.Time).Seconds() / 2))
			off := e.Maximum.Time.Sub(mid).Seconds()
			worst.midTotality = math.Max(worst.midTotality, math.Abs(off))
			t.Logf("%-12s %d  maximum %+.3f s from mid-totality, %.1f s long", row.label, row.year, off, e.C3.Time.Sub(e.C2.Time).Seconds())
		}

		var obsc float64
		if _, err := fmt.Sscanf(row.obscuration, "%f%%", &obsc); err != nil {
			t.Fatalf("%s: obscuration %q: %v", row.label, row.obscuration, err)
		}

		dMag := e.Magnitude - row.magnitude
		dObsc := e.Obscuration - obsc/100
		worst.magnitude = math.Max(worst.magnitude, math.Abs(dMag))
		worst.obscuration = math.Max(worst.obscuration, math.Abs(dObsc))
		t.Logf("%-12s %d  magnitude %+.4f  obscuration %+.4f", row.label, row.year, dMag, dObsc)

		for _, p := range row.local {
			c, ok, inner := usnoLocalContact(e, p.phenomenon)
			if !ok {
				continue
			}

			if c == nil {
				t.Errorf("%s %d: %s missing", row.label, row.year, p.phenomenon)

				continue
			}

			q := parallacticDeg(c.Azimuth.Degrees(), c.Altitude.Degrees(), row.lat)
			if off := angleDiffDeg(c.PositionAngle.Degrees()-q, c.VertexAngle.Degrees()); math.Abs(off) > 1e-9 {
				t.Errorf("%s %d: %s vertex angle %.9f°, position angle less parallactic angle %.9f°",
					row.label, row.year, p.phenomenon, c.VertexAngle.Degrees(), c.PositionAngle.Degrees()-q)
			}

			wantTT := usnoLocalUTC(t, row, p).TT().Add(unit.Seconds(row.deltaT - ours))
			dt := c.Time.TT().Sub(wantTT).Seconds()
			dAlt := c.Altitude.Degrees() - p.alt
			dAz := angleDiffDeg(c.Azimuth.Degrees(), p.az)

			if p.phenomenon == "Maximum Eclipse" {
				worst.maxTime = math.Max(worst.maxTime, math.Abs(dt))
			} else {
				worst.time = math.Max(worst.time, math.Abs(dt))
			}

			worst.alt = math.Max(worst.alt, math.Abs(dAlt))
			worst.az = math.Max(worst.az, math.Abs(dAz))

			line := fmt.Sprintf("%-12s %d  %-17s  time %+6.2f s  alt %+.3f  az %+.3f",
				row.label, row.year, p.phenomenon, dt, dAlt, dAz)

			if !math.IsNaN(p.pa) {
				turn := 0.0
				if wantKind == plan.EclipseAnnular && inner {
					turn = 180
				}

				dPA := angleDiffDeg(c.PositionAngle.Degrees(), p.pa+turn)
				dVA := angleDiffDeg(c.VertexAngle.Degrees(), p.va+turn)

				if inner {
					worst.innerPA = math.Max(worst.innerPA, math.Abs(dPA))
					worst.innerVA = math.Max(worst.innerVA, math.Abs(dVA))
				} else {
					worst.outerPA = math.Max(worst.outerPA, math.Abs(dPA))
					worst.outerVA = math.Max(worst.outerVA, math.Abs(dVA))
				}

				line += fmt.Sprintf("  PA %+.2f  VA %+.2f", dPA, dVA)
			}

			t.Log(line)
		}
	}

	t.Logf("worst: time %.2f s, maximum %.2f s, alt %.3f°, az %.3f°, PA %.3f°/%.3f°, VA %.3f°/%.3f° "+
		"(first and last/second and third), magnitude %.4f, obscuration %.4f, maximum from mid-totality %.3f s",
		worst.time, worst.maxTime, worst.alt, worst.az, worst.outerPA, worst.innerPA, worst.outerVA, worst.innerVA,
		worst.magnitude, worst.obscuration, worst.midTotality)

	return worst
}

// usnoJPLBounds bound LocalSolarEclipses over DE440s against USNO, which
// computes from a JPL ephemeris too, so what remains are differences of
// convention, each measured from USNO's own answers:
//
//   - USNO's Sun is 959.23″ in semi-diameter at one astronomical unit, the
//     IAU's nominal solar radius of 695,700 km, where LocalSolarEclipses
//     takes NASA's 959.63″. That moves every contact, by up to 1.07 s for the
//     first and last and 1.88 s for the second and third here, and the second
//     and third contacts' position angles by up to 1.36°. With the Sun shrunk
//     to USNO's size, they agree within 0.17 s, 0.67 s and 0.17°.
//   - USNO's maximum precedes the centers' closest approach by 0.88 to
//     1.08 s: it is 0.8 to 1.1 s before midway between its own second and
//     third contacts at every total and annular eclipse here, where the
//     closest approach is −0.02 to +0.19 s from it (midTotality), and the
//     partial eclipses show the same second. With 0.05 s of rounding, 1.13 s.
//   - USNO prints a tenth of a degree, 0.05° of rounding, to which the
//     contacts' time differences add the Sun's motion, at most 0.0042°/s in
//     altitude and 0.0096°/s in azimuth at these sites (Dallas near noon),
//     and the contact point's motion around the limb, 0.016° in the 1.07 s.
//   - USNO's vertex angles depart by up to 0.45° from the parallactic angle
//     its own altitude and azimuth give, growing with the Sun's altitude,
//     where LocalSolarEclipses's are that parallactic angle exactly.
//   - The magnitude takes USNO's rounding, 0.0005, and the Sun's radius,
//     0.40″ over a Sun 1916″ across, 0.0002; the obscuration its rounding,
//     0.0005, and the radius, at most twice its 0.42 parts per thousand of
//     the Sun's radius, 0.0008.
//   - midTotality is how far the maximum strays from midway between the
//     second and third contacts, as the Moon's apparent radius changes with
//     its distance from the site, fastest with the Moon low in the east or
//     west: 0.19 s at La Serena, the Moon 13° up near sunset, and 0.11 s at
//     Burgos, at 8°.
var usnoJPLBounds = usnoResiduals{
	time:        2.0,
	maxTime:     1.2,
	alt:         0.06,
	az:          0.07,
	outerPA:     0.07,
	outerVA:     0.55,
	innerPA:     1.5,
	innerVA:     2.0,
	magnitude:   0.001,
	obscuration: 0.0015,
	midTotality: 0.25,
}

// usnoDefaultBounds bound LocalSolarEclipses over the default ephemeris
// against USNO: usnoJPLBounds and what the Moon from Moon98 adds, its 99th
// percentile error against JPL Horizons, 18.1 km, 9.7″ seen from the Earth.
// The Moon gains on the Sun at about 0.5″/s, so that is 19.6 s on an
// instant, 20 s, and 0.092° on the Sun's altitude and 0.19° on its azimuth
// over it. Across the 1900″ between the centers at the first and last
// contacts it is 0.29° of position angle, and over the Sun's 1916″ diameter
// 0.0051 of magnitude and at most 0.0065 of obscuration. Where the Moon
// barely covers the Sun, the second and third contacts are a few
// kilometers' separation of the centers apart, which an error of that size
// turns through any angle: their position and vertex angles are held only to
// the right side of the Sun, within 90°, here, and to usnoJPLBounds over
// DE440s.
var usnoDefaultBounds = usnoResiduals{
	time:        usnoJPLBounds.time + 20,
	maxTime:     usnoJPLBounds.maxTime + 20,
	alt:         usnoJPLBounds.alt + 0.092,
	az:          usnoJPLBounds.az + 0.19,
	outerPA:     usnoJPLBounds.outerPA + 0.29,
	outerVA:     usnoJPLBounds.outerVA + 0.29,
	innerPA:     90,
	innerVA:     90,
	magnitude:   usnoJPLBounds.magnitude + 0.0051,
	obscuration: usnoJPLBounds.obscuration + 0.0065,
	midTotality: usnoJPLBounds.midTotality,
}

// TestLocalSolarEclipsesAgreeWithUSNO holds LocalSolarEclipses over the
// default ephemeris to USNO's local circumstances.
func TestLocalSolarEclipsesAgreeWithUSNO(t *testing.T) {
	t.Parallel()

	compareWithUSNO(t, nil).within(t, usnoDefaultBounds)
}

// TestLocalSolarEclipsesNoneWhereUSNOSeesNone: on 2024-04-08 the Moon's
// shadow crossed North America, and from Sydney USNO answers "Eclipse not
// visible from selected location."
func TestLocalSolarEclipsesNoneWhereUSNOSeesNone(t *testing.T) {
	t.Parallel()

	sydney, err := plan.NewSite("Sydney", angle.LatDeg(-33.87), angle.LonDeg(151.21), unit.Meters(20))
	if err != nil {
		t.Fatal(err)
	}

	day := epoch.Date(2024, time.April, 8, 0, 0, 0, 0, time.UTC)

	got, err := plan.LocalSolarEclipses(plan.Window{Start: day, End: day.Add(unit.Days(1))}, sydney, nil)
	if err != nil {
		t.Fatal(err)
	}

	if len(got) != 0 {
		t.Errorf("Sydney on 2024-04-08: %d eclipses, maximum %v, want none", len(got), got[0].Maximum.Time)
	}
}

// TestLocalSolarEclipsesLeavesOutEclipsesTheSiteMisses: of 2026's two solar
// eclipses, Burgos sees the total one of August 12 and not the annular one of
// February 17, whose shadow fell on Antarctica.
func TestLocalSolarEclipsesLeavesOutEclipsesTheSiteMisses(t *testing.T) {
	t.Parallel()

	burgos, err := plan.NewSite("Burgos", angle.LatDeg(42.34), angle.LonDeg(-3.7), unit.Meters(860))
	if err != nil {
		t.Fatal(err)
	}

	year := plan.Window{Start: epoch.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC), End: epoch.Date(2027, time.January, 1, 0, 0, 0, 0, time.UTC)}

	global, err := plan.SolarEclipses(year, nil)
	if err != nil {
		t.Fatal(err)
	}

	if len(global) != 2 {
		t.Fatalf("SolarEclipses in 2026: %d, want 2", len(global))
	}

	got, err := plan.LocalSolarEclipses(year, burgos, nil)
	if err != nil {
		t.Fatal(err)
	}

	if len(got) != 1 {
		t.Fatalf("Burgos in 2026: %d eclipses, want 1", len(got))
	}

	if day := got[0].Maximum.Time.ToGo().Format(time.DateOnly); day != "2026-08-12" || got[0].Kind != plan.EclipseTotal {
		t.Errorf("Burgos in 2026: %v eclipse on %s, want total on 2026-08-12", got[0].Kind, day)
	}

	// The same eclipse: SolarEclipses finds its greatest instant to its
	// solver's tolerance, in digits that differ with the window searched.
	if d := got[0].Eclipse.Time.Sub(global[1].Time).Seconds(); math.Abs(d) > 1 {
		t.Errorf("Burgos's eclipse is SolarEclipses' of %v, %.3f s from its %v", got[0].Eclipse.Time, d, global[1].Time)
	}
}

// TestLocalSolarEclipsesKeepsTheMaximumInTheWindow: an eclipse belongs to the
// window its maximum falls in, the window's ends included, not one that holds
// only some of its contacts.
func TestLocalSolarEclipsesKeepsTheMaximumInTheWindow(t *testing.T) {
	t.Parallel()

	dallas, err := plan.NewSite("Dallas", angle.LatDeg(32.78), angle.LonDeg(-96.8), unit.Meters(150))
	if err != nil {
		t.Fatal(err)
	}

	day := epoch.Date(2024, time.April, 8, 0, 0, 0, 0, time.UTC)

	all, err := plan.LocalSolarEclipses(plan.Window{Start: day, End: day.Add(unit.Days(1))}, dallas, nil)
	if err != nil {
		t.Fatal(err)
	}

	if len(all) != 1 {
		t.Fatalf("Dallas on 2024-04-08: %d eclipses, want 1", len(all))
	}

	e := all[0]
	second := unit.Seconds(1)

	for _, c := range []struct {
		name string
		w    plan.Window
		want int
	}{
		{"from the first contact to just before the maximum", plan.Window{Start: e.C1.Time, End: e.Maximum.Time.Add(-second)}, 0},
		{"from just after the maximum to the last contact", plan.Window{Start: e.Maximum.Time.Add(second), End: e.C4.Time}, 0},
		{"the maximum's instant alone", plan.Window{Start: e.Maximum.Time, End: e.Maximum.Time}, 1},
		{"ending at the maximum", plan.Window{Start: day, End: e.Maximum.Time}, 1},
		{"starting at the maximum", plan.Window{Start: e.Maximum.Time, End: day.Add(unit.Days(1))}, 1},
	} {
		got, err := plan.LocalSolarEclipses(c.w, dallas, nil)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}

		if len(got) != c.want {
			t.Errorf("%s: %d eclipses, want %d", c.name, len(got), c.want)
		}
	}
}

// TestLocalSolarEclipsesNilSiteAndProvider: a nil site is ErrNilSite, and a
// nil provider is eph.Default.
func TestLocalSolarEclipsesNilSiteAndProvider(t *testing.T) {
	t.Parallel()

	day := epoch.Date(2024, time.April, 8, 0, 0, 0, 0, time.UTC)
	w := plan.Window{Start: day, End: day.Add(unit.Days(1))}

	if _, err := plan.LocalSolarEclipses(w, nil, nil); !errors.Is(err, plan.ErrNilSite) {
		t.Errorf("nil site: err %v, want ErrNilSite", err)
	}

	dallas, err := plan.NewSite("Dallas", angle.LatDeg(32.78), angle.LonDeg(-96.8), unit.Meters(150))
	if err != nil {
		t.Fatal(err)
	}

	byNil, err := plan.LocalSolarEclipses(w, dallas, nil)
	if err != nil {
		t.Fatal(err)
	}

	byDefault, err := plan.LocalSolarEclipses(w, dallas, eph.Default())
	if err != nil {
		t.Fatal(err)
	}

	if !reflect.DeepEqual(byNil, byDefault) {
		t.Errorf("nil provider: %+v, eph.Default: %+v", byNil, byDefault)
	}
}
