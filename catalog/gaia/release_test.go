package gaia

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/catalog/resolve"
	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/internal/testutil"
	"github.com/TuSKan/astrogo/magnitude"
	"github.com/TuSKan/astrogo/unit"
)

// dr4Header is the header of a DR4 answer, the columns DR4's queries select.
const dr4Header = "source_id,ref_epoch,ra,dec,pmra,pmdec,parallax,ra_error,dec_error,pmra_error,pmdec_error," +
	"ra_dec_corr,ra_pmra_corr,ra_pmdec_corr,dec_pmra_corr,dec_pmdec_corr,pmra_pmdec_corr," +
	"phot_g_mean_mag,bp_rp,astrometry_origin,phot_rp_mean_mag"

// dr4Barnard is Barnard's star in DR4, as ARI Heidelberg's archive served it
// on 2026-12-02. DR4 gave it a new source_id: DR3's 4472832130942575872 names
// no DR4 source, and ESA's DR3 cross-match pairs it with this one.
const dr4Barnard = "4472832822427129472,2017.5,269.448167362794,4.743738144628498," +
	"-801.6573345440308,10364.291640282148,546.942835356706,0.012101534,0.010667786,0.00926856,0.008679644," +
	"-0.13151132,-0.08148916,0.02448459,-0.03212748,-0.032932874,-0.15471743," +
	"8.234897,2.8410892,all_source_astrometry,6.9744673"

// dr4Binary is a DR4 source whose astrometry is a binary star's orbital
// solution, as ARI served it on 2026-12-02.
const dr4Binary = "2149893094590648960,2017.5,270.1634733830978,55.45330849827925," +
	"-4.8058429571224694,1.7367040099666684,1.9975666336900355,0.029097728,0.021512298,0.03516513,0.010059," +
	"-0.21055381,-0.6023714,0.6943193,0.36434466,-0.42916828,-0.65248644," +
	"12.00287,0.7590513,nss_two_body_orbit,11.539121"

// j2017p5 is DR4's reference epoch: J2017.5 = JD 2457936.875 (TCB), as
// ref_epoch's description in DR4's data model gives it.
const j2017p5 = 2457936.875

func TestNewReadsTheReleaseItIsGiven(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		opts []Option
		want Release
	}{
		{nil, DR3},
		{[]Option{WithRelease(DR3)}, DR3},
		{[]Option{WithRelease(DR4)}, DR4},
		{[]Option{WithRelease(DR4), WithRelease(DR3)}, DR3},
	} {
		p, err := New("", c.opts...)
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		if p.release != c.want {
			t.Errorf("release %v, want %v", p.release, c.want)
		}
	}

	for _, r := range []Release{-1, 2, 7} {
		if p, err := New("", WithRelease(r)); !errors.Is(err, resolve.ErrUnsupported) {
			t.Errorf("New with %v = %v, %v; want resolve.ErrUnsupported", r, p, err)
		}
	}
}

func TestReleaseSpellsItselfAsGaiaDesignationsDo(t *testing.T) {
	t.Parallel()

	testutil.AssertEqual(t, "DR3", DR3.String(), "DR3")
	testutil.AssertEqual(t, "DR4", DR4.String(), "DR4")
	testutil.AssertEqual(t, "unknown", Release(7).String(), "Release(7)")
}

