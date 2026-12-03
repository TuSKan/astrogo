package coord_test

import (
	"encoding/json"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/atmosphere"
	"github.com/TuSKan/astrogo/constants"
	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/internal/metrology"
	"github.com/TuSKan/astrogo/unit"
	"github.com/TuSKan/astrogo/vector"
)

// rvReferencePath is the checked-in JPL Horizons reference for the
// radial-velocity correction, written by TestGenerateRVReference under the
// network tag with -update-rv.
const rvReferencePath = "testdata/rv_horizons.json"

// rvReferenceSchemaVersion is the layout this reader understands.
const rvReferenceSchemaVersion = 1

// rvReference is the whole reference document: for each site and epoch, the
// solar system barycenter's velocity and the Sun's position and velocity as
// Horizons gives them from the site, geometric, in the ICRF, in km and km/s.
type rvReference struct {
	SchemaVersion int    `json:"schema_version"`
	Fetched       string `json:"fetched"`
	Source        string `json:"source"`
	Ephemeris     string `json:"ephemeris"`
	EOPFile       string `json:"eop_file"`
	Query         string `json:"query"`

	EpochsUTC []string          `json:"epochs_utc"`
	Sites     []rvReferenceSite `json:"sites"`
}

// rvReferenceSite is one site's vectors, one per epoch, and its distance from
// the geocenter as Horizons places it.
type rvReferenceSite struct {
	referenceSite

	GeocentricKm float64      `json:"geocentric_km"`
	SSBVelocity  [][3]float64 `json:"ssb_velocity_from_site_km_s"`
	SunPosition  [][3]float64 `json:"sun_position_from_site_km"`
	SunVelocity  [][3]float64 `json:"sun_velocity_from_site_km_s"`
}

func loadRVReference(t *testing.T) rvReference {
	t.Helper()

	data, err := os.ReadFile(filepath.Clean(rvReferencePath))
	if err != nil {
		t.Fatalf("reading %s: %v\n  regenerate with: go test -tags network -run TestGenerateRVReference ./coord/ -update-rv",
			rvReferencePath, err)
	}

	var ref rvReference
	if err := json.Unmarshal(data, &ref); err != nil {
		t.Fatalf("decoding %s: %v", rvReferencePath, err)
	}

	if ref.SchemaVersion != rvReferenceSchemaVersion {
		t.Fatalf("%s is schema version %d, this reader understands %d",
			rvReferencePath, ref.SchemaVersion, rvReferenceSchemaVersion)
	}

	sites := make([]referenceSite, len(ref.Sites))
	for i, s := range ref.Sites {
		sites[i] = s.referenceSite
	}

	checkReferenceCases(t, rvReferencePath, ref.EpochsUTC, sites, func(i int) int {
		s := ref.Sites[i]
		if len(s.SunPosition) != len(s.SSBVelocity) || len(s.SunVelocity) != len(s.SSBVelocity) {
			return -1
		}

		return len(s.SSBVelocity)
	})

	return ref
}

// negated is a Horizons vector of something seen from the site, turned into
// the site's own about that something.
func negated(v [3]float64) vector.Vec3 { return vector.V3(-v[0], -v[1], -v[2]) }

