package catalog

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/catalog/gaia"
	"github.com/TuSKan/astrogo/catalog/resolve"
	"github.com/TuSKan/astrogo/internal/testutil"
	"github.com/TuSKan/astrogo/remote"
)

var errSlow = errors.New("simulated timeout")

// failingBridge is a provider bridged in by identifier and by position. For an
// object that asks for ends any of its identifiers with, or for any when ends
// is empty, it yields first and then fails with err.
type failingBridge struct {
	err   error
	ends  string
	first []Target
}

func (*failingBridge) Capabilities() []resolve.Capability { return nil }

func (b *failingBridge) ResolveIdentifiers(_ context.Context, ids []resolve.Identifier) resolve.SeqIterator[Target] {
	fails := false
	for _, id := range ids {
		fails = fails || strings.HasSuffix(id.Value, b.ends)
	}

	return b.answer(fails)
}

func (b *failingBridge) ConeSearch(context.Context, resolve.ConeRequest) resolve.SeqIterator[Target] {
	return b.answer(true)
}

func (b *failingBridge) answer(fails bool) resolve.SeqIterator[Target] {
	return func(yield func(Target, error) bool) {
		if !fails {
			return
		}

		for _, t := range b.first {
			if !yield(t, nil) {
				return
			}
		}

		yield(Target{}, b.err)
	}
}

// named is a provider that answers query with t.
func named(name, query string, t Target) *mockProvider {
	return &mockProvider{name: name, targets: map[string]Target{resolve.Normalize(query): t}}
}

// withGaia is a Resolver over providers and a "gaia" that resolves no names
// and answers identifiers with b.
func withGaia(b *failingBridge, providers ...resolve.Provider) *Resolver {
	r := resolverOf(0, append(providers, &mockProvider{name: "gaia", failWith: resolve.ErrUnsupported}))
	r.idResolvers = []idProvider{{name: "gaia", ir: b}}

	return r
}

// TestABridgedCatalogThatCannotAnswerIsReported: Gaia resolves no names, and
// is asked for the star another catalog found. Its failure was dropped, so a
// star without its Gaia record looked like one Gaia does not hold (#1390).
// Resolve now fails with it, and Search says so beside the match.
func TestABridgedCatalogThatCannotAnswerIsReported(t *testing.T) {
	t.Parallel()

	simbad := named("simbad", barnardSimbad.Name, barnardSimbad)

	byPosition := resolverOf(angle.Arcsec(1), []resolve.Provider{simbad, &mockProvider{name: "gaia", failWith: resolve.ErrUnsupported}},
		coneProvider{name: "gaia", cs: &failingBridge{err: errOutage}})

	for how, r := range map[string]*Resolver{
		"by identifier": withGaia(&failingBridge{err: errOutage}, simbad),
		"by position":   byPosition,
		"cut short":     withGaia(&failingBridge{err: errOutage, first: []Target{barnardDR3}}, simbad),
	} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()

			got, err := r.Resolve(t.Context(), barnardSimbad.Name)
			if !errors.Is(err, errOutage) || errors.Is(err, ErrNotFound) || errors.Is(err, ErrIncomplete) {
				t.Errorf("Resolve: %v, want the outage", err)
			}

			if !reflect.DeepEqual(got, Target{}) {
				t.Errorf("Resolve returned %q beside the error, want no target", got.ID)
			}

			if err != nil && !strings.Contains(err.Error(), "gaia: "+errOutage.Error()) {
				t.Errorf("Resolve: %q does not name the catalog", err)
			}

			matches, err := r.Search(t.Context(), barnardSimbad.Name)
			if len(matches) != 1 || matches[0].ID != barnardSimbad.ID {
				t.Errorf("Search found %d matches, want SIMBAD's star", len(matches))
			}

			if !errors.Is(err, ErrIncomplete) || !errors.Is(err, errOutage) {
				t.Fatalf("Search: %v, want ErrIncomplete and the outage", err)
			}

			if !strings.Contains(err.Error(), "1 of 2 catalogs") {
				t.Errorf("Search: %q does not count the catalog", err)
			}
		})
	}
}

