package fits_test

import (
	"math"
	"testing"
)

// TestWorldToPixelInvertsLinearAxes holds WorldToPixel to PixelToWorld on the
// axes outside a celestial pair.
//
// Two faults lived there. A WCS with no celestial pair at all, a spectrum or
// any linear image, made WorldToPixel panic: its refinement step indexed the
// celestial axes, which such a WCS does not have. And the linear inverse
// divided each axis by its own CDELT, ignoring PC, so a rotated or skewed pair
// of linear axes read back to the wrong pixel.
//
// A cube whose CD matrix covers only its celestial axes leaves the third row
// of PC zero, a block with no inverse: no pixel moves that axis's world value.
// It is read axis by axis, as before, and only its reference pixel reads back;
// what matters there is that the celestial pair still inverts and nothing
// fails.
func TestWorldToPixelInvertsLinearAxes(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		cards  string
		pixels [][]float64
	}{
		{"a spectrum", `
NAXIS   =                    1
CTYPE1  = 'WAVE    '
CUNIT1  = 'Angstrom'
CRPIX1  =                  1.0
CRVAL1  =               5000.0
CDELT1  =                  2.5
`, [][]float64{{1}, {5}, {1024.25}}},
		{"two linear axes turned 30° by PC", `
NAXIS   =                    2
CRPIX1  =                 50.0
CRPIX2  =                 70.0
CRVAL1  =                 10.0
CRVAL2  =                -20.0
CDELT1  =                 -0.2
CDELT2  =                  0.3
PC1_1   =   0.8660254037844387
PC1_2   =                 -0.5
PC2_1   =                  0.5
PC2_2   =   0.8660254037844387
`, [][]float64{{1, 1}, {100, 250}, {-30, 4000}}},
		// PC's diagonal is zero, so the solve has to take its pivot from
		// the second row.
		{"two linear axes exchanged by PC", `
NAXIS   =                    2
CRPIX1  =                 50.0
CRPIX2  =                 70.0
CRVAL1  =                 10.0
CRVAL2  =                -20.0
CDELT1  =                 -0.2
CDELT2  =                  0.3
PC1_1   =                    0
PC1_2   =                    1
PC2_1   =                    1
PC2_2   =                    0
`, [][]float64{{1, 1}, {100, 250}, {-30, 4000}}},
		{"a TAN cube with a frequency axis", `
NAXIS   =                    3
CTYPE1  = 'RA---TAN'
CTYPE2  = 'DEC--TAN'
CTYPE3  = 'FREQ    '
CRPIX1  =                 64.5
CRPIX2  =                 64.5
CRPIX3  =                  1.0
CRVAL1  =                 83.8
CRVAL2  =                 -5.4
CRVAL3  =         1420405752.0
CDELT1  =              -0.0025
CDELT2  =               0.0025
CDELT3  =             -24414.0
`, [][]float64{{1, 1, 1}, {128, 1, 512}, {40, 100, 33.5}}},
		{"a cube whose CD matrix leaves its third axis out", `
NAXIS   =                    3
CTYPE1  = 'RA---TAN'
CTYPE2  = 'DEC--TAN'
CTYPE3  = 'FREQ    '
CRPIX1  =                 64.5
CRPIX2  =                 64.5
CRPIX3  =                  1.0
CRVAL1  =                 83.8
CRVAL2  =                 -5.4
CRVAL3  =         1420405752.0
CD1_1   =              -0.0025
CD1_2   =                0.001
CD2_1   =                0.001
CD2_2   =               0.0025
`, [][]float64{{1, 1, 1}, {128, 1, 1}, {40, 100, 1}}},
	} {
		w := wcsFromImages(t, tc.cards)

		for _, px := range tc.pixels {
			world, err := w.PixelToWorld(px)
			if err != nil {
				t.Fatalf("%s: PixelToWorld(%v): %v", tc.name, px, err)
			}

			back, err := w.WorldToPixel(world)
			if err != nil {
				t.Errorf("%s: WorldToPixel(%v): %v", tc.name, world, err)

				continue
			}

			for i := range px {
				if math.Abs(back[i]-px[i]) > 1e-6 {
					t.Errorf("%s: pixel %v → world %v → pixel %v", tc.name, px, world, back)

					break
				}
			}
		}
	}
}