// TestRVCorrectionAgainstHorizons checks the radial-velocity correction
// against JPL Horizons, 175 cases, in four parts.
//
//   - coord.rv.barycentric: BarycentricRVCorrection against Horizons' velocity
//     of the site about the solar system barycenter, on the line of sight.
//   - coord.rv.heliocentric: HeliocentricRVCorrection against the site's
//     velocity about the Sun.
//   - ObserverFrameShift against Wright & Eastman's (2014) three clock terms,
//     second-order Doppler, the Sun's potential and Earth's, evaluated from
//     Horizons' speed, solar distance and geocentric radius.
//   - BarycentricRadialVelocity at radial velocities of 0 and ±300 km/s
//     against the three Doppler shifts multiplied out exactly,
//     c[(1+z₁)(1+z₂)(1+z₃) − 1], from the values above, with the projection's
//     own error taken out: what remains is how the shifts compose.
//
// Horizons computes the observer's state from DE441 and its own Earth
// orientation, so nothing is shared with astrogo's SOFA epv00 but the
// formulas. The invariant tests beside this one check identities an error
// on both sides of them can pass, such as a wrong sign convention, which still
// flips sign for antipodal targets; this compares with somebody else's
// numbers.
func TestRVCorrectionAgainstHorizons(t *testing.T) {
	t.Parallel()

	ref := loadRVReference(t)

	t.Logf("reference: %s, fetched %s, %s, EOP %s", ref.Source, ref.Fetched, ref.Ephemeris, ref.EOPFile)

	horizons := metrology.Reference{
		Kind:    metrology.KindHorizons,
		Name:    "JPL Horizons",
		Version: "the barycenter's and the Sun's velocity from each site, " + ref.Ephemeris,
		Source:  ref.Source,
		Dataset: rvReferencePath + ", fetched " + ref.Fetched + ": " + ref.Query,
	}

	bary := metrology.NewSuite("coord.rv.barycentric", horizons, rvContract)
	helio := metrology.NewSuite("coord.rv.heliocentric", horizons, rvContract)

	cMS := constants.SI2019.SpeedOfLight.Value
	cKmS := cMS / 1e3

	var shiftWorst, composeWorst, shapiroLargest float64

	var shapiroWhere string

	shifts := make([]float64, 0, len(referenceSites)*len(referenceEpochs))

	// Refraction has no bearing on a velocity projection.
	atm := atmosphere.Refraction{Pressure: 0}

	for si, s := range referenceSites {
		geodetic, err := coord.NewGeodetic(angle.LatDeg(s.Lat), angle.LonDeg(s.Lon), unit.Meters(s.HeightM))
		if err != nil {
			t.Fatalf("%s: %v", s.Name, err)
		}

		site := ref.Sites[si]

		for ei, e := range referenceEpochs {
			ctx, err := coord.NewContext(epoch.FromGo(referenceUTC(t, e.UTC)), geodetic, atm)
			if err != nil {
				t.Fatal(err)
			}

			observer := negated(site.SSBVelocity[ei])
			aboutSun := negated(site.SunVelocity[ei])

			// Wright & Eastman's three terms, from Horizons' quantities.
			v := observer.Norm() * 1e3
			r := negated(site.SunPosition[ei]).Norm() * 1e3
			wantShift := v*v/(2*cMS*cMS) +
				constants.Ephemeris.SunGravitationalParameter.Value/(r*cMS*cMS) +
				constants.Ephemeris.EarthGravitationalParameter.Value/(site.GeocentricKm*1e3*cMS*cMS)

			gotShift, err := ctx.ObserverFrameShift()
			if err != nil {
				t.Fatalf("%s, %s: ObserverFrameShift: %v", s.Name, e.UTC, err)
			}

			shiftWorst = max(shiftWorst, math.Abs(gotShift-wantShift)*cMS)
			shifts = append(shifts, wantShift*cMS)

			for _, tg := range referenceTargets {
				label := tg.Name + " @ " + s.Name + ", " + e.UTC[:10]
				context := e.UTC + " (" + e.Note + ")"

				target := coord.NewICRS(angle.Deg(tg.RA), angle.Deg(tg.Dec))
				toward := target.ToUnitVector()

				wantBary := observer.Dot(toward)
				gotBary := ctx.BarycentricRVCorrection(target).KmPerSec()

				gotHelio, err := ctx.HeliocentricRVCorrection(target)
				if err != nil {
					t.Fatalf("%s: HeliocentricRVCorrection: %v", label, err)
				}

				// Signed, so a convention mismatch shows as every case
				// leaning one way rather than as scatter.
				bary.Add(metrology.Sample{Error: gotBary - wantBary, Label: label, Context: context})
				helio.Add(metrology.Sample{Error: gotHelio.KmPerSec() - aboutSun.Dot(toward), Label: label, Context: context})

				wantShapiro := shapiroFromHorizons(negated(site.SunPosition[ei]), observer, toward, cKmS)
				if math.Abs(wantShapiro)*cMS > shapiroLargest {
					shapiroLargest, shapiroWhere = math.Abs(wantShapiro)*cMS, label+", "+e.Note
				}

				for _, rv := range []float64{0, 300, -300} {
					got, err := ctx.BarycentricRadialVelocity(target, unit.KmPerSec(rv))
					if err != nil {
						t.Fatalf("%s: BarycentricRadialVelocity: %v", label, err)
					}

					// The projection's own error, carried through the
					// composition, is coord.rv.barycentric's to measure.
					carried := (gotBary - wantBary) * (1 + rv/cKmS) * (1 + wantShift)
					want := composedShifts(rv, wantBary, wantShift, cKmS) - wantShapiro*(cKmS+rv)

					composeWorst = max(composeWorst, math.Abs(got.KmPerSec()-want-carried)*1e3)
				}
			}
		}
	}

	bary.Report(t)
	helio.Report(t)

	slices.Sort(shifts)

	t.Logf("observer frame shift, Horizons: p50 %.4f m/s (Wright & Eastman's three terms); "+
		"astrogo at most %.2e m/s from it", metrology.Quantile(shifts, 0.5), shiftWorst)
	t.Logf("composed at 0 and ±300 km/s, the projection's own error out: at most %.2e m/s", composeWorst)
	t.Logf("Shapiro delay's term at most %.3f m/s, at %s", shapiroLargest, shapiroWhere)

	if shiftWorst > rvShiftTolerance {
		t.Errorf("ObserverFrameShift is %.2e m/s from Wright & Eastman's terms evaluated from Horizons, "+
			"past the %.0e m/s their inputs' disagreement allows", shiftWorst, rvShiftTolerance)
	}

	if composeWorst > rvShiftTolerance {
		t.Errorf("BarycentricRadialVelocity is %.2e m/s from the three shifts multiplied out, "+
			"past the %.0e m/s the frame shift's own disagreement allows", composeWorst, rvShiftTolerance)
	}

	// The terms are the size ObserverFrameShift's documentation gives,
	// 1.48 + 2.96 + 0.21 m/s.
	if p50 := metrology.Quantile(shifts, 0.5); math.Abs(p50-4.649) > 0.05 {
		t.Errorf("Wright & Eastman's three terms come to %.4f m/s from Horizons' quantities, "+
			"not the 4.65 m/s ObserverFrameShift documents", p50)
	}
}

