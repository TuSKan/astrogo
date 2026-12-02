package catalog

import (
	"testing"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/internal/testutil"
)

// binaryDR4 is Gaia DR4 2149893094590648960, whose astrometry is a binary
// star's orbital solution, as ARI Heidelberg's archive served it on
// 2026-12-02; linear is the same star with a linear-motion solution, as a
// catalog fitting only linear motion would give it.
var (
	binaryDR4 = Target{
		ID: "2149893094590648960", Name: "Gaia DR4 2149893094590648960", HasCoord: true,
		Coord: coord.NewICRS(angle.Deg(270.1634733830978), angle.Deg(55.45330849827925)),
		PmRA:  angle.Arcsec(-0.0048058429571224694), PmDec: angle.Arcsec(0.0017367040099666684),
		Parallax: angle.Arcsec(0.0019975666336900355),
		Epoch:    epoch.FromJDParts(2451545.0, 17.5*365.25, epoch.TCB),

		AstrometryModel: "nss_two_body_orbit",
	}
	linear = Target{
		ID: "linear", Name: "linear", HasCoord: true,
		Coord: coord.NewICRS(angle.Deg(270.1634), angle.Deg(55.4533)),
		PmRA:  angle.Arcsec(-0.0049), PmDec: angle.Arcsec(0.0018), Parallax: angle.Arcsec(0.0021),
		Epoch: epoch.J2000(),
	}
)

// TestMergeGroupPrefersALinearSolution: a binary-star solution describes the
// star at its epoch only, so the merge takes a lower-ranked provider's
// linear solution over it, whole, and leaves AstrometryModel empty: the
// merged target is linear motion.
func TestMergeGroupPrefersALinearSolution(t *testing.T) {
	t.Parallel()

	got := mergeGroup(group{candidates: []candidate{
		{provider: "gaia", target: binaryDR4},
		{provider: "simbad", target: linear},
	}})

	if !got.Coord.Equal(linear.Coord) || got.AstrometryModel != "" {
		t.Errorf("Coord %v with AstrometryModel %q, want simbad's linear %v", got.Coord, got.AstrometryModel, linear.Coord)
	}

	testutil.AssertNear(t, "PmRA", got.PmRA.Arcseconds(), linear.PmRA.Arcseconds(), 1e-15)
	testutil.AssertNear(t, "Parallax", got.Parallax.Arcseconds(), linear.Parallax.Arcseconds(), 1e-15)

	if !got.Epoch.Equal(linear.Epoch) {
		t.Errorf("Epoch %v, want simbad's %v", got.Epoch, linear.Epoch)
	}

	for _, field := range []string{"Coord", "PmRA", "Parallax", "Epoch"} {
		if got.Provenance[field] != "simbad" {
			t.Errorf("Provenance[%q] = %q, want simbad", field, got.Provenance[field])
		}
	}

	if p, ok := got.Provenance["AstrometryModel"]; ok {
		t.Errorf("Provenance[AstrometryModel] = %q, want none", p)
	}
}

// TestMergeGroupKeepsTheModelItHasNoAlternativeTo: where only a binary-star
// solution places the star, the merge takes it with its model's name, so
// what the target is placed with is not mistaken for linear motion.
func TestMergeGroupKeepsTheModelItHasNoAlternativeTo(t *testing.T) {
	t.Parallel()

	got := mergeGroup(group{candidates: []candidate{
		{provider: "simbad", target: Target{ID: "named only", Name: "named only"}},
		{provider: "gaia", target: binaryDR4},
	}})

	if !got.Coord.Equal(binaryDR4.Coord) || !got.Epoch.Equal(binaryDR4.Epoch) {
		t.Errorf("Coord %v at %v, want gaia's %v at %v", got.Coord, got.Epoch, binaryDR4.Coord, binaryDR4.Epoch)
	}

	testutil.AssertEqual(t, "AstrometryModel", got.AstrometryModel, "nss_two_body_orbit")
	testutil.AssertEqual(t, "Provenance[AstrometryModel]", got.Provenance["AstrometryModel"], "gaia")
	testutil.AssertEqual(t, "Provenance[Coord]", got.Provenance["Coord"], "gaia")
}
