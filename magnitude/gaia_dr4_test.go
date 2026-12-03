package magnitude_test

import (
	"math"
	"slices"
	"testing"

	"github.com/TuSKan/astrogo/magnitude"
)

// landoltDR4 is a Landolt (2009, AJ 137, 4186) UBVRI standard's Johnson V,
// with its Gaia DR4 G_RP and BP−RP as ARI Heidelberg's archive served them on
// 2026-12-02.
type landoltDR4 struct {
	star     string
	sourceID string
	v        float64
	rp, bpRp float64
}

// landoltStandards are ten of Landolt's standards: the first two by name in
// each of five color bins spanning the relation's range, from the 277
// standards observed ten times or more at V 9.5 to 14.5 that have one
// unblended DR4 source within 1.8″ of their position moved to J2017.5.
// Nothing in this repository chose their magnitudes.
var landoltStandards = []landoltDR4{
	{"101 363", "3833425368727958144", 9.874, 9.607455, 0.35640907},
	{"106 1024", "3651657301880214912", 11.599, 11.243152, 0.46125603},
	{"100 280", "3074353950007976576", 11.799, 11.323107, 0.66195107},
	{"101 207", "3833021676162331904", 12.421, 11.847758, 0.7237587},
	{"101 315", "3833084421339564160", 11.249, 10.1813, 1.3330278},
	{"101 320", "3833109160351179264", 13.823, 12.801712, 1.2735758},
	{"104 460", "3683906016577078144", 12.895, 11.520759, 1.6056452},
	{"106 700", "3651584807127464960", 9.786, 8.52521, 1.5303087},
	{"101 268", "3833091568165133056", 14.38, 12.331334, 2.2750416},
	{"107 970", "4416741923924491136", 10.939, 8.5288105, 2.6707268},
}

// TestGaiaDR4ToJohnsonVReproducesLandoltStandards holds DR4's V relation to
// Johnson V measured independently, at every color it is fitted for.
//
// Over all 277 standards the relation's V differs from Landolt's by a median
// of +0.001 mag, with 272 of them within 0.06; each fifth of the color range
// has a median within 0.017. Reading Table 5.3's columns the other way
// round, constant first, misses these ten by up to 0.41 mag and the reddest
// fifth by a median of 0.37, so the bounds below tell the two readings apart.
// DR3's relation applied to DR4's G is 0.022 mag faint on the median: DR4's
// magnitudes need DR4's relation.
func TestGaiaDR4ToJohnsonVReproducesLandoltStandards(t *testing.T) {
	t.Parallel()

	in := inRange(t)

	residuals := make([]float64, 0, len(landoltStandards))

	for _, s := range landoltStandards {
		d := in(magnitude.GaiaDR4ToJohnsonV(s.rp, s.bpRp)) - s.v
		if math.Abs(d) > 0.06 {
			t.Errorf("Landolt %s (Gaia DR4 %s): V = %.3f, Landolt measured %.3f", s.star, s.sourceID, s.v+d, s.v)
		}

		residuals = append(residuals, d)
	}

	slices.Sort(residuals)

	if median := (residuals[4] + residuals[5]) / 2; math.Abs(median) > 0.015 {
		t.Errorf("median V − V_Landolt = %+.4f mag, want within 0.015", median)
	}
}

// TestGaiaDR4ToJohnsonVKeepsToItsFittedColors: DR4 fitted the relation for
// −0.5 < BP−RP < 4.2 (Table 5.5), and ok says whether a color is inside
// that. Inside it the conversion is a pure offset from G_RP at a given
// color, and V is fainter than G_RP for any star redder than BP−RP = 0,
// since V sits blueward of G_RP's passband.
func TestGaiaDR4ToJohnsonVKeepsToItsFittedColors(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		bpRp float64
		ok   bool
	}{
		{-0.6, false}, {-0.5, false}, {-0.49, true}, {0.82, true}, {4.19, true}, {4.2, false}, {7, false},
	} {
		if _, ok := magnitude.GaiaDR4ToJohnsonV(10, c.bpRp); ok != c.ok {
			t.Errorf("BP−RP = %v: ok = %v, want %v", c.bpRp, ok, c.ok)
		}
	}

	in := inRange(t)

	a := in(magnitude.GaiaDR4ToJohnsonV(10, 1))
	b := in(magnitude.GaiaDR4ToJohnsonV(15, 1))

	if math.Abs((b-a)-5) > 1e-12 {
		t.Errorf("five magnitudes of G_RP became %.6f of V", b-a)
	}

	for _, c := range []float64{0.1, 0.5, 1, 2, 3, 4} {
		if v := in(magnitude.GaiaDR4ToJohnsonV(10, c)); v <= 10 {
			t.Errorf("BP−RP = %v gives V = %.3f for G_RP = 10; V cannot be brighter than G_RP", c, v)
		}
	}
}