// TestDR4ConeAsksDR4sOwnTables: a DR4 provider reads DR4's gaia_source alone,
// selecting what a DR4 row is read with, and seeks a moving center at
// J2017.5. Barnard's star, as SIMBAD gives it at J2000, lands 0.195″ from its
// own DR4 row; sought at DR3's J2016.0 it would be 15.5″ short.
//
// The 0.195″ is not DR4's: DR3's row moved to J2017.5 by its own proper
// motion lands within 2 mas of DR4's. It is the star's perspective
// acceleration, about 1.3 mas/yr² of proper motion, which a rigorous
// propagation applies and SIMBAD's J2000 position does not hold; over 17.5
// years ½·a·t² is 0.20″. The bound leaves room for that and nothing like
// the 15.5″ a wrong epoch costs.
func TestDR4ConeAsksDR4sOwnTables(t *testing.T) {
	adql, requests := coneServer(t)

	prov, err := New("", WithRelease(DR4))
	testutil.AssertNoError(t, err)

	barnard := coord.NewICRSWithKinematics(angle.Deg(269.4520769586), angle.Deg(4.6933649666),
		angle.Arcsec(-0.8015510), angle.Arcsec(10.3623940), angle.Arcsec(0.5469759), unit.KmPerSec(-110.11), epoch.J2000())

	_, err = resolve.Drain(prov.ConeSearch(context.Background(), resolve.ConeRequest{Center: barnard, Radius: angle.Arcsec(5), Limit: 5}), 0)
	testutil.AssertNoError(t, err)

	if requests.Load() != 2 {
		t.Fatalf("%d requests, want one for the bright stars and one for the cone", requests.Load())
	}

	q := *adql

	for _, want := range []string{
		"FROM gaiadr4.gaia_source AS g WHERE",
		"g.ref_epoch AS ref_epoch", "g.astrometry_origin AS astrometry_origin", "g.phot_rp_mean_mag AS phot_rp_mean_mag",
	} {
		if !strings.Contains(q, want) {
			t.Errorf("the cone query lacks %q:\n%s", want, q)
		}
	}

	for _, unwanted := range []string{"gaiadr3", "hip.", "tyc.", "dr3_neighbourhood"} {
		if strings.Contains(q, unwanted) {
			t.Errorf("the cone query holds %q:\n%s", unwanted, q)
		}
	}

	m := regexp.MustCompile(`CIRCLE\('ICRS', ([-0-9.]+), ([-0-9.]+),`).FindStringSubmatch(q)
	if m == nil {
		t.Fatalf("no CIRCLE in the cone query:\n%s", q)
	}

	ra, errRA := strconv.ParseFloat(m[1], 64)
	dec, errDec := strconv.ParseFloat(m[2], 64)

	if errRA != nil || errDec != nil {
		t.Fatalf("unparseable CIRCLE center %q, %q", m[1], m[2])
	}

	center := coord.NewICRS(angle.Deg(ra), angle.Deg(dec))
	row := coord.NewICRS(angle.Deg(269.448167362794), angle.Deg(4.743738144628498))

	if sep := coord.Separation(center, row).Arcseconds(); sep > 0.25 {
		t.Errorf("the cone is centered %.3f″ from Barnard's star's DR4 row, want within 0.25″", sep)
	}
}

// TestADR4RowIsReadAsDR4s: a DR4 row carries DR4's designation and catalog,
// holds at the epoch it states, J2017.5 in TCB, takes its V from DR4's own
// relation, and names a binary-star solution as its astrometry's model.
func TestADR4RowIsReadAsDR4s(t *testing.T) {
	t.Parallel()

	targets, _, err := parseResult(strings.NewReader(dr4Header+"\n"+dr4Barnard+"\n"+dr4Binary+"\n"), DR4)
	testutil.AssertNoError(t, err)

	if len(targets) != 2 {
		t.Fatalf("%d targets, want 2", len(targets))
	}

	barnard, binary := targets[0], targets[1]

	testutil.AssertEqual(t, "ID", barnard.ID, "4472832822427129472")
	testutil.AssertEqual(t, "Designation", barnard.Designation, "Gaia DR4 4472832822427129472")
	testutil.AssertEqual(t, "Name", barnard.Name, "Gaia DR4 4472832822427129472")
	testutil.AssertEqual(t, "Catalog", barnard.Catalog, "Gaia DR4")
	testutil.AssertEqual(t, "AstrometryModel", barnard.AstrometryModel, "")

	if got := barnard.Epoch.TCB().JD(); math.Abs(got-j2017p5) > 1e-9 {
		t.Errorf("Epoch is JD %.9f (TCB), want J2017.5 = %.3f", got, j2017p5)
	}

	testutil.AssertNear(t, "PmDec", barnard.PmDec.Arcseconds(), 10.364291640282148, 1e-12)

	wantV, _ := magnitude.GaiaDR4ToJohnsonV(6.9744673, 2.8410892)
	if !barnard.HasVMag || math.Abs(barnard.VMag-wantV) > 1e-6 {
		t.Errorf("V = %v (has %v), want DR4's relation's %v", barnard.VMag, barnard.HasVMag, wantV)
	}

	if len(barnard.Aliases) != 0 {
		t.Errorf("aliases %v; DR4 publishes no Hipparcos-2 or Tycho-2 cross-match", barnard.Aliases)
	}

	testutil.AssertEqual(t, "binary's AstrometryModel", binary.AstrometryModel, "nss_two_body_orbit")
	testutil.AssertEqual(t, "binary's Designation", binary.Designation, "Gaia DR4 2149893094590648960")
}

