package catalog

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/catalog/gaia"
	"github.com/TuSKan/astrogo/catalog/horizons"
	"github.com/TuSKan/astrogo/catalog/internal/posmatch"
	"github.com/TuSKan/astrogo/catalog/mast"
	"github.com/TuSKan/astrogo/catalog/norad"
	"github.com/TuSKan/astrogo/catalog/openngc"
	"github.com/TuSKan/astrogo/catalog/resolve"
	"github.com/TuSKan/astrogo/catalog/sbdb"
	"github.com/TuSKan/astrogo/catalog/simbad"
	"github.com/TuSKan/astrogo/catalog/vizier"
	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/epoch"
)

// Source represents an astronomical data provider type.
type Source int

const (
	// OpenNGC is the embedded OpenNGC deep-sky catalog.
	OpenNGC Source = iota
	// SIMBAD is the CDS SIMBAD astronomical database.
	SIMBAD
	// MAST is the Mikulski Archive for Space Telescopes.
	MAST
	// JPL is the NASA JPL Horizons ephemeris service.
	JPL
	// SBDB is the NASA JPL Small-Body Database.
	SBDB
	// Gaia is the ESA Gaia DR3 catalog via TAP.
	Gaia
	// VizieR is the CDS VizieR catalog service.
	VizieR
	// NORAD is the NORAD space-track satellite catalog.
	NORAD
	// GaiaDR4 is the ESA Gaia DR4 catalog via TAP. Its records rank above
	// [Gaia]'s, DR3's, for a target's astrometry and V magnitude, and it
	// resolves a DR3 designation through ESA's DR3 cross-match, so the two
	// releases' records of one source are merged.
	GaiaDR4
)

// Sentinels, aliased from resolve rather than redeclared.
//
// That matters because [Provider] is itself an alias for [resolve.Provider],
// and that interface's documentation is written entirely in terms of
// resolve.ErrNotFound: a caller who reads the contract and follows it lands in
// their "the catalogs could not be reached" branch for an object that simply
// does not exist, unless the values are shared.
//
// Sharing them makes errors.Is true against either spelling.
var (
	// ErrNotFound is returned when no catalog provider can resolve a query.
	ErrNotFound = resolve.ErrNotFound
	// ErrAmbiguous is returned when a query matches multiple targets.
	ErrAmbiguous = resolve.ErrAmbiguous
	// ErrIncomplete is returned by [Resolver.Search] together with the matches
	// it found, when some catalogs could not answer. See
	// [resolve.ErrIncomplete].
	ErrIncomplete = resolve.ErrIncomplete
)

// Target and related types are re-exported from the resolve package.
type (
	// Target is a resolved astronomical target.
	Target = resolve.Target
	// Provider is a catalog data source.
	Provider = resolve.Provider
	// Kind is the classification of an astronomical object.
	Kind = resolve.Kind
	// ObjectRequest is a query for resolving objects.
	ObjectRequest = resolve.ObjectRequest
	// SeqIterator is a streaming result iterator.
	SeqIterator[T any] = resolve.SeqIterator[T]
)

// defaultCap is Search's default result-count ceiling — see Resolver.Limit.
const defaultCap = 10

type resolverConfig struct {
	resolution angle.Angle
	cap        int
}

// coneProvider pairs a resolve.ConeSearcher with the provider name
// (Provider.Name()) that produced it — ConeSearcher itself has no Name()
// method, so this is captured once at construction from the same
// concrete provider value that also satisfies Provider.
type coneProvider struct {
	name string
	cs   resolve.ConeSearcher
}

// idProvider pairs a resolve.IdentifierResolver with the name of the
// provider that is one, as coneProvider does a ConeSearcher.
type idProvider struct {
	name string
	ir   resolve.IdentifierResolver
}

// Resolver orchestrates multiple providers to find astronomical targets.
//
// Resolve and Search cross-match every provider's results for the same
// query — by shared alias/ID first, falling back to angular separation
// (after epoch-normalizing via proper motion) when alias sets don't
// overlap — and merge each group of matching Targets field-by-field from a
// provider-precedence table, rather than returning one provider's whole,
// possibly-incomplete record.
//
// Providers that resolve no names are bridged in after the cross-match, so
// their astrometry can participate. One that resolves identifiers, as Gaia
// does, is asked for the records each group's identifiers name: a SIMBAD
// star's "Gaia DR3 …" brings in its Gaia row, and so does its "HIP …" or
// "TYC …" through Gaia's own cross-match of those catalogs. One that searches cones, as
// Gaia and VizieR do, is searched within [Resolver.Resolution] of each
// group's position, when one is set. One that cannot answer is reported:
// Resolve fails, and Search returns [ErrIncomplete] beside its matches.
type Resolver struct {
	providers     []Provider
	coneSearchers []coneProvider
	idResolvers   []idProvider
	cfg           resolverConfig
}

// ErrUnknownSource is returned by NewProvider for a Source value with no
// registered provider.
var ErrUnknownSource = errors.New("catalog: unknown source")