// TestResolveFailsForAnObjectOnlySearchFinds: a name no catalog resolves is
// searched for, and what the search finds is held to the same rule.
func TestResolveFailsForAnObjectOnlySearchFinds(t *testing.T) {
	t.Parallel()

	r := withGaia(&failingBridge{err: errOutage}, searchOnly{named("simbad", barnardSimbad.Name, barnardSimbad)})

	if got, err := r.Resolve(t.Context(), barnardSimbad.Name); !errors.Is(err, errOutage) || errors.Is(err, ErrIncomplete) || got.ID != "" {
		t.Errorf("Resolve = %q, %v; want the outage", got.ID, err)
	}
}

// TestAnotherCatalogsAnswerExcusesNoOutage: each catalog bridged in is asked
// for its own record, and each one that cannot answer is named.
func TestAnotherCatalogsAnswerExcusesNoOutage(t *testing.T) {
	t.Parallel()

	r := resolverOf(angle.Arcsec(1), []resolve.Provider{named("simbad", barnardSimbad.Name, barnardSimbad)},
		coneProvider{name: "vizier", cs: &failingBridge{err: errSlow}})
	r.idResolvers = []idProvider{{name: "gaia", ir: &mockIDResolver{targets: []Target{barnardDR3}}}}

	if _, err := r.Resolve(t.Context(), barnardSimbad.Name); !errors.Is(err, errSlow) {
		t.Errorf("Gaia answers: Resolve: %v, want VizieR's failure", err)
	}

	r.idResolvers[0].ir = &failingBridge{err: errOutage}
	if _, err := r.Resolve(t.Context(), barnardSimbad.Name); !errors.Is(err, errOutage) || !errors.Is(err, errSlow) {
		t.Errorf("neither answers: Resolve: %v, want both failures", err)
	}
}

// TestSearchKeepsWhatACutAnswerGave: a catalog that fails after its first
// record has given that one, which the match beside the error keeps.
func TestSearchKeepsWhatACutAnswerGave(t *testing.T) {
	t.Parallel()

	r := withGaia(&failingBridge{err: errOutage, first: []Target{barnardDR3}}, named("simbad", barnardSimbad.Name, barnardSimbad))

	got, err := r.Search(t.Context(), barnardSimbad.Name)
	if len(got) != 1 || got[0].Provenance["Parallax"] != "gaia" || !errors.Is(err, ErrIncomplete) {
		t.Errorf("Search = %d matches, %v; want one with Gaia's parallax, and ErrIncomplete", len(got), err)
	}
}

// looseMatch is a provider that resolves no name, and finds found by any search.
type looseMatch struct {
	*mockProvider

	found Target
}

func (looseMatch) Resolve(context.Context, string) (Target, error) {
	return Target{}, resolve.ErrNotFound
}

func (m looseMatch) Search(context.Context, string) ([]Target, error) { return []Target{m.found}, nil }

// TestAFailureStaysWithItsObject: of two objects, the outage of the one that
// Resolve returns fails the call, and the outage of the other does not,
// also when their order is the search's ranking and not the registration.
func TestAFailureStaysWithItsObject(t *testing.T) {
	t.Parallel()

	star := Target{ID: "HIP 87937", Name: "star"}
	other := Target{ID: "HIP 71683", Name: "star two"}

	for how, providers := range map[string][]resolve.Provider{
		"resolved": {named("simbad", "star", star), named("sbdb", "star", other)},
		"searched": {looseMatch{&mockProvider{name: "simbad"}, other}, looseMatch{&mockProvider{name: "sbdb"}, star}},
	} {
		if got, err := withGaia(&failingBridge{err: errOutage, ends: "87937"}, providers...).Resolve(t.Context(), "star"); !errors.Is(err, errOutage) {
			t.Errorf("%s, Gaia out for the star: Resolve = %q, %v; want the outage", how, got.ID, err)
		}

		if got, err := withGaia(&failingBridge{err: errOutage, ends: "71683"}, providers...).Resolve(t.Context(), "star"); err != nil || got.ID != star.ID {
			t.Errorf("%s, Gaia out for the other: Resolve = %q, %v; want the star", how, got.ID, err)
		}
	}
}

