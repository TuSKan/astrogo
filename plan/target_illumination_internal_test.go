package plan

import (
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	eph "github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/vector"
)

// TestTargetIlluminationOfASatellite: a satellite is lit by its phase while
// the Sun reaches it, and not at all in the Earth's shadow, which it enters at
// 14:27:28 and leaves at 15:03:20 by Skyfield (skyfieldISSShadow). Its own
// provider answers every ID with the satellite, so the Sun read from it would
// be the satellite and the fraction meaningless.
func TestTargetIlluminationOfASatellite(t *testing.T) {
	t.Parallel()

	c, err := NewTargetIllumination(0.001, 1)
	if err != nil {
		t.Fatal(err)
	}

	dark := epoch.Date(2026, 4, 19, 14, 45, 0, 0, time.UTC)
	sat, site, ctx := issOverSaoPaulo(t, dark)

	if res, err := c.CheckCtx(sat, site, dark, ctx); err != nil || res.Pass || res.Value != 0 {
		t.Errorf("in shadow: %+v, %v; want a failure at 0", res, err)
	}

	lit := epoch.Date(2026, 4, 19, 17, 17, 0, 0, time.UTC)
	sat, site, ctx = issOverSaoPaulo(t, lit)

	res, err := c.CheckCtx(sat, site, lit, ctx)
	if err != nil || !res.Pass {
		t.Fatalf("in sunlight: %+v, %v; want a pass", res, err)
	}

	// The phase angle from the satellite's and the Sun's vectors: the Sun is
	// 1 AU off, so its direction is the same from the satellite to 10⁻⁵.
	vec, err := sat.GeocentricVec(lit)
	if err != nil {
		t.Fatal(err)
	}

	sun, err := eph.At(eph.Default(), lit).Geometric(eph.Sun, eph.Earth)
	if err != nil {
		t.Fatal(err)
	}

	toSite := ctx.ObsVec().Sub(vec)
	cosI := toSite.Dot(sun.Pos) / toSite.Norm() / sun.Pos.Norm()

	if want := (1 + cosI) / 2; math.Abs(res.Value-want) > 1e-4 {
		t.Errorf("in sunlight it is %.5f lit, want %.5f", res.Value, want)
	}
}

// noMoon is the default ephemeris without the Moon.
type noMoon struct{ eph.Provider }

var errNoMoon = errors.New("noMoon: no Moon here")

func (p noMoon) Locate(id eph.ID, t epoch.Time) (eph.State, error) {
	if id == eph.Moon {
		return eph.State{}, errNoMoon
	}

	return p.Provider.Locate(id, t) //nolint:wrapcheck // the provider's own answer
}

// TestTargetIlluminationReadsATargetWithoutAProviderFromItsOwn: a body that
// brings no ephemeris is placed by the one the constraint was given.
func TestTargetIlluminationReadsATargetWithoutAProviderFromItsOwn(t *testing.T) {
	t.Parallel()

	site := runSkySite(t)
	at := runSkyStart()

	c, err := NewTargetIllumination(0, 1, WithIlluminationProvider(noMoon{eph.Default()}))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := c.Check(NewGenericBody("Moon", eph.Moon, nil), site, at); !errors.Is(err, errNoMoon) {
		t.Errorf("a Moon with no provider: %v, want the constraint's own provider to be asked", err)
	}

	if res, err := c.Check(NewGenericBody("Moon", eph.Moon, eph.Default()), site, at); err != nil || !res.Pass {
		t.Errorf("a Moon with one: %+v, %v; want a pass", res, err)
	}
}

// ownBody is a caller's own body: it says where it is, and nothing else knows.
type ownBody struct {
	*Planet

	at vector.Vec3
}

func (b ownBody) GeocentricVec(epoch.Time) (vector.Vec3, error) { return b.at, nil }

// TestTargetIlluminationAsksABodyWhereItIs: a body of the caller's own is where
// its GeocentricVec says, and not where a body with its ID would be. Halfway to
// the Sun it is dark, and as far on the other side of us it is lit.
func TestTargetIlluminationAsksABodyWhereItIs(t *testing.T) {
	t.Parallel()

	site := runSkySite(t)
	at := runSkyStart()

	sun, err := eph.At(eph.Default(), at).Geometric(eph.Sun, eph.Earth)
	if err != nil {
		t.Fatal(err)
	}

	c, err := NewTargetIllumination(0, 1)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ along, want float64 }{{0.5, 0}, {-0.5, 1}} {
		body := ownBody{NewVenus(eph.Default()), sun.Pos.MulScalar(tc.along)}

		res, err := c.Check(body, site, at)
		if err != nil || math.Abs(res.Value-tc.want) > 1e-4 {
			t.Errorf("at %g of the way to the Sun: %+v, %v; want it %g lit", tc.along, res, err, tc.want)
		}
	}
}

// TestTargetIlluminationReportsWhatItCannotRead: a provider that fails is an
// error, for the Sun and for the target, and not a target that is dark.
func TestTargetIlluminationReportsWhatItCannotRead(t *testing.T) {
	t.Parallel()

	site := runSkySite(t)
	at := runSkyStart()

	noSun, err := NewTargetIllumination(0, 1, WithIlluminationProvider(failingProvider{}))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := noSun.Check(NewMoon(eph.Default()), site, at); !errors.Is(err, errFailingProvider) {
		t.Errorf("no Sun: %v, want the provider's error", err)
	}

	// Nil is the default ephemeris again, whatever came before it.
	restored, err := NewTargetIllumination(0, 1, WithIlluminationProvider(failingProvider{}), WithIlluminationProvider(nil))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := restored.Check(NewMoon(failingProvider{}), site, at); !errors.Is(err, errFailingProvider) {
		t.Errorf("no Moon: %v, want the provider's error", err)
	}

	if res, err := restored.Check(NewMoon(nil), site, at); err != nil || !res.Pass {
		t.Errorf("the default provider: %+v, %v; want a pass", res, err)
	}
}

// TestAnIlluminationErrorNamesItsTargetOnce: what calls a constraint adds the
// target's name to its error.
func TestAnIlluminationErrorNamesItsTargetOnce(t *testing.T) {
	t.Parallel()

	_, site, ctx := skyConstraintFixture(t, 12)

	c, err := NewTargetIllumination(0, 1, WithIlluminationProvider(errStateProvider{}))
	if err != nil {
		t.Fatal(err)
	}

	_, err = IsObservable(NewMoon(eph.Default()), site, ctx.Time(), c)
	if !errors.Is(err, errMoonPhaseTestProvider) || strings.Count(err.Error(), "Moon") != 1 {
		t.Errorf("with no Sun: %v, want errMoonPhaseTestProvider naming the Moon once", err)
	}
}
