//go:build integration

package plan_test

import (
	"testing"

	eph "github.com/TuSKan/astrogo/ephemeris"
)

// TestLocalSolarEclipsesOverAJPLKernelAgreeWithUSNO is
// TestLocalSolarEclipsesAgreeWithUSNO with the Sun and the Moon from JPL's
// DE440s, held to usnoJPLBounds.
func TestLocalSolarEclipsesOverAJPLKernelAgreeWithUSNO(t *testing.T) {
	prov, err := eph.NewProvider(kernelContext(t), eph.Planets, "de440s")
	requireKernel(t, "DE440s provider", err)

	t.Cleanup(func() { _ = prov.Close() })

	compareWithUSNO(t, prov).within(t, usnoJPLBounds)
}
