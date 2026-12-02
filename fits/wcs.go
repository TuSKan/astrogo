package fits

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
)

// WCS defines the mathematical boundaries transforming image pixel matrices
// into absolute scientific world coordinates (e.g., Right Ascension / Declination mapping).
//
// [WCS.PixelToWorld] and [WCS.WorldToPixel] only read a WCS, so any number of
// goroutines may transform through one at once; the setters change it, and
// must not run beside them. The projection and the celestial axes are derived
// when CTYPE is set, the one thing they depend on.
type WCS struct {
	sipA    sipPoly
	tpv2    map[int]float64
	tpv1    map[int]float64
	sipBP   sipPoly
	sipAP   sipPoly
	sipB    sipPoly
	cdelt   []float64
	pc      [][]float64
	ctype   []string
	cunit   []string
	crval   []float64
	crpix   []float64
	proj    string // the celestial projection CTYPE names, or "" for none; see celestialAxes
	latAxis int
	lonAxis int
	nAxis   int
	// LONPOLE and LATPOLE, in degrees, where set; unset, the defaults of
	// Calabretta & Greisen (2002) Sect. 2.2 and 2.4 apply. See rotation.
	lonpole    float64
	latpole    float64
	lonpoleSet bool
	latpoleSet bool
}

// NewWCS constructs an empty identity-mapped N-dimensional Coordinate System.
func NewWCS(naxis int) *WCS {
	pc := make([][]float64, naxis)
	for i := range naxis {
		pc[i] = make([]float64, naxis)
		pc[i][i] = 1.0 // Initialize with standard Identity matrix
	}

	w := &WCS{
		nAxis: naxis,
		crpix: make([]float64, naxis),
		crval: make([]float64, naxis),
		cdelt: make([]float64, naxis),
		ctype: make([]string, naxis),
		cunit: make([]string, naxis),
		pc:    pc,
	}

	// Blank axes name no projection, so there is nothing to refuse.
	w.proj, w.lonAxis, w.latAxis, _ = celestialAxes(w.ctype)

	return w
}

// The accessors copy in both directions, and the ones with a length invariant
// enforce it.
//
// # Why copying
//
// They used to store and return the caller's slice. Either direction is a way
// to rewrite a WCS without going through a setter: a caller holding the slice
// they passed to SetCRVAL could change the reference position afterwards, and
// a caller mutating what CRVAL returned did the same from the other side. For a
// value describing where an image is on the sky, that is state changing under
// whoever is transforming coordinates through it.
//
// # Why the length is an error rather than a comment
//
// PixelToWorld indexes crpix, crval and cdelt from 0 to nAxis, so a slice
// shorter than nAxis is a panic reachable from a public method — and one longer
// is a silent misunderstanding about how many axes this WCS has. Both used to
// be accepted without a word. The map-valued setters carry no such invariant
// and return nothing.

// SetCRPIX sets the reference pixel coordinate array (1-based FITS indexing).
//
// Returns [ErrWCSDimension] unless len(crpix) is the WCS's axis count.
func (w *WCS) SetCRPIX(crpix []float64) error {
	if len(crpix) != w.nAxis {
		return fmt.Errorf("%w: CRPIX has %d values, want %d", ErrWCSDimension, len(crpix), w.nAxis)
	}

	w.crpix = append([]float64(nil), crpix...)

	return nil
}

// SetCRVAL sets the world coordinate values at the reference pixel.
//
// Returns [ErrWCSDimension] unless len(crval) is the WCS's axis count.
func (w *WCS) SetCRVAL(crval []float64) error {
	if len(crval) != w.nAxis {
		return fmt.Errorf("%w: CRVAL has %d values, want %d", ErrWCSDimension, len(crval), w.nAxis)
	}

	w.crval = append([]float64(nil), crval...)

	return nil
}

// SetCDELT sets the pixel scale (degrees per pixel) along each axis.
//
// Returns [ErrWCSDimension] unless len(cdelt) is the WCS's axis count.
func (w *WCS) SetCDELT(cdelt []float64) error {
	if len(cdelt) != w.nAxis {
		return fmt.Errorf("%w: CDELT has %d values, want %d", ErrWCSDimension, len(cdelt), w.nAxis)
	}

	w.cdelt = append([]float64(nil), cdelt...)

	return nil
}

// SetCTYPE sets the coordinate axis type identifiers (e.g., "RA---TAN", "DEC--TAN").
//
// Returns [ErrWCSDimension] unless len(ctype) is the WCS's axis count, and
// [ErrWCSUnsupported] for a celestial axis whose projection this package does
// not implement; either way the WCS is left as it was.
func (w *WCS) SetCTYPE(ctype []string) error {
	if len(ctype) != w.nAxis {
		return fmt.Errorf("%w: CTYPE has %d values, want %d", ErrWCSDimension, len(ctype), w.nAxis)
	}

	proj, lon, lat, err := celestialAxes(ctype)
	if err != nil {
		return err
	}

	w.ctype = append([]string(nil), ctype...)
	w.proj, w.lonAxis, w.latAxis = proj, lon, lat

	return nil
}

// SetPC sets the linear transformation (rotation/skew) matrix.
//
// Returns [ErrWCSDimension] unless pc is square with the WCS's axis count —
// a ragged matrix is checked row by row, since one short row is enough to make
// the transform index past its end.
func (w *WCS) SetPC(pc [][]float64) error {
	if len(pc) != w.nAxis {
		return fmt.Errorf("%w: PC has %d rows, want %d", ErrWCSDimension, len(pc), w.nAxis)
	}

	out := make([][]float64, w.nAxis)

	for i, row := range pc {
		if len(row) != w.nAxis {
			return fmt.Errorf("%w: PC row %d has %d values, want %d",
				ErrWCSDimension, i, len(row), w.nAxis)
		}

		out[i] = append([]float64(nil), row...)
	}

	w.pc = out

	return nil
}

// SetSIP sets the forward SIP distortion polynomial coefficients.
// Each map key [2]int{p, q} represents the exponent pair for u^p * v^q.
// The maps may be nil to disable SIP distortion.
func (w *WCS) SetSIP(a, b map[[2]int]float64) {
	w.sipA = newSIPPoly(a)
	w.sipB = newSIPPoly(b)
}

// SetSIPInverse sets the inverse SIP polynomial coefficients (AP, BP).
// These are used in WorldToPixel to compute a direct inverse without iteration.
func (w *WCS) SetSIPInverse(ap, bp map[[2]int]float64) {
	w.sipAP = newSIPPoly(ap)
	w.sipBP = newSIPPoly(bp)
}

// SetTPV sets the TPV distortion polynomial coefficients.
// pv1 and pv2 map term index (0–39) to coefficient value, as PV1_n and PV2_n.
// pv1 gives the longitude intermediate coordinate as a polynomial in (x, y),
// where pv1[1] multiplies x and pv1[2] multiplies y. pv2 gives the latitude
// one with the same term layout and x and y exchanged, as the TPV convention
// defines it: pv2[1] multiplies y and pv2[2] multiplies x.
//
// An index left out is 0, including index 1. [ExtractWCS] fills in the
// convention's default of 1 for PV1_1 and PV2_1 when a header omits them;
// a caller building the maps itself sets them.
func (w *WCS) SetTPV(pv1, pv2 map[int]float64) {
	w.tpv1 = cloneTPV(pv1)
	w.tpv2 = cloneTPV(pv2)
}

// SetLONPOLE sets LONPOLE, the native longitude of the celestial pole, in
// degrees. NaN unsets it. Unset, the default of Calabretta & Greisen (2002)
// Sect. 2.2 applies: 180° for a zenithal projection, or 0 with the reference
// point at the north celestial pole; and for AIT 0 when the reference point is
// north of the equator or on it, and 180° south of it.
func (w *WCS) SetLONPOLE(lonpole float64) {
	w.lonpole, w.lonpoleSet = lonpole, !math.IsNaN(lonpole)
}

// LONPOLE returns LONPOLE in degrees, and whether it is set.
func (w *WCS) LONPOLE() (lonpole float64, ok bool) {
	if !w.lonpoleSet {
		return 0, false
	}

	return w.lonpole, true
}

// SetLATPOLE sets LATPOLE, in degrees. NaN unsets it.
//
// It matters only for a projection whose reference point is away from its
// native pole, AIT here: there the native pole can lie at either of two
// celestial latitudes, and the one nearer LATPOLE is taken. Unset, +90 picks
// the northern. A zenithal projection ignores it.
func (w *WCS) SetLATPOLE(latpole float64) {
	w.latpole, w.latpoleSet = latpole, !math.IsNaN(latpole)
}

