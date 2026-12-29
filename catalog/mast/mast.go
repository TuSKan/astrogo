package mast

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/catalog/internal/finite"
	"github.com/TuSKan/astrogo/catalog/resolve"
	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/remote"
)

// ErrAPIError indicates a MAST API error response.
var ErrAPIError = errors.New("mast: API error")

// Provider implements the resolve.Provider interface for the MAST catalog.
type Provider struct {
	client *remote.Client
	cache  resolve.Cache
}

// New creates a new MAST provider.
func New() *Provider {
	client := remote.Default()

	return &Provider{
		client: client,
		cache:  resolve.NewMapCache(),
	}
}

// Name returns the name of the provider.
func (p *Provider) Name() string { return "mast" }

// Capabilities returns the capabilities of the provider.
func (p *Provider) Capabilities() []resolve.Capability {
	return []resolve.Capability{resolve.CapObjectResolution}
}

// Resolve resolves a query to a target.
//
// A name that is not in one of MAST's own catalogs, as "TIC 402026209" is, MAST
// asks SIMBAD and NED for. While it reports that it cannot reach SIMBAD, an
// object that another service gave for such a name is [ErrAPIError], since it may
// not be the one asked for: NED answers for the star lam Cen with the nebula
// IC 2944.
func (p *Provider) Resolve(ctx context.Context, query string) (resolve.Target, error) {
	targets, err := p.Search(ctx, query)
	if err != nil {
		return resolve.Target{}, err
	}

	if len(targets) == 0 {
		return resolve.Target{}, fmt.Errorf("%w: %q in mast", resolve.ErrNotFound, query)
	}

	return targets[0], nil
}

// Search searches for targets matching the query. It fails when
// [Provider.Resolve] does, but for a name that MAST does not know, which is no
// target and no error.
func (p *Provider) Search(ctx context.Context, query string) ([]resolve.Target, error) {
	req := resolve.ObjectRequest{Query: query, Limit: 10}

	targets, err := resolve.Drain(p.ResolveObject(ctx, req), 10)
	if err != nil {
		return nil, fmt.Errorf("searching for %q: %w", query, err)
	}

	return targets, nil
}

// ResolveObject resolves a query to its targets, and fails as [Provider.Search]
// does.
func (p *Provider) ResolveObject(ctx context.Context, req resolve.ObjectRequest) resolve.SeqIterator[resolve.Target] {
	cacheKey := "resolve:mast:" + resolve.Normalize(req.Query)
	if seq, ok := p.cache.Get(cacheKey); ok {
		return seq
	}

	payload := map[string]any{
		"service": "Mast.Name.Lookup",
		"format":  "json",
		"params": map[string]string{
			"input": req.Query,
		},
	}

	b, err := json.Marshal(payload)
	if err != nil {
		return resolve.SliceSeq([]resolve.Target{})
	}

	v := url.Values{}
	v.Set("request", string(b))

	return func(yield func(resolve.Target, error) bool) {
		body, err := p.client.PostForm(ctx, remote.MAST, "", v)
		if err != nil {
			yield(resolve.Target{}, err)
			return
		}
		defer func() { _ = body.Close() }()

		data, err := io.ReadAll(body)
		if err != nil {
			yield(resolve.Target{}, fmt.Errorf("mast: read response: %w", err))
			return
		}

		// The request above always sets "format": "json", but MAST has been
		// observed to ignore it and return its default XML body anyway —
		// sniff the actual content instead of trusting the requested format.
		var (
			matches []match
			status  string
		)

		if trimmed := bytes.TrimSpace(data); len(trimmed) > 0 && trimmed[0] == '<' {
			var xmlPayload struct {
				Status             string `xml:"status"`
				ResolvedCoordinate []struct {
					CanonicalName string   `xml:"canonicalName"`
					Resolver      string   `xml:"resolver"`
					RA            *float64 `xml:"ra"`
					Dec           *float64 `xml:"dec"`
				} `xml:"resolvedCoordinate"`
			}

			if err := xml.Unmarshal(data, &xmlPayload); err != nil {
				yield(resolve.Target{}, fmt.Errorf("mast: decode XML response: %w", err))
				return
			}

			status = xmlPayload.Status

			for _, m := range xmlPayload.ResolvedCoordinate {
				matches = append(matches, match{m.CanonicalName, m.Resolver, m.RA, m.Dec})
			}
		} else {
			var jsonPayload struct {
				Status             string `json:"status"`
				Msg                string `json:"msg"`
				ResolvedCoordinate []struct {
					CanonicalName string   `json:"canonicalName"`
					Resolver      string   `json:"resolver"`
					RA            *float64 `json:"ra"`
					Decl          *float64 `json:"decl"`
				} `json:"resolvedCoordinate"`
			}

			if err := json.Unmarshal(data, &jsonPayload); err != nil {
				yield(resolve.Target{}, fmt.Errorf("mast: decode response: %w", err))
				return
			}

			if jsonPayload.Status == "ERROR" {
				yield(resolve.Target{}, fmt.Errorf("%w: %s", ErrAPIError, jsonPayload.Msg))
				return
			}

			status = jsonPayload.Status

			for _, m := range jsonPayload.ResolvedCoordinate {
				matches = append(matches, match{m.CanonicalName, m.Resolver, m.RA, m.Decl})
			}
		}

		matches, err = answered(status, matches)
		if err != nil {
			yield(resolve.Target{}, err)
			return
		}

		targets := make([]resolve.Target, 0, len(matches))
		for _, m := range matches {
			targets = append(targets, newMASTTarget(m.name, m.ra, m.dec))
		}

		if err := p.cache.Set(cacheKey, targets); err != nil {
			yield(resolve.Target{}, err)
			return
		}

		for _, t := range targets {
			if !yield(t, nil) {
				return
			}
		}
	}
}