// NewProvider constructs the single underlying provider for source — the
// same construction NewResolver uses internally for each of its sources,
// exposed directly so a caller needing one specific provider (rather than
// Resolver's cross-provider reconciliation) never has to import a
// catalog subpackage (catalog/simbad, catalog/openngc, ...) itself.
//
// The returned Provider is the base resolve.Provider interface; a caller
// needing a provider's narrower capabilities (resolve.BrightObjectSearcher,
// resolve.ConeSearcher, resolve.ObjectResolver, ...) type-asserts the
// result, the same way this package's own NewResolver detects ConeSearcher
// support internally.
func NewProvider(source Source) (Provider, error) {
	switch source {
	case OpenNGC:
		return openngc.New(), nil
	case SIMBAD:
		return simbad.New(), nil
	case MAST:
		return mast.New(), nil
	case JPL:
		return horizons.New(), nil
	case SBDB:
		return sbdb.New(), nil
	case Gaia:
		// The zero endpoint means the package's own default, so the choice of
		// archive stays in one place rather than being restated here.
		p, err := gaia.New("")
		if err != nil {
			return nil, fmt.Errorf("catalog: %w", err)
		}

		return p, nil
	case GaiaDR4:
		p, err := gaia.New("", gaia.WithRelease(gaia.DR4))
		if err != nil {
			return nil, fmt.Errorf("catalog: %w", err)
		}

		return p, nil
	case VizieR:
		return vizier.New(), nil
	case NORAD:
		return norad.New(), nil
	default:
		return nil, fmt.Errorf("%w: %d", ErrUnknownSource, source)
	}
}

// NewResolver instantiates remote and local catalog implementations
// securely for the given sources. Use Limit and Resolution on the returned
// Resolver to override their defaults: 10 results, and no resolution.
//
// A source [NewProvider] refuses is a catalog that cannot answer: Resolve and
// Search report its error as they do any other catalog's.
func NewResolver(sources ...Source) *Resolver {
	cfg := resolverConfig{cap: defaultCap}

	providers := make([]Provider, 0, len(sources))

	for _, src := range sources {
		p, err := NewProvider(src)
		if err != nil {
			p = refusedSource{src, err}
		}

		providers = append(providers, p)
	}

	var (
		coneSearchers []coneProvider
		idResolvers   []idProvider
	)

	for _, p := range providers {
		if cs, ok := p.(resolve.ConeSearcher); ok {
			coneSearchers = append(coneSearchers, coneProvider{name: p.Name(), cs: cs})
		}

		if ir, ok := p.(resolve.IdentifierResolver); ok {
			idResolvers = append(idResolvers, idProvider{name: p.Name(), ir: ir})
		}
	}

	return &Resolver{providers: providers, coneSearchers: coneSearchers, idResolvers: idResolvers, cfg: cfg}
}

// refusedSource is the provider of a source [NewProvider] refused: asked
// anything, it fails with the refusal.
type refusedSource struct {
	source Source
	err    error
}

func (s refusedSource) Name() string { return fmt.Sprintf("Source(%d)", int(s.source)) }

func (s refusedSource) Resolve(context.Context, string) (Target, error) { return Target{}, s.err }

func (s refusedSource) Search(context.Context, string) ([]Target, error) { return nil, s.err }

// Limit sets the maximum number of results Search returns (default 10) and
// returns r for chaining.
func (r *Resolver) Limit(n int) *Resolver {
	r.cfg.cap = n
	return r
}

// Resolution sets how far apart two records must be, compared at a common
// epoch, for them to be two objects, where either publishes no position
// error, and returns r for chaining. Two records sharing no identifier and
// closer together than sep are one object. It also bounds the cone searches
// the Resolver bridges providers in with.
//
// The default is none: zero, or anything below it, matches a record that
// publishes no position error by its identifiers alone, and makes no cone
// search. Two records that both publish one are compared by D² against
// their errors whatever the resolution, as [resolve.Association]'s D2
// describes. A record that matches two records of one provider, either way,
// is matched with neither.
//
// A compatible pair is joined however crowded its field: nothing weighs how
// likely an unrelated source is to fall that close. Where a provider answers
// with the true counterpart as well, the record matches two of that
// provider's records and is matched with neither. Where the counterpart is
// missing and exactly one unrelated record is compatible, the two are
// joined. At Gaia's average density, about 0.01 unrelated sources fall
// within 1″ of a position; in the most crowded fields Gaia resolves, the
// Galactic bulge and cluster cores at about a million sources per square
// degree, about a quarter do. The risk lies with faint targets with
// arcsecond position errors in such fields.
func (r *Resolver) Resolution(sep angle.Angle) *Resolver {
	r.cfg.resolution = sep
	return r
}

// candidate pairs a Target with the name of the provider (Provider.Name(),
// never Target.Catalog) that produced it.
type candidate struct {
	target   Target
	provider string
}

// failure is why a provider that was asked could not answer.
type failure struct {
	provider string
	err      error
}

// failed reports whether err means its provider could not answer. That it
// holds no such object, or does not answer such a question, is an answer.
func failed(err error) bool {
	return err != nil && !errors.Is(err, resolve.ErrNotFound) && !errors.Is(err, resolve.ErrUnsupported)
}

// failures are the reasons of the providers that could not answer. One may be
// here more than once, asked again or for another object.
type failures []failure