// composedShifts is c[(1 + rv/c)(1 + corr/c)(1 + shift) − 1], the three
// Doppler shifts multiplied out, in km/s. It is computed at 256 bits, so the
// bracket's cancellation against 1 costs nothing and the product needs none of
// the expansion BarycentricRadialVelocity uses.
func composedShifts(rv, corr, shift, c float64) float64 {
	const prec = 256

	one := new(big.Float).SetPrec(prec).SetInt64(1)
	cb := new(big.Float).SetPrec(prec).SetFloat64(c)

	factor := func(x *big.Float) *big.Float { return new(big.Float).SetPrec(prec).Add(one, x) }
	ratio := func(v float64) *big.Float {
		return new(big.Float).SetPrec(prec).Quo(new(big.Float).SetPrec(prec).SetFloat64(v), cb)
	}

	p := factor(ratio(rv))
	p.Mul(p, factor(ratio(corr)))
	p.Mul(p, factor(new(big.Float).SetPrec(prec).SetFloat64(shift)))
	p.Sub(p, one)
	p.Mul(p, cb)

	out, _ := p.Float64()

	return out
}

// shapiroFromHorizons is the Shapiro delay's redshift from Horizons'
// quantities: the time derivative of −(2GM☉/c³)·ln(1 + ĥ·ρ̂) as the observer
// moves, with fromSun the observer's position from the Sun and observer its
// barycentric velocity, both in km and km/s, and toward the line of sight.
func shapiroFromHorizons(fromSun, observer, toward vector.Vec3, cKmS float64) float64 {
	h := fromSun.Unit()
	cosine := h.Dot(toward)

	// The Schwarzschild radius in km, over the observer's solar distance.
	schwarzschild := 2 * constants.Ephemeris.SunGravitationalParameter.Value / (cKmS * cKmS * 1e6) / 1e3

	return -schwarzschild / fromSun.Norm() * observer.MulScalar(1/cKmS).Dot(toward.Sub(h.MulScalar(cosine))) / (1 + cosine)
}

// rvContract is astrogo's stated accuracy for the classical projection, 1 m/s.
// Against DE441 the observer's velocity can differ by epv00's 4.9 mm/s
// maximum against DE405, by SOFA's own comparison, and by the diurnal velocity
// an unloaded DUT1, under 0.9 s, turns: 465 m/s × 0.9 s × 7.29e-5 rad/s, under
// 0.03 m/s. A disagreement above the contract is a sign, a site or a time scale.
var rvContract = metrology.MustContract(1e-3, "km/s",
	"1 m/s, astrogo's stated accuracy for the classical projection; the observer's velocity against DE441 "+
		"differs by epv00's 4.9 mm/s and the diurnal velocity an unloaded DUT1 turns, under 0.03 m/s",
	"coord/radialvelocity.go's accuracy note; SOFA iauEpv00, note 4; UTC's definition for the DUT1 bound")

// rvShiftTolerance bounds the frame shift's disagreement, in m/s, by its
// inputs': the speed, v·Δv/c with Δv under 0.035 m/s, 3.5e-6 m/s; the solar
// distance, GM☉Δr/(r²c) with epv00's 11.2 km heliocentric maximum, 2.2e-7 m/s;
// and the geocentric radius, which both take from WGS 84.
const rvShiftTolerance = 1e-5