// LATPOLE returns LATPOLE in degrees, and whether it is set.
func (w *WCS) LATPOLE() (latpole float64, ok bool) {
	if !w.latpoleSet {
		return 0, false
	}

	return w.latpole, true
}

// sipPoly is a SIP polynomial, Σ c · u^p · v^q, held as its terms in one fixed
// order rather than as the map it is set from.
//
// # Why not the map
//
// Summed in map order, the same pixel could transform to two different
// answers from one call to the next: Go randomizes a map's iteration order,
// and floating-point addition is not associative. Under an ordinary
// fourth-order distortion, in the run that found it, 5 of 1,089 pixels sampled
// over a 2048² frame did, in the last bit (#796). Sorted, the terms are summed
// in one order, always.
//
// # Why each power is computed for its own term
//
// The power tables this replaced were sized by the largest exponent present
// and allocated on every evaluation, so a polynomial cost what its largest
// exponent said rather than what its terms did: one coefficient named
// A_100000000_0, which a HIERARCH keyword can carry, would have made every
// pixel cost 800 MB. [ipow] takes log₂ of the exponent in multiplications and
// allocates nothing, so a polynomial costs its terms and no more.
type sipPoly []sipTerm

// sipTerm is one c · u^p · v^q.
type sipTerm struct {
	p, q int
	c    float64
}

// newSIPPoly copies a coefficient map into a sipPoly ordered by (p, q). An
// empty map is no distortion, the same as nil.
func newSIPPoly(m map[[2]int]float64) sipPoly {
	if len(m) == 0 {
		return nil
	}

	poly := make(sipPoly, 0, len(m))
	for pq, c := range m {
		poly = append(poly, sipTerm{p: pq[0], q: pq[1], c: c})
	}

	slices.SortFunc(poly, func(a, b sipTerm) int {
		return cmp.Or(cmp.Compare(a.p, b.p), cmp.Compare(a.q, b.q))
	})

	return poly
}

// eval is the polynomial at (u, v).
func (s sipPoly) eval(u, v float64) float64 {
	var sum float64
	for _, t := range s {
		sum += t.c * ipow(u, t.p) * ipow(v, t.q)
	}

	return sum
}

// ipow is x^n for an integer n, by repeated squaring.
//
// A negative n is 1/x^-n, the power it names, rather than an index out of
// range: SetSIP takes any exponent, and the power tables this replaced
// panicked on one. The magnitude is taken as a uint so that the most negative
// int, whose negation overflows an int, is still exact.
func ipow(x float64, n int) float64 {
	m := uint(n)
	if n < 0 {
		m = -m
	}

	r := 1.0

	for ; m > 0; m >>= 1 {
		if m&1 == 1 {
			r *= x
		}

		x *= x
	}

	if n < 0 {
		return 1 / r
	}

	return r
}

// cloneTPV copies a TPV term map, preserving nil — a nil map means "no
// distortion" and an empty one would too, but only nil says it was never set.
func cloneTPV(m map[int]float64) map[int]float64 {
	if m == nil {
		return nil
	}

	out := make(map[int]float64, len(m))
	maps.Copy(out, m)

	return out
}

// CRPIX returns the reference pixel coordinate array.
func (w *WCS) CRPIX() []float64 { return append([]float64(nil), w.crpix...) }

// CRVAL returns the world coordinate values at the reference pixel.
func (w *WCS) CRVAL() []float64 { return append([]float64(nil), w.crval...) }

// CDELT returns the pixel scale along each axis.
func (w *WCS) CDELT() []float64 { return append([]float64(nil), w.cdelt...) }

// CTYPE returns the coordinate axis type identifiers.
func (w *WCS) CTYPE() []string { return append([]string(nil), w.ctype...) }

// PC returns the linear transformation matrix.
func (w *WCS) PC() [][]float64 {
	out := make([][]float64, len(w.pc))
	for i, row := range w.pc {
		out[i] = append([]float64(nil), row...)
	}

	return out
}

// NAxis returns how many axes this WCS describes, which is every setter's
// length invariant and PixelToWorld's expected input length.
func (w *WCS) NAxis() int { return w.nAxis }

const (
	deg2rad = math.Pi / 180.0
	rad2deg = 180.0 / math.Pi
)

// CUnit returns the physical unit declared for each axis by the header's
// CUNITi keywords, as written and with no interpretation, or an empty string
// for an axis whose header did not declare one.
//
// # Why it is here and why it is a string
//
// Because [WCS.PixelToWorld] returns a bare float per axis, and for a
// non-celestial axis nothing else in this package says what that number is.
// A spectral axis may be meters, Hertz or Angstrom; a time axis seconds or
// days. The value astrogo returns is correct in the header's unit, and this is
// where a caller reads that unit.
//
// It is not parsed into a typed quantity because FITS units are a small
// language of their own (Paper I §4.3: prefixes, powers, products, and forms
// like "10**(-20) erg/s/cm**2/Angstrom"), and a partial parser that silently
// mishandled the rest would be worse than the string. That is also why
// [WCS.PixelToWorld] returns a bare float64 per axis rather than a typed
// quantity: a non-celestial axis is in whatever unit this says, and
// this is how a caller finds out which.
//
// Celestial axes are the exception that needs no interpretation: WCS Paper II
// requires degrees, which is what this package assumes and what
// [WCS.PixelToWorld] documents.
func (w *WCS) CUnit() []string { return slices.Clone(w.cunit) }

// SetCUnit records the physical unit of each axis. Like the other setters
// carrying a length invariant, it refuses a slice that disagrees with
// [WCS.NAxis] rather than accepting a quiet disagreement about axis count.
//
// astrogo never acts on these values — see [WCS.CUnit] — so setting them wrong
// changes no result. It changes what a caller reading them back is told, which
// is the entire purpose of the field.
func (w *WCS) SetCUnit(cunit []string) error {
	if len(cunit) != w.nAxis {
		return fmt.Errorf("%w: expected %d", ErrWCSDimension, w.nAxis)
	}

	w.cunit = slices.Clone(cunit)

	return nil
}

