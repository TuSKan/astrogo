package gaia

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/catalog/resolve"
	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/internal/testutil"
	"github.com/TuSKan/astrogo/magnitude"
	"github.com/TuSKan/astrogo/remote"
)

// brightHeader is the header of an answer to brightQuery.
const brightHeader = "source_id,ref_epoch,ra,dec,pmra,pmdec,parallax,ra_error,dec_error,pmra_error,pmdec_error," +
	"ra_dec_corr,ra_pmra_corr,ra_pmdec_corr,dec_pmra_corr,dec_pmdec_corr,pmra_pmdec_corr,matched_source_id"

// Four of DR4's full bright-star solutions, as ARI Heidelberg's archive
// served them on 2026-12-02. Wezen (δ CMa) and Alioth (ε UMa) were matched
// to gaia_source sources, Vega to none, and Suhail (λ Vel) to a source that
// gaia_source does not hold.
const (
	brightWezen = "5611037106190188928,2017.5,107.0978334110117,-26.3931809887257," +
		"-2.3244217626506813,4.0689250299127515,1.4584333768531006,0.2783604,0.4396705,0.1546257,0.26371303," +
		"0.34149325,-0.8813739,-0.26147762,-0.32865846,-0.86474884,0.3628322,5611037089022251776"
	brightAlioth = "1576683546628612864,2017.5,193.5082639096667,55.95978253498722," +
		"107.89472544044476,-6.7630724602487255,37.95471854874592,1.5677067,0.83477116,0.9591228,0.46427345," +
		"-0.12923008,-0.9715381,0.15775038,0.122895285,-0.91897374,-0.16295627,1576683529448755328"
	brightVega = "2097893839636294656,2017.5,279.23599123471604,38.78508038803319," +
		"197.61835346985004,284.1698356506244,130.0130690445032,1.3759689,1.6321234,0.84265536,0.97603244," +
		"0.2346114,-0.9235312,-0.25769654,-0.29722935,-0.9511411,0.31542516,0"
	brightSuhail = "5427200308214266880,2017.5,136.99895850420944,-43.43255992790075," +
		"-185.2443776143728,74.13137012345626,12.331013734720361,16.14925,14.87145,9.566775,8.229375," +
		"0.072663456,-0.92512125,-0.07794745,-0.12697183,-0.920968,0.13075022,5427200291047985408"
)

// brightTable is the bright-star table's answer, the four solutions above.
const brightTable = brightHeader + "\n" + brightWezen + "\n" + brightAlioth + "\n" + brightVega + "\n" + brightSuhail + "\n"

// The gaia_source rows Wezen's and Alioth's solutions were matched to, as
// ARI served them on 2026-12-02. Wezen's has no parallax or proper motion.
// ESA's DR3 cross-match pairs Alioth's with DR3 1576683529448755328 as a
// probable match.
const (
	dr4Wezen = "5611037089022251776,2017.5,107.09783307837613,-26.393180703674915," +
		",,,0.30511028,0.5609789,,," +
		"-0.282426,,,,,," +
		"1.7001879,0.8490292,all_source_astrometry,1.8901995"
	dr4Alioth = "1576683529448755328,2017.5,193.50826146174455,55.95978270654307," +
		"112.1230832855549,-8.911299237591418,39.982589053876715,0.22324377,0.34691912,0.13671252,0.18684487," +
		"0.5308482,-0.028048793,-0.05757324,0.10350571,-0.43019983,0.32189694," +
		"1.7798114,0.3349291,all_source_astrometry,1.9998215"
)

// nearVega is a cone answer of two faint sources due north of Vega's
// bright-star position, 3″ and 6″ from it.
const nearVega = "source_id,ra,dec\n101,279.23599123471604,38.785913721366524\n102,279.23599123471604,38.78674705469986\n"

// vega is Vega's position in its bright-star solution.
var vega = coord.NewICRS(angle.Deg(279.23599123471604), angle.Deg(38.78508038803319))

