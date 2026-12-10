package bls_test

import (
	"os"
	"testing"

	"github.com/TuSKan/astrogo/internal/leakcheck"
	"github.com/TuSKan/astrogo/internal/remotetest"
)

// Search spreads its periods over goroutines and waits for all of them,
// failing or not, before it returns; the leak check holds it to that.
func TestMain(m *testing.M) {
	os.Exit(remotetest.Run(func() int { return leakcheck.RunWithLeakCheck(m) }))
}