// PixelToWorld transforms a continuous FITS 1-indexed pixel coordinate
// slice mapping it against spherical Sky metrics.
//
// Supported projections: TAN (Gnomonic), SIN (Orthographic),
// ARC (Zenithal equidistant), STG (Stereographic), AIT (Hammer-Aitoff).
// SIP distortion is applied when CTYPE contains the "-SIP" suffix.
//
// # What the numbers are
//
// The return is one value per axis, and the unit is not the same for all of
// them. Saying so is the point of this section: the signature is a bare
// []float64 both ways, so nothing but this comment distinguishes a right
// ascension in degrees from a wavelength in Angstrom.
//
//   - Celestial axes — the pair CTYPE names as longitude and latitude — come
//     back in DEGREES, right ascension normalized to [0, 360). Degrees rather
//     than radians because WCS Paper II requires celestial CRVAL and CDELT to
//     be in degrees, so it is the header's unit and not a choice made here.
//   - Every other axis comes back in the unit its own CUNITi declares, because
//     the value is CRVAL plus a linear offset and astrogo does not convert it.
//     A spectral axis is meters, Hertz or Angstrom as the header says; a time
//     axis seconds or days. [WCS.CUnit] is how a caller finds out which.
//   - When no celestial pair is present, every axis is the linear case above.
//
// A caller mixing the two — passing a spectral value to something expecting an
// angle — is not stopped by anything here, and that is decided. A typed
// return would need a unit for every axis, and for
// anything but a celestial one that unit is the header's CUNITi, a small
// language astrogo does not parse: a typed shape would have to refuse most
// headers or guess at them.
func (w *WCS) PixelToWorld(pixels []float64) ([]float64, error) {
	if len(pixels) != w.nAxis {
		return nil, fmt.Errorf("%w: expected %d", ErrWCSDimension, w.nAxis)
	}

	proj := w.proj

	// Step 1: Compute pixel offsets from reference pixel.
	offset := make([]float64, w.nAxis)
	for i := range w.nAxis {
		offset[i] = pixels[i] - w.crpix[i]
	}

	// Step 1b: Apply SIP forward distortion to the celestial pixel offsets.
	// SIP corrects (u,v) → (u + f(u,v), v + g(u,v)) before the CD matrix.
	if w.nAxis >= 2 && len(w.sipA) > 0 && w.lonAxis >= 0 {
		u := offset[w.lonAxis]
		v := offset[w.latAxis]
		offset[w.lonAxis] = u + w.sipA.eval(u, v)
		offset[w.latAxis] = v + w.sipB.eval(u, v)
	}

	// Step 2: Linear Transformation mapping offsets onto standard linear plane.
	inter := make([]float64, w.nAxis)
	for i := range w.nAxis {
		var sum float64
		for j := range w.nAxis {
			sum += w.pc[i][j] * offset[j]
		}

		inter[i] = sum * w.cdelt[i]
	}

	// Step 2b: Apply TPV distortion in intermediate coordinate space.
	// TPV replaces (x, y) with polynomial functions of (x, y). The second
	// polynomial lays its terms out as the first does with x and y exchanged,
	// so PV2_1 multiplies y and PV2_2 x: it is evaluated at (y, x).
	if w.nAxis >= 2 && len(w.tpv1) > 0 && w.lonAxis >= 0 {
		x := inter[w.lonAxis]
		y := inter[w.latAxis]
		inter[w.lonAxis] = tpvEval(w.tpv1, x, y)
		inter[w.latAxis] = tpvEval(w.tpv2, y, x)
	}

	// Step 3: Spherical de-projection if celestial axes are present.
	if w.nAxis >= 2 && proj != "" {
		// Map intermediate coords using axis order detected from CTYPE.
		xRad := inter[w.lonAxis] * deg2rad
		yRad := inter[w.latAxis] * deg2rad

		rot, err := w.rotation()
		if err != nil {
			return nil, err
		}

		ra, dec, err := deproject(proj, xRad, yRad, rot)
		if err != nil {
			return nil, err
		}

		// Normalize RA into [0, 2π).
		if ra < 0 {
			ra += 2 * math.Pi
		}

		ra = math.Mod(ra, 2*math.Pi)

		res := make([]float64, w.nAxis)
		res[w.lonAxis] = ra * rad2deg

		res[w.latAxis] = dec * rad2deg
		for i := range w.nAxis {
			if i != w.lonAxis && i != w.latAxis {
				res[i] = w.crval[i] + inter[i]
			}
		}

		return res, nil
	}

	// Fallback: linear mapping.
	res := make([]float64, w.nAxis)
	for i := range w.nAxis {
		res[i] = w.crval[i] + inter[i]
	}

	return res, nil
}

// WorldToPixel converts world coordinates back to FITS 1-indexed pixel coordinates.
//
// world takes the units [WCS.PixelToWorld] returns — degrees for celestial
// axes, each other axis in its own CUNITi — and the two are exact inverses
// only when given the same convention. Passing radians produces a pixel
// coordinate that is wrong without being obviously wrong, which is why the
// unit is stated rather than implied.
//
// For recognized spherical projections (TAN, SIN, ARC, STG, AIT), the initial
// guess is computed analytically via the forward projection, then refined with
// Newton-Raphson iteration. This ensures convergence even at large field offsets.
// Every other axis inverts the linear part exactly, PC included. A block of PC
// with no inverse, as an axis with a row of zeros gives, is read axis by axis
// by CDELT.
//
// Returns an error if the solver does not converge within 20 iterations
// or if the Jacobian becomes singular.
func (w *WCS) WorldToPixel(world []float64) ([]float64, error) {
	if len(world) != w.nAxis {
		return nil, fmt.Errorf("%w: expected %d", ErrWCSDimension, w.nAxis)
	}

	pix := make([]float64, w.nAxis)
	proj := w.proj

	// Every axis outside the celestial pair is linear, and inverts exactly.
	w.linearInverse(world, pix)

	if w.nAxis >= 2 && proj != "" {
		// Analytical initial guess via forward spherical projection.
		//
		// lo is the longitude axis and la the latitude axis, as in the Newton
		// loop below. They were declared the other way round, so this guess
		// projected the transposed point (right ascension read as declination)
		// about the transposed reference. The loop usually recovered from that
		// start; within about a degree of a celestial pole it did not, and a
		// polar field could not map most of its own sky back to pixels (#469).
		lo, la := w.lonAxis, w.latAxis
		raRad := world[lo] * deg2rad
		decRad := world[la] * deg2rad

		rot, err := w.rotation()
		if err != nil {
			return nil, err
		}

		xRad, yRad, err := project(proj, raRad, decRad, rot)
		if err != nil {
			// Fall back to a linear guess if the projection fails.
			pix[lo] = w.crpix[lo] + (world[lo]-w.crval[lo])/w.cdelt[lo]
			pix[la] = w.crpix[la] + (world[la]-w.crval[la])/w.cdelt[la]
		} else {
			// Convert intermediate coords (radians) to degrees.
			xDeg := xRad * rad2deg
			yDeg := yRad * rad2deg

			// Invert the linear transform: inter = PC * (pix - crpix) * cdelt
			// First divide by cdelt to get u = PC * dp:
			u := [2]float64{xDeg / w.cdelt[lo], yDeg / w.cdelt[la]}

			// Invert 2x2 PC sub-matrix for the celestial axes:
			det := w.pc[lo][lo]*w.pc[la][la] - w.pc[lo][la]*w.pc[la][lo]
			if math.Abs(det) < 1e-30 {
				return nil, ErrWCSSingular
			}

			dp := [2]float64{
				(w.pc[la][la]*u[0] - w.pc[lo][la]*u[1]) / det,
				(w.pc[lo][lo]*u[1] - w.pc[la][lo]*u[0]) / det,
			}

			// Apply SIP inverse correction if available.
			// dp gives undistorted pixel offsets; AP/BP map back to distorted.
			if len(w.sipAP) > 0 {
				dp = w.sipInverse(dp)
			}

			pix[lo] = w.crpix[lo] + dp[0]
			pix[la] = w.crpix[la] + dp[1]
		}
	}

	// Without a celestial pair the linear inverse above is the whole answer.
	// The refinement below is for the projections and their distortions, and
	// indexes the celestial axes, which used to panic for a WCS with none.
	if proj == "" {
		return pix, nil
	}

	const maxIter = 20

	const tol = 1e-9 // degrees (~3.6 mas — well below pixel scale, matches SCAMP fit precision)

	for range maxIter {
		fwd, err := w.PixelToWorld(pix)
		if err != nil {
			return nil, fmt.Errorf("wcs: WorldToPixel forward evaluation failed: %w", err)
		}

		// Residual in (lon, lat) world coordinates.
		lo, la := w.lonAxis, w.latAxis
		dx := fwd[lo] - world[lo]
		dy := fwd[la] - world[la]

		// Handle RA wrap-around: pick shortest arc
		if dx > 180 {
			dx -= 360
		} else if dx < -180 {
			dx += 360
		}

		// Converged when the residual is small on the sky. A difference in
		// right ascension spans cos(dec) of that angle there, and none at a
		// pole, where right ascension is undefined: tested raw, a pixel at
		// the pole never converged, because its right ascension is whatever
		// the projection's arithmetic happens to give (#469).
		if math.Abs(dx*math.Cos(world[la]*deg2rad)) < tol && math.Abs(dy) < tol {
			return pix, nil
		}

		// Numerical Jacobian via finite differences along pixel axes.
		const h = 1e-6

		pix1 := make([]float64, w.nAxis)
		copy(pix1, pix)
		pix1[lo] += h

		f1, err := w.PixelToWorld(pix1)
		if err != nil {
			return nil, err
		}

		pix2 := make([]float64, w.nAxis)
		copy(pix2, pix)
		pix2[la] += h

		f2, err := w.PixelToWorld(pix2)
		if err != nil {
			return nil, err
		}

		// J = [[d(lon)/dp_lo, d(lon)/dp_la], [d(lat)/dp_lo, d(lat)/dp_la]]
		j00 := (f1[lo] - fwd[lo]) / h
		j01 := (f2[lo] - fwd[lo]) / h
		j10 := (f1[la] - fwd[la]) / h
		j11 := (f2[la] - fwd[la]) / h

		// Handle RA wrap in Jacobian columns
		if j00 > 180 {
			j00 -= 360
		} else if j00 < -180 {
			j00 += 360
		}

		if j01 > 180 {
			j01 -= 360
		} else if j01 < -180 {
			j01 += 360
		}

		det := j00*j11 - j01*j10
		if math.Abs(det) < 1e-30 {
			return nil, ErrWCSSingular
		}

		// Newton update: pix -= J^{-1} * residual
		pix[lo] -= (j11*dx - j01*dy) / det
		pix[la] -= (-j10*dx + j00*dy) / det
	}

	return nil, fmt.Errorf("%w: after %d iterations", ErrWCSNotConverged, maxIter)
}