// brightArchive points the default endpoint at a DR4 archive whose
// bright-star table answers bright and whose every other query answers what
// others gives for it. It returns the queries asked so far, in order.
func brightArchive(t *testing.T, bright string, others func(query string) string) func() []string {
	t.Helper()

	var (
		mu      sync.Mutex
		queries []string
	)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		q := r.PostFormValue("QUERY")

		mu.Lock()

		queries = append(queries, q)

		mu.Unlock()

		answer := bright
		if !strings.Contains(q, "bright_source_astrometry") {
			answer = others(q)
		}

		_, _ = fmt.Fprint(w, answer)
	}))
	t.Cleanup(server.Close)

	redirect(t, server.URL)

	return func() []string {
		mu.Lock()
		defer mu.Unlock()

		return slices.Clone(queries)
	}
}

// brightAsked counts the queries of the bright-star table among queries.
func brightAsked(queries []string) int {
	n := 0

	for _, q := range queries {
		if strings.Contains(q, "bright_source_astrometry") {
			n++
		}
	}

	return n
}

// TestABrightStarsSolutionPlacesTheSourceItWasMatchedTo: Wezen's gaia_source
// row has no parallax or proper motion, and DR4's bright-star solution for
// it has both. A DR4 cone around Wezen places the source by that solution,
// keeps the V its gaia_source photometry gives, and carries the solution's
// designation. The bright-star table is asked once per provider.
func TestABrightStarsSolutionPlacesTheSourceItWasMatchedTo(t *testing.T) {
	queries := brightArchive(t, brightTable, func(string) string { return dr4Header + "\n" + dr4Wezen + "\n" })

	prov, err := New("", WithRelease(DR4))
	testutil.AssertNoError(t, err)

	wezen := coord.NewICRS(angle.Deg(107.09783307837613), angle.Deg(-26.393180703674915))

	got, err := resolve.Drain(prov.ConeSearch(context.Background(), resolve.ConeRequest{Center: wezen, Radius: angle.Arcsec(10), Limit: 5}), 0)
	testutil.AssertNoError(t, err)

	if len(got) != 1 {
		t.Fatalf("%d targets, want Wezen alone: %+v", len(got), got)
	}

	w := got[0]

	testutil.AssertEqual(t, "ID", w.ID, "5611037089022251776")
	testutil.AssertEqual(t, "Designation", w.Designation, "Gaia DR4 5611037089022251776")
	testutil.AssertNear(t, "RA", w.Coord.RA().Degrees(), 107.0978334110117, 1e-12)
	testutil.AssertNear(t, "Dec", w.Coord.Dec().Degrees(), -26.3931809887257, 1e-12)
	testutil.AssertNear(t, "Parallax", w.Parallax.Arcseconds(), 1.4584333768531006e-3, 1e-15)
	testutil.AssertNear(t, "PmRA", w.PmRA.Arcseconds(), -2.3244217626506813e-3, 1e-15)
	testutil.AssertNear(t, "PmDec", w.PmDec.Arcseconds(), 4.0689250299127515e-3, 1e-15)
	testutil.AssertNear(t, "PmRA error", w.AstrometricError.PmRA.Arcseconds(), 0.1546257e-3, 1e-12)
	testutil.AssertNear(t, "RA–PmRA correlation", w.AstrometricError.RAPmRA, -0.8813739, 1e-7)
	testutil.AssertEqual(t, "AstrometryModel", w.AstrometryModel, "")

	if jd := w.Epoch.TCB().JD(); math.Abs(jd-j2017p5) > 1e-9 {
		t.Errorf("Epoch is JD %.9f (TCB), want J2017.5", jd)
	}

	wantV, _ := magnitude.GaiaDR4ToJohnsonV(1.8901995, 0.8490292)
	if !w.HasVMag || math.Abs(w.VMag-wantV) > 1e-6 {
		t.Errorf("V = %v (has %v), want its gaia_source photometry's %v", w.VMag, w.HasVMag, wantV)
	}

	if want := []string{"Gaia DR4 5611037106190188928"}; !slices.Equal(w.Aliases, want) {
		t.Errorf("aliases %v, want %v", w.Aliases, want)
	}

	_, err = resolve.Drain(prov.ConeSearch(context.Background(), resolve.ConeRequest{Center: wezen, Radius: angle.Arcsec(20), Limit: 5}), 0)
	testutil.AssertNoError(t, err)

	if asked := queries(); len(asked) != 3 || brightAsked(asked) != 1 {
		t.Errorf("%d queries, %d of the bright stars; want two cones and the bright stars once", len(asked), brightAsked(asked))
	}
}

