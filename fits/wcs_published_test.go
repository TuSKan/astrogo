package fits_test

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/TuSKan/astrogo/fits"
	"github.com/TuSKan/astrogo/internal/metrology"
)

// The WCS tests in this file compare PixelToWorld and WorldToPixel with values
// someone else computed and published, and with closed forms of the
// projections' definitions. The other WCS tests check the transform against
// itself (the reference pixel maps to CRVAL, a pixel round-trips, an axis step
// moves the sky the way CDELT's sign says), and a projection wrong the same way
// in both directions passes all of those.
//
// Until #1293 this was a table of 731 points from WCSLIB, reached through
// Astropy by a Python generator. That table found #524 on its first run: a CD
// matrix split into CDELT and PC by columns, which read every rotated
// sky-parity header rotated the wrong way. Every header here is typed from its
// source, so no tool is needed to reproduce a number.

// headerFromImages builds a header from FITS card images, one per line, as a
// file or a publication prints them. Each line is padded to a card's 80
// columns, and blank lines are skipped.
func headerFromImages(t *testing.T, images string) *fits.Header {
	t.Helper()

	h := fits.NewHeader()

	for line := range strings.SplitSeq(images, "\n") {
		line = strings.TrimRight(line, " \r")
		if line == "" {
			continue
		}

		if len(line) > 80 {
			t.Fatalf("card longer than 80 columns: %q", line)
		}

		h.Append(fits.ParseCard([]byte(line + strings.Repeat(" ", 80-len(line)))))
	}

	return h
}

// wcsFromImages is headerFromImages followed by fits.ExtractWCS.
func wcsFromImages(t *testing.T, images string) *fits.WCS {
	t.Helper()

	w, err := fits.ExtractWCS(headerFromImages(t, images))
	if err != nil {
		t.Fatalf("ExtractWCS: %v", err)
	}

	return w
}

// publishedPoint is one pixel and the world coordinates a source gives for it,
// celestial longitude and latitude first when the axes are celestial.
type publishedPoint struct {
	pixel, world []float64
}

// measurePoints adds both directions of each point to suite.
//
// PixelToWorld is measured on the sky, as the great-circle distance from the
// published world coordinates, or for linear axes as the distance in the plane
// they span. WorldToPixel is measured as the pixel residual times pixelArcsec,
// the pixel's angular size, so both directions share the suite's unit.
func measurePoints(t *testing.T, suite *metrology.Suite, label string, w *fits.WCS,
	points []publishedPoint, pixelArcsec float64, linear bool,
) {
	t.Helper()

	for _, pt := range points {
		context := fmt.Sprintf("pixel %v, world %v", pt.pixel, pt.world)

		world, err := w.PixelToWorld(pt.pixel)
		if err != nil {
			t.Errorf("%s: PixelToWorld(%v): %v", label, pt.pixel, err)

			continue
		}

		sky := separationArcsec(world[0], world[1], pt.world[0], pt.world[1])
		if linear {
			sky = math.Hypot(world[0]-pt.world[0], world[1]-pt.world[1]) * 3600
		}

		suite.Add(metrology.Sample{Error: sky, Label: label + ", pixel to world", Context: context})

		pixel, err := w.WorldToPixel(pt.world)
		if err != nil {
			t.Errorf("%s: WorldToPixel(%v): %v", label, pt.world, err)

			continue
		}

		suite.Add(metrology.Sample{
			Error:   math.Hypot(pixel[0]-pt.pixel[0], pixel[1]-pt.pixel[1]) * pixelArcsec,
			Label:   label + ", world to pixel",
			Context: context,
		})
	}
}

// calabrettaGreisenExample1 is the header of Calabretta & Greisen (2002)'s
// header interpretation example 1, their Table 5, card for card with the
// comments left off: a TAN image cube with a velocity and a Stokes axis.
const calabrettaGreisenExample1 = `
NAXIS   =                    4
NAXIS1  =                  512
NAXIS2  =                  512
NAXIS3  =                  196
NAXIS4  =                    1
CRPIX1  =                  256
CDELT1  =               -0.003
CTYPE1  = 'RA---TAN'
CRVAL1  =                45.83
CUNIT1  = 'deg     '
CRPIX2  =                  257
CDELT2  =                0.003
CTYPE2  = 'DEC--TAN'
CRVAL2  =                63.57
CUNIT2  = 'deg     '
CRPIX3  =                    1
CDELT3  =               7128.3
CTYPE3  = 'VELOCITY'
CRVAL3  =             500000.0
CUNIT3  = 'm/s     '
CRPIX4  =                    1
CDELT4  =                    1
CTYPE4  = 'STOKES  '
CRVAL4  =                    1
CUNIT4  = '        '
LONPOLE =                  180
RADESYS = 'FK5     '
EQUINOX =               2000.0
`

