package gaia

import (
	"bufio"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/catalog/internal/finite"
	"github.com/TuSKan/astrogo/catalog/resolve"
	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/internal/votable"
	"github.com/TuSKan/astrogo/magnitude"
	"github.com/TuSKan/astrogo/remote"
)

// Provider implements resolve.Provider and resolve.ConeSearcher over one
// Gaia data release, [DR3] unless [WithRelease] names another.
type Provider struct {
	client   *remote.Client
	cache    resolve.Cache
	endpoint remote.EndpointID
	release  Release
}

// DefaultEndpoint is the archive a provider talks to when the caller names
// none.
//
// Gaia@AIP rather than ESA's own archive, on measured behavior rather than
// preference. Both serve the same tables of each release - a published
// release is fixed, so there is no question of one being more current - and
// on the same schema query AIP answers in about three seconds against ESA's
// ten. ESA has also been unreachable for a whole working day while AIP
// answered throughout, and this package's own network test carries a helper
// whose comment records that ESA "routinely accepts the connection and then
// never answers".
//
// A default is a decision made on behalf of callers who have not thought about
// it, so it should be the endpoint most likely to answer. ESA stays registered
// and selectable, and is what the cross-archive validation compares against;
// see TestArchivesAgree.
//
// Each archive's endpoint has the other two as mirrors, asked the same request
// in turn when it is not serving: Gaia@AIP falls back to ESA and then ARI
// Heidelberg, and ESA to Gaia@AIP and then ARI. ARI serves DR4 alone, so a DR3
// query is not sent to it.
const DefaultEndpoint = remote.GaiaAIP

// New creates a Gaia catalog provider against one archive, reading [DR3]
// unless [WithRelease] names another release.
//
// The zero endpoint selects [DefaultEndpoint]. Naming one picks the archive
// asked first; its mirrors answer when it is not serving. A caller who needs
// one archive's own answer, to compare two of them, pins it with
// [remote.SetURL], which clears the endpoint's mirrors.
//
// A release this package does not read is refused with
// [resolve.ErrUnsupported].
func New(endpoint remote.EndpointID, opts ...Option) (*Provider, error) {
	if endpoint == "" {
		endpoint = DefaultEndpoint
	}

	p := &Provider{
		client:   remote.Default(),
		cache:    resolve.NewMapCache(),
		endpoint: endpoint,
	}

	for _, opt := range opts {
		opt(p)
	}

	if !p.release.known() {
		return nil, fmt.Errorf("gaia: %w: %v", resolve.ErrUnsupported, p.release)
	}

	return p, nil
}

// Endpoint reports which archive this provider queries.
func (p *Provider) Endpoint() remote.EndpointID { return p.endpoint }

// Name returns the provider identifier: "gaia" reading [DR3] and "gaiadr4"
// reading [DR4], so a catalog resolver holding both tells their records apart
// and ranks them.
func (p *Provider) Name() string {
	if p.release == DR4 {
		return "gaiadr4"
	}

	return "gaia"
}

// Capabilities returns the set of supported resolution operations.
func (p *Provider) Capabilities() []resolve.Capability {
	return []resolve.Capability{resolve.CapConeSearch, resolve.CapIdentifierResolution}
}

// Resolve reports [resolve.ErrUnsupported]: Gaia is a cone-search provider and
// does not resolve names.
func (p *Provider) Resolve(_ context.Context, _ string) (resolve.Target, error) {
	return resolve.Target{}, fmt.Errorf("%w: gaia resolves positions, not names", resolve.ErrUnsupported)
}

// Search reports [resolve.ErrUnsupported], for the reason given on
// [Provider.Resolve].
func (p *Provider) Search(_ context.Context, _ string) ([]resolve.Target, error) {
	return nil, fmt.Errorf("%w: gaia resolves positions, not names", resolve.ErrUnsupported)
}