// TestABrightStarGaiaSourceLacksIsATargetOfItsOwn: Vega is in DR4's
// bright-star table and matched to no gaia_source source. A DR4 cone that
// holds its position holds Vega, with no V, in its place among the nearest
// sources, and the limit counts it. A cone that does not hold its position
// does not hold Vega.
func TestABrightStarGaiaSourceLacksIsATargetOfItsOwn(t *testing.T) {
	brightArchive(t, brightTable, func(string) string { return nearVega })

	prov, err := New("", WithRelease(DR4))
	testutil.AssertNoError(t, err)

	got, err := resolve.Drain(prov.ConeSearch(context.Background(), resolve.ConeRequest{Center: vega, Radius: angle.Arcsec(10), Limit: 2}), 0)
	testutil.AssertNoError(t, err)

	ids := make([]string, 0, len(got))
	for _, tgt := range got {
		ids = append(ids, tgt.ID)
	}

	if want := []string{"2097893839636294656", "101"}; !slices.Equal(ids, want) {
		t.Fatalf("got %v, want Vega and then the nearer faint source", ids)
	}

	v := got[0]

	testutil.AssertEqual(t, "Designation", v.Designation, "Gaia DR4 2097893839636294656")
	testutil.AssertEqual(t, "Catalog", v.Catalog, "Gaia DR4")
	testutil.AssertNear(t, "Parallax", v.Parallax.Arcseconds(), 130.0130690445032e-3, 1e-15)

	if v.HasVMag || len(v.Aliases) != 0 {
		t.Errorf("Vega has V %v (has %v) and aliases %v; the bright-star table publishes no photometry, and it was matched to nothing",
			v.VMag, v.HasVMag, v.Aliases)
	}

	// 8″ south of Vega: a 9″ cone holds it, and a 7″ one does not.
	south := coord.NewICRS(angle.Deg(279.23599123471604), angle.Deg(38.78285816581097))

	for _, c := range []struct {
		radius float64
		holds  bool
	}{{9, true}, {7, false}} {
		got, err := resolve.Drain(prov.ConeSearch(context.Background(), resolve.ConeRequest{Center: south, Radius: angle.Arcsec(c.radius), Limit: 5}), 0)
		testutil.AssertNoError(t, err)

		holds := slices.ContainsFunc(got, func(tgt resolve.Target) bool { return tgt.ID == "2097893839636294656" })
		if holds != c.holds {
			t.Errorf("a %g″ cone 8″ from Vega holds it: %v, want %v", c.radius, holds, c.holds)
		}
	}
}

