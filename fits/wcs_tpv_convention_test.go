package fits_test

import (
	"fmt"
	"testing"
)

// TestTPVReadsTheRegisteredForm holds ExtractWCS to the TPV convention as the
// FITS registry defines it (fits.gsfc.nasa.gov/registry/tpvwcs/tpv.html).
//
// The registry writes TPV as the projection code, CTYPE1 = 'RA---TPV', which
// is the form SCAMP writes. Only 'RA---TAN-TPV' used to be read as celestial:
// the registered form came back as two linear axes, with the projection and
// the distortion both dropped. With no PV card at all the convention is plain
// TAN, and the two spellings mean the same thing.
func TestTPVReadsTheRegisteredForm(t *testing.T) {
	t.Parallel()

	const cards = `
NAXIS   =                    2
CTYPE1  = '%s'
CTYPE2  = '%s'
CRVAL1  =                150.0
CRVAL2  =                 45.0
CRPIX1  =               1024.5
CRPIX2  =               1024.5
CDELT1  =              -0.0005
CDELT2  =               0.0005
%s`

	const distortion = `
PV1_4   =                 0.02
PV2_6   =                 0.01
PV2_7   =                  0.6
`

	tan := wcsFromImages(t, fmt.Sprintf(cards, "RA---TAN", "DEC--TAN", ""))
	bare := wcsFromImages(t, fmt.Sprintf(cards, "RA---TPV", "DEC--TPV", ""))
	registered := wcsFromImages(t, fmt.Sprintf(cards, "RA---TPV", "DEC--TPV", distortion))
	appended := wcsFromImages(t, fmt.Sprintf(cards, "RA---TAN-TPV", "DEC--TAN-TPV", distortion))

	for _, px := range [][]float64{{1, 1}, {2048, 1}, {1024.5, 1024.5}, {2048, 2048}, {300, 1700}} {
		want, err := tan.PixelToWorld(px)
		if err != nil {
			t.Fatalf("TAN PixelToWorld(%v): %v", px, err)
		}

		got, err := bare.PixelToWorld(px)
		if err != nil {
			t.Fatalf("'RA---TPV' PixelToWorld(%v): %v", px, err)
		}

		if sep := separationArcsec(got[0], got[1], want[0], want[1]); sep > 1e-9 {
			t.Errorf("pixel %v: 'RA---TPV' with no PV card is %.3g arcsec from TAN, want the same point",
				px, sep)
		}

		reg, err := registered.PixelToWorld(px)
		if err != nil {
			t.Fatalf("'RA---TPV' PixelToWorld(%v): %v", px, err)
		}

		app, err := appended.PixelToWorld(px)
		if err != nil {
			t.Fatalf("'RA---TAN-TPV' PixelToWorld(%v): %v", px, err)
		}

		if sep := separationArcsec(reg[0], reg[1], app[0], app[1]); sep > 1e-9 {
			t.Errorf("pixel %v: 'RA---TPV' gives %v and 'RA---TAN-TPV' %v for the same PV cards", px, reg, app)
		}

		// The same pixel gives the same bits on every call. The polynomial
		// used to be summed in a map's randomized order, which moved the last
		// digit from call to call.
		for range 50 {
			again, err := registered.PixelToWorld(px)
			if err != nil {
				t.Fatalf("'RA---TPV' PixelToWorld(%v): %v", px, err)
			}

			if again[0] != reg[0] || again[1] != reg[1] {
				t.Errorf("pixel %v: PixelToWorld gave %v, then %v", px, reg, again)

				break
			}
		}

		// The distortion is applied: ξ² and ξ³ terms of a few hundredths
		// move a corner by arcseconds, and the reference pixel not at all.
		moved := separationArcsec(reg[0], reg[1], want[0], want[1])

		atReference := px[0] == 1024.5 && px[1] == 1024.5
		if (atReference && moved > 1e-9) || (!atReference && moved < 1) {
			t.Errorf("pixel %v: the TPV distortion moves it %.3g arcsec from TAN", px, moved)
		}
	}
}