// unresolving is a provider that finds nothing: its name lookup ends with
// lookup, or with a no when that is nil, and its search with search.
type unresolving struct {
	*mockProvider

	lookup, search error
}

func (p unresolving) Resolve(context.Context, string) (Target, error) {
	if p.lookup != nil {
		return Target{}, p.lookup
	}

	return Target{}, resolve.ErrNotFound
}

func (p unresolving) Search(context.Context, string) ([]Target, error) { return nil, p.search }

// TestALooseMatchNeedsEveryAnswer: while SIMBAD was out, or once the caller's
// deadline had cut it off, a search of OpenNGC for the star Merope found the
// Merope Nebula, and Resolve returned that with no error.
func TestALooseMatchNeedsEveryAnswer(t *testing.T) {
	t.Parallel()

	nebula := looseMatch{&mockProvider{name: "openngc"}, Target{ID: "NGC1435", Name: "Merope Nebula"}}

	several := unresolving{mockProvider: &mockProvider{name: "sbdb"}, lookup: resolve.ErrAmbiguous, search: resolve.ErrAmbiguous}

	for why, simbad := range map[string]unresolving{
		"its lookup fails":                  {lookup: errOutage},
		"its search fails":                  {search: errOutage},
		"the call ends in it":               {lookup: context.Canceled, search: context.Canceled},
		"the call ends in its search":       {search: context.DeadlineExceeded},
		"its answer is cut short":           {lookup: resolve.ErrTruncated, search: resolve.ErrTruncated},
		"its search fails after its lookup": {lookup: resolve.ErrAmbiguous, search: errOutage},
	} {
		simbad.mockProvider = &mockProvider{name: "simbad"}

		// Neither a name that is the query itself, nor another catalog that
		// finds several objects, before or after, excuses the outage.
		for beside, providers := range map[string][]resolve.Provider{
			"alone":                     {nebula, simbad},
			"before an ambiguous name":  {nebula, simbad, several},
			"after an ambiguous name":   {nebula, several, simbad},
			"beside a match named that": {looseMatch{&mockProvider{name: "openngc"}, Target{ID: "NGC1435", Name: "Merope"}}, simbad},
		} {
			got, err := resolverOf(0, providers).Resolve(t.Context(), "Merope")
			if got.ID != "" || errors.Is(err, ErrNotFound) {
				t.Errorf("%s, %s: Resolve = %q, %v; want an error", why, beside, got.ID, err)
			}

			for _, want := range []error{simbad.lookup, simbad.search} {
				if want != nil && !errors.Is(err, want) {
					t.Errorf("%s, %s: Resolve: %v, want %v", why, beside, err, want)
				}
			}
		}
	}

	for why, answered := range map[string]unresolving{
		"it holds no such object": {},
		"several objects match":   {lookup: resolve.ErrAmbiguous, search: resolve.ErrAmbiguous},
	} {
		answered.mockProvider = &mockProvider{name: "sbdb"}

		if got, err := resolverOf(0, []resolve.Provider{nebula, answered}).Resolve(t.Context(), "Merope"); err != nil || got.ID != "NGC1435" {
			t.Errorf("%s: Resolve = %q, %v; want the match", why, got.ID, err)
		}
	}
}

// searchedFor is a provider that resolves no name, for the reason lookup, and
// counts the searches it is asked for.
type searchedFor struct {
	unresolving

	searches *atomic.Int32
}

func (p searchedFor) Search(ctx context.Context, query string) ([]Target, error) {
	p.searches.Add(1)

	return p.unresolving.Search(ctx, query)
}

