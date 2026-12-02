package fits_test

import (
	"errors"
	"fmt"
	"math"
	"testing"

	"github.com/TuSKan/astrogo/fits"
)

// TestPoleKeywordsAreRecordedAsStated holds SetLONPOLE, SetLATPOLE and
// ExtractWCS to recording what was stated and nothing else. A new WCS states
// neither, NaN unsets one again, and a header gives exactly the cards it
// carries, so "the header said 180" and "the header said nothing" stay
// different facts, as CUNIT keeps them.
func TestPoleKeywordsAreRecordedAsStated(t *testing.T) {
	t.Parallel()

	w := fits.NewWCS(2)
	if _, ok := w.LONPOLE(); ok {
		t.Error("a new WCS reports a LONPOLE")
	}

	if _, ok := w.LATPOLE(); ok {
		t.Error("a new WCS reports a LATPOLE")
	}

	w.SetLONPOLE(210)
	w.SetLATPOLE(-45)

	if v, ok := w.LONPOLE(); !ok || v != 210 {
		t.Errorf("LONPOLE() = %g, %v after SetLONPOLE(210)", v, ok)
	}

	if v, ok := w.LATPOLE(); !ok || v != -45 {
		t.Errorf("LATPOLE() = %g, %v after SetLATPOLE(-45)", v, ok)
	}

	w.SetLONPOLE(math.NaN())
	w.SetLATPOLE(math.NaN())

	if v, ok := w.LONPOLE(); ok {
		t.Errorf("LONPOLE() = %g, true after SetLONPOLE(NaN)", v)
	}

	if v, ok := w.LATPOLE(); ok {
		t.Errorf("LATPOLE() = %g, true after SetLATPOLE(NaN)", v)
	}

	h := wcsFromImages(t, `
NAXIS   =                    2
CTYPE1  = 'RA---TAN'
CTYPE2  = 'DEC--TAN'
CRVAL1  =                 10.0
CRVAL2  =                 20.0
LONPOLE =                180.0
`)
	if v, ok := h.LONPOLE(); !ok || v != 180 {
		t.Errorf("a header stating LONPOLE 180 reads back %g, %v", v, ok)
	}

	if v, ok := h.LATPOLE(); ok {
		t.Errorf("a header stating no LATPOLE reads back %g, true", v)
	}
}

// TestStatedDefaultsChangeNothing holds a header stating the default LONPOLE
// and LATPOLE to the same transform as one stating neither, and a zenithal
// header to ignoring LATPOLE, which Calabretta & Greisen (2002) say it never
// needs.
func TestStatedDefaultsChangeNothing(t *testing.T) {
	t.Parallel()

	const base = `
NAXIS   =                    2
CTYPE1  = 'RA---%s'
CTYPE2  = 'DEC--%s'
CRVAL1  =                100.0
CRVAL2  = %20.17g
CRPIX1  =                 50.0
CRPIX2  =                 50.0
CDELT1  =                 -0.5
CDELT2  =                  0.5
%s`

	for _, tc := range []struct {
		proj, cards string
		dec0        float64
	}{
		{"TAN", poleCard("LONPOLE", 180), 30},
		{"TAN", poleCard("LATPOLE", -90), 30},
		{"STG", poleCard("LONPOLE", 0), 90},
		{"SIN", poleCard("LONPOLE", 180), -60},
		{"AIT", poleCard("LONPOLE", 0) + "\n" + poleCard("LATPOLE", 90), 30},
		{"AIT", poleCard("LONPOLE", 180) + "\n" + poleCard("LATPOLE", 90), -45},
	} {
		plain := wcsFromImages(t, fmt.Sprintf(base, tc.proj, tc.proj, tc.dec0, ""))
		stated := wcsFromImages(t, fmt.Sprintf(base, tc.proj, tc.proj, tc.dec0, tc.cards))

		for _, px := range [][]float64{{50, 50}, {1, 1}, {100, 20}, {70, 95}} {
			want, err := plain.PixelToWorld(px)
			if err != nil {
				t.Fatalf("%s: PixelToWorld(%v): %v", tc.proj, px, err)
			}

			got, err := stated.PixelToWorld(px)
			if err != nil {
				t.Fatalf("%s with %q: PixelToWorld(%v): %v", tc.proj, tc.cards, px, err)
			}

			if sep := separationArcsec(got[0], got[1], want[0], want[1]); sep > 1e-9 {
				t.Errorf("%s at %+g° with %q: pixel %v is %.3g arcsec from the plain header's",
					tc.proj, tc.dec0, tc.cards, px, sep)
			}
		}
	}
}

// TestPoleKeywordsRefuseAnInconsistentHeader holds ExtractWCS to refusing a
// LONPOLE and LATPOLE that admit no rotation for the reference point, as
// Calabretta & Greisen (2002) Sect. 2.4's rules say, rather than transforming
// with something else. WCSLIB refuses the same headers.
func TestPoleKeywordsRefuseAnInconsistentHeader(t *testing.T) {
	t.Parallel()

	const base = `
NAXIS   =                    2
CTYPE1  = 'RA---AIT'
CTYPE2  = 'DEC--AIT'
CRVAL1  =                100.0
CRVAL2  = %20.17g
%s`

	for _, tc := range []struct {
		name  string
		dec0  float64
		cards string
	}{
		// cos δp · cos 80° = cos 30° has no solution.
		{"LONPOLE 80 with the reference at +60°", 60, poleCard("LONPOLE", 80)},
		// With φp = 90° only a reference on the equator is consistent.
		{"LONPOLE 90 with the reference at +10°", 10, poleCard("LONPOLE", 90)},
		// There δp is LATPOLE's alone, and LATPOLE has no default.
		{"LONPOLE 90 on the equator with no LATPOLE", 0, poleCard("LONPOLE", 90)},
		{"an infinite LONPOLE", 30, "LONPOLE =                  Inf"},
		{"an infinite LATPOLE", 30, "LATPOLE =                 -Inf"},
	} {
		_, err := fits.ExtractWCS(headerFromImages(t, fmt.Sprintf(base, tc.dec0, tc.cards)))
		if !errors.Is(err, fits.ErrWCSMalformedKeyword) {
			t.Errorf("%s: ExtractWCS returned %v, want ErrWCSMalformedKeyword", tc.name, err)
		}
	}

	// A WCS built with the setters is refused at its first transform.
	w := fits.NewWCS(2)
	for _, err := range []error{
		w.SetCTYPE([]string{"RA---AIT", "DEC--AIT"}),
		w.SetCRVAL([]float64{100, 60}),
		w.SetCRPIX([]float64{50, 50}),
		w.SetCDELT([]float64{-1, 1}),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}

	w.SetLONPOLE(80)

	if _, err := w.PixelToWorld([]float64{50, 50}); !errors.Is(err, fits.ErrWCSMalformedKeyword) {
		t.Errorf("PixelToWorld with LONPOLE 80 at +60°: %v, want ErrWCSMalformedKeyword", err)
	}

	if _, err := w.WorldToPixel([]float64{100, 60}); !errors.Is(err, fits.ErrWCSMalformedKeyword) {
		t.Errorf("WorldToPixel with LONPOLE 80 at +60°: %v, want ErrWCSMalformedKeyword", err)
	}
}