// TestOnlyASingleStarSolutionIsLinearMotion: DR4's documentation lists three
// single-star sources of astrometry and four binary-star ones. A value it
// does not list is taken for a model too, since nothing says it is linear.
func TestOnlyASingleStarSolutionIsLinearMotion(t *testing.T) {
	t.Parallel()

	for origin, want := range map[string]string{
		"all_source_astrometry":   "",
		"gaia_source_environment": "",
		"crowded_field_source":    "",
		"":                        "",
		"nss_acceleration_astro":  "nss_acceleration_astro",
		"nss_two_body_orbit":      "nss_two_body_orbit",
		"nss_vim_fl":              "nss_vim_fl",
		"nss_multiple_orbits":     "nss_multiple_orbits",
		"a_future_model":          "a_future_model",
	} {
		targets, _, err := parseResult(strings.NewReader("source_id,ra,dec,astrometry_origin\n1,10,20,"+origin+"\n"), DR4)
		testutil.AssertNoError(t, err)

		if len(targets) != 1 || targets[0].AstrometryModel != want {
			t.Errorf("astrometry_origin %q: got %+v, want AstrometryModel %q", origin, targets, want)
		}
	}
}

// TestARowHoldsAtTheEpochItStates: a row's ref_epoch is when its astrometry
// holds, a Julian year in TCB. A row with none holds at its release's
// reference epoch, and so does one whose year Gaia never observed in.
func TestARowHoldsAtTheEpochItStates(t *testing.T) {
	t.Parallel()

	julian := func(y float64) float64 { return 2451545.0 + (y-2000)*365.25 }

	for _, c := range []struct {
		release  Release
		refEpoch string
		want     float64
	}{
		{DR4, "2017.5", julian(2017.5)},
		{DR4, "2016.0", julian(2016.0)},
		{DR4, "", julian(2017.5)},
		{DR3, "", julian(2016.0)},
		{DR3, "2016.0", julian(2016.0)},
		{DR4, "0", julian(2017.5)},
		{DR4, "1e308", julian(2017.5)},
		{DR4, "NaN", julian(2017.5)},
		{DR3, "2027", julian(2016.0)},
	} {
		targets, _, err := parseResult(strings.NewReader("source_id,ref_epoch,ra,dec\n1,"+c.refEpoch+",10,20\n"), c.release)
		testutil.AssertNoError(t, err)

		if len(targets) != 1 {
			t.Fatalf("%v, ref_epoch %q: %d targets, want 1", c.release, c.refEpoch, len(targets))
		}

		if got := targets[0].Epoch.TCB().JD(); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("%v, ref_epoch %q: epoch JD %.6f (TCB), want %.6f", c.release, c.refEpoch, got, c.want)
		}
	}
}