// match is one decoded resolvedCoordinate, in either the XML or JSON response
// shape: an object, and the service MAST has it from.
type match struct {
	name, service string
	ra, dec       *float64
}

// answered is those of matches that answer for the name, by the status MAST gave
// beside them, or an error when a service that MAST asked did not answer and none
// of them stands in for it.
//
// MAST says that one did not in the status of a 200 ("SantaError: Unable to
// connect to SimbadCFA Service"). With no match, it means that the name is not
// known to be unknown. When it was SIMBAD, MAST went on to services that take a
// name more loosely, so only what SIMBAD gave answers for it. On 2026-12-28 NED
// gave the star lam Cen as the nebula IC 2944, at the star's position, and the
// galaxy UGC 12158 as "SN 2004ef HOST". A caller that goes on by the name, as a
// Resolver does to match catalogs, has another object.
//
// A "SantaWarning" names a service that MAST has stopped asking, and comes with
// what it has kept of SIMBAD's answers too.
func answered(status string, matches []match) ([]match, error) {
	var failed, simbad bool

	for part := range strings.SplitSeq(status, "Santa") {
		if reason, isError := strings.CutPrefix(part, "Error"); isError {
			failed = true
			simbad = simbad || isSIMBAD(reason)
		}
	}

	kept := matches
	if simbad {
		kept = slices.DeleteFunc(slices.Clone(matches), func(m match) bool { return !isSIMBAD(m.service) })
	}

	switch {
	case !failed || len(kept) > 0:
		return kept, nil
	case len(matches) == 0:
		return nil, fmt.Errorf("%w: %s", ErrAPIError, status)
	default:
		return nil, fmt.Errorf("%w: %s; %q, which %s gave instead, may be another object",
			ErrAPIError, status, matches[0].name, cmp.Or(matches[0].service, "another service"))
	}
}

// isSIMBAD reports whether s names SIMBAD, at CDS or its mirror at the CfA, which
// MAST writes "SIMBAD", "SIMBADCFA" and "SimbadCFA".
func isSIMBAD(s string) bool { return strings.Contains(strings.ToUpper(s), "SIMBAD") }

// newMASTTarget builds a resolve.Target from one match.
//
// ra/dec are pointers rather than bare float64 so a genuinely-absent field
// (no <ra> element, no "ra" JSON key) decodes to nil instead of a
// masquerading 0.0 — HasCoord is only set true when both are actually
// present, matching how every other astrogo catalog provider treats a
// missing position as absent rather than real.
//
// Catalog is always "mast" (consistent with every other provider setting
// Catalog to its own name), never the relayed sub-resolver name (NED,
// Simbad, VizieR) MAST's Name.Lookup service internally used to answer, so
// Catalog keeps one consistent meaning ("which provider produced this row")
// across the whole package.
//
// The sub-resolver's name is not kept as an alias either, as it once was. An
// alias is a name of the object, and catalog.Resolver and xmatch match on
// aliases: with "SIMBAD" on every MAST result, xmatch paired M31 with M33 and
// with Vega (#612).
//
// Epoch defaults to epoch.J2000() as a best-effort assumption: the API doesn't
// report which sub-resolver's native epoch actually answered, but
// SIMBAD/NED name-lookup responses are conventionally J2000.
func newMASTTarget(canonicalName string, ra, dec *float64) resolve.Target {
	t := resolve.Target{
		ID:      canonicalName,
		Name:    canonicalName,
		Catalog: "mast",
		Epoch:   epoch.J2000(),
	}

	// encoding/xml and encoding/json decode into a float64 through
	// strconv.ParseFloat, which accepts NaN and the infinities. A position
	// like that, or an impossible one, is read as absent (#1080).
	if ra != nil && dec != nil && finite.Position(*ra, *dec) {
		t.Coord = coord.NewICRS(angle.Deg(*ra), angle.Deg(*dec))
		t.HasCoord = true
	}

	return t
}