// ConeSearch performs a spatial cone search in the provider's release, over
// the archive's TAP service.
//
// It returns the req.Limit sources nearest the center, nearest first, or the
// 100 nearest when req.Limit is not set. Without the ordering a TAP service
// returns the first rows it reaches, so a cone holding more sources than the
// limit would come back as an arbitrary subset of it, as likely from the edge
// as from the center.
//
// Reading [DR4], the answer holds DR4's full solutions for the very bright
// stars, which gaia_source leaves out. ESA solved them apart, from the
// observations Gaia made of them in a mode of their own, and published them
// in bright_source_astrometry without photometry. A source that ESA matched
// to such a star takes the star's astrometry in place of its own. It keeps
// its own V, and carries the star's designation as an alias. A star with
// no such source in the cone is a target of its own, with no V, where its
// position lies inside the cone. The table's position-only solutions are
// not read, nor is its row for α Cru B, which places B at A's position.
func (p *Provider) ConeSearch(ctx context.Context, req resolve.ConeRequest) resolve.SeqIterator[resolve.Target] {
	c, err := p.cone(req)
	if err != nil {
		return func(yield func(resolve.Target, error) bool) {
			yield(resolve.Target{}, err)
		}
	}

	center, ra, dec, radius, limit := c.center, c.ra, c.dec, c.radius, c.limit

	// Ordered by an alias rather than by the DISTANCE expression itself, which
	// ADQL 2.0 does not allow in ORDER BY.
	adql := fmt.Sprintf(`SELECT TOP %d %s, DISTANCE(POINT('ICRS', g.ra, g.dec), POINT('ICRS', %s, %s)) AS dist FROM %s WHERE 1=CONTAINS(POINT('ICRS', g.ra, g.dec), CIRCLE('ICRS', %s, %s, %s)) ORDER BY dist ASC`, limit, p.release.columns(), ra, dec, p.release.sources(), ra, dec, radius)

	// The archive and the release are part of the key. Two providers over
	// one cache would otherwise serve each other's answers, and the whole
	// point of holding both is to be able to tell them apart.
	answer := p.query(ctx, adql, fmt.Sprintf("gaia:%v:cone:%s:%s:%s:%s:%d", p.release, p.endpoint, ra, dec, radius, limit), limit)
	if p.release != DR4 {
		return answer
	}

	return nearest(p.brightened(ctx, answer, inCone(center, req.Radius)), center, limit)
}

// ResolveIdentifiers returns the sources of the provider's release that ids
// name, as other catalogs cross-identify them: SIMBAD lists Barnard's star
// as "Gaia DR3 4472832130942575872", "HIP 87937" and "TYC 425-2502-1". A
// source ID of the provider's own release names its source.
//
// Reading [DR3], a Hipparcos-2 or Tycho-2 identifier names the source Gaia's
// own cross-match gives as its best neighbor. Reading [DR4], a DR3 source ID
// names each DR4 source ESA's DR3 cross-match calls its probable match, which
// carries the DR3 designation as an alias; DR4 cross-matches neither
// Hipparcos-2 nor Tycho-2, so neither names a DR4 source. A DR4 source takes
// a very bright star's solution as [Provider.ConeSearch] describes, and a
// DR4 source ID names such a star by its own ID, or by the source ESA
// matched it to.
//
// An identifier in another naming scheme or release names none of them, and
// when ids hold none of these, no query is made. Each scheme ids hold is
// asked in a query of its own, and a source two of them name is returned
// once: asked in one query, the schemes would have the archive scan every
// source rather than look each identifier up.
func (p *Provider) ResolveIdentifiers(ctx context.Context, ids []resolve.Identifier) resolve.SeqIterator[resolve.Target] {
	var own, dr3, hip, tyc []string

	add := func(list *[]string, v string) {
		if !slices.Contains(*list, v) {
			*list = append(*list, v)
		}
	}

	// Only a number, or a Tycho identifier's three numbers, goes into the
	// query.
	for _, id := range ids {
		switch {
		case id.Namespace == "gaia" && id.Release == p.release.String() && isNumber(id.Value):
			add(&own, id.Value)
		case p.release == DR4 && id.Namespace == "gaia" && id.Release == DR3.String() && isNumber(id.Value):
			add(&dr3, id.Value)
		case p.release == DR3 && id.Namespace == "hip" && isNumber(id.Value):
			add(&hip, id.Value)
		case p.release == DR3 && id.Namespace == "tyc" && tychoID.MatchString(id.Value):
			add(&tyc, "'"+id.Value+"'")
		}
	}

	var queries []resolve.SeqIterator[resolve.Target]

	from, columns := p.release.sources(), p.release.columns()

	for _, c := range []struct {
		list           []string
		from, selected string
		column         string
	}{
		{own, from, columns, "g.source_id"},
		// Every DR4 source near the DR3 one, each in a row of its own with
		// ESA's verdict on the pair, which targetFromRow reads. The verdict
		// is not filtered here: it is a boolean at ESA and a short at ARI,
		// and no one comparison in ADQL reads both.
		{
			dr3, from + " JOIN gaiadr4.dr3_neighbourhood AS n ON n.source_id = g.source_id",
			columns + ", n.dr3_source_id AS dr3_source_id, n.probable_match AS dr3_probable_match",
			"n.dr3_source_id",
		},
		{hip, from, columns, "hip.original_ext_source_id"},
		{tyc, from, columns, "tyc.original_ext_source_id"},
	} {
		if len(c.list) == 0 {
			continue
		}

		slices.Sort(c.list)
		in := strings.Join(c.list, ", ")
		adql := fmt.Sprintf(`SELECT %s FROM %s WHERE %s IN (%s)`, c.selected, c.from, c.column, in)
		queries = append(queries, p.query(ctx, adql, fmt.Sprintf("gaia:%v:ids:%s:%s:%s", p.release, p.endpoint, c.column, in), len(c.list)))
	}

	sources := distinctSources(queries)
	if p.release != DR4 || len(queries) == 0 {
		return sources
	}

	asked := make(map[string]bool, len(own))
	for _, v := range own {
		asked["Gaia "+p.release.String()+" "+v] = true
	}

	return p.brightened(ctx, sources, func(b resolve.Target) bool {
		return asked[b.Designation] || slices.ContainsFunc(b.Aliases, func(a string) bool { return asked[a] })
	})
}

