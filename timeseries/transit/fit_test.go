package transit

import (
	"math"
	"testing"

	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/unit"
)

func TestPhysicalReference(t *testing.T) {
	m, err := NewTemplate(Geometry{Period: unit.Days(1.3382312041933788), RadiusRatio: .15201, ScaledSemimajorAxis: 5.451, Impact: 5.451 * math.Cos(89.06*math.Pi/180), U1: .382, U2: .210})
	if err != nil {
		t.Fatal(err)
	}
	// Independent Cartesian chord integration, normalized to central depth.
	for _, v := range []struct{ time, short, long float64 }{
		{0, .9999994205, .9999791376}, {2000, .9143160694, .9142542573},
		{3000, .6593124854, .6585817754}, {3400, .2971942037, .2975411252},
		{3700, .0742044045, .0751021296}, {3900, .000503349, .0027354903}, {4100, 0, 0},
	} {
		if math.Abs(m.average(v.time, 20)-v.short) > 3e-5 || math.Abs(m.average(-v.time, 120)-v.long) > 3e-5 {
			t.Fatalf("exposure integral at %g seconds: %.10f %.10f, expected %.10f %.10f", v.time, m.average(v.time, 20), m.average(-v.time, 120), v.short, v.long)
		}
	}

	seed := epoch.FromJDParts(2457000, 1355.125, epoch.TDB)
	result := Measurement{Status: Measured, Offset: unit.Seconds(.125)}

	actual, ok := result.Midpoint(seed)
	if !ok || math.Abs(actual.Sub(seed).Seconds()-.125) > 1e-7 {
		t.Fatal("lost subsecond barycentric precision")
	}

	if _, ok = result.Midpoint(seed.UTC()); ok {
		t.Fatal("accepted UTC seed")
	}
}

func TestUniformDiscAndExposureAverage(t *testing.T) {
	g := Geometry{Period: unit.Days(1.34), RadiusRatio: .15, ScaledSemimajorAxis: 5.45, Impact: 0}

	m, err := NewTemplate(g)
	if err != nil {
		t.Fatal(err)
	}

	if v := m.average(0, 120); math.Abs(v-1) > 1e-9 {
		t.Fatalf("flat central depth %g", v)
	}

	if v := m.average(m.outer+61, 120); v != 0 {
		t.Fatalf("out of transit %g", v)
	}

	k := g.RadiusRatio
	for _, z := range []float64{.4, .91, 1., 1.13} {
		want := math.Pi * k * k
		if z > 1-k {
			p := math.Acos((z*z + k*k - 1) / (2 * z * k))
			s := math.Acos((z*z + 1 - k*k) / (2 * z))
			want = k*k*p + s - .5*math.Sqrt((-z+k+1)*(z+k-1)*(z-k+1)*(z+k+1))
		}

		if diff := math.Abs(blocked(z, g) - want); diff > 2e-6 {
			t.Fatalf("z=%g, overlap error %g", z, diff)
		}
	}

	if _, err = m.Fit([]Exposure{{Sigma: 0}}, unit.Minutes(10)); err == nil {
		t.Fatal("accepted invalid exposure")
	}

	if _, err = m.Fit(nil, unit.Days(1)); err == nil {
		t.Fatal("accepted adjacent transit in search")
	}

	if _, err = NewTemplate(Geometry{}); err == nil {
		t.Fatal("accepted zero geometry")
	}

	var rows []Exposure
	for i := -160; i <= 160; i++ {
		rows = append(rows, Exposure{Offset: unit.Seconds(float64(i) * 120), Width: unit.Seconds(120), Flux: 1, Sigma: .001})
	}

	v, err := m.Fit(rows, unit.Minutes(45))
	if err != nil || v.Status == Measured {
		t.Fatalf("flat light curve: %+v %v", v, err)
	}
}