// TestDR4ResolvesDR3IdentifiersThroughTheCrossMatch: a DR4 provider looks a
// DR3 source ID up in ESA's DR3 cross-match, never as a DR4 source_id, and
// keeps only the pairs ESA calls a probable match. The DR4 source carries the
// DR3 designation, so SIMBAD's "Gaia DR3 n" still names it. DR4 has no
// Hipparcos-2 or Tycho-2 cross-match, so those identifiers are not asked.
func TestDR4ResolvesDR3IdentifiersThroughTheCrossMatch(t *testing.T) {
	var (
		mu      sync.Mutex
		queries []string
	)

	// A DR4 source near Barnard's star that is not it: ESA pairs it with DR3's
	// Barnard row but not as a probable match.
	const neighbor = "4472832238306754944,2017.5,269.4479,4.7426,0,0,1,0.1,0.1,0.1,0.1,0,0,0,0,0,0,19.6,1.4,all_source_astrometry,18.5"

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		q := r.PostFormValue("QUERY")

		mu.Lock()

		queries = append(queries, q)

		mu.Unlock()

		w.Header().Set("Content-Type", "text/csv")

		if strings.Contains(q, "bright_source_astrometry") {
			_, _ = fmt.Fprint(w, "source_id,ra,dec\n")

			return
		}

		if strings.Contains(q, "dr3_neighbourhood") {
			_, _ = fmt.Fprint(w, dr4Header+",dr3_source_id,dr3_probable_match\n"+
				dr4Barnard+",4472832130942575872,1\n"+
				neighbor+",4472832130942575872,0\n")

			return
		}

		_, _ = fmt.Fprint(w, dr4Header+"\n"+dr4Binary+"\n")
	}))
	defer server.Close()

	prov, err := New("", WithRelease(DR4))
	testutil.AssertNoError(t, err)

	redirect(t, server.URL)

	ids := []resolve.Identifier{
		{Namespace: "gaia", Release: "DR3", Value: "4472832130942575872"},
		{Namespace: "gaia", Release: "DR4", Value: "2149893094590648960"},
		{Namespace: "gaia", Release: "DR2", Value: "4472832130931075840"},
		{Namespace: "gaia", Release: "DR3", Value: "1 OR 1=1"},
		{Namespace: "hip", Value: "87937"},
		{Namespace: "tyc", Value: "425-2502-1"},
	}

	got, err := resolve.Drain(prov.ResolveIdentifiers(context.Background(), ids), 0)
	testutil.AssertNoError(t, err)

	mu.Lock()
	asked, adql := len(queries), strings.Join(queries, "\n")
	mu.Unlock()

	if asked != 3 {
		t.Errorf("%d queries, want one for DR4's own IDs, one for DR3's and one for the bright stars:\n%s", asked, adql)
	}

	for _, want := range []string{
		"FROM gaiadr4.gaia_source AS g JOIN gaiadr4.dr3_neighbourhood AS n ON n.source_id = g.source_id WHERE n.dr3_source_id IN (4472832130942575872)",
		"n.dr3_source_id AS dr3_source_id, n.probable_match AS dr3_probable_match",
		"FROM gaiadr4.gaia_source AS g WHERE g.source_id IN (2149893094590648960)",
	} {
		if !strings.Contains(adql, want) {
			t.Errorf("the queries lack %q:\n%s", want, adql)
		}
	}

	for _, unwanted := range []string{"gaiadr3", "hip", "tyc", "4472832130931075840", "OR 1"} {
		if strings.Contains(adql, unwanted) {
			t.Errorf("the queries hold %q:\n%s", unwanted, adql)
		}
	}

	designations := make([]string, 0, len(got))

	for _, tgt := range got {
		designations = append(designations, tgt.Designation)

		if tgt.ID == "4472832822427129472" && (len(tgt.Aliases) != 1 || tgt.Aliases[0] != "Gaia DR3 4472832130942575872") {
			t.Errorf("Barnard's star's aliases %v, want its DR3 designation", tgt.Aliases)
		}
	}

	slices.Sort(designations)

	if want := []string{"Gaia DR4 2149893094590648960", "Gaia DR4 4472832822427129472"}; !slices.Equal(designations, want) {
		t.Errorf("got %v, want %v and not the neighbor", designations, want)
	}
}

// TestAReleaseAsksNothingForAnotherReleasesSchemes: a DR3 provider has no
// DR4 source to look up, and a DR4 provider no Hipparcos-2 or Tycho-2
// cross-match, so an identifier only in those schemes asks nothing.
func TestAReleaseAsksNothingForAnotherReleasesSchemes(t *testing.T) {
	_, requests := coneServer(t)

	for _, c := range []struct {
		release Release
		ids     []resolve.Identifier
	}{
		{DR3, []resolve.Identifier{{Namespace: "gaia", Release: "DR4", Value: "2149893094590648960"}}},
		{DR4, []resolve.Identifier{{Namespace: "hip", Value: "87937"}, {Namespace: "tyc", Value: "425-2502-1"}}},
	} {
		prov, err := New("", WithRelease(c.release))
		testutil.AssertNoError(t, err)

		got, err := resolve.Drain(prov.ResolveIdentifiers(context.Background(), c.ids), 0)
		testutil.AssertNoError(t, err)

		if len(got) != 0 {
			t.Errorf("%v: got %+v, want nothing", c.release, got)
		}
	}

	if n := requests.Load(); n != 0 {
		t.Errorf("%d requests, want none", n)
	}
}