// distinctSources yields what each of queries yields, in turn, each source
// once, and stops at the first error.
func distinctSources(queries []resolve.SeqIterator[resolve.Target]) resolve.SeqIterator[resolve.Target] {
	return func(yield func(resolve.Target, error) bool) {
		seen := make(map[string]bool)

		for _, q := range queries {
			done := false

			q(func(t resolve.Target, err error) bool {
				if err != nil {
					done = true

					yield(resolve.Target{}, err)

					return false
				}

				if seen[t.ID] {
					return true
				}

				seen[t.ID] = true
				done = !yield(t, nil)

				return !done
			})

			if done {
				return
			}
		}
	}
}

// tychoID is a Tycho-2 identifier as Gaia's cross-match writes it: region,
// running number and component, unpadded.
var tychoID = regexp.MustCompile(`^[0-9]+-[0-9]+-[0-9]+$`)

// isNumber reports whether s is a non-negative integer.
func isNumber(s string) bool {
	_, err := strconv.ParseUint(s, 10, 64)

	return err == nil
}

// cone is a cone request as a query sends it: the center moved to the
// release's reference epoch, its coordinates and the radius in degrees, and
// the row limit, 100 when the request sets none.
type cone struct {
	center          coord.ICRS
	ra, dec, radius string
	limit           int
}

// cone checks req and writes its cone for a query.
func (p *Provider) cone(req resolve.ConeRequest) (cone, error) {
	c := cone{limit: req.Limit}
	if c.limit <= 0 {
		c.limit = 100
	}

	// Gaia's positions are at the release's reference epoch, J2016.0 for DR3
	// and J2017.5 for DR4, so a moving center is sought there. DR3's was
	// once JD 2457388.5, midnight on 2016 January 1, half a day early (#611).
	center, err := coord.PropagateEpoch(req.Center, p.release.refEpoch())
	if err != nil {
		return cone{}, fmt.Errorf("gaia: cone center: %w", err)
	}

	rad := req.Radius.Degrees()
	if math.IsNaN(rad) || math.IsInf(rad, 0) || rad < 0 {
		return cone{}, fmt.Errorf("gaia: %w: %g deg", resolve.ErrInvalidRadius, rad)
	}

	// Every number goes out exactly, as the shortest decimal that reads back
	// to the same float64. It was %f, six decimals of a degree, so a radius
	// under 1.8 mas was sent as 0, an empty cone, and cones within 3.6 mas of
	// one another shared a cache entry (#762).
	c.center = center
	c.ra = strconv.FormatFloat(center.RA().Degrees(), 'f', -1, 64)
	c.dec = strconv.FormatFloat(center.Dec().Degrees(), 'f', -1, 64)
	c.radius = strconv.FormatFloat(rad, 'f', -1, 64)

	return c, nil
}

