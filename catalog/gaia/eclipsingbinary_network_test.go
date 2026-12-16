//go:build network

package gaia

import (
	"context"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/internal/testutil"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/catalog/resolve"
	"github.com/TuSKan/astrogo/coord"
)

// TestGaiaNetworkEclipsingBinaries asks the default archive for the eclipsing
// binaries within half a degree of WASP-4: DR3 lists two, the answer the
// recorded fixture holds.
func TestGaiaNetworkEclipsingBinaries(t *testing.T) {
	control := requireRelease(t, DefaultEndpoint, DR3)

	prov, err := New("")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	got, err := prov.EclipsingBinaries(ctx, resolve.ConeRequest{
		Center: coord.NewICRS(angle.Deg(353.562915), angle.Deg(-42.061779)),
		Radius: angle.Deg(0.5),
	})
	if err != nil {
		testutil.SkipOnDegradedService(t, err, control)
		t.Fatalf("EclipsingBinaries: %v", err)
	}

	if len(got) != 2 || got[0].Designation != "Gaia DR3 6535499147021417344" || got[1].Designation != "Gaia DR3 6535417336484311296" {
		t.Fatalf("binaries %+v, want Gaia DR3 6535499147021417344 and 6535417336484311296, nearest first", got)
	}

	if got[0].Primary == nil || got[0].Secondary == nil || got[0].Period.Hours() < 9 || got[0].Period.Hours() > 9.5 {
		t.Errorf("the nearer binary %+v, want both eclipses and a 9.25-hour period", got[0])
	}
}