// TestDR4AsksOnlyTheFullBrightSolutions: the bright-star table is asked for
// its full solutions, with the source each was matched to, and without α Cru
// B's row, which places B at A's position. A DR3 provider never asks it.
func TestDR4AsksOnlyTheFullBrightSolutions(t *testing.T) {
	queries := brightArchive(t, brightHeader+"\n", func(string) string { return "source_id,ra,dec\n" })

	req := resolve.ConeRequest{Center: vega, Radius: angle.Arcsec(10), Limit: 5}

	dr3, err := New("")
	testutil.AssertNoError(t, err)

	_, err = resolve.Drain(dr3.ConeSearch(context.Background(), req), 0)
	testutil.AssertNoError(t, err)

	if asked := queries(); len(asked) != 1 || brightAsked(asked) != 0 {
		t.Fatalf("DR3 asked %d queries, %d of the bright stars; want the cone alone", len(asked), brightAsked(asked))
	}

	dr4, err := New("", WithRelease(DR4))
	testutil.AssertNoError(t, err)

	_, err = resolve.Drain(dr4.ConeSearch(context.Background(), req), 0)
	testutil.AssertNoError(t, err)

	asked := queries()
	if brightAsked(asked) != 1 {
		t.Fatalf("DR4 asked the bright stars %d times, want once", brightAsked(asked))
	}

	i := slices.IndexFunc(asked, func(q string) bool { return strings.Contains(q, "bright_source_astrometry") })
	q := asked[i]

	for _, want := range []string{
		"FROM gaiadr4.bright_source_astrometry AS g WHERE",
		"g.parallax IS NOT NULL", "g.pmra IS NOT NULL", "g.pmdec IS NOT NULL",
		"g.source_id <> 6053808308391810048",
		"g.matched_source_id AS matched_source_id", "g.ref_epoch AS ref_epoch", "g.pmra_pmdec_corr AS pmra_pmdec_corr",
	} {
		if !strings.Contains(q, want) {
			t.Errorf("the bright-star query lacks %q:\n%s", want, q)
		}
	}

	if strings.Contains(q, "phot_") {
		t.Errorf("the bright-star query asks for photometry, which the table does not publish:\n%s", q)
	}
}

// TestAGaiaSourceQueryAsksForThePhotometry: V comes from gaia_source's
// photometry, which every release's queries ask for beside the astrometry
// that the bright-star table shares.
func TestAGaiaSourceQueryAsksForThePhotometry(t *testing.T) {
	t.Parallel()

	for _, r := range []Release{DR3, DR4} {
		for _, want := range []string{
			"g.source_id AS source_id", "g.pmra_pmdec_corr AS pmra_pmdec_corr",
			"g.phot_g_mean_mag AS phot_g_mean_mag", "g.bp_rp AS bp_rp",
		} {
			if !strings.Contains(r.columns(), want) {
				t.Errorf("%v's columns lack %q: %s", r, want, r.columns())
			}
		}
	}
}

// TestDR4IdentifiersNameTheBrightStars: Alioth's DR3 designation reaches its
// gaia_source source through ESA's cross-match, and the source takes its
// bright-star solution; asked by its solution's own ID too, Alioth comes
// once. Vega is named by its solution's ID, and Suhail by the ID of the
// source it was matched to, which gaia_source does not hold. Wezen, not
// asked, is not returned.
func TestDR4IdentifiersNameTheBrightStars(t *testing.T) {
	brightArchive(t, brightTable, func(q string) string {
		if strings.Contains(q, "dr3_neighbourhood") {
			return dr4Header + ",dr3_source_id,dr3_probable_match\n" + dr4Alioth + ",1576683529448755328,1\n"
		}

		return dr4Header + "\n"
	})

	prov, err := New("", WithRelease(DR4))
	testutil.AssertNoError(t, err)

	ids := []resolve.Identifier{
		{Namespace: "gaia", Release: "DR3", Value: "1576683529448755328"},
		{Namespace: "gaia", Release: "DR4", Value: "1576683546628612864"},
		{Namespace: "gaia", Release: "DR4", Value: "2097893839636294656"},
		{Namespace: "gaia", Release: "DR4", Value: "5427200291047985408"},
	}

	got, err := resolve.Drain(prov.ResolveIdentifiers(context.Background(), ids), 0)
	testutil.AssertNoError(t, err)

	byID := make(map[string]resolve.Target, len(got))
	for _, tgt := range got {
		byID[tgt.ID] = tgt
	}

	if len(got) != 3 || len(byID) != 3 {
		t.Fatalf("got %d targets, want Alioth, Vega and Suhail once each: %+v", len(got), got)
	}

	alioth, ok := byID["1576683529448755328"]
	if !ok {
		t.Fatalf("no Alioth in %+v", got)
	}

	testutil.AssertNear(t, "Alioth's parallax", alioth.Parallax.Arcseconds(), 37.95471854874592e-3, 1e-15)
	testutil.AssertNear(t, "Alioth's RA", alioth.Coord.RA().Degrees(), 193.5082639096667, 1e-12)

	if want := []string{"Gaia DR3 1576683529448755328", "Gaia DR4 1576683546628612864"}; !slices.Equal(alioth.Aliases, want) {
		t.Errorf("Alioth's aliases %v, want %v", alioth.Aliases, want)
	}

	wantV, _ := magnitude.GaiaDR4ToJohnsonV(1.9998215, 0.3349291)
	if !alioth.HasVMag || math.Abs(alioth.VMag-wantV) > 1e-6 {
		t.Errorf("Alioth's V = %v (has %v), want %v", alioth.VMag, alioth.HasVMag, wantV)
	}

	if _, ok := byID["2097893839636294656"]; !ok {
		t.Errorf("no Vega in %+v", got)
	}

	suhail, ok := byID["5427200308214266880"]
	if !ok {
		t.Fatalf("no Suhail in %+v", got)
	}

	if want := []string{"Gaia DR4 5427200291047985408"}; !slices.Equal(suhail.Aliases, want) {
		t.Errorf("Suhail's aliases %v, want %v", suhail.Aliases, want)
	}
}

