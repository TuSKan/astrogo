package fits

import (
	"errors"
	"math"
	"testing"
)

// A projection must answer a direction or an error, never a NaN.
//
// deproject takes intermediate coordinates that come from a pixel, and a pixel
// can be anywhere in an image — including far outside the region its projection
// describes. Three of the five zenithal cases feed a combination straight into
// math.Asin, whose argument is sin(dec) for a valid rotation but can exceed one
// by rounding, and ARC additionally has no bound on its radius at all, so a
// pixel more than pi radians from the reference point is off the sphere.
//
// A NaN here does not stop anything. It propagates into a coordinate, into a
// catalog match, into a plot, and looks like a missing value rather than a
// bug in the transform.
func TestDeprojectNeverReturnsNaN(t *testing.T) {
	t.Parallel()

	projections := []string{"TAN", "SIN", "ARC", "STG", "AIT"}

	// Reference points including both poles, where sin/cos of the reference
	// declination are degenerate.
	references := []struct{ alpha0, delta0 float64 }{
		{0, 0},
		{math.Pi, 0},
		{0, math.Pi / 2},
		{0, -math.Pi / 2},
		{1.2, 0.9},
		{5.5, -1.1},
	}

	// Intermediate coordinates from just off the reference point out to well
	// beyond any sane image, in radians.
	offsets := []float64{
		0, 1e-12, 1e-6, 0.001, 0.1, 0.5, 1, 1.5,
		math.Pi / 2, 3, math.Pi, 3.5, 6, 100,
	}

	for _, proj := range projections {
		for _, ref := range references {
			for _, x := range offsets {
				for _, y := range offsets {
					for _, sx := range []float64{1, -1} {
						for _, sy := range []float64{1, -1} {
							ra, dec, err := deproject(proj, sx*x, sy*y, defaultRotation(t, proj, ref.alpha0, ref.delta0))
							if err != nil {
								continue // refusing is a correct answer
							}

							if math.IsNaN(ra) || math.IsNaN(dec) ||
								math.IsInf(ra, 0) || math.IsInf(dec, 0) {
								t.Errorf("%s at x=%+.6g y=%+.6g from (%.3f, %.3f) returned "+
									"ra=%v dec=%v with no error",
									proj, sx*x, sy*y, ref.alpha0, ref.delta0, ra, dec)

								continue
							}

							if math.Abs(dec) > math.Pi/2+1e-9 {
								t.Errorf("%s at x=%+.6g y=%+.6g returned declination %.6f rad, "+
									"which is off the sphere", proj, sx*x, sy*y, dec)
							}
						}
					}
				}
			}
		}
	}
}

// The forward projection has the same obligation.
func TestProjectNeverReturnsNaN(t *testing.T) {
	t.Parallel()

	projections := []string{"TAN", "SIN", "ARC", "STG", "AIT"}

	for _, proj := range projections {
		for _, delta0 := range []float64{0, 0.7, -0.7, math.Pi / 2, -math.Pi / 2} {
			for decStep := range 37 {
				dec := (float64(decStep)/36)*math.Pi - math.Pi/2

				for raStep := range 25 {
					ra := (float64(raStep) / 24) * 2 * math.Pi

					// A TAN point behind the tangent plane and the AIT
					// antipode have no projection, and project says so;
					// nothing else on the sphere is refused.
					x, y, err := project(proj, ra, dec, defaultRotation(t, proj, 0, delta0))
					if errors.Is(err, ErrWCSBehindPlane) || errors.Is(err, ErrWCSAntipodal) {
						continue
					}

					if err != nil {
						t.Errorf("%s at ra=%.4f dec=%+.4f from delta0=%+.4f: %v", proj, ra, dec, delta0, err)

						continue
					}

					if math.IsNaN(x) || math.IsNaN(y) {
						t.Errorf("%s at ra=%.4f dec=%+.4f from delta0=%+.4f returned "+
							"x=%v y=%v with no error", proj, ra, dec, delta0, x, y)
					}
				}
			}
		}
	}
}

