package kepler_test

import (
	"os"
	"testing"

	"github.com/TuSKan/astrogo/internal/remotetest"
)

func TestMain(m *testing.M) { os.Exit(remotetest.Run(m.Run)) }