// TestDR4FailsWhenTheBrightStarsCannotBeRead: without the bright stars an
// answer is not DR4's, so an archive that will not serve their table fails
// the call before any source is returned.
func TestDR4FailsWhenTheBrightStarsCannotBeRead(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil || strings.Contains(r.PostFormValue("QUERY"), "bright_source_astrometry") {
			http.Error(w, "Unknown table", http.StatusBadRequest)
			return
		}

		_, _ = fmt.Fprint(w, dr4Header+"\n"+dr4Wezen+"\n")
	}))
	defer server.Close()

	redirect(t, server.URL)

	prov, err := New("", WithRelease(DR4))
	testutil.AssertNoError(t, err)

	wezen := coord.NewICRS(angle.Deg(107.09783307837613), angle.Deg(-26.393180703674915))

	for name, seq := range map[string]resolve.SeqIterator[resolve.Target]{
		"ConeSearch": prov.ConeSearch(context.Background(), resolve.ConeRequest{Center: wezen, Radius: angle.Arcsec(10), Limit: 5}),
		"ResolveIdentifiers": prov.ResolveIdentifiers(context.Background(),
			[]resolve.Identifier{{Namespace: "gaia", Release: "DR4", Value: "5611037089022251776"}}),
	} {
		var (
			sources int
			failure error
		)

		for _, err := range seq {
			if err != nil {
				failure = err
				break
			}

			sources++
		}

		if failure == nil || sources != 0 {
			t.Errorf("%s: %d sources, error %v; want an error and nothing before it", name, sources, failure)
		}
	}
}

// TestADR4ConeTheArchiveCutStillSaysSo: the bright stars join an answer the
// archive cut, and the cut is still reported, after the sources.
func TestADR4ConeTheArchiveCutStillSaysSo(t *testing.T) {
	brightArchive(t, brightHeader+"\n"+brightVega+"\n", func(string) string {
		return `<?xml version="1.0"?>
<VOTABLE version="1.4"><RESOURCE type="results">
<TABLE><FIELD name="source_id" datatype="long"/><FIELD name="ra" datatype="double"/><FIELD name="dec" datatype="double"/>
<DATA><TABLEDATA>
<TR><TD>101</TD><TD>279.23599123471604</TD><TD>38.785913721366524</TD></TR>
<TR><TD>102</TD><TD>279.23599123471604</TD><TD>38.78674705469986</TD></TR>
</TABLEDATA></DATA></TABLE>
<INFO name="QUERY_STATUS" value="OVERFLOW"/>
</RESOURCE></VOTABLE>`
	})

	prov, err := New("", WithRelease(DR4))
	testutil.AssertNoError(t, err)

	var (
		ids  []string
		cuts int
	)

	for tgt, err := range prov.ConeSearch(context.Background(), resolve.ConeRequest{Center: vega, Radius: angle.Arcsec(10), Limit: 5}) {
		if errors.Is(err, resolve.ErrTruncated) {
			cuts++
			continue
		}

		if err != nil {
			t.Errorf("ConeSearch: %v", err)
			continue
		}

		if cuts != 0 {
			t.Errorf("source %s after the cut was reported", tgt.ID)
		}

		ids = append(ids, tgt.ID)
	}

	if want := []string{"2097893839636294656", "101", "102"}; !slices.Equal(ids, want) {
		t.Errorf("got %v, want %v", ids, want)
	}

	if cuts != 1 {
		t.Errorf("the cut was reported %d times, want once", cuts)
	}
}