// query runs adql against the archive and yields its sources, keeping the
// answer under cacheKey unless the archive cut it. A cut answer, short of
// the limit rows asked for, ends with resolve.ErrTruncated.
func (p *Provider) query(ctx context.Context, adql, cacheKey string, limit int) resolve.SeqIterator[resolve.Target] {
	if seq, ok := p.cache.Get(cacheKey); ok {
		return seq
	}

	return func(yield func(resolve.Target, error) bool) {
		body, err := p.post(ctx, adql)
		if err != nil {
			yield(resolve.Target{}, err)
			return
		}
		defer func() { _ = body.Close() }()

		targets, truncated, err := parseResult(body, p.release)
		if err != nil {
			yield(resolve.Target{}, err)
			return
		}

		// A cut list is not the answer to this query, so it is not kept as
		// one.
		if !truncated {
			if err := p.cache.Set(cacheKey, targets); err != nil {
				yield(resolve.Target{}, err)
				return
			}
		}

		for _, t := range targets {
			if !yield(t, nil) {
				return
			}
		}

		if truncated {
			yield(resolve.Target{}, fmt.Errorf("gaia: %w: the archive returned %d of the %d sources asked for",
				resolve.ErrTruncated, len(targets), limit))
		}
	}
}

// post sends adql, a query of the provider's release, to the archive and
// returns its answer, which the caller closes.
func (p *Provider) post(ctx context.Context, adql string) (io.ReadCloser, error) {
	v := url.Values{}
	v.Set("REQUEST", "doQuery")
	v.Set("LANG", "ADQL")
	v.Set("FORMAT", responseFormat)
	v.Set("QUERY", adql)

	return p.client.PostForm(ctx, p.endpoint, "", v, p.release.schema()) //nolint:wrapcheck // it names the host, and each caller wraps or yields it
}

// responseFormat is the FORMAT this provider asks every archive for:
// "votable", the one name ESA, Gaia@AIP and ARI Heidelberg all accept, so the
// request an endpoint is sent can go unchanged to its mirrors. Gaia@AIP
// refuses every name that carries a serialization, and ESA writes TABLEDATA
// only for "votable_plain", which the other two refuse.
//
// A VOTable rather than CSV, because its QUERY_STATUS is the only way an
// archive says it cut an answer, and CSV has nowhere to put it. ESA's
// synchronous endpoint caps an answer at 50,000 rows and, asked for TOP 60000
// as CSV, sends exactly 50,000 and nothing else (measured 2026-10-14; #786).
// Each archive answers in a serialization of its own, ESA in BINARY2, Gaia@AIP
// in TABLEDATA and ARI in BINARY, and the VOTable reader reads all three.
const responseFormat = "votable"

// parseResult decodes whichever serialization the archive actually sent.
//
// The format is read off the payload rather than off the request, the same way
// the star-map loader tells Parquet from CSV by the file's own magic. It has
// to be: ESA honors FORMAT=csv and Gaia@AIP's synchronous endpoint does not —
// it answers VOTable for FORMAT=csv, RESPONSEFORMAT=csv and text/csv alike,
// checked against the live service — so what was asked for does not determine
// what arrives. Sniffing also means a service that changes its mind is handled
// rather than discovered.
//
// A VOTable begins with an XML declaration or its root element and a CSV with
// a column name, so the first non-space byte separates them without ambiguity.
//
// truncated reports a VOTable whose QUERY_STATUS says the archive cut it. A
// CSV cannot say so, and is never reported truncated. Its rows are read as
// release r's.
func parseResult(body io.Reader, r Release) (targets []resolve.Target, truncated bool, err error) {
	t, err := readTable(body)
	if err != nil {
		return nil, false, err
	}

	targets = make([]resolve.Target, 0, len(t.rows))

	for _, row := range t.rows {
		if target, ok := targetFromRow(row, t.col, r); ok {
			targets = append(targets, target)
		}
	}

	return mergeRows(targets), t.truncated, nil
}