// ── Projection Helpers ───────────────────────────────────────────────────────

// celestialAxes returns the 3-letter projection code CTYPE names (e.g.,
// "TAN") and which axes hold longitude and latitude.
//
// Standard layout: CTYPE1="RA---TAN", CTYPE2="DEC--TAN" → lon=0, lat=1.
// Swapped layout:  CTYPE1="DEC--TAN", CTYPE2="RA---TAN" → lon=1, lat=0.
// SIP distortion:  CTYPE1="RA---TAN-SIP" → the "-SIP" suffix is stripped.
//
// Returns "", -1, -1 if no celestial projection is found, and
// [ErrWCSUnsupported] for a celestial axis whose projection this package does
// not implement. That axis is not linear: evaluated as though it were, it put
// a frame's center 7″ off on a 1″-per-pixel frame, with no error (#1125).
//
// A function of CTYPE alone, so it is computed when CTYPE is set and never by
// a transform (#797).
func celestialAxes(ctype []string) (proj string, lon, lat int, err error) {
	if len(ctype) < 2 {
		return "", -1, -1, nil
	}

	known := map[string]bool{"TAN": true, "SIN": true, "ARC": true, "STG": true, "AIT": true}

	// Identify which axis is longitude (RA) and which is latitude (DEC).
	lon, lat = -1, -1

	for i := range 2 {
		ct := ctype[i]
		// Strip the "-SIP" distortion suffix if present.
		ct = strings.TrimSuffix(ct, "-SIP")

		// TPV is TAN with a distortion polynomial. The convention registers
		// it as the projection code, 'RA---TPV', which is what SCAMP writes;
		// the form appended to TAN, 'RA---TAN-TPV', is read the same way.
		if len(ct) >= 8 && ct[5:8] == "TPV" {
			ct = ct[:5] + "TAN" + ct[8:]
		}

		ct = strings.TrimSuffix(ct, "-TPV")
		if len(ct) < 8 {
			continue
		}

		prefix := ct[:4]

		code := ct[5:8]
		if !known[code] {
			if celestialPrefix(prefix) {
				return "", -1, -1, fmt.Errorf("%w: CTYPE%d %q", ErrWCSUnsupported, i+1, ctype[i])
			}

			continue
		}

		switch {
		case strings.HasPrefix(prefix, "RA"):
			lon = i
			proj = code
		case strings.HasPrefix(prefix, "DEC"):
			lat = i
			proj = code
		case strings.HasPrefix(prefix, "GLON") || strings.HasPrefix(prefix, "ELON"):
			lon = i
			proj = code
		case strings.HasPrefix(prefix, "GLAT") || strings.HasPrefix(prefix, "ELAT"):
			lat = i
			proj = code
		}
	}

	// Both axes must be identified for a valid celestial WCS.
	if lon < 0 || lat < 0 {
		return "", -1, -1, nil
	}

	return proj, lon, lat, nil
}

// celestialPrefix reports whether a CTYPE's first four characters name a
// celestial longitude or latitude, the axes celestialAxes assigns.
func celestialPrefix(prefix string) bool {
	for _, p := range []string{"RA", "DEC", "GLON", "GLAT", "ELON", "ELAT"} {
		if strings.HasPrefix(prefix, p) {
			return true
		}
	}

	return false
}

// sipInverse moves an undistorted pixel offset to its distorted one by the
// inverse polynomials, (u + AP(u, v), v + BP(u, v)).
//
// Both are evaluated at the same undistorted offset, as the convention defines
// them. BP used to be evaluated at an offset AP had already moved: a worse
// starting guess for WorldToPixel, which its Newton loop hid by converging
// anyway.
func (w *WCS) sipInverse(dp [2]float64) [2]float64 {
	return [2]float64{
		dp[0] + w.sipAP.eval(dp[0], dp[1]),
		dp[1] + w.sipBP.eval(dp[0], dp[1]),
	}
}

// linearInverse sets pix on every axis outside the celestial pair, inverting
// what PixelToWorld applies there: world_i = CRVAL_i + CDELT_i·Σ_j PC_ij·(p_j −
// CRPIX_j), the sum over those same axes.
//
// The block is inverted whole, so a PC matrix that rotates or skews two linear
// axes reads back. Each axis used to be divided by its own CDELT alone, which
// ignores PC: Calabretta & Greisen's example 2 came back 7.4 pixels out.
//
// A singular block, as a degenerate axis gives with a row of zeros in PC, has
// no inverse, and is read axis by axis by CDELT as before. PC coupling the
// celestial pair to another axis is not undone; PixelToWorld applies it, and
// no header in practice carries it.
func (w *WCS) linearInverse(world, pix []float64) {
	axes := make([]int, 0, w.nAxis)

	for i := range w.nAxis {
		if i != w.lonAxis && i != w.latAxis {
			axes = append(axes, i)
		}
	}

	rows := make([][]float64, len(axes))

	for r, i := range axes {
		rows[r] = make([]float64, len(axes)+1)
		for c, j := range axes {
			rows[r][c] = w.pc[i][j]
		}

		rows[r][len(axes)] = (world[i] - w.crval[i]) / w.cdelt[i]
	}

	dp, ok := solveAugmented(rows)

	for r, i := range axes {
		if ok {
			pix[i] = w.crpix[i] + dp[r]
		} else {
			pix[i] = w.crpix[i] + (world[i]-w.crval[i])/w.cdelt[i]
		}
	}
}

// rotation is the spherical rotation between a projection's native coordinates
// and celestial ones (Calabretta & Greisen 2002, Sect. 2.3): the celestial
// coordinates (αp, δp) of the native pole and the native longitude φp of the
// celestial pole, in radians, with δp's sine and cosine exact at ±90°.
//
// The zenithal formulas in project and deproject build in φp = 180°, the
// default whenever the reference point is south of the native pole. turn is
// how far φp lies from that, the angle the projection plane is turned by, with
// its sine and cosine exact at multiples of 90°.
type rotation struct {
	alphaP, deltaP, phiP   float64
	sinDeltaP, cosDeltaP   float64
	turn, sinTurn, cosTurn float64
}

// rotation is the WCS's rotation, from its reference point and LONPOLE and
// LATPOLE; see [poleRotation]. A WCS with no celestial axes has none.
func (w *WCS) rotation() (rotation, error) {
	if w.proj == "" {
		return rotation{}, nil
	}

	lonpole, latpole := math.NaN(), math.NaN()
	if w.lonpoleSet {
		lonpole = w.lonpole
	}

	if w.latpoleSet {
		latpole = w.latpole
	}

	return poleRotation(w.proj, w.crval[w.lonAxis], w.crval[w.latAxis], lonpole, latpole)
}

// poleTolerance absorbs rounding where an angle in degrees is tested against
// ±90° or a cosine against 1.
const poleTolerance = 1e-10

// poleRotation is Calabretta & Greisen (2002) Sect. 2.2–2.4 for a reference
// point at (alpha0, delta0), all in degrees, NaN for an unset LONPOLE or
// LATPOLE.
//
// The reference point has native coordinates (φ0, θ0) = (0, 90°) for a
// zenithal projection, so it is the native pole, and (0, 0) for AIT. LONPOLE
// defaults to 0 when δ0 ≥ θ0 and to 180° otherwise. Away from the native pole,
// δp comes from their Eq. (8), which has up to two solutions, of which LATPOLE
// (default +90) picks the nearer, and αp from Eqs. (9) and (10).
func poleRotation(proj string, alpha0, delta0, lonpole, latpole float64) (rotation, error) {
	if math.IsInf(lonpole, 0) || math.IsInf(latpole, 0) {
		return rotation{}, fmt.Errorf("%w: LONPOLE %g, LATPOLE %g", ErrWCSMalformedKeyword, lonpole, latpole)
	}

	theta0 := 90.0
	if proj == "AIT" {
		theta0 = 0
	}

	phiP := lonpole
	if math.IsNaN(phiP) {
		phiP = 180
		if delta0 >= theta0 {
			phiP = 0
		}
	}

	alphaP, deltaP := alpha0, delta0

	if theta0 != 90 {
		var err error
		if deltaP, err = nativePoleLatitude(theta0, delta0, phiP, latpole); err != nil {
			return rotation{}, err
		}

		alphaP = nativePoleLongitude(theta0, alpha0, delta0, deltaP, phiP)
	}

	r := rotation{
		alphaP: alphaP * deg2rad,
		deltaP: deltaP * deg2rad,
		phiP:   phiP * deg2rad,
		turn:   (phiP - 180) * deg2rad,
	}
	r.sinDeltaP, r.cosDeltaP = sincosDeg(deltaP)
	r.sinTurn, r.cosTurn = sincosDeg(phiP - 180)

	return r, nil
}