// TestNothingIsSearchedForPastAnOutage: whatever a search finds is not returned
// once a catalog could not say whether it holds the name, so none is asked to
// search. MAST takes 12 seconds to say that it cannot reach SIMBAD.
func TestNothingIsSearchedForPastAnOutage(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		why    string
		lookup error
		want   int32
	}{
		{"an outage", errOutage, 0},
		{"several objects", resolve.ErrAmbiguous, 1},
		{"no such object", nil, 1},
	} {
		var searches atomic.Int32

		// The one that answered is not asked again either.
		r := resolverOf(0, []resolve.Provider{
			searchedFor{unresolving{mockProvider: &mockProvider{name: "mast"}, lookup: tc.lookup}, &searches},
			looseMatch{&mockProvider{name: "openngc"}, Target{ID: "NGC1435", Name: "Merope Nebula"}},
			searchedFor{unresolving{mockProvider: &mockProvider{name: "sbdb"}}, &searches},
		})

		if got, err := r.Resolve(t.Context(), "Merope"); (tc.want == 0) != errors.Is(err, errOutage) || (tc.want == 0) != (got.ID == "") {
			t.Errorf("%s: Resolve = %q, %v", tc.why, got.ID, err)
		}

		if n := searches.Load(); n != 2*tc.want {
			t.Errorf("%s: two catalogs were asked for %d searches, want %d", tc.why, n, 2*tc.want)
		}
	}
}

// TestAnAmbiguousNameIsNotAnUnknownOne: with no match to return, that one
// catalog finds several objects of the name is the answer, and not that none
// holds it.
func TestAnAmbiguousNameIsNotAnUnknownOne(t *testing.T) {
	t.Parallel()

	r := resolverOf(0, []resolve.Provider{
		unresolving{mockProvider: &mockProvider{name: "openngc"}},
		unresolving{mockProvider: &mockProvider{name: "sbdb"}, lookup: resolve.ErrAmbiguous, search: resolve.ErrAmbiguous},
	})

	if _, err := r.Resolve(t.Context(), "Halley"); !errors.Is(err, ErrAmbiguous) || errors.Is(err, ErrNotFound) {
		t.Errorf("Resolve: %v, want ErrAmbiguous", err)
	}
}

// TestANameLookupThatFailedIsReported: a search that finds nothing does not
// answer for the name lookup that failed before it.
func TestANameLookupThatFailedIsReported(t *testing.T) {
	t.Parallel()

	r := resolverOf(0, []resolve.Provider{unresolving{mockProvider: &mockProvider{name: "simbad"}, lookup: errOutage}})

	if _, err := r.Resolve(t.Context(), "Merope"); !errors.Is(err, errOutage) || errors.Is(err, ErrNotFound) {
		t.Errorf("Resolve: %v, want the outage", err)
	}
}

// TestResolveReportsASearchThatFailed: a catalog that resolves no such name but
// could not be searched for it has not said that it holds no such object.
func TestResolveReportsASearchThatFailed(t *testing.T) {
	t.Parallel()

	r := resolverOf(0, []resolve.Provider{searchOnly{&mockProvider{name: "simbad", failWith: errOutage}}})

	if _, err := r.Resolve(t.Context(), "barnard"); !errors.Is(err, errOutage) || errors.Is(err, ErrNotFound) {
		t.Errorf("Resolve: %v, want the outage", err)
	}
}

// TestLimitBoundsSearchAlone: Limit is how many results Search returns, so a
// Resolver that returns none still resolves a name that only a search finds.
func TestLimitBoundsSearchAlone(t *testing.T) {
	t.Parallel()

	r := resolverOf(0, []resolve.Provider{searchOnly{named("simbad", barnardSimbad.Name, barnardSimbad)}}).Limit(0)

	if got, err := r.Search(t.Context(), barnardSimbad.Name); len(got) != 0 || err != nil {
		t.Errorf("Search = %d matches, %v; want none", len(got), err)
	}

	if got, err := r.Resolve(t.Context(), barnardSimbad.Name); got.ID != barnardSimbad.ID || err != nil {
		t.Errorf("Resolve = %q, %v; want the star", got.ID, err)
	}
}

// searchOnly is a provider that finds its targets by Search and resolves none.
type searchOnly struct{ *mockProvider }