// table is an archive's answer as text, whichever serialization it came
// in: each column's index by name, the rows, and whether the archive cut
// the answer.
type table struct {
	col       map[string]int
	rows      [][]string
	truncated bool
}

// errNoSourceID marks a body that is not an answer to a query. Every query
// asks for source_id, and an archive that holds no such source still sends a
// table with that column.
var errNoSourceID = errors.New("gaia: the archive's answer has no source_id column")

// readTable reads an answer as [parseResult] describes, VOTable or CSV. A body
// without a source_id column, an empty one or a line of plain text included, is
// errNoSourceID and not an answer of no rows.
func readTable(body io.Reader) (table, error) {
	buf := bufio.NewReader(body)

	for {
		b, err := buf.Peek(1)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return table{}, fmt.Errorf("%w: it is empty", errNoSourceID)
			}

			return table{}, fmt.Errorf("gaia: read result: %w", err)
		}

		// Leading whitespace belongs to neither format, so it is skipped
		// rather than allowed to decide the answer.
		if b[0] == ' ' || b[0] == '\n' || b[0] == '\r' || b[0] == '\t' {
			if _, err := buf.Discard(1); err != nil {
				return table{}, fmt.Errorf("gaia: read result: %w", err)
			}

			continue
		}

		read := readCSV
		if b[0] == '<' {
			read = readVOTable
		}

		t, err := read(buf)
		if err != nil {
			return table{}, err
		}

		if _, ok := t.col["source_id"]; !ok {
			return table{}, errNoSourceID
		}

		return t, nil
	}
}

// mergeRows makes one target of the rows a source has in an answer: it has
// one for each pairing of its counterparts when the cross-match joins give it
// more than one. A source that two Hipparcos-2 objects, or two Tycho-2 ones,
// both name as their best neighbor is neither's alone, so it keeps neither
// identifier, and a DR4 source that is the probable match of two DR3 sources
// keeps neither DR3 designation.
func mergeRows(rows []resolve.Target) []resolve.Target {
	index := make(map[string]int, len(rows))
	out := make([]resolve.Target, 0, len(rows))

	for _, r := range rows {
		if k, seen := index[r.ID]; seen {
			out[k].Aliases = append(out[k].Aliases, r.Aliases...)

			continue
		}

		index[r.ID] = len(out)
		out = append(out, r)
	}

	for i := range out {
		out[i].Aliases = unambiguous(out[i].Aliases)
	}

	return out
}

// unambiguous is aliases with each repeat dropped, and with no "HIP ", "TYC "
// or "Gaia " alias at all where two different ones remain.
func unambiguous(aliases []string) []string {
	var out []string

	count := map[string]int{}

	for _, a := range aliases {
		if slices.Contains(out, a) {
			continue
		}

		out = append(out, a)

		if scheme, _, ok := strings.Cut(a, " "); ok {
			count[scheme]++
		}
	}

	return slices.DeleteFunc(out, func(a string) bool {
		scheme, _, _ := strings.Cut(a, " ")

		return (scheme == "HIP" || scheme == "TYC" || scheme == "Gaia") && count[scheme] > 1
	})
}

// readVOTable reads a VOTable answer.
func readVOTable(body io.Reader) (table, error) {
	t, err := votable.Read(body)
	if err != nil {
		// A web page is the archive being down, not a malformed result, and
		// a caller has to be able to tell those apart to know whether
		// retrying is worth anything. votable spots it; remote names it.
		if errors.Is(err, votable.ErrNotVOTable) {
			return table{}, fmt.Errorf("gaia: %w: %w", remote.ErrNotServingData, err)
		}

		return table{}, fmt.Errorf("gaia: %w", err)
	}

	col := make(map[string]int, len(t.Fields))
	for i, f := range t.Fields {
		col[f] = i
	}

	return table{col: col, rows: t.Rows, truncated: t.Truncated}, nil
}

// readCSV reads a CSV answer, which cannot say the archive cut it.
func readCSV(body io.Reader) (table, error) {
	reader := csv.NewReader(body)

	header, err := reader.Read()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return table{}, nil
		}

		return table{}, fmt.Errorf("gaia: failed to read CSV header: %w", err)
	}

	t := table{col: make(map[string]int, len(header))}
	for i, h := range header {
		t.col[h] = i
	}

	for {
		row, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return t, nil
		}

		if err != nil {
			return table{}, fmt.Errorf("gaia: read CSV: %w", err)
		}

		t.rows = append(t.rows, row)
	}
}

