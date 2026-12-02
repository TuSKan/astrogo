package plan_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/catalog"
	"github.com/TuSKan/astrogo/catalog/resolve"
	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/plan"
)

// TestFromCatalogRefusesNonlinearMotion: a fixed target is moved in a
// straight line from its catalog epoch, and a binary star's orbital
// solution is not one, so FromCatalog refuses a target whose astrometry
// names another model, saying which. The row is Gaia DR4
// 2149893094590648960 as ARI Heidelberg's archive served it on 2026-12-02;
// the same row with no model builds.
func TestFromCatalogRefusesNonlinearMotion(t *testing.T) {
	t.Parallel()

	binary := catalog.Target{
		Name: "Gaia DR4 2149893094590648960", Kind: resolve.KindStar, HasCoord: true,
		Coord: coord.NewICRS(angle.Deg(270.1634733830978), angle.Deg(55.45330849827925)),
		PmRA:  angle.Arcsec(-0.0048058429571224694), PmDec: angle.Arcsec(0.0017367040099666684),
		Parallax: angle.Arcsec(0.0019975666336900355),
		Epoch:    epoch.FromJDParts(2451545.0, 17.5*365.25, epoch.TCB),

		AstrometryModel: "nss_two_body_orbit",
	}

	obs, err := plan.FromCatalog(binary, nil)
	if !errors.Is(err, plan.ErrNonlinearMotion) {
		t.Fatalf("FromCatalog = %v, %v; want plan.ErrNonlinearMotion", obs, err)
	}

	for _, want := range []string{binary.Name, "nss_two_body_orbit"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %q", err, want)
		}
	}

	binary.AstrometryModel = ""

	if _, err := plan.FromCatalog(binary, nil); err != nil {
		t.Errorf("FromCatalog with linear motion: %v", err)
	}
}
