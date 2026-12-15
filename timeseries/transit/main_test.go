package transit

import (
	"os"
	"testing"

	"github.com/TuSKan/astrogo/internal/leakcheck"
	"github.com/TuSKan/astrogo/internal/remotetest"
)

// FitGeometry runs its starts, and each start the columns of its Jacobian,
// on goroutines it waits for before it returns; the leak check holds it to
// that.
func TestMain(m *testing.M) {
	os.Exit(remotetest.Run(func() int { return leakcheck.RunWithLeakCheck(m) }))
}