// targetFromRow turns one result row into a target, reporting false for a row
// that cannot be used.
//
// Shared by both serializations deliberately. They differ only in how bytes
// become cells; what a cell means — which column is the identifier, how a
// proper motion is scaled, how V follows from G and BP−RP — is the same
// question with the same answer, and two copies of it would be two things to
// keep in step.
//
// Every column is looked up before it is indexed. A missing name yields index
// zero from a map, so the previous form read column zero as though it were the
// one asked for, and a short row indexed past its end; both are reachable from
// a service that returns fewer columns than the query named.
func targetFromRow(row []string, col map[string]int, r Release) (resolve.Target, bool) {
	cell := func(name string) (string, bool) {
		i, ok := col[name]
		if !ok || i >= len(row) {
			return "", false
		}

		return row[i], true
	}

	number := func(name string) (float64, bool) {
		s, ok := cell(name)
		if !ok || s == "" {
			return 0, false
		}

		// NaN and the infinities parse, and VOTable allows NaN for a null
		// float. Read as absent, as an empty cell is (#1080).
		return finite.Parse(s)
	}

	id, ok := cell("source_id")
	if !ok || id == "" {
		return resolve.Target{}, false
	}

	// A row of ESA's DR3 cross-match pairs the source with a DR3 one, and is
	// kept only where ESA calls the pair a probable match: in every other row
	// the DR3 source is a neighbor, not the same object.
	var dr3Alias string

	if match, paired := cell("dr3_probable_match"); paired {
		dr3, _ := cell("dr3_source_id")
		if !probable(match) || !isNumber(dr3) {
			return resolve.Target{}, false
		}

		dr3Alias = "Gaia DR3 " + dr3
	}

	raDeg, okRA := number("ra")
	decDeg, okDec := number("dec")

	if !okRA || !okDec || !finite.Position(raDeg, decDeg) {
		// A row with an unparseable, missing or impossible position is
		// useless for astrometric cross-matching and worse than absent — drop
		// it rather than reporting a fake (0,0) as if it were real.
		return resolve.Target{}, false
	}

	// The designation is Gaia's own, as its designation column spells it,
	// and the identity key every other catalog's cross-identification of
	// the source carries: SIMBAD lists Barnard's star as "Gaia DR3
	// 4472832130942575872". A bare source ID is in no naming scheme, and the
	// same number can name different sources in two releases.
	designation := "Gaia " + r.String() + " " + id

	t := resolve.Target{
		ID:          id,
		Name:        designation,
		Designation: designation,
		Kind:        resolve.KindStar,
		Coord:       coord.NewICRS(angle.Deg(raDeg), angle.Deg(decDeg)),
		HasCoord:    true,
		Epoch:       rowEpoch(r, number),
		Catalog:     "Gaia " + r.String(),
	}

	if v, ok := number("pmra"); ok {
		t.PmRA = angle.Arcsec(v / 1000.0)
	}

	if v, ok := number("pmdec"); ok {
		t.PmDec = angle.Arcsec(v / 1000.0)
	}

	if v, ok := number("parallax"); ok {
		t.Parallax = angle.Arcsec(v / 1000.0)
	}

	t.AstrometricError = astrometricError(number)

	// DR4 names the solution its astrometry comes from. A binary-star one
	// places the source at its epoch only, and a caller has to be told.
	if origin, ok := cell("astrometry_origin"); ok && origin != "" && !linearOrigins[origin] {
		t.AstrometryModel = origin
	}

	if dr3Alias != "" {
		t.Aliases = append(t.Aliases, dr3Alias)
	}

	// A bright-star solution names the source ESA matched the star to, and
	// 0 where it matched none.
	if m, ok := cell("matched_source_id"); ok {
		if n, err := strconv.ParseUint(m, 10, 64); err == nil && n != 0 {
			t.Aliases = append(t.Aliases, "Gaia "+r.String()+" "+strconv.FormatUint(n, 10))
		}
	}

	// Gaia's own cross-match names the source's Hipparcos-2 and Tycho-2
	// counterparts, an identity key each that SIMBAD's cross-identifications
	// carry too.
	if id, ok := counterpart(cell, number, "hip_id", "hip_xm_flag"); ok {
		t.Aliases = append(t.Aliases, "HIP "+id)
	}

	if id, ok := counterpart(cell, number, "tyc_id", "tyc_xm_flag"); ok {
		t.Aliases = append(t.Aliases, "TYC "+id)
	}

	if v, ok := johnsonV(r, number); ok {
		t.VMag, t.HasVMag = v, true
	}

	return t, true
}