// calabrettaGreisenExample2Linear is the linear part of their example 2's
// header, Table 7: the reference pixel, a skewed PC matrix and CDELT. Its
// conic equal-area projection is not one fits implements, so CTYPE, CRVAL and
// PV are left off, the axes are linear, and PixelToWorld returns the
// intermediate world coordinates of their Eq. (1).
const calabrettaGreisenExample2Linear = `
NAXIS   =                    2
NAXIS1  =                 2048
NAXIS2  =                 2048
CRPIX1  =               1024.5
CRPIX2  =              -1023.5
PC1_1   =                    1
PC1_2   =               -0.004
PC2_1   =               -0.002
PC2_2   =                    1
CDELT1  =               -0.005
CDELT2  =                0.005
`

// TestWCSAgreesWithCalabrettaGreisen holds the transform to the worked
// examples of the paper that defines it.
//
// Table 6 gives right ascension and declination at three corners of example
// 1's image, and the velocity of its planes, to the sixth decimal of a degree.
// Table 8 gives the intermediate world coordinates (x, y) of example 2's field
// point to the seventh. The latter pins the order of Eq. (1), CDELT applied
// to each row of PC times the pixel offset: PC1_2 and PC2_1 differ, so a
// transposed matrix fails, and a CDELT applied by column moves x by 0.07°.
func TestWCSAgreesWithCalabrettaGreisen(t *testing.T) {
	t.Parallel()

	ref := metrology.Reference{
		Kind:    metrology.KindPaper,
		Name:    "Calabretta & Greisen 2002",
		Version: "A&A 395, 1077",
		Source:  "doi:10.1051/0004-6361:20021327",
		Dataset: "header interpretation examples 1 and 2, Tables 5 to 8",
		// Independent: the paper's numbers are its authors' own, and
		// astrogo's projections are its own Go written from the paper.
	}

	suite := metrology.NewSuite("fits.wcs.calabretta_greisen", ref, metrology.MustContract(2.6e-3, "arcsec",
		"half a unit in the sixth decimal of a degree, the precision Table 6 prints, on both coordinates: "+
			"0.5e-6·√2 degrees is 2.5 mas",
		"Calabretta & Greisen (2002), A&A 395, 1077, Tables 6 and 8"))

	// Example 1, Table 6: the southeast, northeast and northwest corners.
	cube := wcsFromImages(t, calabrettaGreisenExample1)
	corners := []publishedPoint{
		{pixel: []float64{1, 2, 1, 1}, world: []float64{47.503264, 62.795111, 500000.00, 1}},
		{pixel: []float64{1, 512, 1, 1}, world: []float64{47.595581, 64.324332, 500000.00, 1}},
		{pixel: []float64{511, 512, 196, 1}, world: []float64{44.064419, 64.324332, 1890018.50, 1}},
	}
	measurePoints(t, suite, "example 1 (TAN)", cube, corners, 10.8, false)

	// The linear axes, held to the precision Table 6 prints them at: the
	// velocity to a hundredth of a meter per second, Stokes exactly.
	for _, pt := range corners {
		world, err := cube.PixelToWorld(pt.pixel)
		if err != nil {
			t.Fatalf("PixelToWorld(%v): %v", pt.pixel, err)
		}

		if math.Abs(world[2]-pt.world[2]) > 0.005 || world[3] != pt.world[3] {
			t.Errorf("pixel %v: velocity %.4f m/s and Stokes %g, Table 6 gives %.2f and %g",
				pt.pixel, world[2], world[3], pt.world[2], pt.world[3])
		}

		pixel, err := cube.WorldToPixel(pt.world)
		if err != nil {
			t.Fatalf("WorldToPixel(%v): %v", pt.world, err)
		}

		if math.Abs(pixel[2]-pt.pixel[2]) > 1e-6 || math.Abs(pixel[3]-pt.pixel[3]) > 1e-12 {
			t.Errorf("world %v: planes %v, want %v", pt.world, pixel[2:], pt.pixel[2:])
		}
	}

	// Example 2, Table 8: the field point's intermediate world coordinates.
	// A pixel is 0.005°, 18″.
	measurePoints(t, suite, "example 2 (linear part)", wcsFromImages(t, calabrettaGreisenExample2Linear),
		[]publishedPoint{{pixel: []float64{1957.2, 775.4}, world: []float64{-4.6275220, 8.9851730}}},
		18, true)

	suite.Report(t)
}