// nativePoleLatitude is δp from Calabretta & Greisen's Eq. (8), with φ0 = 0,
// and the rules beneath it: of two valid solutions the one nearer LATPOLE
// (default +90) is taken, and none at all is an inconsistent header. With
// θ0 = 0 and φp = ±90°, Eq. (8) leaves δp to LATPOLE alone, which then has no
// default, and only a reference point on the equator is consistent.
func nativePoleLatitude(theta0, delta0, phiP, latpole float64) (float64, error) {
	sinT0, cosT0 := sincosDeg(theta0)
	_, cosP := sincosDeg(phiP)
	sinD0, _ := sincosDeg(delta0)

	x, y := cosT0*cosP, sinT0

	z := math.Hypot(x, y)
	if z == 0 {
		switch {
		case sinD0 != 0:
			return 0, fmt.Errorf("%w: LONPOLE %g needs the reference point on the equator, not at latitude %g",
				ErrWCSMalformedKeyword, phiP, delta0)
		case math.IsNaN(latpole):
			return 0, fmt.Errorf("%w: LONPOLE %g leaves the native pole to LATPOLE, which is not set",
				ErrWCSMalformedKeyword, phiP)
		}

		return math.Max(-90, math.Min(90, latpole)), nil
	}

	ratio := sinD0 / z
	if math.Abs(ratio) > 1 {
		if math.Abs(ratio)-1 > poleTolerance {
			return 0, fmt.Errorf("%w: LONPOLE %g admits no native pole for a reference point at latitude %g",
				ErrWCSMalformedKeyword, phiP, delta0)
		}

		ratio = math.Copysign(1, ratio)
	}

	u, v := math.Atan2(y, x)*rad2deg, math.Acos(ratio)*rad2deg

	want := latpole
	if math.IsNaN(want) {
		want = 90
	}

	best, found := 0.0, false

	for _, c := range [2]float64{wrap180(u + v), wrap180(u - v)} {
		if math.Abs(c) > 90+poleTolerance {
			continue
		}

		if !found || math.Abs(want-c) < math.Abs(want-best) {
			best, found = c, true
		}
	}

	if !found {
		return 0, fmt.Errorf("%w: LONPOLE %g admits no native pole for a reference point at latitude %g",
			ErrWCSMalformedKeyword, phiP, delta0)
	}

	return math.Max(-90, math.Min(90, best)), nil
}

// nativePoleLongitude is αp from Calabretta & Greisen's Eqs. (9) and (10),
// with φ0 = 0, and their rules for the poles: with the reference point at a
// celestial pole αp is α0, and with the celestial pole at the native pole it
// is α0 + φp − 180° in the north and α0 − φp in the south.
func nativePoleLongitude(theta0, alpha0, delta0, deltaP, phiP float64) float64 {
	sinT0, cosT0 := sincosDeg(theta0)
	sinD0, cosD0 := sincosDeg(delta0)
	sinDP, cosDP := sincosDeg(deltaP)

	if z := cosDP * cosD0; math.Abs(z) < poleTolerance {
		switch {
		case math.Abs(cosD0) < poleTolerance:
			return alpha0
		case deltaP > 0:
			return alpha0 + phiP - 180
		default:
			return alpha0 - phiP
		}
	}

	sinP, _ := sincosDeg(phiP)
	sinDA := sinP * cosT0 / cosD0                    // Eq. (9): sin(α0 − αp)
	cosDA := (sinT0 - sinDP*sinD0) / (cosDP * cosD0) // Eq. (10): cos(α0 − αp)

	return alpha0 - math.Atan2(sinDA, cosDA)*rad2deg
}

// toNative is Calabretta & Greisen's Eq. (5), celestial (α, δ) to native
// (φ, θ), in radians. θ comes from atan2 of Eq. (7)'s components, which stays
// accurate near the native poles where asin does not.
func (r rotation) toNative(alpha, delta float64) (phi, theta float64) {
	sinD, cosD := math.Sincos(delta)
	sinA, cosA := math.Sincos(alpha - r.alphaP)
	c := sinD*r.cosDeltaP - cosD*r.sinDeltaP*cosA // cos θ cos(φ − φp)
	s := -cosD * sinA                             // cos θ sin(φ − φp)

	return r.phiP + math.Atan2(s, c), math.Atan2(sinD*r.sinDeltaP+cosD*r.cosDeltaP*cosA, math.Hypot(c, s))
}

// toCelestial is Eq. (2), native (φ, θ) to celestial (α, δ), in radians, with
// δ from atan2 of Eq. (6)'s components.
func (r rotation) toCelestial(phi, theta float64) (alpha, delta float64) {
	sinT, cosT := math.Sincos(theta)
	sinP, cosP := math.Sincos(phi - r.phiP)
	c := sinT*r.cosDeltaP - cosT*r.sinDeltaP*cosP // cos δ cos(α − αp)
	s := -cosT * sinP                             // cos δ sin(α − αp)

	return r.alphaP + math.Atan2(s, c), math.Atan2(sinT*r.sinDeltaP+cosT*r.cosDeltaP*cosP, math.Hypot(c, s))
}

// turnPlane turns a zenithal projection's plane coordinates by the rotation's
// turn, from the orientation project's formulas give them to the one φp asks
// for. Native longitude grows by the turn, and with x = R·sin φ and
// y = −R·cos φ the plane turns with it. sign −1 turns them back.
func (r rotation) turnPlane(x, y, sign float64) (xt, yt float64) {
	if r.turn == 0 {
		return x, y
	}

	s := sign * r.sinTurn

	return x*r.cosTurn - y*s, x*s + y*r.cosTurn
}

// sincosDeg is math.Sincos for an angle in degrees, exact at multiples of 90°,
// where converting to radians first leaves cos 90° at 6e-17 rather than 0.
func sincosDeg(deg float64) (sin, cos float64) {
	if math.Mod(deg, 90) == 0 {
		switch q := math.Mod(deg/90, 4); q {
		case 0:
			return 0, 1
		case 1, -3:
			return 1, 0
		case 2, -2:
			return 0, -1
		default:
			return -1, 0
		}
	}

	return math.Sincos(deg * deg2rad)
}

// wrap180 brings an angle in degrees within (−360°, 360°) into [−180°, 180°].
func wrap180(a float64) float64 {
	switch {
	case a > 180:
		return a - 360
	case a < -180:
		return a + 360
	}

	return a
}

// solveAugmented solves the square system whose augmented rows are m, each
// its coefficients followed by its right-hand side, by Gaussian elimination
// with partial pivoting. It reports false for a singular system, and
// overwrites m.
func solveAugmented(m [][]float64) ([]float64, bool) {
	n := len(m)

	for col := range n {
		pivot := col
		for r := col + 1; r < n; r++ {
			if math.Abs(m[r][col]) > math.Abs(m[pivot][col]) {
				pivot = r
			}
		}

		if math.Abs(m[pivot][col]) < 1e-30 {
			return nil, false
		}

		m[col], m[pivot] = m[pivot], m[col]

		for r := col + 1; r < n; r++ {
			f := m[r][col] / m[col][col]
			for c := col; c <= n; c++ {
				m[r][c] -= f * m[col][c]
			}
		}
	}

	x := make([]float64, n)

	for r := n - 1; r >= 0; r-- {
		sum := m[r][n]
		for c := r + 1; c < n; c++ {
			sum -= m[r][c] * x[c]
		}

		x[r] = sum / m[r][r]
	}

	return x, true
}