// Projecting a direction and deprojecting the result must return the direction.
//
// This is the property that catches a sign, a swapped axis or a wrong quadrant
// in either half — each of which produces a perfectly finite coordinate
// somewhere else on the sky.
func TestProjectAndDeprojectRoundTrip(t *testing.T) {
	t.Parallel()

	projections := []string{"TAN", "SIN", "ARC", "STG", "AIT"}

	for _, proj := range projections {
		for _, delta0 := range []float64{0, 0.5, -0.8} {
			const alpha0 = 1.0

			// Stay within a few degrees of the reference point, where every
			// one of these projections is well conditioned.
			for _, dRA := range []float64{-0.05, -0.01, 0, 0.01, 0.05} {
				for _, dDec := range []float64{-0.05, -0.01, 0, 0.01, 0.05} {
					ra, dec := alpha0+dRA, delta0+dDec

					x, y, err := project(proj, ra, dec, defaultRotation(t, proj, alpha0, delta0))
					if err != nil {
						t.Errorf("%s: (%.4f, %+.4f), a few degrees from the reference point: %v",
							proj, ra, dec, err)

						continue
					}

					gotRA, gotDec, err := deproject(proj, x, y, defaultRotation(t, proj, alpha0, delta0))
					if err != nil {
						t.Errorf("%s: projected (%.4f, %+.4f) then failed to invert: %v",
							proj, ra, dec, err)

						continue
					}

					// Compare as directions, so the right-ascension wrap does
					// not read as a disagreement.
					if sep := angularSeparation(ra, dec, gotRA, gotDec); sep > 1e-9 {
						t.Errorf("%s: (%.6f, %+.6f) round-tripped to (%.6f, %+.6f), %.3g rad away",
							proj, ra, dec, gotRA, gotDec, sep)
					}
				}
			}
		}
	}
}

// defaultRotation is the rotation of a header that sets neither LONPOLE nor
// LATPOLE, for a reference point at (alpha0, delta0) in radians.
func defaultRotation(tb testing.TB, proj string, alpha0, delta0 float64) rotation {
	tb.Helper()

	r, err := poleRotation(proj, alpha0*rad2deg, delta0*rad2deg, math.NaN(), math.NaN())
	if err != nil {
		tb.Fatalf("poleRotation(%s, %g, %g): %v", proj, alpha0, delta0, err)
	}

	return r
}

// angularSeparation is the great-circle distance between two directions, in
// radians, via the haversine form so it stays accurate for small separations.
func angularSeparation(ra1, dec1, ra2, dec2 float64) float64 {
	dRA := ra2 - ra1
	dDec := dec2 - dec1

	h := math.Sin(dDec/2)*math.Sin(dDec/2) +
		math.Cos(dec1)*math.Cos(dec2)*math.Sin(dRA/2)*math.Sin(dRA/2)

	return 2 * math.Asin(math.Sqrt(math.Min(1, h)))
}

// TestWorldToPixelRefusesWhatTANCannotShow asks a TAN frame for points on the
// far side of its tangent plane. No pixel shows them, so the answer has to be
// an error, not a pixel and not a NaN. The analytic first guess fails there,
// and WorldToPixel falls back to a linear one for the Newton step to start
// from, which can only fail to converge.
func TestWorldToPixelRefusesWhatTANCannotShow(t *testing.T) {
	t.Parallel()

	w := NewWCS(2)
	for _, err := range []error{
		w.SetCTYPE([]string{"RA---TAN", "DEC--TAN"}),
		w.SetCRVAL([]float64{100, 20}),
		w.SetCRPIX([]float64{512, 512}),
		w.SetCDELT([]float64{-0.01, 0.01}),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}

	// The antipode, and points 100° and 150° from the reference.
	for _, world := range [][]float64{{280, -20}, {200, 20}, {280, 10}} {
		pix, err := w.WorldToPixel(world)
		if err == nil {
			t.Errorf("WorldToPixel(%v) = %v with no error; TAN cannot show the point", world, pix)

			continue
		}

		if !errors.Is(err, ErrWCSNotConverged) && !errors.Is(err, ErrWCSSingular) {
			t.Errorf("WorldToPixel(%v): %v, want ErrWCSNotConverged or ErrWCSSingular", world, err)
		}
	}
}