// TestTakingABrightSolutionLeavesTheCachedAnswerAlone: a target from the
// cache shares its aliases' storage with the cached answer, so taking a
// solution's designation must not write into it.
func TestTakingABrightSolutionLeavesTheCachedAnswerAlone(t *testing.T) {
	t.Parallel()

	aliases := make([]string, 1, 4)
	aliases[0] = "Gaia DR3 1"

	cached := resolve.Target{ID: "2", Designation: "Gaia DR4 2", Aliases: aliases}

	first := withAstrometry(cached, resolve.Target{Designation: "Gaia DR4 3"})
	second := withAstrometry(cached, resolve.Target{Designation: "Gaia DR4 4"})

	if want := []string{"Gaia DR3 1", "Gaia DR4 3"}; !slices.Equal(first.Aliases, want) {
		t.Errorf("first: aliases %v, want %v", first.Aliases, want)
	}

	if want := []string{"Gaia DR3 1", "Gaia DR4 4"}; !slices.Equal(second.Aliases, want) {
		t.Errorf("second: aliases %v, want %v", second.Aliases, want)
	}

	if !slices.Equal(cached.Aliases, []string{"Gaia DR3 1"}) {
		t.Errorf("the cached target's aliases became %v", cached.Aliases)
	}
}

// TestABrightSolutionIsWholeAndLinear: a source takes a solution's epoch
// with its position, and its linear model: a gaia_source row fitted with a
// binary-star model no longer names one once a bright-star solution places
// it. DR4's rows all hold at J2017.5, so only a made-up pair tells the
// epochs apart.
func TestABrightSolutionIsWholeAndLinear(t *testing.T) {
	t.Parallel()

	source := resolve.Target{ID: "2", Designation: "Gaia DR4 2", Epoch: julianEpoch(2016.0), AstrometryModel: "nss_two_body_orbit"}
	solution := resolve.Target{Designation: "Gaia DR4 3", Epoch: julianEpoch(2017.5)}

	got := withAstrometry(source, solution)

	if jd := got.Epoch.TCB().JD(); math.Abs(jd-j2017p5) > 1e-9 {
		t.Errorf("epoch JD %.6f (TCB), want the solution's J2017.5", jd)
	}

	testutil.AssertEqual(t, "AstrometryModel", got.AstrometryModel, "")
}

// TestABrightSolutionNamesTheSourceItWasMatchedTo: matched_source_id becomes
// an alias in the release's own scheme. 0, which names no source, and a
// value that is not a source ID do not.
func TestABrightSolutionNamesTheSourceItWasMatchedTo(t *testing.T) {
	t.Parallel()

	for m, want := range map[string][]string{
		"5611037089022251776": {"Gaia DR4 5611037089022251776"},
		"007":                 {"Gaia DR4 7"},
		"0":                   nil,
		"":                    nil,
		"-1":                  nil,
		"1e3":                 nil,
		"NaN":                 nil,
	} {
		targets, _, err := parseResult(strings.NewReader("source_id,ra,dec,matched_source_id\n1,10,20,"+m+"\n"), DR4)
		testutil.AssertNoError(t, err)

		if len(targets) != 1 || !slices.Equal(targets[0].Aliases, want) {
			t.Errorf("matched_source_id %q: got %+v, want aliases %v", m, targets, want)
		}
	}
}

