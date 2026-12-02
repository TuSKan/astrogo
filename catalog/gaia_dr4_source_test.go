package catalog

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/catalog/resolve"
	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/internal/testutil"
)

// Barnard's star in both Gaia releases and in SIMBAD. The Gaia astrometry is
// as the archives answered (DR3 on 2026-11-18, DR4 from ARI Heidelberg on
// 2026-12-02); DR4 gave the star a new source_id, and ESA's DR3 cross-match
// pairs it with DR3's, which catalog/gaia carries as the DR4 row's alias.
// DR4's V is what its own relation gives from the row's photometry; DR3's
// differs from it only to show which row the merge took.
var (
	barnardSimbad = Target{
		ID: "NAME Barnard's star", Name: "Barnard's star", Kind: resolve.KindStar, HasCoord: true,
		Coord:   coord.NewICRS(angle.Deg(269.4520769586), angle.Deg(4.6933649666)),
		Epoch:   epoch.J2000(),
		Aliases: []string{"Gaia DR3 4472832130942575872"},
	}
	barnardDR3 = Target{
		ID: "4472832130942575872", Name: "Gaia DR3 4472832130942575872", Designation: "Gaia DR3 4472832130942575872",
		Kind: resolve.KindStar, HasCoord: true, Catalog: "Gaia DR3",
		Coord: coord.NewICRS(angle.Deg(269.44850252543836), angle.Deg(4.739420051112412)),
		PmRA:  mas(-801.5509783684709), PmDec: mas(10362.394206546573), Parallax: mas(546.9759),
		Epoch: epoch.FromJDParts(2451545.0, 16*365.25, epoch.TCB),
		VMag:  9.62, HasVMag: true,
		Aliases: []string{"HIP 87937", "TYC 425-2502-1"},
	}
	barnardDR4 = Target{
		ID: "4472832822427129472", Name: "Gaia DR4 4472832822427129472", Designation: "Gaia DR4 4472832822427129472",
		Kind: resolve.KindStar, HasCoord: true, Catalog: "Gaia DR4",
		Coord: coord.NewICRS(angle.Deg(269.448167362794), angle.Deg(4.743738144628498)),
		PmRA:  mas(-801.6573345440308), PmDec: mas(10364.291640282148), Parallax: mas(546.942835356706),
		Epoch: epoch.FromJDParts(2451545.0, 17.5*365.25, epoch.TCB),
		VMag:  9.578, HasVMag: true,
		Aliases: []string{"Gaia DR3 4472832130942575872"},
	}
)

// TestNewProviderNamesEachGaiaRelease: GaiaDR4 builds a provider of its own
// name, which resolves identifiers and searches cones as Gaia's does.
func TestNewProviderNamesEachGaiaRelease(t *testing.T) {
	t.Parallel()

	for src, want := range map[Source]string{Gaia: "gaia", GaiaDR4: "gaiadr4"} {
		p, err := NewProvider(src)
		testutil.AssertNoError(t, err)
		testutil.AssertEqual(t, "Name", p.Name(), want)

		if _, ok := p.(resolve.IdentifierResolver); !ok {
			t.Errorf("%s resolves no identifiers", want)
		}

		if _, ok := p.(resolve.ConeSearcher); !ok {
			t.Errorf("%s searches no cones", want)
		}
	}
}

// TestResolverMergesBothGaiaReleases: SIMBAD's "Gaia DR3" designation of
// Barnard's star brings in the star's row from each release, and the two are
// one target, joined by that designation. DR4's astrometry and V rank above
// DR3's, and the merged target carries both releases' designations.
func TestResolverMergesBothGaiaReleases(t *testing.T) {
	t.Parallel()

	dr3 := &mockIDResolver{targets: []Target{barnardDR3}}
	dr4 := &mockIDResolver{targets: []Target{barnardDR4}}

	r := resolverOf(0, []resolve.Provider{&mockProvider{name: "simbad", targets: map[string]Target{"barnard": barnardSimbad}}})
	r.idResolvers = []idProvider{{name: "gaia", ir: dr3}, {name: "gaiadr4", ir: dr4}}

	got, err := r.Resolve(context.Background(), "barnard")
	testutil.AssertNoError(t, err)

	if !got.Coord.Equal(barnardDR4.Coord) || !got.Epoch.Equal(barnardDR4.Epoch) {
		t.Errorf("Coord %v at %v, want DR4's %v at %v", got.Coord, got.Epoch, barnardDR4.Coord, barnardDR4.Epoch)
	}

	for _, field := range []string{"Coord", "Epoch", "PmRA", "Parallax", "VMag"} {
		if got.Provenance[field] != "gaiadr4" {
			t.Errorf("Provenance[%q] = %q, want gaiadr4", field, got.Provenance[field])
		}
	}

	for _, alias := range []string{"Gaia DR3 4472832130942575872", "Gaia DR4 4472832822427129472", "HIP 87937"} {
		if !slices.ContainsFunc(append([]string{got.Designation}, got.Aliases...), func(a string) bool {
			return resolve.Normalize(a) == resolve.Normalize(alias)
		}) {
			t.Errorf("merged target %q with aliases %v lacks %q", got.Designation, got.Aliases, alias)
		}
	}
}