func (searchOnly) Resolve(context.Context, string) (Target, error) {
	return Target{}, resolve.ErrNotFound
}

// TestResolveNeedsOnlyTheCatalogsItAsked: a catalog that is down fails
// nothing when it was not asked about the object returned, or when it answered
// that it holds none.
func TestResolveNeedsOnlyTheCatalogsItAsked(t *testing.T) {
	t.Parallel()

	star := Target{ID: "HIP 87937", Name: "star"}
	other := Target{ID: "HIP 71683", Name: "star"}
	unnumbered := Target{Name: "star"}

	for _, c := range []struct {
		why string
		r   *Resolver
		id  string
	}{
		{"nothing to ask it about", withGaia(&failingBridge{err: errOutage}, named("simbad", "star", unnumbered)), unnumbered.ID},
		{"the outage is of another object", withGaia(&failingBridge{err: errOutage, ends: "71683"}, named("simbad", "star", star), named("sbdb", "star", other)), star.ID},
		{"it holds no such object", withGaia(&failingBridge{err: resolve.ErrNotFound}, named("simbad", "star", star)), star.ID},
		{"it does not answer such a question", withGaia(&failingBridge{err: resolve.ErrUnsupported}, named("simbad", "star", star)), star.ID},
	} {
		if got, err := c.r.Resolve(t.Context(), "star"); err != nil || got.ID != c.id {
			t.Errorf("%s: Resolve = %q, %v; want %q", c.why, got.ID, err, c.id)
		}
	}
}

// TestSearchReportsOnlyWhatItsMatchesLack: a match past the limit is not
// returned, so a catalog that failed for that one alone leaves nothing out.
func TestSearchReportsOnlyWhatItsMatchesLack(t *testing.T) {
	t.Parallel()

	first := named("simbad", "star", Target{ID: "HIP 87937", Name: "star"})
	second := named("sbdb", "star", Target{ID: "HIP 71683", Name: "star"})
	r := withGaia(&failingBridge{err: errOutage, ends: "71683"}, first, second)

	if got, err := r.Search(t.Context(), "star"); len(got) != 2 || !errors.Is(err, ErrIncomplete) {
		t.Fatalf("Search = %d matches, %v; want both and ErrIncomplete", len(got), err)
	}

	// Asked for each match, it is still one catalog.
	r.idResolvers[0].ir = &failingBridge{err: errOutage}
	if _, err := r.Search(t.Context(), "star"); err == nil || !strings.Contains(err.Error(), "1 of 3 catalogs") {
		t.Errorf("Search: %v, want one catalog of three", err)
	}

	r.idResolvers[0].ir = &failingBridge{err: errOutage, ends: "71683"}
	if got, err := r.Limit(1).Search(t.Context(), "star"); len(got) != 1 || got[0].ID != "HIP 87937" || err != nil {
		t.Errorf("Search for one = %v, %v; want the first match and no error", got, err)
	}
}

// TestFailuresGiveEachReasonOnce: an outage met for each of ten matches is one
// line of the error and one catalog, while a second reason is kept, so a
// caller who canceled still finds it behind an earlier outage.
func TestFailuresGiveEachReasonOnce(t *testing.T) {
	t.Parallel()

	fs := failures{{"gaia", errOutage}, {"vizier", errOutage}, {"gaia", errOutage}, {"gaia", errSlow}}

	if got, want := fs.err().Error(), "gaia: "+errOutage.Error()+"\nvizier: "+errOutage.Error()+"\ngaia: "+errSlow.Error(); got != want {
		t.Errorf("err = %q, want %q", got, want)
	}

	if !errors.Is(fs.err(), errSlow) {
		t.Error("the second reason is lost")
	}

	if n := fs.providers(); n != 2 {
		t.Errorf("providers = %d, want 2", n)
	}
}