// snyderHeader is a header for one of Snyder's sphere examples, which are all
// centered at latitude 40° N, longitude 100° W. CDELT is one unit of his x and
// y per pixel for a sphere of the given radius, 180/(πR) degrees, and CRPIX is
// zero, so the pixel coordinates are his x and y as printed.
func snyderHeader(t *testing.T, proj string, radius float64) *fits.WCS {
	t.Helper()

	scale := 180 / (math.Pi * radius)

	return wcsFromImages(t, fmt.Sprintf(`
NAXIS   =                    2
CTYPE1  = 'RA---%s'
CTYPE2  = 'DEC--%s'
CRVAL1  =                260.0
CRVAL2  =                 40.0
CRPIX1  =                  0.0
CRPIX2  =                  0.0
CDELT1  = %20.17g
CDELT2  = %20.17g
`, proj, proj, scale, scale))
}

// TestWCSAgreesWithSnyder holds the four zenithal projections to the oblique
// examples in Snyder (1987), the U.S. Geological Survey's working manual of
// map projections.
//
// Appendix A works one forward example on a sphere for each: the
// orthographic, stereographic, gnomonic and azimuthal equidistant projections,
// which FITS calls SIN, STG (at unit scale factor), TAN and ARC. Each gives x
// and y to seven decimals for a point at a stated latitude and longitude.
// Snyder's x points east and y north, which is the FITS sense for celestial
// axes: longitude grows with x, as right ascension does across Calabretta &
// Greisen's Table 6. The azimuthal equidistant point is 153.7° from the
// center, far into the projection, where an error in its radius or in the
// rotation to the center would be largest.
//
// The cartographic and FITS formalisms share nothing but the geometry, so
// this is the check of most use against a convention error: a mirrored axis,
// north pointing down, or the wrong radius for a projection.
func TestWCSAgreesWithSnyder(t *testing.T) {
	t.Parallel()

	ref := metrology.Reference{
		Kind:    metrology.KindPaper,
		Name:    "Snyder 1987, Map Projections: A Working Manual",
		Version: "USGS Professional Paper 1395",
		Source:  "doi:10.3133/pp1395",
		Dataset: "Appendix A, sphere forward examples: orthographic, stereographic, gnomonic, azimuthal equidistant",
		// Independent: the cartographic formalism and astrogo's FITS one
		// share only the geometry.
	}

	suite := metrology.NewSuite("fits.wcs.snyder", ref, metrology.MustContract(0.016, "arcsec",
		"half a unit in the seventh decimal Snyder prints, on both of x and y: 0.5e-7·√2 radians, "+
			"15 mas for a unit sphere, and at most 1.03 times that on the sky the other way, the "+
			"orthographic's radial scale 1/cos(c) at 12.9° from the center",
		"Snyder (1987), USGS Professional Paper 1395, Appendix A"))

	const arcsecPerRadian = 180 / math.Pi * 3600

	for _, tc := range []struct {
		name, proj  string
		radius      float64
		lon, lat    float64 // the point, east longitude
		x, y        float64 // as Snyder prints them
		appendixRef string
	}{
		{"orthographic (SIN)", "SIN", 1, -110, 30, -0.1503837, -0.1651911, "p. 311"},
		{"stereographic (STG)", "STG", 1, -75, 30, 0.3807224, -0.1263802, "p. 312"},
		{"gnomonic (TAN)", "TAN", 1, -110, 30, -0.1542826, -0.1694739, "pp. 319-320"},
		{"azimuthal equidistant (ARC)", "ARC", 3, 100, -20, -5.8311398, 5.5444634, "p. 337"},
	} {
		measurePoints(t, suite, tc.name+", "+tc.appendixRef, snyderHeader(t, tc.proj, tc.radius),
			[]publishedPoint{{
				pixel: []float64{tc.x, tc.y},
				world: []float64{math.Mod(tc.lon+360, 360), tc.lat},
			}},
			arcsecPerRadian/tc.radius, false)
	}

	suite.Report(t)
}