// lateIDResolver answers as its mockIDResolver does, but only once first has
// answered and a moment more has passed, so the provider registered before
// first answers after it.
type lateIDResolver struct {
	mockIDResolver

	first <-chan struct{}
}

func (l *lateIDResolver) ResolveIdentifiers(ctx context.Context, ids []resolve.Identifier) resolve.SeqIterator[Target] {
	<-l.first
	time.Sleep(20 * time.Millisecond)

	return l.mockIDResolver.ResolveIdentifiers(ctx, ids)
}

// signalingIDResolver answers as its mockIDResolver does, and closes answered
// once it has.
type signalingIDResolver struct {
	mockIDResolver

	answered chan struct{}
}

func (s *signalingIDResolver) ResolveIdentifiers(ctx context.Context, ids []resolve.Identifier) resolve.SeqIterator[Target] {
	seq := s.mockIDResolver.ResolveIdentifiers(ctx, ids)

	return func(yield func(Target, error) bool) {
		seq(yield)
		close(s.answered)
	}
}

// TestBridgedAnswersMergeInRegistrationOrder: a merged target takes its
// designation from the first provider registered that has one, whichever
// answered first. DR3's provider is registered first and made to answer
// last, and the target is still DR3's by designation, carrying DR4's as an
// alias.
func TestBridgedAnswersMergeInRegistrationOrder(t *testing.T) {
	t.Parallel()

	dr4 := &signalingIDResolver{targets: []Target{barnardDR4}, answered: make(chan struct{})}
	dr3 := &lateIDResolver{targets: []Target{barnardDR3}, first: dr4.answered}

	r := resolverOf(0, []resolve.Provider{&mockProvider{name: "simbad", targets: map[string]Target{"barnard": barnardSimbad}}})
	r.idResolvers = []idProvider{{name: "gaia", ir: dr3}, {name: "gaiadr4", ir: dr4}}

	got, err := r.Resolve(context.Background(), "barnard")
	testutil.AssertNoError(t, err)

	if got.Designation != barnardDR3.Designation || got.Provenance["Designation"] != "gaia" {
		t.Errorf("Designation %q from %q, want DR3's, registered first", got.Designation, got.Provenance["Designation"])
	}

	if !slices.Contains(got.Aliases, barnardDR4.Designation) {
		t.Errorf("aliases %v lack DR4's designation", got.Aliases)
	}
}

// TestMergeGroupTakesDR3WhereDR4HasOnlyABinaryModel: DR4 outranks DR3, but a
// linear solution outranks a binary-star one, so a star DR4 fits with an
// orbit is placed for all time by its DR3 row.
func TestMergeGroupTakesDR3WhereDR4HasOnlyABinaryModel(t *testing.T) {
	t.Parallel()

	orbit := barnardDR4
	orbit.AstrometryModel = "nss_two_body_orbit"

	got := mergeGroup(group{candidates: []candidate{
		{provider: "gaiadr4", target: orbit},
		{provider: "gaia", target: barnardDR3},
	}})

	if !got.Coord.Equal(barnardDR3.Coord) || got.AstrometryModel != "" || got.Provenance["Coord"] != "gaia" {
		t.Errorf("Coord %v from %q with model %q, want DR3's linear %v", got.Coord, got.Provenance["Coord"], got.AstrometryModel, barnardDR3.Coord)
	}
}
