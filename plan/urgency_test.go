package plan

import (
	"math"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/unit"
	"github.com/TuSKan/astrogo/vector"
)

// TestHoursUntilSetInterpolatesBetweenProbes is #554. estimateHoursUntilSet
// probes the altitude at +0.5, 1, 2, 4 and 8 h and interpolates across the
// probe interval the target sets in. It used to interpolate from now to the
// first probe below the horizon instead, ignoring the probes the target was
// still up at, so a star that had just risen came out about to set: 1.57 h
// against a true 7.07 h, quadrupling its urgency.
//
// The property is that the estimate lies between the two probes bracketing
// the true set, which linear interpolation across them guarantees whatever
// the altitude curve; the true set is the window's end from VisibleIntervals.
func TestHoursUntilSetInterpolatesBetweenProbes(t *testing.T) {
	t.Parallel()

	loc, err := coord.NewGeodetic(angle.LatDeg(45), angle.Longitude{}, 0)
	if err != nil {
		t.Fatal(err)
	}

	site, err := NewSite("45N", loc.Lat(), loc.Lon(), loc.Height())
	if err != nil {
		t.Fatal(err)
	}

	// Dec −30° culminates at 15° from 45° N: up about seven hours, and still
	// rising for the first half of them, which is the case the old
	// interpolation got wrong.
	star := mockObject{pos: coord.NewICRS(angle.Deg(100), angle.Deg(-30))}
	day := epoch.Date(2024, time.June, 15, 0, 0, 0, 0, time.UTC)

	windows, err := VisibleIntervals(star, site, Window{Start: day, End: day.Add(unit.Days(1))}, unit.Minutes(5), angle.Zero())
	if err != nil || len(windows) != 1 {
		t.Fatalf("reference day: %d windows, %v; want one", len(windows), err)
	}

	w := windows[0]
	probes := []float64{0, 0.5, 1, 2, 4, 8}

	for _, after := range []float64{0.25, 0.5, 1, 2, 3, 5} {
		tm := w.Start.Add(unit.Hours(after))

		ctx, err := coord.NewContext(tm, site.Location(), site.Refraction())
		if err != nil {
			t.Fatal(err)
		}

		pos, err := star.Position(tm)
		if err != nil {
			t.Fatal(err)
		}

		aa, err := observedAltAz(star, tm, ctx, pos)
		if err != nil {
			t.Fatal(err)
		}

		got := estimateHoursUntilSet(star, tm, ctx, aa.Alt().Degrees())
		want := w.End.Sub(tm).Hours()

		lo, hi := probes[0], probes[len(probes)-1]
		for i := 1; i < len(probes); i++ {
			if probes[i] >= want {
				lo, hi = probes[i-1], probes[i]

				break
			}
		}

		if got < lo || got > hi {
			t.Errorf("rise+%.2f h: estimate %.2f h, outside the probes [%g, %g] h that bracket the true %.2f h",
				after, got, lo, hi, want)
		}

		// Linear across a probe gap of up to four hours: an hour is loose
		// enough for the curvature, and the old error was five and a half.
		if math.Abs(got-want) > 1 {
			t.Errorf("rise+%.2f h: estimate %.2f h, true %.2f h", after, got, want)
		}
	}
}

// blinkingBody is a body a thousand AU away with no position at one instant.
type blinkingBody struct {
	*Planet

	pos coord.ICRS
	gap epoch.Time
}

func (b blinkingBody) Position(epoch.Time) (coord.ICRS, error) { return b.pos, nil }

func (b blinkingBody) GeocentricVec(t epoch.Time) (vector.Vec3, error) {
	if t.Equal(b.gap) {
		return vector.Vec3{X: math.NaN()}, nil
	}

	return b.pos.ToUnitVector().MulScalar(1000), nil
}

// TestHoursUntilSetSkipsAProbeWithNoAltitude: a probe that finds no altitude
// is passed over like one that fails, and the estimate interpolates across it
// to the next, rather than coming out as no number at all.
func TestHoursUntilSetSkipsAProbeWithNoAltitude(t *testing.T) {
	t.Parallel()

	_, site, ctx := skyConstraintFixture(t, 12)
	at := ctx.Time()

	// Four hours past the meridian, where the local sidereal time is 11 h. It
	// sets between the probes at 2 and 4 h.
	pos := coord.NewICRS(angle.Hour(7), angle.Deg(-24.6272))
	whole := blinkingBody{Planet: NewMars(nil), pos: pos}
	holed := blinkingBody{Planet: NewMars(nil), pos: pos, gap: at.Add(unit.Hours(2))}

	eval, err := IsObservable(whole, site, at)
	if err != nil {
		t.Fatalf("IsObservable: %v", err)
	}

	alt := eval.AltAz.Alt().Degrees()

	want := estimateHoursUntilSet(whole, at, ctx, alt)
	if want < 2 || want > 4 {
		t.Fatalf("the body sets in %v h; the case needs one between the probes at 2 and 4", want)
	}

	if got := estimateHoursUntilSet(holed, at, ctx, alt); math.IsNaN(got) || got < 1 || got > 4 {
		t.Errorf("with no altitude at the 2 h probe the estimate is %v h, want one between 1 and 4", got)
	}
}