// wcslibSIP is the primary representation in WCSLIB 8.10's C/test/SIPTPV.keyrec,
// card for card with the comments left off: a Palomar Transient Factory chip
// whose reference pixel lies 4000 pixels off it, with a CD matrix of opposite
// signs on its diagonal and a fourth-order SIP distortion. The keyrec is
// WCSLIB's, LGPL-3.0; the header was adapted, its comments say, from IPAC
// files provided by David Shupe.
const wcslibSIP = `
SIMPLE  =                    T
BITPIX  =                  -32
NAXIS   =                    2
NAXIS1  =                 2048
NAXIS2  =                 4096
CRPIX1  =             -3925.16
CRPIX2  =              4360.23
CD1_1   =  0.00028610265860158
CD1_2   = -6.2881662833181E-07
CD2_1   = -5.7720701811452E-06
CD2_2   = -0.00028152525617189
CTYPE1  = 'RA---TAN-SIP'
CTYPE2  = 'DEC--TAN-SIP'
CRVAL1  =    274.8069457088980
CRVAL2  =    -25.9746476963393
CUNIT1  = 'deg     '
CUNIT2  = 'deg     '
A_ORDER =                    4
A_2_0   = -4.6101438020313E-06
A_1_1   =  1.4745130969827E-06
A_0_2   = -6.8832077243635E-08
A_3_0   =  5.1080179892854E-10
A_2_1   = -3.2570122733976E-10
A_1_2   = -5.4789597808432E-11
A_0_3   = -3.9165520771852E-11
A_4_0   = -2.2410038481669E-14
A_3_1   =  2.4024589153935E-14
A_2_2   =  5.8725301231513E-15
A_1_3   =  4.3257176022080E-15
A_0_4   = -1.3734790334086E-15
A_DMAX  =                96.50
AP_ORDER=                    4
AP_1_0  =  5.9649623134206E-06
AP_0_1  = -8.3563633819506E-06
AP_2_0  =  4.6391279824110E-06
AP_1_1  = -1.4755159708559E-06
AP_0_2  =  6.4191937073851E-08
AP_3_0  = -5.0301820040373E-10
AP_2_1  =  3.2299095062767E-10
AP_1_2  =  5.9682183111397E-11
AP_0_3  =  3.8257592980128E-11
AP_4_0  =  2.1394444946766E-14
AP_3_1  = -2.3531528160891E-14
AP_2_2  = -6.3049777026371E-15
AP_1_3  = -4.0743135634870E-15
AP_0_4  =  1.3469594159815E-15
B_ORDER =                    4
B_2_0   = -6.2926490499120E-06
B_1_1   =  5.9146560187892E-08
B_0_2   =  2.1061956862630E-07
B_3_0   =  8.6240995389586E-10
B_2_1   = -6.7715107588365E-11
B_1_2   = -5.1237410950671E-11
B_0_3   = -5.0622542139077E-12
B_4_0   = -4.3853697321471E-14
B_3_1   =  4.0077335382236E-15
B_2_2   =  3.3307943746343E-15
B_1_3   = -1.8559485838936E-15
B_0_4   =  5.1753961684558E-16
B_DMAX  =                95.54
BP_ORDER=                    4
BP_1_0  =  2.2440627219345E-05
BP_0_1  = -5.3534179990933E-06
BP_2_0  =  6.3381348251001E-06
BP_1_1  = -5.7866326487642E-08
BP_0_2  = -2.1754801138237E-07
BP_3_0  = -8.5509468876083E-10
BP_2_1  =  5.9962354835928E-11
BP_1_2  =  5.4445150144274E-11
BP_0_3  =  3.4614188483640E-12
BP_4_0  =  4.2670473211337E-14
BP_3_1  = -2.7332730855666E-15
BP_2_2  = -3.3053766170687E-15
BP_1_3  =  2.2994237554827E-15
BP_0_4  = -5.5022506030438E-16
`

// wcslibTPV is the same keyrec's alternate representation P, the same
// distortion as a TPV polynomial, with its keywords' alternate letter dropped,
// since ExtractWCS reads the primary representation. The NAXIS cards are the
// primary's, which the alternates share.
const wcslibTPV = `
NAXIS   =                    2
NAXIS1  =                 2048
NAXIS2  =                 4096
CRPIX1  =             -3925.16
CRPIX2  =              4360.23
CD1_1   =  0.00028610265860158
CD1_2   = -6.2881662833181E-07
CD2_1   = -5.7720701811452E-06
CD2_2   = -0.00028152525617189
CTYPE1  = 'RA---TPV'
CTYPE2  = 'DEC--TPV'
CRVAL1  =    274.8069457088980
CRVAL2  =    -25.9746476963393
CUNIT1  = 'deg     '
CUNIT2  = 'deg     '
PV1_1   =                  1.0
PV1_4   = -0.01616956178892100
PV1_5   = -0.00517474938746320
PV1_6   = -0.00023850435805678
PV1_7   =  0.00629760478963159
PV1_8   =  0.00397207946734115
PV1_9   = -0.00067729620645185
PV1_10  =  0.00050354679706662
PV1_12  = -0.00097355342974408
PV1_13  = -0.00102312736844768
PV1_14  =  0.00025362356834782
PV1_15  = -0.00020021192475813
PV1_16  = -6.2162660705097E-05
PV2_1   =                  1.0
PV2_4   = -0.00074364565692291
PV2_5   =  0.00018425002539649
PV2_6   =  0.02197159197666640
PV2_7   = -7.5449775263740E-05
PV2_8   =  0.00064935718511019
PV2_9   = -0.00081219646536117
PV2_10  = -0.01050984336151780
PV2_12  = -2.1755521894303E-05
PV2_13  = -7.9010371768005E-05
PV2_14  = -0.00015571170306733
PV2_15  =  0.00016933561718011
PV2_16  =  0.00186540574051853
`