// project applies the forward spherical projection to compute intermediate
// coordinates (x, y) in radians from (ra, dec) in radians, through the
// rotation r. This is the analytical inverse of [deproject].
//
// The zenithal cases are written for the reference point (alpha0, delta0) at
// the native pole and φp = 180°, and the plane is then turned to r's φp. AIT
// rotates to native coordinates by r and projects those.
func project(proj string, ra, dec float64, r rotation) (x, y float64, err error) {
	alpha0, delta0 := r.alphaP, r.deltaP

	dra := ra - alpha0
	sinDRA, cosDRA := math.Sincos(dra)
	sinDec, cosDec := math.Sincos(dec)
	sinD0, cosD0 := math.Sincos(delta0)

	switch proj {
	case "TAN":
		denom := sinDec*sinD0 + cosDec*cosD0*cosDRA
		if denom <= 0 {
			return 0, 0, ErrWCSBehindPlane
		}

		x = cosDec * sinDRA / denom
		y = (sinDec*cosD0 - cosDec*sinD0*cosDRA) / denom

	case "SIN":
		x = cosDec * sinDRA
		y = sinDec*cosD0 - cosDec*sinD0*cosDRA

	case "ARC":
		// The angular distance from the reference point, via Atan2 of the
		// perpendicular and parallel components rather than through Asin.
		//
		// Both forms are correct in exact arithmetic and only one survives
		// floating point. The parallel component IS cos(c), so the obvious
		// route is c = pi/2 - asin(cos c) - and asin loses half its
		// significant digits as its argument approaches 1, which is exactly
		// where the reference point sits. A 2e-16 rounding in that dot
		// product emerges as a 2e-8 radian error in c, about 4 milliarcsec,
		// and whether it appears at all depends on whether the machine fuses
		// the multiply-add: this passed on every amd64 machine and failed in
		// CI on arm64. Atan2 is well conditioned across the whole range, and
		// the two components it needs are the ones phi already uses.
		perpX := cosDec * sinDRA
		perpY := sinDec*cosD0 - cosDec*sinD0*cosDRA

		r := math.Atan2(math.Hypot(perpX, perpY), sinDec*sinD0+cosDec*cosD0*cosDRA)
		if r < 1e-15 {
			x, y = 0, 0
		} else {
			phi := math.Atan2(perpX, perpY)
			x = r * math.Sin(phi)
			y = r * math.Cos(phi)
		}

	case "STG":
		// Same conditioning argument as ARC above: the angular distance c
		// comes from Atan2, and the stereographic radius is 2*tan(c/2).
		perpX := cosDec * sinDRA
		perpY := sinDec*cosD0 - cosDec*sinD0*cosDRA

		c := math.Atan2(math.Hypot(perpX, perpY), sinDec*sinD0+cosDec*cosD0*cosDRA)

		r := 2 * math.Tan(c/2)
		if r < 1e-15 {
			x, y = 0, 0
		} else {
			phi := math.Atan2(perpX, perpY)
			x = r * math.Sin(phi)
			y = r * math.Cos(phi)
		}

	case "AIT":
		// Hammer-Aitoff equal-area (pseudo-cylindrical, theta_0 = 0).
		//
		// Step 1: Celestial → native spherical coordinates, by r.
		nativePhi, nativeTheta := r.toNative(ra, dec)
		// Normalize to [-π, π] to prevent wrapping in the Hammer formula.
		nativePhi = math.Remainder(nativePhi, 2*math.Pi)

		// Step 2: Hammer projection of native coordinates.
		sinNT, cosNT := math.Sincos(nativeTheta)
		halfPhi := nativePhi / 2
		cosNTcosHalf := cosNT * math.Cos(halfPhi)

		denom := math.Sqrt(1 + cosNTcosHalf)
		if denom < 1e-15 {
			return 0, 0, ErrWCSAntipodal
		}

		s2 := math.Sqrt(2)
		x = 2 * s2 * cosNT * math.Sin(halfPhi) / denom
		y = s2 * sinNT / denom

		return x, y, nil

	default:
		return 0, 0, fmt.Errorf("%w: %q", ErrWCSUnsupported, proj)
	}

	x, y = r.turnPlane(x, y, 1)

	return x, y, nil
}

// deproject applies the inverse spherical projection to recover (ra, dec) in radians
// from intermediate coordinates (x, y) in radians relative to the reference point.
//
// It is the exact inverse of project, which produces standard coordinates with
// x increasing toward the east and y toward the north:
//
//	dec = asin(sinT·sinD0 + (y/r)·cosT·cosD0)
//	ra  = alpha0 + atan2(x·cosT, r·sinT·cosD0 − y·cosT·sinD0)
//
// where theta = atan(1/r) for TAN, so sinT is cos of the angular distance from
// the reference point and cosT is its sine.
//
// An earlier revision was written to the Calabretta & Greisen native-longitude
// convention, x = R·sin(phi) with y = −R·cos(phi), while project was written to
// the standard-coordinate one. The two disagreed by a half turn: a position
// east and north of the reference came back west and south of it. Nothing
// caught it because the reference pixel itself is exact either way, and because
// PixelToWorld and WorldToPixel were both wrong in the same direction, so a
// round trip closed. Only comparing a moved pixel against the sign of its own
// CDELT shows it.
//
// The zenithal cases first turn the plane back from r's φp to the 180° they
// are written for; AIT deprojects to native coordinates and rotates those by r.
func deproject(proj string, x, y float64, r rotation) (ra, dec float64, err error) {
	alpha0, delta0 := r.alphaP, r.deltaP
	if proj != "AIT" {
		x, y = r.turnPlane(x, y, -1)
	}

	sinD0, cosD0 := math.Sincos(delta0)

	switch proj {
	case "TAN":
		r := math.Hypot(x, y)
		if r == 0 {
			return alpha0, delta0, nil
		}
		// θ = atan(1/r) for gnomonic (TAN)
		theta := math.Atan(1.0 / r)
		sinT, cosT := math.Sincos(theta)
		// cos(φ) = −y/r, sin(φ) = x/r
		ra, dec = zenithalToCelestial(x, y, r, sinT, cosT, sinD0, cosD0, alpha0)

	case "SIN":
		// Orthographic (slant-projection variant with xi=0, eta=0)
		// For SIN, R(θ) = cos(θ), so x = cos(θ)sin(φ), y = −cos(θ)cos(φ)
		// sinT = sqrt(1 − r²), cosT = r = sqrt(x²+y²)
		r2 := x*x + y*y
		if r2 > 1.0 {
			return 0, 0, fmt.Errorf("%w: r²=%.6f", ErrWCSOutsideSphere, r2)
		}

		sinT := math.Sqrt(1 - r2)
		// x and sinT·cosD0 − y·sinD0 are cos(dec) times the sine and cosine
		// of the right ascension offset; see zenithalToCelestial for why the
		// declination comes from atan2 rather than asin.
		n, d := x, sinT*cosD0-y*sinD0
		dec = math.Atan2(sinT*sinD0+y*cosD0, math.Hypot(n, d))
		ra = alpha0 + math.Atan2(n, d)

	case "ARC":
		// Zenithal equidistant: R(θ) = π/2 − θ
		r := math.Hypot(x, y)
		if r == 0 {
			return alpha0, delta0, nil
		}

		theta := math.Pi/2 - r
		sinT, cosT := math.Sincos(theta)
		ra, dec = zenithalToCelestial(x, y, r, sinT, cosT, sinD0, cosD0, alpha0)

	case "STG":
		// Stereographic: R(θ) = 2·tan((π/2−θ)/2)
		r := math.Hypot(x, y)
		if r == 0 {
			return alpha0, delta0, nil
		}

		theta := math.Pi/2 - 2*math.Atan(r/2)
		sinT, cosT := math.Sincos(theta)
		ra, dec = zenithalToCelestial(x, y, r, sinT, cosT, sinD0, cosD0, alpha0)

	case "AIT":
		// Hammer-Aitoff (full-sky equal-area, pseudo-cylindrical, theta_0 = 0).
		//
		// Step 1: Inverse Hammer → native (φ, θ).
		z2 := 1.0 - (x/4)*(x/4) - (y/2)*(y/2)
		if z2 < 0 {
			return 0, 0, ErrWCSOutsideRegion
		}

		z := math.Sqrt(z2)
		nativeTheta := asinUnit(y * z)
		nativePhi := 2 * math.Atan2(x*z, 2*(2*z2-1))

		// Step 2: Native → celestial, by r.
		ra, dec = r.toCelestial(nativePhi, nativeTheta)

	default:
		return 0, 0, fmt.Errorf("%w: %q", ErrWCSUnsupported, proj)
	}

	return ra, dec, nil
}