// TestADR4AnswerPassesOnTheArchivesRefusal: the bright stars read, an
// archive that refuses the gaia_source query fails the call with its own
// refusal, and no source comes before it.
func TestADR4AnswerPassesOnTheArchivesRefusal(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err == nil && strings.Contains(r.PostFormValue("QUERY"), "bright_source_astrometry") {
			_, _ = fmt.Fprint(w, brightTable)
			return
		}

		http.Error(w, "Unknown column", http.StatusBadRequest)
	}))
	defer server.Close()

	redirect(t, server.URL)

	prov, err := New("", WithRelease(DR4))
	testutil.AssertNoError(t, err)

	for name, seq := range map[string]resolve.SeqIterator[resolve.Target]{
		"ConeSearch": prov.ConeSearch(context.Background(), resolve.ConeRequest{Center: vega, Radius: angle.Arcsec(10), Limit: 5}),
		"ResolveIdentifiers": prov.ResolveIdentifiers(context.Background(),
			[]resolve.Identifier{{Namespace: "gaia", Release: "DR4", Value: "2097893839636294656"}}),
	} {
		var (
			sources int
			failure error
		)

		for _, err := range seq {
			if err != nil {
				failure = err
				break
			}

			sources++
		}

		var refusal *remote.HTTPError
		if !errors.As(failure, &refusal) || refusal.StatusCode != http.StatusBadRequest || sources != 0 {
			t.Errorf("%s: %d sources, error %v; want the archive's 400 and nothing before it", name, sources, failure)
		}
	}
}

// TestADR4AnswerStopsWhenItsCallerDoes: a caller that stops ranging over an
// answer is yielded nothing more, wherever it stops: among the sources the
// archive returned, among the bright stars added after them, or in a cone
// ordered by separation. Yielding again would panic.
func TestADR4AnswerStopsWhenItsCallerDoes(t *testing.T) {
	brightArchive(t, brightTable, func(q string) string {
		if strings.Contains(q, "CONTAINS") {
			return nearVega
		}

		return dr4Header + "\n" + dr4Alioth + "\n"
	})

	prov, err := New("", WithRelease(DR4))
	testutil.AssertNoError(t, err)

	// Alioth's source, which the archive returns, then Vega's and Suhail's
	// solutions, which no source took.
	ids := []resolve.Identifier{
		{Namespace: "gaia", Release: "DR4", Value: "1576683529448755328"},
		{Namespace: "gaia", Release: "DR4", Value: "2097893839636294656"},
		{Namespace: "gaia", Release: "DR4", Value: "5427200291047985408"},
	}

	for name, c := range map[string]struct {
		seq  func() resolve.SeqIterator[resolve.Target]
		stop int
	}{
		"ResolveIdentifiers, at the archive's source": {
			func() resolve.SeqIterator[resolve.Target] { return prov.ResolveIdentifiers(context.Background(), ids) }, 1,
		},
		"ResolveIdentifiers, at a bright star": {
			func() resolve.SeqIterator[resolve.Target] { return prov.ResolveIdentifiers(context.Background(), ids) }, 2,
		},
		"ConeSearch, at the nearest": {
			func() resolve.SeqIterator[resolve.Target] {
				return prov.ConeSearch(context.Background(), resolve.ConeRequest{Center: vega, Radius: angle.Arcsec(10), Limit: 5})
			}, 1,
		},
	} {
		yielded := 0

		for _, err := range c.seq() {
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}

			yielded++
			if yielded == c.stop {
				break
			}
		}

		if yielded != c.stop {
			t.Errorf("%s: %d yielded, want %d before the caller stopped", name, yielded, c.stop)
		}
	}
}