// TestWCSAgreesWithWCSLIBDistortions holds SIP and TPV to WCSLIB's own test
// output.
//
// WCSLIB's tdis3 test transforms the four corners of the SIPTPV header's
// image with each of its ten representations, and C/test/tdis3.out records
// the result to the sixth decimal of a degree. All ten print the same four
// points, so the SIP and TPV forms here share one set of answers.
//
// The CD matrix is the shape #524 read wrongly: CD1_1 > 0 and CD2_2 < 0, so
// splitting it by columns flips both cross terms, which moves these corners by
// minutes of arc.
func TestWCSAgreesWithWCSLIBDistortions(t *testing.T) {
	t.Parallel()

	ref := metrology.Reference{
		Kind:    metrology.KindImplementation,
		Name:    "WCSLIB",
		Version: "8.10",
		Source:  "https://www.atnf.csiro.au/computing/software/wcs/",
		Dataset: "C/test/tdis3.out for C/test/SIPTPV.keyrec, the SIP primary and the TPV alternate P",
		// Independent: WCSLIB is Calabretta's C, and astrogo's distortions
		// are its own Go.
	}

	suite := metrology.NewSuite("fits.wcs.wcslib_distortion", ref, metrology.MustContract(2.6e-3, "arcsec",
		"half a unit in the sixth decimal of a degree that tdis3.out prints, on both coordinates: "+
			"0.5e-6·√2 degrees is 2.5 mas",
		"WCSLIB 8.10, C/test/tdis3.out"))

	corners := []publishedPoint{
		{pixel: []float64{1, 1}, world: []float64{276.028383, -24.750794}},
		{pixel: []float64{2048, 1}, world: []float64{276.660243, -24.744974}},
		{pixel: []float64{2048, 4096}, world: []float64{276.679433, -25.895134}},
		{pixel: []float64{1, 4096}, world: []float64{276.041106, -25.901929}},
	}

	// A pixel's angular size, the square root of |det CD|.
	pixelArcsec := math.Sqrt(math.Abs(0.00028610265860158*-0.00028152525617189-
		-6.2881662833181e-07*-5.7720701811452e-06)) * 3600

	measurePoints(t, suite, "SIP", wcsFromImages(t, wcslibSIP), corners, pixelArcsec, false)
	measurePoints(t, suite, "TPV", wcsFromImages(t, wcslibTPV), corners, pixelArcsec, false)

	// The TPV convention defaults PV1_1 and PV2_1 to 1, so the header means
	// the same without them.
	implicit := strings.NewReplacer(
		"PV1_1   =                  1.0\n", "",
		"PV2_1   =                  1.0\n", "",
	).Replace(wcslibTPV)
	if implicit == wcslibTPV {
		t.Fatal("removing PV1_1 and PV2_1 changed nothing; the cards above no longer match")
	}

	measurePoints(t, suite, "TPV, PV1_1 and PV2_1 by default", wcsFromImages(t, implicit),
		corners, pixelArcsec, false)

	suite.Report(t)
}

// geometryHeader is a two-axis celestial header for the closed-form checks,
// with any further card images appended.
func geometryHeader(t *testing.T, lonType, latType string, crval1, crval2, crpix, cdelt float64,
	extra ...string,
) *fits.WCS {
	t.Helper()

	return wcsFromImages(t, fmt.Sprintf(`
NAXIS   =                    2
CTYPE1  = '%s'
CTYPE2  = '%s'
CRVAL1  = %20.17g
CRVAL2  = %20.17g
CRPIX1  = %20.17g
CRPIX2  = %20.17g
CDELT1  = %20.17g
CDELT2  = %20.17g
`, lonType, latType, crval1, crval2, crpix, crpix, -cdelt, cdelt)+strings.Join(extra, "\n"))
}