// probable reads ESA's verdict on a DR3 cross-match pair, as an archive
// writes the boolean: "true" in CSV, "T" in a binary VOTable, and 1 where
// the archive declares it a short, as ARI does.
func probable(s string) bool {
	return strings.EqualFold(s, "true") || strings.EqualFold(s, "t") || s == "1"
}

// rowEpoch is when a row's astrometry holds: its own ref_epoch, a Julian
// year in TCB, or the release's reference epoch where the row has none. A
// year outside 2014 to 2026, the years Gaia observed in with one to spare,
// is no solution's reference epoch, and is not believed.
func rowEpoch(r Release, number func(string) (float64, bool)) epoch.Time {
	if y, ok := number("ref_epoch"); ok && y >= 2014 && y <= 2026 {
		return julianEpoch(y)
	}

	return r.refEpoch()
}

// johnsonV is a row's Johnson V by its release's own relation: from G and
// BP−RP for DR3 (Riello et al. 2021), and from RP and BP−RP for DR4, whose
// passbands and calibration are new. A row with no color has its G stand in,
// within about 0.3 mag for most stars.
//
// Outside the colors a relation was fitted over its polynomial extrapolates,
// several magnitudes adrift by BP−RP = 7, so an L dwarf or a carbon star has
// no V rather than an invented one. This used to inline its own copy of the
// DR3 cubic and apply it at any color (#530).
func johnsonV(r Release, number func(string) (float64, bool)) (float64, bool) {
	g, okG := number("phot_g_mean_mag")

	bpRp, okC := number("bp_rp")
	if !okC {
		return g, okG
	}

	if r == DR4 {
		rp, okRP := number("phot_rp_mean_mag")
		if !okRP {
			return g, okG
		}

		return magnitude.GaiaDR4ToJohnsonV(rp, bpRp)
	}

	if !okG {
		return 0, false
	}

	return magnitude.GaiaGToJohnsonV(g, bpRp)
}

// astrometricError reads a row's position and proper-motion errors, in mas
// and mas/yr, and their correlations, through number. A cell the row does
// not have is left zero, which AstrometricError reads as unpublished.
func astrometricError(number func(string) (float64, bool)) resolve.AstrometricError {
	mas := func(name string) angle.Angle {
		v, _ := number(name)

		return angle.Arcsec(v / 1000)
	}

	corr := func(name string) float64 {
		v, _ := number(name)

		return v
	}

	return resolve.AstrometricError{
		RA: mas("ra_error"), Dec: mas("dec_error"),
		PmRA: mas("pmra_error"), PmDec: mas("pmdec_error"),
		RADec:     corr("ra_dec_corr"),
		RAPmRA:    corr("ra_pmra_corr"),
		RAPmDec:   corr("ra_pmdec_corr"),
		DecPmRA:   corr("dec_pmra_corr"),
		DecPmDec:  corr("dec_pmdec_corr"),
		PmRAPmDec: corr("pmra_pmdec_corr"),
	}
}

// ambiguousMatch is the cross-match flags that make a best neighbor no
// identity: the external object has multiples (1) or suspected duplicates
// (2), or Gaia resolves it into several sources (4).
const ambiguousMatch = 1 | 2 | 4

// counterpart reads a row's counterpart in one of Gaia's best-neighbor
// cross-matches: its identifier in column idCol, false where the row has
// none, or where flagCol marks the match ambiguous.
func counterpart(cell func(string) (string, bool), number func(string) (float64, bool), idCol, flagCol string) (string, bool) {
	id, ok := cell(idCol)
	if !ok || id == "" {
		return "", false
	}

	flag, ok := number(flagCol)
	if !ok || int(flag)&ambiguousMatch != 0 {
		return "", false
	}

	return id, true
}