// zenithalToCelestial turns a zenithal projection's native latitude, given as
// sinT and cosT, at standard coordinates (x, y) with r = hypot(x, y) > 0,
// into celestial (ra, dec) about the reference point (alpha0, delta0).
//
// n and d are r·cos(dec) times the sine and cosine of the right ascension
// offset, and r·sinT·sinD0 + y·cosT·cosD0 is r·sin(dec), so the declination
// is the atan2 of the two. It was the asin of the sine alone, which is
// ill-conditioned at ±1: within a few milliarcseconds of a celestial pole a
// one-ulp error in the sine became a 3 mas error in the declination, or
// pushed the sine past 1 and made it NaN. About one pixel in ten aimed at a
// pole came back NaN through TAN, ARC and STG (#469).
func zenithalToCelestial(x, y, r, sinT, cosT, sinD0, cosD0, alpha0 float64) (ra, dec float64) {
	n := x * cosT
	d := r*sinT*cosD0 - y*cosT*sinD0

	return alpha0 + math.Atan2(n, d), math.Atan2(r*sinT*sinD0+y*cosT*cosD0, math.Hypot(n, d))
}

// asinUnit is math.Asin with its argument clamped to [-1, 1]. It is left for
// Hammer-Aitoff's native latitude, in each direction, which is a sine built
// from a rotation: within [-1, 1] in exact arithmetic and up to an ulp beyond
// it in floating point, where math.Asin returns NaN.
func asinUnit(v float64) float64 {
	return math.Asin(math.Max(-1, math.Min(1, v)))
}

// ── FITS Header Extraction ───────────────────────────────────────────────────

// ExtractWCS builds a [WCS] from a header's primary WCS keywords: CTYPEi,
// CUNITi, CRVALi and CRPIXi; CDi_j, or else PCi_j and CDELTi; LONPOLE and
// LATPOLE; and SIP or TPV distortion coefficients. A keyword the header omits
// takes the default the FITS WCS papers, or the distortion's convention, give.
//
// It returns [ErrWCSMissingNAXIS] or [ErrWCSZeroDim] for a header with no
// axes, [ErrWCSUnsupported] for a celestial projection this package does not
// implement, and [ErrWCSMalformedKeyword] for a value that does not parse, or
// a LONPOLE and LATPOLE that admit no rotation for the reference point.
func ExtractWCS(h *Header) (*WCS, error) {
	naxis, err := h.GetInt("NAXIS")
	if errors.Is(err, ErrKeyNotFound) {
		return nil, ErrWCSMissingNAXIS
	}

	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrWCSMalformedKeyword, err)
	}

	if naxis <= 0 {
		return nil, ErrWCSZeroDim
	}

	// The standard's cap, which Read applies to an image's data but nothing
	// applied here: a table's header reaches this with an NAXIS Read never
	// looked at, and 100000000000 sized the axis slices at 800 GB, which ends
	// the process rather than returning (#796). Capped, the matrices below are
	// at most 999 × 999.
	if naxis > maxNAXIS {
		return nil, fmt.Errorf("%w: NAXIS = %d exceeds %d", ErrWCSMalformedKeyword, naxis, maxNAXIS)
	}

	crpix := make([]float64, naxis)
	crval := make([]float64, naxis)
	cdelt := make([]float64, naxis)
	ctype := make([]string, naxis)
	cunit := make([]string, naxis)
	pc := make([][]float64, naxis)

	for i := 1; i <= naxis; i++ {
		idx := i - 1

		c, _ := h.GetString(fmt.Sprintf("CTYPE%d", i))
		ctype[idx] = strings.TrimSpace(c)

		// CUNIT is optional and frequently absent. An empty string is
		// recorded as-is rather than defaulted, because "the header did not
		// say" and "the header said degrees" are different facts and only the
		// caller knows whether the difference matters. See [WCS.CUnit].
		u, _ := h.GetString(fmt.Sprintf("CUNIT%d", i))
		cunit[idx] = strings.TrimSpace(u)

		var err error

		if crval[idx], _, err = optionalFloat(h, fmt.Sprintf("CRVAL%d", i), 0); err != nil {
			return nil, err
		}

		if crpix[idx], _, err = optionalFloat(h, fmt.Sprintf("CRPIX%d", i), 0); err != nil {
			return nil, err
		}

		if cdelt[idx], _, err = optionalFloat(h, fmt.Sprintf("CDELT%d", i), 1); err != nil {
			return nil, err
		}

		pc[idx] = make([]float64, naxis)
	}

	// Try CDi_j first (used by HST, JWST, DES, LSST, and most survey pipelines).
	// If any CDi_j keyword is found, use the CD matrix convention exclusively.
	hasCDMatrix := false

	cd := make([][]float64, naxis)
	for i := 1; i <= naxis; i++ {
		cd[i-1] = make([]float64, naxis)
		for j := 1; j <= naxis; j++ {
			val, present, err := optionalFloat(h, fmt.Sprintf("CD%d_%d", i, j), 0)
			if err != nil {
				return nil, err
			}

			if present {
				hasCDMatrix = true
				cd[i-1][j-1] = val
			}
		}
	}

	if hasCDMatrix {
		// Decompose CDi_j = CDELTi · PCi_j (Greisen & Calabretta 2002, A&A
		// 395, 1061, §2.1.2). CDELTi scales row i — intermediate world axis i
		// — which is how PixelToWorld applies it, so the split is by row:
		// CDELTi is the row's norm, signed by its diagonal element, and PCi_j
		// is the row divided by it. Their product is CDi_j again whatever the
		// sign chosen, which is the only property the transform needs.
		//
		// It used to split by columns and divide column-wise, which makes
		// CDELTi·PCi_j come out as CDi_j·CDELTi/CDELTj. On an ordinary sky
		// image, CD1_1 < 0 and CD2_2 > 0, that ratio is -1 and every rotated
		// header was read rotated the other way: 0.09 degrees out at 900
		// pixels for a 30-degree turn (#524).
		for i := range naxis {
			var rowNorm float64
			for j := range naxis {
				rowNorm += cd[i][j] * cd[i][j]
			}

			rowNorm = math.Sqrt(rowNorm)
			if rowNorm == 0 {
				rowNorm = 1.0 // a degenerate axis: PC stays zero, nothing to scale
			}

			if cd[i][i] < 0 {
				cdelt[i] = -rowNorm
			} else {
				cdelt[i] = rowNorm
			}

			for j := range naxis {
				pc[i][j] = cd[i][j] / cdelt[i]
			}
		}
	} else {
		// Fall back to PCi_j + CDELT convention.
		for i := 1; i <= naxis; i++ {
			for j := 1; j <= naxis; j++ {
				def := 0.0
				if i == j {
					def = 1
				}

				val, _, err := optionalFloat(h, fmt.Sprintf("PC%d_%d", i, j), def)
				if err != nil {
					return nil, err
				}

				pc[i-1][j-1] = val
			}
		}
	}

	w := NewWCS(naxis)

	// Every array above was built at length naxis, so a dimension refusal here
	// means the construction above disagrees with itself; the one the header
	// can cause is SetCTYPE's, for a celestial projection this package does
	// not implement (#1125). Reported rather than dropped: the alternative is
	// a WCS silently holding NewWCS's zeros, which transforms every pixel to
	// the same place, or one evaluating a projection as linear.
	for _, err := range []error{
		w.SetCTYPE(ctype),
		w.SetCUnit(cunit),
		w.SetCRVAL(crval),
		w.SetCRPIX(crpix),
		w.SetCDELT(cdelt),
		w.SetPC(pc),
	} {
		if err != nil {
			return nil, fmt.Errorf("fits: building WCS from header: %w", err)
		}
	}

	// LONPOLE and LATPOLE set the rotation between native and celestial
	// coordinates where the defaults do not. A pair that admits no rotation
	// for this reference point is refused here, not at the first transform.
	for _, pole := range []struct {
		keyword string
		set     func(float64)
	}{{"LONPOLE", w.SetLONPOLE}, {"LATPOLE", w.SetLATPOLE}} {
		v, present, err := optionalFloat(h, pole.keyword, 0)
		if err != nil {
			return nil, err
		}

		if present {
			pole.set(v)
		}
	}

	if _, err := w.rotation(); err != nil {
		return nil, fmt.Errorf("fits: building WCS from header: %w", err)
	}

	// Extract SIP distortion coefficients if present.
	var sip [4]map[[2]int]float64

	for i, prefix := range []string{"A", "B", "AP", "BP"} {
		if sip[i], err = parseSIPPoly(h, prefix); err != nil {
			return nil, err
		}
	}

	if len(sip[0]) > 0 || len(sip[1]) > 0 {
		w.SetSIP(sip[0], sip[1])
	}

	if len(sip[2]) > 0 || len(sip[3]) > 0 {
		w.SetSIPInverse(sip[2], sip[3])
	}

	// Extract TPV distortion coefficients if CTYPE contains "-TPV" suffix.
	hasTPV := false

	for _, ct := range ctype {
		if strings.HasSuffix(ct, "-TPV") {
			hasTPV = true
			break
		}
	}

	if hasTPV {
		pv1, err := parseTPVCoeffs(h, 1)
		if err != nil {
			return nil, err
		}

		pv2, err := parseTPVCoeffs(h, 2)
		if err != nil {
			return nil, err
		}

		if len(pv1) > 0 || len(pv2) > 0 {
			w.SetTPV(pv1, pv2)
		}
	}

	return w, nil
}