// poleCard is a LONPOLE or LATPOLE card image.
func poleCard(keyword string, deg float64) string {
	return fmt.Sprintf("%-8s= %20.17g", keyword, deg)
}

// hammer is Hammer-Aitoff's plane coordinates in degrees for a native
// longitude and latitude in degrees, by Snyder & Voxland (1989)'s Eqs.
// (170)–(172) with R = 1, x increasing with longitude.
func hammer(lon, lat float64) (x, y float64) {
	const rad = 180 / math.Pi

	half := lon / 2 / rad
	cosLat, sinLat := math.Cos(lat/rad), math.Sin(lat/rad)
	d := 2 / (1 + cosLat*math.Cos(half))

	return 2 * math.Sqrt(d) * cosLat * math.Sin(half) * rad, math.Sqrt(d) * sinLat * rad
}

// TestWCSGeometry holds the transform to closed forms of the projections'
// definitions, at points where spherical geometry gives the answer exactly.
// It covers what no published example reaches: Hammer-Aitoff (AIT), the
// default LONPOLE on either side of the equator, a pole crossed inside the
// image, and the right-ascension wrap.
//
//   - **Hammer-Aitoff at the origin**, where native and celestial coordinates
//     coincide, against Snyder & Voxland (1989)'s Eqs. (170)–(172), the
//     cartographers' statement of the projection, x increasing east.
//   - **The nearer celestial pole**, for each projection with the reference
//     30° north and 30° south of the equator. It lies straight above or below
//     the reference pixel at the projection's radius for its 60° distance,
//     Calabretta & Greisen's R_θ: tan d for TAN, sin d for SIN, d for ARC and
//     2 tan(d/2) for STG; and 2 sin(d/2) for AIT, Hammer's y on the central
//     meridian. AIT's default LONPOLE is 0 north of the equator and 180 south
//     of it, so a reference on the wrong side of that rule turns the pole to
//     the other side. One ARC pair uses galactic axes.
//   - **A zenithal reference at the north pole itself.** The default LONPOLE
//     is 180° for a zenithal projection "unless δ0 = 90°" (Calabretta &
//     Greisen Sect. 2.2), where it is 0, so the meridian of CRVAL1 runs up
//     from the reference pixel. The point 10° up the column is on it, and the
//     point 10° down is on the meridian opposite.
//   - **LONPOLE and LATPOLE away from their defaults.** By LONPOLE's
//     definition the celestial pole sits at native longitude φp, and at native
//     latitude δp; a rotation keeps the pole's distance from the reference
//     point, which fixes δp up to the sign LATPOLE picks. For a zenithal
//     projection that puts the pole at x = R sin φp, y = −R cos φp; for AIT
//     at Hammer's plane coordinates of (φp, δp), including LONPOLE 90° on the
//     equator, where LATPOLE alone sets δp. The reference pixel stays at CRVAL.
//   - **A pole inside the image.** A TAN reference half a degree from the
//     north pole and a SIN reference one degree from the south pole, with a
//     point beyond the pole on the reference column: its longitude is the
//     reference's plus 180°.
//   - **The wrap.** A TAN reference at RA 359.8° on the equator, with points
//     half a degree either side along it, at x = ±tan(0.5°). The one to the
//     east must come back as 0.3°, not 360.3°.
func TestWCSGeometry(t *testing.T) {
	t.Parallel()

	ref := metrology.Reference{
		Kind: metrology.KindInvariant,
		Name: "closed forms of the projections' definitions",
		Source: "Calabretta & Greisen (2002) Sect. 5.1 (R_θ); Snyder & Voxland (1989), " +
			"USGS Professional Paper 1453, Eqs. (170)-(172)",
	}

	suite := metrology.NewSuite("fits.wcs.geometry", ref, metrology.MustContract(1e-6, "arcsec",
		"three orders above the ~1e-10 arcsec of float64 rounding on angles of hundreds of degrees, "+
			"and arcseconds to degrees below what a projection convention error produces",
		"Calabretta & Greisen (2002), A&A 395, 1077"))

	const rad = 180 / math.Pi

	// Hammer-Aitoff at the origin, one degree per pixel, longitude increasing
	// to the left as on the sky.
	{
		const crpix = 200.0

		w := geometryHeader(t, "RA---AIT", "DEC--AIT", 0, 0, crpix, 1)

		lons := []float64{-150, -90, -30, 0, 30, 90, 150}
		lats := []float64{-60, -30, 0, 30, 60}
		points := make([]publishedPoint, 0, len(lons)*len(lats))

		for _, lon := range lons {
			for _, lat := range lats {
				x, y := hammer(lon, lat)

				points = append(points, publishedPoint{
					pixel: []float64{crpix - x, crpix + y},
					world: []float64{math.Mod(lon+360, 360), lat},
				})
			}
		}

		measurePoints(t, suite, "AIT at the origin", w, points, 3600, false)
	}

	// The nearer pole, 60° from a reference at declination ±30°.
	{
		const (
			crpix = 500.0
			cdelt = 0.5
			dist  = 60 / rad
		)

		radius := map[string]float64{
			"TAN": math.Tan(dist),
			"SIN": math.Sin(dist),
			"ARC": dist,
			"STG": 2 * math.Tan(dist/2),
			"AIT": 2 * math.Sin(dist/2),
		}

		for _, proj := range []string{"TAN", "SIN", "ARC", "STG", "AIT"} {
			for _, north := range []bool{true, false} {
				lonType, latType := "RA---"+proj, "DEC--"+proj
				if proj == "ARC" && !north {
					lonType, latType = "GLON-"+proj, "GLAT-"+proj
				}

				dec0, pole, side := 30.0, 90.0, 1.0
				if !north {
					dec0, pole, side = -30, -90, -1
				}

				w := geometryHeader(t, lonType, latType, 100, dec0, crpix, cdelt)

				measurePoints(t, suite, fmt.Sprintf("%s, pole from %+g°", lonType, dec0), w,
					[]publishedPoint{{
						pixel: []float64{crpix, crpix + side*radius[proj]*rad/cdelt},
						world: []float64{100, pole},
					}},
					cdelt*3600, false)
			}
		}
	}

	// A zenithal reference at the north pole, 10° up and down its column.
	{
		const (
			crpix = 500.0
			cdelt = 0.5
			dist  = 10 / rad
		)

		for _, proj := range []struct {
			name   string
			radius float64
		}{
			{"TAN", math.Tan(dist)},
			{"SIN", math.Sin(dist)},
			{"ARC", dist},
			{"STG", 2 * math.Tan(dist/2)},
		} {
			w := geometryHeader(t, "RA---"+proj.name, "DEC--"+proj.name, 100, 90, crpix, cdelt)
			offset := proj.radius * rad / cdelt

			measurePoints(t, suite, proj.name+" from the north pole", w, []publishedPoint{
				{pixel: []float64{crpix, crpix + offset}, world: []float64{100, 80}},
				{pixel: []float64{crpix, crpix - offset}, world: []float64{280, 80}},
			}, cdelt*3600, false)
		}
	}

	// LONPOLE turns a zenithal plane. The celestial pole sits at native
	// longitude φp, at the native latitude δ0 of a reference 60° from it, so
	// at Calabretta & Greisen's x = R sin φp, y = −R cos φp; the reference
	// pixel stays at CRVAL.
	{
		const (
			crpix = 500.0
			cdelt = 0.5
			dist  = 60 / rad
		)

		for _, proj := range []struct {
			name   string
			radius float64
		}{
			{"TAN", math.Tan(dist)},
			{"SIN", math.Sin(dist)},
			{"ARC", dist},
			{"STG", 2 * math.Tan(dist/2)},
		} {
			for _, lonpole := range []float64{90, 210, 300} {
				w := geometryHeader(t, "RA---"+proj.name, "DEC--"+proj.name, 100, 30, crpix, cdelt,
					poleCard("LONPOLE", lonpole))
				x := proj.radius * math.Sin(lonpole/rad) * rad
				y := -proj.radius * math.Cos(lonpole/rad) * rad

				measurePoints(t, suite, fmt.Sprintf("%s, LONPOLE %g", proj.name, lonpole), w, []publishedPoint{
					{pixel: []float64{crpix, crpix}, world: []float64{100, 30}},
					{pixel: []float64{crpix - x/cdelt, crpix + y/cdelt}, world: []float64{100, 90}},
				}, cdelt*3600, false)
			}
		}
	}

	// AIT away from its defaults. The celestial pole sits at native longitude
	// φp and at native latitude δp, the native pole's celestial latitude
	// (Calabretta & Greisen's Eq. (5) at δ = 90°). A rotation keeps its
	// distance from the reference point, at native (0, 0), so
	// cos δp · cos φp = cos(90° − δ0), and LATPOLE picks δp's sign. With
	// φp = 90° on the equator that leaves δp to LATPOLE alone. The reference
	// pixel stays at CRVAL, which holds αp.
	{
		const (
			crpix = 200.0
			cdelt = 1.0
		)

		off := math.Acos(math.Cos(60/rad)/math.Cos(30/rad)) * rad

		for _, tc := range []struct {
			name         string
			dec0         float64
			cards        []string
			phiP, thetaP float64
		}{
			{"AIT from +30°, LATPOLE -90", 30, []string{poleCard("LATPOLE", -90)}, 0, -60},
			{"AIT from +30°, LONPOLE 30", 30, []string{poleCard("LONPOLE", 30)}, 30, off},
			{"AIT from +30°, LONPOLE 30, LATPOLE -90", 30,
				[]string{poleCard("LONPOLE", 30), poleCard("LATPOLE", -90)}, 30, -off},
			{"AIT on the equator, LONPOLE 90, LATPOLE 45", 0,
				[]string{poleCard("LONPOLE", 90), poleCard("LATPOLE", 45)}, 90, 45},
		} {
			w := geometryHeader(t, "RA---AIT", "DEC--AIT", 100, tc.dec0, crpix, cdelt, tc.cards...)
			x, y := hammer(tc.phiP, tc.thetaP)

			measurePoints(t, suite, tc.name, w, []publishedPoint{
				{pixel: []float64{crpix, crpix}, world: []float64{100, tc.dec0}},
				{pixel: []float64{crpix - x/cdelt, crpix + y/cdelt}, world: []float64{100, 90}},
			}, cdelt*3600, false)
		}
	}

	// A pole inside the image: s degrees along the reference column, past the
	// pole once s exceeds the reference's distance from it.
	{
		const (
			crpix = 100.0
			cdelt = 0.01
		)

		tan := geometryHeader(t, "RA---TAN", "DEC--TAN", 60, 89.5, crpix, cdelt)
		measurePoints(t, suite, "TAN across the north pole", tan, []publishedPoint{
			{pixel: []float64{crpix, crpix + math.Tan(0.25/rad)*rad/cdelt}, world: []float64{60, 89.75}},
			{pixel: []float64{crpix, crpix + math.Tan(1.5/rad)*rad/cdelt}, world: []float64{240, 89}},
		}, cdelt*3600, false)

		sin := geometryHeader(t, "RA---SIN", "DEC--SIN", 300, -89, crpix, cdelt)
		measurePoints(t, suite, "SIN across the south pole", sin, []publishedPoint{
			{pixel: []float64{crpix, crpix - math.Sin(0.5/rad)*rad/cdelt}, world: []float64{300, -89.5}},
			{pixel: []float64{crpix, crpix - math.Sin(2/rad)*rad/cdelt}, world: []float64{120, -89}},
		}, cdelt*3600, false)
	}

	// The wrap, half a degree either side of a reference at RA 359.8°.
	{
		const (
			crpix = 100.0
			cdelt = 0.01
		)

		w := geometryHeader(t, "RA---TAN", "DEC--TAN", 359.8, 0, crpix, cdelt)
		offset := math.Tan(0.5/rad) * rad / cdelt
		east := publishedPoint{pixel: []float64{crpix - offset, crpix}, world: []float64{0.3, 0}}
		west := publishedPoint{pixel: []float64{crpix + offset, crpix}, world: []float64{359.3, 0}}

		measurePoints(t, suite, "TAN across RA 0", w, []publishedPoint{east, west}, cdelt*3600, false)

		world, err := w.PixelToWorld(east.pixel)
		if err != nil {
			t.Fatalf("PixelToWorld(%v): %v", east.pixel, err)
		}

		if math.Abs(world[0]-0.3) > 1e-9 {
			t.Errorf("the point 0.5° east of RA 359.8° came back at RA %.12f°, want 0.3° in [0°, 360°)", world[0])
		}
	}

	suite.Report(t)
}

// separationArcsec is the great-circle distance between two (longitude,
// latitude) points in degrees, by the haversine-stable Vincenty form, which
// stays accurate at the tiny separations being measured.
func separationArcsec(lon1, lat1, lon2, lat2 float64) float64 {
	const deg = math.Pi / 180

	dLon := (lon2 - lon1) * deg
	sinDLon, cosDLon := math.Sincos(dLon)
	sin1, cos1 := math.Sincos(lat1 * deg)
	sin2, cos2 := math.Sincos(lat2 * deg)

	num := math.Hypot(cos2*sinDLon, cos1*sin2-sin1*cos2*cosDLon)
	den := sin1*sin2 + cos1*cos2*cosDLon

	return math.Atan2(num, den) / deg * 3600
}