// TestADR4SourceTwoDR3SourcesMatchKeepsNeitherDesignation: a DR4 source that
// is the probable match of two DR3 sources is neither's alone, as a source
// two Hipparcos-2 objects name is neither's.
func TestADR4SourceTwoDR3SourcesMatchKeepsNeitherDesignation(t *testing.T) {
	t.Parallel()

	targets, _, err := parseResult(strings.NewReader(dr4Header+",dr3_source_id,dr3_probable_match\n"+
		dr4Barnard+",4472832130942575872,true\n"+
		dr4Barnard+",4472832130942575873,T\n"), DR4)
	testutil.AssertNoError(t, err)

	if len(targets) != 1 || len(targets[0].Aliases) != 0 {
		t.Errorf("got %+v, want Barnard's star once, with neither DR3 designation", targets)
	}
}

// TestAProbableMatchReadsInEveryArchivesSpelling: ESA's CSV writes the
// verdict "true", a binary VOTable "T", and ARI declares it a short, 1.
func TestAProbableMatchReadsInEveryArchivesSpelling(t *testing.T) {
	t.Parallel()

	for s, want := range map[string]bool{
		"true": true, "True": true, "T": true, "t": true, "1": true,
		"false": false, "F": false, "0": false, "": false, "?": false, "yes": false,
	} {
		if got := probable(s); got != want {
			t.Errorf("probable(%q) = %v, want %v", s, got, want)
		}
	}
}

// TestADR4RowsVIsDR4s: a DR4 row's V is DR4's relation from G_RP and BP−RP,
// and nothing outside the colors it was fitted over. A row with no color, or
// with a color but no G_RP, has its G stand in, as a DR3 row with no color
// does.
func TestADR4RowsVIsDR4s(t *testing.T) {
	t.Parallel()

	inRange, _ := magnitude.GaiaDR4ToJohnsonV(11.539121, 0.7590513)

	for _, c := range []struct {
		row   string
		has   bool
		wantV float64
	}{
		{"12.00287,0.7590513,11.539121", true, inRange},
		{"12.00287,4.5,9.1", false, 0},
		{"12.00287,-0.6,12.1", false, 0},
		{"12.00287,,11.539121", true, 12.00287},
		{"12.00287,0.7590513,", true, 12.00287},
		{",0.7590513,", false, 0},
	} {
		targets, _, err := parseResult(strings.NewReader("source_id,ra,dec,phot_g_mean_mag,bp_rp,phot_rp_mean_mag\n1,10,20,"+c.row+"\n"), DR4)
		testutil.AssertNoError(t, err)

		if len(targets) != 1 {
			t.Fatalf("G, BP−RP, G_RP = %s: %d targets, want 1", c.row, len(targets))
		}

		if got := targets[0]; got.HasVMag != c.has || math.Abs(got.VMag-c.wantV) > 1e-6 {
			t.Errorf("G, BP−RP, G_RP = %s: V = %v (has %v), want %v (has %v)", c.row, got.VMag, got.HasVMag, c.wantV, c.has)
		}
	}
}

// TestEachReleaseNamesItsProvider: a resolver holding both releases ranks
// and attributes their records by provider name, so the two differ.
func TestEachReleaseNamesItsProvider(t *testing.T) {
	t.Parallel()

	for r, want := range map[Release]string{DR3: "gaia", DR4: "gaiadr4"} {
		p, err := New("", WithRelease(r))
		testutil.AssertNoError(t, err)
		testutil.AssertEqual(t, r.String(), p.Name(), want)
	}
}
