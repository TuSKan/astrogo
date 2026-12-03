package plan

import (
	"math"
	"testing"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/coord"
	eph "github.com/TuSKan/astrogo/ephemeris"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/unit"
)

// lostEarth is an ephemeris that cannot place the Earth, as a kernel asked
// outside its span cannot.
type lostEarth struct{}

func (lostEarth) Locate(eph.ID, epoch.Time) (eph.State, error) { return eph.State{}, errTestDouble }
func (lostEarth) Close() error                                 { return nil }

// TestBarycentricDelayDoesNotDependOnHowTheContextGotThere: a Context moved to
// an instant gives the delay one built there gives, whether SetTime held its
// state (minutes away), interpolated it (hours away) or rebuilt it (days
// away). ObserveTransits moves one Context from contact to contact, and the
// state a Context uses between evaluations is placed for directions: read as
// a position it would put the observer thousands of kilometers from where it
// is.
func TestBarycentricDelayDoesNotDependOnHowTheContextGotThere(t *testing.T) {
	t.Parallel()

	site, err := NewSite("delay", angle.LatDeg(-30.17), angle.LonDeg(-70.81), unit.Meters(2207))
	if err != nil {
		t.Fatal(err)
	}

	prov := eph.Default()
	t0 := epoch.FromJD(2461045.25, epoch.UTC)
	target := coord.NewICRS(angle.Deg(30), angle.Deg(10))

	moved, err := siteContext(t0, site)
	if err != nil {
		t.Fatal(err)
	}

	for _, offset := range []unit.Duration{unit.Minutes(10), unit.Hours(6), unit.Hours(18), unit.Days(3)} {
		at := t0.Add(offset)
		moved.SetTime(at)

		fresh, err := siteContext(at, site)
		if err != nil {
			t.Fatal(err)
		}

		got, err := barycentricDelay(moved, target, prov)
		if err != nil {
			t.Fatal(err)
		}

		want, err := barycentricDelay(fresh, target, prov)
		if err != nil {
			t.Fatal(err)
		}

		if d := got.Seconds() - want.Seconds(); math.Abs(d) > 1e-9 {
			t.Errorf("%v after the build: a moved Context's delay %.9f s, a fresh one's %.9f s, %.3g s apart",
				offset, got.Seconds(), want.Seconds(), d)
		}
	}
}