// TestResolveReportsAnAnswerCutShort: a call that ends while a bridged catalog
// is asked, or a catalog that sends only part of its answer, is not taken for
// that catalog's no.
func TestResolveReportsAnAnswerCutShort(t *testing.T) {
	t.Parallel()

	for _, cut := range []error{context.Canceled, context.DeadlineExceeded, resolve.ErrTruncated} {
		r := withGaia(&failingBridge{err: cut}, named("simbad", barnardSimbad.Name, barnardSimbad))

		if _, err := r.Resolve(t.Context(), barnardSimbad.Name); !errors.Is(err, cut) {
			t.Errorf("Resolve: %v, want %v", err, cut)
		}
	}
}

// TestNewResolverReportsASourceItCannotBuild: a source NewProvider refuses was
// left out without a word, so a Resolver of it alone answered that every
// catalog was asked and none held the object.
func TestNewResolverReportsASourceItCannotBuild(t *testing.T) {
	t.Parallel()

	r := NewResolver(Source(99))

	if _, err := r.Resolve(t.Context(), "M31"); !errors.Is(err, ErrUnknownSource) || errors.Is(err, ErrNotFound) {
		t.Errorf("Resolve: %v, want ErrUnknownSource", err)
	}

	if _, err := r.Search(t.Context(), "M31"); !errors.Is(err, ErrUnknownSource) || !strings.Contains(err.Error(), "Source(99)") {
		t.Errorf("Search: %v, want ErrUnknownSource, naming the source", err)
	}

	// Nor is a match returned that the source it cannot build might better.
	r.providers = append(r.providers, looseMatch{&mockProvider{name: "openngc"}, Target{ID: "NGC1435", Name: "Merope Nebula"}})
	if got, err := r.Resolve(t.Context(), "Merope"); !errors.Is(err, ErrUnknownSource) || got.ID != "" {
		t.Errorf("beside a loose match: Resolve = %q, %v; want ErrUnknownSource", got.ID, err)
	}

	// Gaia resolves no names, so this name was asked of no catalog.
	if _, err := NewResolver(Gaia, Source(99)).Resolve(t.Context(), "M31"); !errors.Is(err, ErrUnknownSource) {
		t.Errorf("beside Gaia: Resolve: %v, want ErrUnknownSource", err)
	}
}

// TestAnEmptyAnswerIsNoAnswer runs the real Gaia provider against an archive
// that sends a 200 and nothing else, which was read as Gaia holding no such
// star.
func TestAnEmptyAnswerIsNoAnswer(t *testing.T) {
	t.Cleanup(remote.Capture().Restore)

	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(srv.Close)

	if err := remote.SetURL(gaia.DefaultEndpoint, srv.URL); err != nil {
		t.Fatal(err)
	}

	r := NewResolver(Gaia)
	r.providers = append(r.providers, named("simbad", barnardSimbad.Name, barnardSimbad))

	if got, err := r.Resolve(t.Context(), barnardSimbad.Name); err == nil || !strings.Contains(err.Error(), "gaia: ") || got.ID != "" {
		t.Errorf("Resolve = %q, %v; want an error naming Gaia", got.ID, err)
	}
}

// TestAGaiaOutageReachesTheCaller runs the real Gaia provider against an
// archive that answers every query with a 503. What Resolve returns is still
// remote's error, which a caller tells an outage by, and so do the live tests.
func TestAGaiaOutageReachesTheCaller(t *testing.T) {
	t.Cleanup(remote.Capture().Restore)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "down for maintenance", http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)

	if err := remote.SetURL(gaia.DefaultEndpoint, srv.URL); err != nil {
		t.Fatal(err)
	}

	r := NewResolver(Gaia)
	r.providers = append(r.providers, named("simbad", barnardSimbad.Name, barnardSimbad))

	_, err := r.Resolve(t.Context(), barnardSimbad.Name)
	if !errors.Is(err, remote.ErrRetriable) {
		t.Errorf("Resolve: %v, want remote.ErrRetriable", err)
	}

	if reason, outage := testutil.UpstreamFailure(err); !outage {
		t.Errorf("UpstreamFailure(%v) = %q, false; want an outage", err, reason)
	}
}