// parseSIPPoly reads a SIP polynomial from a FITS header.
// prefix is one of "A", "B", "AP", "BP".
// Returns an empty polynomial if the ORDER keyword is not found.
//
// An absent coefficient is zero, by the SIP convention. A present one that
// does not parse is an error: until #409 it was taken for absent, so the term
// vanished from the distortion without a word, and a malformed ORDER took the
// whole polynomial with it.
func parseSIPPoly(h *Header, prefix string) (map[[2]int]float64, error) {
	order, err := h.GetInt(prefix + "_ORDER")
	if errors.Is(err, ErrKeyNotFound) {
		return map[[2]int]float64{}, nil
	}

	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrWCSMalformedKeyword, err)
	}

	if order < 0 {
		return nil, fmt.Errorf("%w: %s_ORDER = %d", ErrWCSMalformedKeyword, prefix, order)
	}

	// The coefficients are the cards the header holds, not a lookup of every
	// term the order allows. That lookup was (order+1)(order+2)/2 keywords,
	// about 140 ns each, so one card claiming an order of a million held the
	// caller for some 19 hours (#796). Read from the cards, the work is what
	// the header contains, whatever order it claims; the order only decides
	// which of them are terms.
	coeffs := make(map[[2]int]float64)

	for _, card := range h.Cards {
		key := strings.ToUpper(strings.TrimSpace(card.Keyword))

		p, q, ok := sipTermKeyword(key, prefix)
		if !ok || p > order || q > order-p {
			continue
		}

		v, _, err := optionalFloat(h, key, 0)
		if err != nil {
			return nil, err
		}

		if v != 0 {
			coeffs[[2]int{p, q}] = v
		}
	}

	return coeffs, nil
}

// sipTermKeyword reads key as prefix_p_q, the name of a SIP coefficient. p and
// q must be written as plain decimals, with no sign and no leading zero, so
// that exactly the keywords a lookup of prefix_p_q would find are terms:
// A_02_0 is not A_2_0.
func sipTermKeyword(key, prefix string) (p, q int, ok bool) {
	rest, ok := strings.CutPrefix(key, prefix+"_")
	if !ok {
		return 0, 0, false
	}

	ps, qs, ok := strings.Cut(rest, "_")
	if !ok {
		return 0, 0, false
	}

	p, okP := sipExponent(ps)
	q, okQ := sipExponent(qs)

	return p, q, okP && okQ
}

// sipExponent is s as a non-negative decimal written the one way %d writes it.
func sipExponent(s string) (int, bool) {
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 || strconv.Itoa(n) != s {
		return 0, false
	}

	return n, true
}

// optionalFloat reads a numeric WCS keyword that may be absent. Absent, it
// is def; present and readable, its value and true; present and unreadable,
// an error wrapping ErrWCSMalformedKeyword — never def, because a keyword the
// header does state is not one it leaves out.
func optionalFloat(h *Header, key string, def float64) (float64, bool, error) {
	v, err := h.GetFloat(key)
	if errors.Is(err, ErrKeyNotFound) {
		return def, false, nil
	}

	if err != nil {
		return 0, false, fmt.Errorf("%w: %w", ErrWCSMalformedKeyword, err)
	}

	return v, true, nil
}

// tpvEval evaluates a TPV distortion polynomial at (x, y): PV1's at the
// intermediate coordinates (x, y), and PV2's at (y, x), since the convention
// lays PV2's terms out with the two exchanged.
// The TPV convention defines up to 40 terms (indices 0–39) using the standard
// SCAMP/SExtractor polynomial ordering. Term index maps to:
//
//	 0: 1            1: x            2: y            3: r
//	 4: x²           5: xy           6: y²           7: x³
//	 8: x²y          9: xy²         10: y³          11: r³
//	12: x⁴          13: x³y         14: x²y²        15: xy³
//	16: y⁴          17: x⁵          18: x⁴y         19: x³y²
//	20: x²y³        21: xy⁴         22: y⁵          23: r⁵
//	24: x⁶          25: x⁵y         26: x⁴y²        27: x³y³
//	28: x²y⁴        29: xy⁵         30: y⁶          31: x⁷
//	32: x⁶y         33: x⁵y²        34: x⁴y³        35: x³y⁴
//	36: x²y⁵        37: xy⁶         38: y⁷          39: r⁷
func tpvEval(coeffs map[int]float64, x, y float64) float64 {
	if len(coeffs) == 0 {
		return 0 // empty polynomial — caller should guard with len() > 0
	}

	x2 := x * x
	y2 := y * y
	xy := x * y
	r2 := x2 + y2
	r := math.Sqrt(r2)

	// Build the term table. Only compute terms that have nonzero coefficients.
	terms := [40]float64{
		0:  1,
		1:  x,
		2:  y,
		3:  r,
		4:  x2,
		5:  xy,
		6:  y2,
		7:  x2 * x,
		8:  x2 * y,
		9:  x * y2,
		10: y2 * y,
		11: r2 * r,
		12: x2 * x2,
		13: x2 * xy,
		14: x2 * y2,
		15: xy * y2,
		16: y2 * y2,
		17: x2 * x2 * x,
		18: x2 * x2 * y,
		19: x2 * x * y2,
		20: x2 * y2 * y,
		21: x * y2 * y2,
		22: y2 * y2 * y,
		23: r2 * r2 * r,
		24: x2 * x2 * x2,
		25: x2 * x2 * xy,
		26: x2 * x2 * y2,
		27: x2 * x * y2 * y,
		28: x2 * y2 * y2,
		29: x * y2 * y2 * y,
		30: y2 * y2 * y2,
		31: x2 * x2 * x2 * x,
		32: x2 * x2 * x2 * y,
		33: x2 * x2 * x * y2,
		34: x2 * x2 * y2 * y,
		35: x2 * x * y2 * y2,
		36: x2 * y2 * y2 * y,
		37: x * y2 * y2 * y2,
		38: y2 * y2 * y2 * y,
		39: r2 * r2 * r2 * r,
	}

	// Summed in index order. Ranging over the map summed in Go's randomized
	// iteration order, so one pixel could come back a unit in the last place
	// different from one call to the next.
	var sum float64

	for idx := range terms {
		if c, ok := coeffs[idx]; ok {
			sum += c * terms[idx]
		}
	}

	return sum
}

// parseTPVCoeffs reads TPV polynomial coefficients from a FITS header.
// axis is 1 or 2 (for PV1_j or PV2_j keywords).
//
// A missing coefficient is 0, except PVi_1, the linear term of each axis's own
// coordinate, which the TPV convention defaults to 1: a header that gives only
// its distortion terms keeps the identity beneath them, and one that gives none
// is plain TAN. Index 1 is therefore always in the map.
func parseTPVCoeffs(h *Header, axis int) (map[int]float64, error) {
	coeffs := make(map[int]float64)

	for j := range 40 {
		def := 0.0
		if j == 1 {
			def = 1
		}

		v, present, err := optionalFloat(h, fmt.Sprintf("PV%d_%d", axis, j), def)
		if err != nil {
			return nil, err
		}

		if present || j == 1 {
			coeffs[j] = v
		}
	}

	return coeffs, nil
}