// err joins fs, each reason tagged by its provider's name and given once: an
// outage fails every request to a catalog alike.
func (fs failures) err() error {
	var errs []error

	given := make(map[string]bool, len(fs))

	for _, f := range fs {
		err := fmt.Errorf("%s: %w", f.provider, f.err)
		if !given[err.Error()] {
			given[err.Error()] = true

			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

// providers is how many providers fs are of.
func (fs failures) providers() int {
	names := make(map[string]bool, len(fs))
	for _, f := range fs {
		names[f.provider] = true
	}

	return len(names)
}

// silent reports whether any of fs is of a provider that gave no answer. One
// that finds several objects of a name has answered, if with none to return.
func (fs failures) silent() bool {
	return slices.ContainsFunc(fs, func(f failure) bool { return !errors.Is(f.err, resolve.ErrAmbiguous) })
}

// Resolve finds a single target matching the query, merged across every
// provider that resolves it directly.
//
// # What an error means here
//
// [ErrNotFound] means every provider was asked and answered no, and
// [ErrAmbiguous] alone that one of them found several objects of that name and
// chose none. Anything else means at least one could not answer. The returned
// error carries their reasons joined together, tagged by provider name.
//
// The distinction is the point: a pipeline resolving ten thousand names
// during an outage gets the outage, not ten thousand confident "no such
// object" answers.
//
// A provider that resolves the name wins outright: the failures of the others
// asked for that name are not reported, because the question was answered.
//
// A name that none resolves is searched for once every provider has answered,
// and the best match is returned only if each answers the search too. While
// SIMBAD is out, the best match for the star Merope is the Merope Nebula, so the
// outage is returned instead. A provider that finds several objects of that
// name, [ErrAmbiguous], has answered.
//
// The catalogs bridged in for the object found are another question. One of
// them that cannot answer, as Gaia during an outage, fails the call. A target
// without that catalog's record would look like one the catalog holds nothing
// about. [Resolver.Search] returns such a target, beside its error, and a
// Resolver built without that catalog does not ask for it.
//
// # Every provider is asked, all at once
//
// Merging is the point of this type, so there is no short-circuit: a hit from
// a local catalog does not mean SIMBAD has nothing to add to it, and
// stopping early would quietly turn Resolve into "ask whichever provider was
// registered first". The providers are queried concurrently instead, so the
// cost is the slowest one rather than the sum — see askAll.
//
// The order they were registered in still decides which of the objects they
// resolve comes back, unchanged by the concurrency.
func (r *Resolver) Resolve(ctx context.Context, query string) (Target, error) {
	q := resolve.Normalize(query)
	if q == "" {
		return Target{}, ErrNotFound
	}

	// Checked before any provider is consulted so a canceled caller gets
	// context.Canceled rather than whatever the first provider makes of it.
	if err := ctx.Err(); err != nil {
		return Target{}, fmt.Errorf("catalog: %w", err)
	}

	var (
		candidates []candidate
		unasked    failures
	)

	asked := askAll(ctx, r.providers, func(ctx context.Context, p Provider) (Target, error) {
		return p.Resolve(ctx, query)
	})

	for _, a := range asked {
		switch {
		case a.err == nil:
			candidates = append(candidates, candidate{a.val, a.name})
		case failed(a.err):
			unasked = append(unasked, failure{a.name, a.err})
		}
	}

	// candidates (and therefore objects) preserve provider-registration
	// order, so the first object corresponds to the highest-priority
	// provider's hit unless it was merged with a later one.
	objects := r.reconcile(ctx, candidates)

	// The best match of the catalogs that answered can be another object than
	// the one a silent catalog would have resolved. So nothing is searched for
	// after a catalog was silent, and nothing found while one is.
	if len(objects) == 0 && !unasked.silent() {
		var more failures

		objects, more = r.search(ctx, query)
		unasked = append(unasked, more...)

		if unasked.silent() {
			objects = nil
		}
	}

	switch {
	case len(objects) > 0 && len(objects[0].failures) > 0:
		return Target{}, fmt.Errorf("catalog: resolving %q: found, but not every catalog could answer for it: %w",
			query, objects[0].failures.err())
	case len(objects) > 0:
		return objects[0].target, nil
	case len(unasked) > 0:
		// Something could not be asked, or found several objects.
		// Reporting ErrNotFound here would be asserting an answer nobody gave.
		return Target{}, fmt.Errorf("catalog: resolving %q: %w", query, unasked.err())
	default:
		return Target{}, ErrNotFound
	}
}

// Search returns all matching, cross-matched-and-merged targets from every
// provider, ranked by name/alias/ID match quality and capped at Limit's
// configured limit (default 10).
//
// # When a catalog cannot be asked
//
// A provider that fails does not suppress the ones that succeed. Search
// returns the matches the working providers found together with an error
// wrapping [ErrIncomplete], which names how many catalogs could not answer and
// each one's reason:
//
//	results, err := resolver.Search(ctx, "Andromeda")
//	switch {
//	case errors.Is(err, catalog.ErrIncomplete):
//	    // results are valid, and may be missing a failed catalog's matches.
//	case err != nil:
//	    // nothing usable came back
//	}
//
// Something is better than nothing, but only when the caller can tell it is
// not everything. A catalog bridged in for one of the matches, as Gaia is, that
// could not answer counts too: the match lacks what that catalog holds. So does
// one that found several objects of the name and returned none, [ErrAmbiguous].
//
// When every provider fails, Search returns no results and an error that does
// not wrap ErrIncomplete: there is nothing usable to be incomplete. An empty
// result with a nil error means every catalog was asked and none matched.
func (r *Resolver) Search(ctx context.Context, query string) ([]Target, error) {
	q := resolve.Normalize(query)
	if q == "" {
		return nil, nil
	}

	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("catalog: %w", err)
	}

	objects, unasked := r.search(ctx, query)

	if len(objects) == 0 {
		if len(unasked) > 0 {
			return nil, fmt.Errorf("catalog: searching %q: %w", query, unasked.err())
		}

		return nil, nil
	}

	objects = objects[:min(len(objects), r.cfg.cap)]
	matches := make([]Target, len(objects))

	for i, o := range objects {
		matches[i] = o.target
		unasked = append(unasked, o.failures...)
	}

	if len(unasked) > 0 {
		return matches, incompleteSearch(query, len(r.providers), unasked)
	}

	return matches, nil
}

// search is what every provider's Search finds for query, cross-matched and
// merged, best match first, and the providers that could not be searched.
func (r *Resolver) search(ctx context.Context, query string) ([]object, failures) {
	var (
		candidates []candidate
		unasked    failures
	)

	asked := askAll(ctx, r.providers, func(ctx context.Context, p Provider) ([]Target, error) {
		return p.Search(ctx, query)
	})

	for _, a := range asked {
		if failed(a.err) {
			unasked = append(unasked, failure{a.name, a.err})

			continue
		}

		for _, t := range a.val {
			candidates = append(candidates, candidate{t, a.name})
		}
	}

	objects := r.reconcile(ctx, candidates)

	type scoredObject struct {
		o     object
		score float64
	}

	scored := make([]scoredObject, len(objects))
	q := resolve.Normalize(query)

	for i, o := range objects {
		t := o.target

		bestScore := resolve.Score(q, t.Name)
		for _, alias := range t.Aliases {
			if s := resolve.Score(q, alias); s > bestScore {
				bestScore = s
			}
		}

		if s := resolve.Score(q, t.ID); s > bestScore {
			bestScore = s
		}

		scored[i] = scoredObject{o, bestScore}
	}

	sort.Slice(scored, func(i, j int) bool {
		return scored[i].score > scored[j].score
	})

	for i, s := range scored {
		objects[i] = s.o
	}

	return objects, unasked
}

// incompleteSearch is the error Search returns beside partial results: it
// wraps [ErrIncomplete], says how many of the catalogs could not answer, and
// joins their reasons.
func incompleteSearch(query string, asked int, unasked failures) error {
	return fmt.Errorf("catalog: searching %q: %w: %d of %d catalogs could not answer, so what they hold is missing: %w",
		query, ErrIncomplete, unasked.providers(), asked, unasked.err())
}

// ── Cross-match + merge pipeline ─────────────────────────────────────────

// reconcile cross-matches candidates describing the same physical object
// (by shared alias/ID, falling back to position after epoch-normalizing),
// bridges any registered ConeSearcher's astrometry in around each group's
// trustworthy anchor position, and merges each resulting group into one
// Target via field-level provider precedence.
func (r *Resolver) reconcile(ctx context.Context, candidates []candidate) []object {
	uf := newUnionFind(len(candidates))
	links := unionByAlias(candidates, uf)
	joined, ambiguous := unionByPosition(candidates, uf, r.cfg.resolution)
	links = append(links, joined...)

	groups := groupCandidates(candidates, uf)
	attachAssociations(groups, candidates, uf, links, ambiguous)

	if len(r.coneSearchers) > 0 || len(r.idResolvers) > 0 {
		groups = r.bridge(ctx, groups)
	}

	merged := make([]object, len(groups))
	for i, g := range groups {
		merged[i] = object{mergeGroup(g), g.failures}
	}

	return merged
}

// object is a group merged into one target, and its group's failures.
type object struct {
	target   Target
	failures failures
}

// group holds every candidate believed to describe the same physical
// object, in provider-registration order, the evidence that joined them, and
// the bridged providers that could not say whether they hold it too.
type group struct {
	candidates   []candidate
	associations []resolve.Association
	failures     failures
}

// attachAssociations gives each group the evidence of the links inside it,
// and each record of an ambiguous link the evidence of the record it was kept
// apart from. The groups are in groupCandidates' order, first-seen root
// first.
func attachAssociations(groups []group, candidates []candidate, uf *unionFind, links, ambiguous []link) {
	index := make(map[int]int, len(groups))

	for i := range candidates {
		if _, ok := index[uf.find(i)]; !ok {
			index[uf.find(i)] = len(index)
		}
	}

	for _, l := range links {
		g := index[uf.find(l.a)]
		groups[g].associations = append(groups[g].associations, associationOf(candidates, l, resolve.Accepted))
	}

	for _, l := range ambiguous {
		for _, end := range [2]int{l.a, l.b} {
			g := index[uf.find(end)]
			groups[g].associations = append(groups[g].associations, associationOf(candidates, l, resolve.Ambiguous))
		}
	}
}

// ── Union-find ────────────────────────────────────────────────────────────

type unionFind struct {
	parent []int
	rank   []int
}

func newUnionFind(n int) *unionFind {
	uf := &unionFind{parent: make([]int, n), rank: make([]int, n)}
	for i := range uf.parent {
		uf.parent[i] = i
	}

	return uf
}

func (uf *unionFind) find(x int) int {
	for uf.parent[x] != x {
		uf.parent[x] = uf.parent[uf.parent[x]] // path halving
		x = uf.parent[x]
	}

	return x
}

func (uf *unionFind) union(a, b int) {
	ra, rb := uf.find(a), uf.find(b)
	if ra == rb {
		return
	}

	if uf.rank[ra] < uf.rank[rb] {
		ra, rb = rb, ra
	}

	uf.parent[rb] = ra
	if uf.rank[ra] == uf.rank[rb] {
		uf.rank[ra]++
	}
}

// ── Alias-graph cross-match (primary signal) ─────────────────────────────

// unionByAlias generalizes bigsky's "join on shared Tycho/Hipparcos ID" to
// Go's Aliases []string: every candidate's own ID and every alias it
// carries are indexed together, and any two candidates sharing a bucket
// are unioned. SIMBAD's own cross-identifier table is the one place
// another provider's native ID format already shows up inside a
// different provider's Aliases, which is what makes this work in
// practice for e.g. a SIMBAD hit and a Gaia ConeSearch hit of the same
// star.
//
// IDs and aliases share one index, so one provider's ID meets another's alias.
// They used to be keyed apart, an ID only ever meeting other IDs, which made
// the cross-identifier match this doc describes impossible (#613).
//
// The keys are [resolve.IdentityKeys], which Consolidate and catalog/xmatch
// match by too: the ID, designation and aliases, each read in its naming
// scheme, so SIMBAD's "* eps Ori" meets OpenNGC's "Eps Ori" and SIMBAD's
// "HD  37128" meets OpenNGC's "HD 037128" (#1136).
//
// It returns one link for each join it makes, naming the key that made it:
// the first a record shares with any earlier one, in the records' order.
func unionByAlias(candidates []candidate, uf *unionFind) []link {
	first := make(map[string]int)

	var links []link

	for i, c := range candidates {
		for _, key := range resolve.IdentityKeys(c.target) {
			j, seen := first[key]
			if !seen {
				first[key] = i

				continue
			}

			if uf.find(i) != uf.find(j) {
				uf.union(j, i)
				links = append(links, link{a: j, b: i, key: key})
			}
		}
	}

	return links
}

// ── Positional fallback cross-match (secondary signal) ───────────────────

// trustworthyCoord reports whether c's Coord should be trusted for
// positional cross-matching. Gaia and MAST have both been observed to set
// HasCoord unconditionally even when the underlying parse/decode failed;
// this is defense in depth on top of the upstream fixes to those
// providers, cheap and correct regardless of whether a future regression
// reintroduces that class of bug.
func trustworthyCoord(t Target, provider string) bool {
	if !t.HasCoord {
		return false
	}

	switch provider {
	case "gaia", "gaiadr4", "mast":
		return !t.Coord.IsZero()
	default:
		return true
	}
}

// singletonIndices returns the indices whose union-find group currently
// has size 1 — the only candidates eligible for positional matching,
// since anything the alias pass already grouped needs no further check.
func singletonIndices(candidates []candidate, uf *unionFind) []int {
	counts := make(map[int]int, len(candidates))
	for i := range candidates {
		counts[uf.find(i)]++
	}

	out := make([]int, 0, len(candidates))

	for i := range candidates {
		if counts[uf.find(i)] == 1 {
			out = append(out, i)
		}
	}

	return out
}

// unionByPosition joins still-singleton, trustworthy-coord candidates from
// different providers whose positions may be one object, as posmatch.Compare
// decides it: by D² where both publish their position errors, and closer
// together than resolution where either publishes none, which a zero
// resolution never is. O(M²) over the remaining singletons
// M, which is bounded by what the providers answered one query with, not by
// catalog size, so a spatial index would buy nothing here.
//
// A join that would make one object of two records from one provider is not
// made, whether directly or through other records: every compatible pair
// among the records such joins would connect is ambiguous instead, and each
// of those records stays its own Target. A Gaia row within reach of a SIMBAD
// star and of its companion is evidence of neither.
//
// It returns one link for each join it makes, and one for each pair it left
// ambiguous, with the evidence of each.
func unionByPosition(candidates []candidate, uf *unionFind, resolution angle.Angle) (joined, ambiguous []link) {
	var eligible []int

	for _, i := range singletonIndices(candidates, uf) {
		if trustworthyCoord(candidates[i].target, candidates[i].provider) {
			eligible = append(eligible, i)
		}
	}

	var compatible []link

	for a := range eligible {
		for b := a + 1; b < len(eligible); b++ {
			i, j := eligible[a], eligible[b]
			if candidates[i].provider == candidates[j].provider {
				continue
			}

			ev, ok, err := posmatch.Compare(candidates[i].target, candidates[j].target, resolution)
			if err == nil && ok {
				compatible = append(compatible, positionalLink(i, j, ev))
			}
		}
	}

	// The records the compatible pairs connect, and whether any two of them
	// come from one provider.
	connected := newUnionFind(len(candidates))
	for _, l := range compatible {
		connected.union(l.a, l.b)
	}

	type member struct {
		root     int
		provider string
	}

	count := make(map[member]int, len(eligible))
	split := make(map[int]bool)

	for _, i := range eligible {
		m := member{connected.find(i), candidates[i].provider}

		count[m]++
		if count[m] > 1 {
			split[m.root] = true
		}
	}

	for _, l := range compatible {
		if split[connected.find(l.a)] {
			ambiguous = append(ambiguous, l)

			continue
		}

		uf.union(l.a, l.b)
		joined = append(joined, l)
	}

	return joined, ambiguous
}

// positionalLink is the link between candidates i and j that a positional
// comparison found.
func positionalLink(i, j int, ev posmatch.Evidence) link {
	return link{a: i, b: j, sep: ev.Separation, d2: ev.D2, hasD2: ev.HasD2}
}

// groupCandidates assembles union-find groups, preserving first-seen-root
// order so group 0 corresponds to the highest-priority (first-registered)
// provider's candidate unless it was merged with a later one.
func groupCandidates(candidates []candidate, uf *unionFind) []group {
	byRoot := make(map[int]*group, len(candidates))

	var order []int

	for i, c := range candidates {
		root := uf.find(i)

		g, ok := byRoot[root]
		if !ok {
			g = &group{}
			byRoot[root] = g

			order = append(order, root)
		}

		g.candidates = append(g.candidates, c)
	}

	groups := make([]group, len(order))
	for i, root := range order {
		groups[i] = *byRoot[root]
	}

	return groups
}

// ── ConeSearch bridge (Gaia/VizieR) ──────────────────────────────────────

// anchor returns the first candidate in g with a trustworthy position that
// can be moved to J2000, and that position, carrying its proper motion: the
// center a ConeSearch bridge query is built around, which each catalog moves
// to its own epoch.
func anchor(g group) (candidate, coord.ICRS, bool) {
	for _, c := range g.candidates {
		if !trustworthyCoord(c.target, c.provider) {
			continue
		}

		propagated, err := coord.PropagateEpoch(posmatch.Coord(c.target), epoch.J2000())
		if err != nil {
			continue
		}

		return c, propagated, true
	}

	return candidate{}, coord.ICRS{}, false
}

// bridge asks the providers that resolve no names for each group's object,
// concurrently and under ctx: every IdentifierResolver for the records the
// group's identifiers name, and, when a resolution is set, every
// ConeSearcher for the records within it of the group's position. It folds
// what they answer into the groups, and gives each group the providers that
// could not answer for it. A group with neither identifiers nor a position
// asks nothing.
func (r *Resolver) bridge(ctx context.Context, groups []group) []group {
	// Each provider's answer for each group has a slot of its own, read back
	// in registration order. Gathered as they arrived, a group's members took
	// the order the providers happened to answer in, and with it whose name
	// and designation mergeGroup took, which it takes in registration order.
	type answer struct {
		found    []candidate
		failures failures
	}

	slots := make([][]answer, len(groups))

	var wg sync.WaitGroup

	collect := func(provider string, seq resolve.SeqIterator[Target]) (a answer) {
		seq(func(t resolve.Target, err error) bool {
			switch {
			case err == nil:
				a.found = append(a.found, candidate{t, provider})
			case failed(err):
				a.failures = append(a.failures, failure{provider, err})
			}

			return true
		})

		return a
	}

	for i, g := range groups {
		slots[i] = make([]answer, len(r.idResolvers)+len(r.coneSearchers))

		if ids := groupIdentifiers(g); len(ids) > 0 {
			for j, ip := range r.idResolvers {
				wg.Go(func() { slots[i][j] = collect(ip.name, ip.ir.ResolveIdentifiers(ctx, ids)) })
			}
		}

		if r.cfg.resolution <= 0 {
			continue
		}

		if _, center, ok := anchor(g); ok {
			req := resolve.ConeRequest{Center: center, Radius: r.cfg.resolution, Limit: 20}
			for j, cp := range r.coneSearchers {
				wg.Go(func() { slots[i][len(r.idResolvers)+j] = collect(cp.name, cp.cs.ConeSearch(ctx, req)) })
			}
		}
	}

	wg.Wait()

	for i := range groups {
		var extra []candidate

		for _, a := range slots[i] {
			extra = append(extra, a.found...)
			groups[i].failures = append(groups[i].failures, a.failures...)
		}

		if len(extra) > 0 {
			groups[i] = foldConeSearchResults(groups[i], extra, r.cfg.resolution)
		}
	}

	return groups
}

// groupIdentifiers is every identifier g's records carry, each once.
func groupIdentifiers(g group) []resolve.Identifier {
	var ids []resolve.Identifier

	for _, c := range g.candidates {
		for _, id := range resolve.Identifiers(c.target) {
			if id != (resolve.Identifier{}) && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}

	return ids
}

// foldConeSearchResults adds to g the bridged records that are g's object.
// newCandidates are what the bridged providers answered: the records g's
// identifiers name, and those within the resolution of its position.
//
// A result carrying one of g's identity keys is g's object by that
// identifier. A result carrying none is compared with g's anchor record by
// position, as posmatch.Compare decides it at resolution, and is g's object
// when the two may be one. Either is added to g, unless g already holds that very record,
// or adding it would make one object of two records from one provider: g
// already holds a record from the result's provider, or another result from
// that provider is g's object too. Such a result stays out of g, and the
// association is kept as ambiguous. A close binary's two Gaia rows within
// reach of one SIMBAD star are not both that star.
func foldConeSearchResults(g group, newCandidates []candidate, resolution angle.Angle) group {
	anchorCand, _, ok := anchor(g)
	if !ok {
		return g
	}

	held := make(map[resolve.SourceRecord]bool, len(g.candidates))
	heldProvider := make(map[string]bool, len(g.candidates))
	keyHolder := make(map[string]candidate)

	for _, c := range g.candidates {
		held[sourceOf(c)] = true
		heldProvider[c.provider] = true

		for _, k := range resolve.IdentityKeys(c.target) {
			if _, ok := keyHolder[k]; !ok {
				keyHolder[k] = c
			}
		}
	}

	type found struct {
		nc candidate
		as resolve.Association
	}

	var (
		order    []string
		matches  = make(map[string][]found)
		inResult = make(map[resolve.SourceRecord]bool)
	)

	for _, nc := range newCandidates {
		src := sourceOf(nc)
		if held[src] || inResult[src] {
			continue
		}

		var as resolve.Association

		if holder, key, ok := sharedKey(nc.target, keyHolder); ok {
			as = associationOf([]candidate{holder, nc}, link{a: 0, b: 1, key: key}, resolve.Accepted)
		} else {
			if !trustworthyCoord(nc.target, nc.provider) {
				continue
			}

			ev, ok, err := posmatch.Compare(anchorCand.target, nc.target, resolution)
			if err != nil || !ok {
				continue
			}

			as = associationOf([]candidate{anchorCand, nc}, positionalLink(0, 1, ev), resolve.Accepted)
		}

		if _, seen := matches[nc.provider]; !seen {
			order = append(order, nc.provider)
		}

		matches[nc.provider] = append(matches[nc.provider], found{nc, as})
		inResult[src] = true
	}

	for _, provider := range order {
		ms := matches[provider]
		ambiguous := heldProvider[provider] || len(ms) > 1

		for _, m := range ms {
			if ambiguous {
				m.as.Status = resolve.Ambiguous
			} else {
				g.candidates = append(g.candidates, m.nc)
			}

			g.associations = append(g.associations, m.as)
		}
	}

	return g
}

// sharedKey returns the first of t's identity keys that keyHolder holds, and
// the record holding it.
func sharedKey(t Target, keyHolder map[string]candidate) (candidate, string, bool) {
	for _, k := range resolve.IdentityKeys(t) {
		if c, ok := keyHolder[k]; ok {
			return c, k, true
		}
	}

	return candidate{}, "", false
}

// ── Field-level precedence merge ─────────────────────────────────────────

// fieldRule coalesces one field (or a tightly-coupled cluster of fields)
// from whichever provider in a group ranks highest in precedence and
// actually has it populated.
type fieldRule struct {
	precedence []string
	hasField   func(Target) bool
	take       func(dst *Target, src Target, provider string)
}

func setProvenance(dst *Target, field, provider string) {
	if dst.Provenance == nil {
		dst.Provenance = make(map[string]string)
	}

	dst.Provenance[field] = provider
}

// scalarFieldRules covers fields whose precedence is independent of
// Coord/Parallax/PmRA/PmDec/Epoch (handled separately in mergeGroup, since
// those five are astrometrically coupled and must come from the same
// source or not at all).
var scalarFieldRules = []fieldRule{
	{
		// Gaia's VMag is a derived G->V estimate, not real photometry —
		// ranks last despite leading astrometry precedence below. DR4's,
		// from DR4's own relation, ranks before DR3's.
		precedence: []string{"simbad", "openngc", "gaiadr4", "gaia"},
		hasField:   func(t Target) bool { return t.HasVMag },
		take: func(dst *Target, src Target, provider string) {
			dst.VMag, dst.HasVMag = src.VMag, true
			setProvenance(dst, "VMag", provider)
		},
	},
	{
		// t.RadialVelocity != 0 used to gate this — silently dropped a
		// genuinely-measured 0 km/s RV (moving neither toward nor away,
		// physically legitimate) the same way an absent measurement would
		// be dropped. HasRadialVelocity makes the two cases distinguishable.
		precedence: []string{"simbad"},
		hasField:   func(t Target) bool { return t.HasRadialVelocity },
		take: func(dst *Target, src Target, provider string) {
			dst.RadialVelocity, dst.HasRadialVelocity = src.RadialVelocity, true
			setProvenance(dst, "RadialVelocity", provider)
		},
	},
	{
		// Physical-parameter cluster (H/G/M1/K1/M2/K2/PC/G1/G2/spin/
		// oblateness/Diameter/Albedo), taken whole from one provider. SBDB
		// and FINK both populate it, and a provider's H, phase parameters
		// and spin are one fit that does not survive being mixed with
		// another's. SBDB ranks first: its H is the V-band absolute
		// magnitude plan predicts in, where FINK's sHG1G2 is fitted to
		// ZTF's r band. FINK's is then what an asteroid SBDB does not know
		// is predicted from. This used to name SBDB alone, and had no rule
		// for spin or oblateness, so every one of FINK's parameters was
		// dropped, even from a result FINK alone found (#648).
		precedence: []string{"sbdb", "fink"},
		hasField: func(t Target) bool {
			return t.HasH || t.HasM1 || t.HasG1G2 || t.HasSpin || t.HasOblateness || t.HasDiameter || t.HasAlbedo
		},
		take: func(dst *Target, src Target, provider string) {
			dst.H, dst.HasH = src.H, src.HasH
			dst.G = src.G
			dst.M1, dst.HasM1 = src.M1, src.HasM1
			dst.K1 = src.K1
			dst.M2 = src.M2
			dst.K2 = src.K2
			dst.PC = src.PC
			dst.G1, dst.G2, dst.HasG1G2 = src.G1, src.G2, src.HasG1G2
			dst.SpinRA, dst.SpinDec, dst.HasSpin = src.SpinRA, src.SpinDec, src.HasSpin
			dst.Oblateness, dst.HasOblateness = src.Oblateness, src.HasOblateness
			dst.Diameter, dst.HasDiameter = src.Diameter, src.HasDiameter
			dst.Albedo, dst.HasAlbedo = src.Albedo, src.HasAlbedo
			setProvenance(dst, "PhysicalParams", provider)
		},
	},
	{
		// SBDB-only osculating orbital-element cluster — Epoch here is the
		// elements' own epoch of osculation, so it's taken alongside them
		// as one coupled unit rather than with the astrometric cluster's
		// (which would let a stellar-catalog epoch from another provider
		// silently mismatch these elements).
		precedence: []string{"sbdb"},
		hasField:   func(t Target) bool { return t.HasElements },
		take: func(dst *Target, src Target, provider string) {
			dst.HasElements = true
			dst.Epoch = src.Epoch
			dst.SemiMajorAxis = src.SemiMajorAxis
			dst.Eccentricity = src.Eccentricity
			dst.Inclination = src.Inclination
			dst.AscendingNode = src.AscendingNode
			dst.ArgPeriapsis = src.ArgPeriapsis
			dst.MeanAnomaly = src.MeanAnomaly
			dst.PerihelionDistance = src.PerihelionDistance
			dst.PerihelionTime = src.PerihelionTime
			setProvenance(dst, "OrbitalElements", provider)
			setProvenance(dst, "Epoch", provider) // overwrites the astrometric cluster's — this one is authoritative for an elements-bearing Target
		},
	},
	{
		// A TLE and its epoch, taken as one unit for the same reason as the
		// elements above: SGP4 propagates from the element set's own epoch,
		// so the two lines mean nothing without it. The lines used to be
		// copied here with no epoch, each from whichever candidate had it
		// first, and NORAD is in no astrometric precedence, so a resolved
		// satellite came back with the zero Time and was propagated from JD 0
		// without an error (#1130).
		precedence: []string{"norad"},
		hasField:   func(t Target) bool { return t.TLELine1 != "" && t.TLELine2 != "" },
		take: func(dst *Target, src Target, provider string) {
			dst.TLELine1, dst.TLELine2 = src.TLELine1, src.TLELine2
			dst.Epoch = src.Epoch
			setProvenance(dst, "TLELine1", provider)
			setProvenance(dst, "TLELine2", provider)
			setProvenance(dst, "Epoch", provider)
		},
	},
}

// astrometricPrecedence orders providers for Coord/Parallax/PmRA/PmDec/Epoch,
// treated as one coupled cluster: mixing Coord from one source with
// proper motion or an epoch from another would describe an
// internally-inconsistent astrometric solution, so whichever provider wins
// Coord also supplies whatever of Parallax/PmRA/PmDec/Epoch it has
// (possibly none). Gaia DR4 leads: its solutions rest on 66 months of
// observations, against DR3's 34.
var astrometricPrecedence = []string{"gaiadr4", "gaia", "simbad", "openngc", "mast", "vizier"}

// mergeGroup coalesces g's candidates into one Target: identity/metadata
// fields take the first group member (registration order) with a value;
// Aliases is always a union; Coord/Parallax/PmRA/PmDec/Epoch come from the
// highest-precedence trustworthy-coord member; every other field follows
// scalarFieldRules. A provider no precedence names ranks after those it does,
// in g's order (see ranking).
func mergeGroup(g group) Target {
	merged := Target{Sources: sourcesOf(g.candidates), Associations: g.associations}

	for _, c := range g.candidates {
		t := c.target

		if merged.ID == "" && t.ID != "" {
			merged.ID = t.ID
			setProvenance(&merged, "ID", c.provider)
		}

		if merged.Name == "" && t.Name != "" {
			merged.Name = t.Name
			setProvenance(&merged, "Name", c.provider)
		}

		if merged.Designation == "" && t.Designation != "" {
			merged.Designation = t.Designation
			setProvenance(&merged, "Designation", c.provider)
		}

		if merged.SPKID == "" && t.SPKID != "" {
			merged.SPKID = t.SPKID
			setProvenance(&merged, "SPKID", c.provider)
		}

		if merged.Catalog == "" && t.Catalog != "" {
			merged.Catalog = t.Catalog
			setProvenance(&merged, "Catalog", c.provider)
		}

		if merged.Kind == "" && t.Kind != "" {
			merged.Kind = t.Kind
			setProvenance(&merged, "Kind", c.provider)
		}
	}

	merged.Aliases = collectAliases(g)
	merged.MemberOf = collectMemberships(g)

	// A solution fitted with a model other than linear motion, a binary
	// star's orbit, describes the target at its epoch only. It ranks after
	// every linear solution, so a merged target is placed for all time
	// wherever any provider can, and keeps the model's name where none can.
astrometry:
	for _, linear := range []bool{true, false} {
		for _, provider := range ranking(astrometricPrecedence, g) {
			for _, c := range g.candidates {
				if c.provider != provider || !trustworthyCoord(c.target, c.provider) || (c.target.AstrometryModel == "") != linear {
					continue
				}

				merged.Coord, merged.HasCoord = c.target.Coord, true
				setProvenance(&merged, "Coord", provider)

				if c.target.AstrometryModel != "" {
					merged.AstrometryModel = c.target.AstrometryModel
					setProvenance(&merged, "AstrometryModel", provider)
				}

				// An epoch belongs to a position: it is when the position
				// held. It had a precedence of its own, which ranked VizieR
				// above OpenNGC and MAST where Coord ranks it below, and so
				// could pair OpenNGC's J2000 position with a 2MASS row's 1998
				// observation date (#628).
				if !c.target.Epoch.IsZero() {
					merged.Epoch = c.target.Epoch
					setProvenance(&merged, "Epoch", provider)
				}

				if c.target.Parallax != 0 {
					merged.Parallax = c.target.Parallax
					setProvenance(&merged, "Parallax", provider)
				}

				if c.target.PmRA != 0 {
					merged.PmRA = c.target.PmRA
					setProvenance(&merged, "PmRA", provider)
				}

				if c.target.PmDec != 0 {
					merged.PmDec = c.target.PmDec
					setProvenance(&merged, "PmDec", provider)
				}

				if e := c.target.AstrometricError; e.RA != 0 || e.Dec != 0 || e.PmRA != 0 || e.PmDec != 0 {
					merged.AstrometricError = e
					setProvenance(&merged, "AstrometricError", provider)
				}

				break astrometry
			}
		}
	}

	for _, rule := range scalarFieldRules {
		for _, provider := range ranking(rule.precedence, g) {
			for _, c := range g.candidates {
				if c.provider != provider || !rule.hasField(c.target) {
					continue
				}

				rule.take(&merged, c.target, provider)

				goto nextRule
			}
		}

	nextRule:
	}

	return merged
}

// ranking returns precedence followed by each other provider in g, in the
// order g first names it. The precedences rank the providers whose data they
// know; one they do not name still supplies a field none of those has,
// rather than having it dropped. Every source Resolver builds is named
// where it supplies data, so this decides only for Consolidate, whose
// records can come from any provider.
func ranking(precedence []string, g group) []string {
	out := slices.Clone(precedence)

	for _, c := range g.candidates {
		if !slices.Contains(out, c.provider) {
			out = append(out, c.provider)
		}
	}

	return out
}

// collectAliases unions every group member's own ID, designation and Aliases
// list — never precedence-picked, since more cross-IDs only helps a future
// alias-graph pass, and this is exactly what feeds it. The merged target
// takes one member's designation, so each other member's survives only
// here: a star both Gaia releases hold keeps "Gaia DR3 n" and "Gaia DR4 m".
//
// Duplicates are dropped by exact spelling. Folding them with
// resolve.Normalize, the search normalization, dropped identifiers that
// identity tells apart, a star's "B" component against a planet's "b", and
// with them the keys a later match needs.
func collectAliases(g group) []string {
	seen := make(map[string]bool)

	var out []string

	add := func(v string) {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			return
		}

		seen[v] = true

		out = append(out, v)
	}

	for _, c := range g.candidates {
		add(c.target.ID)
		add(c.target.Designation)

		for _, a := range c.target.Aliases {
			add(a)
		}
	}

	return out
}

// collectMemberships unions every group member's MemberOf, as collectAliases
// unions their identifiers: each catalog records the hierarchy it knows, so
// no one record's list is the whole of it. Duplicates are dropped by exact
// spelling, as there.
func collectMemberships(g group) []string {
	var out []string

	for _, c := range g.candidates {
		for _, m := range c.target.MemberOf {
			if m = strings.TrimSpace(m); m != "" && !slices.Contains(out, m) {
				out = append(out, m)
			}
		}
	}

	return out
}
