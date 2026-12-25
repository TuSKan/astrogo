package remote_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/catalog/gaia"
	"github.com/TuSKan/astrogo/catalog/resolve"
	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/internal/testutil"
	"github.com/TuSKan/astrogo/remote"
)

// oneSource is an archive's answer with one source, which a provider reads as a
// source and as an eclipsing binary alike.
const oneSource = `<?xml version="1.0"?>
<VOTABLE version="1.4"><RESOURCE type="results"><INFO name="QUERY_STATUS" value="OK"/>
<TABLE><FIELD name="source_id" datatype="long"/><FIELD name="ra" datatype="double"/>
<FIELD name="dec" datatype="double"/><FIELD name="frequency" datatype="double"/>
<DATA><TABLEDATA><TR><TD>1</TD><TD>10</TD><TD>40</TD><TD>0.5</TD></TR></TABLEDATA></DATA></TABLE>
</RESOURCE></VOTABLE>`

// TestAGaiaQueryIsSentOnlyToArchivesWithItsRelease: with Gaia@AIP in
// maintenance and ESA turning everyone away, as on 2026-12-16, a DR3 query is
// not sent to ARI Heidelberg, which serves DR4 alone and refuses it as
// malformed, so the caller is told of the outage; a DR4 query is, and ARI
// answers it. It is so from either archive's endpoint and for every query a
// provider makes (#1366).
//
//nolint:paralleltest // serves the endpoints of remote.Default, which the provider asks
func TestAGaiaQueryIsSentOnlyToArchivesWithItsRelease(t *testing.T) {
	const ari = "https://gaia.ari.uni-heidelberg.de/tap/sync"

	host := func(answer http.HandlerFunc) string {
		srv := httptest.NewServer(answer)
		t.Cleanup(srv.Close)

		return srv.URL + "/sync"
	}

	var ariAsked atomic.Int32

	servers := map[string]string{
		"https://gaia.aip.de/tap/sync": host(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusMethodNotAllowed)
		}),
		"https://gea.esac.esa.int/tap-server/tap/sync": host(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", "3600")
			w.WriteHeader(http.StatusTooManyRequests)
		}),
		ari: host(func(w http.ResponseWriter, r *http.Request) {
			ariAsked.Add(1)

			if query := r.PostFormValue("QUERY"); !strings.Contains(query, "gaiadr4.") || strings.Contains(query, "gaiadr3.") {
				http.Error(w, "Incorrect ADQL query: Unknown table", http.StatusBadRequest)

				return
			}

			_, _ = io.WriteString(w, oneSource)
		}),
	}

	t.Cleanup(remote.Capture(remote.GaiaAIP, remote.GaiaTAP).Restore)

	for _, id := range []remote.EndpointID{remote.GaiaAIP, remote.GaiaTAP} {
		ep, _ := remote.Lookup(id)
		ep.URL = servers[ep.URL]

		for i, m := range ep.Mirrors {
			ep.Mirrors[i].URL = servers[m.URL]
		}

		remote.Default().SetEndpoint(ep)
	}

	req := resolve.ConeRequest{Center: coord.NewICRS(angle.Deg(10), angle.Deg(40)), Radius: angle.Deg(1)}

	queries := map[string]func(p *gaia.Provider, r gaia.Release) (int, error){
		"ConeSearch": func(p *gaia.Provider, _ gaia.Release) (int, error) {
			got, err := resolve.Drain(p.ConeSearch(t.Context(), req), 0)

			return len(got), err
		},
		"ResolveIdentifiers": func(p *gaia.Provider, r gaia.Release) (int, error) {
			ids := []resolve.Identifier{resolve.ParseIdentifier("Gaia " + r.String() + " 1")}
			got, err := resolve.Drain(p.ResolveIdentifiers(t.Context(), ids), 0)

			return len(got), err
		},
		"EclipsingBinaries": func(p *gaia.Provider, _ gaia.Release) (int, error) {
			got, err := p.EclipsingBinaries(t.Context(), req)

			return len(got), err
		},
	}

	for _, id := range []remote.EndpointID{remote.GaiaAIP, remote.GaiaTAP} {
		for _, release := range []gaia.Release{gaia.DR3, gaia.DR4} {
			for name, query := range queries {
				t.Run(string(id)+"/"+release.String()+"/"+name, func(t *testing.T) {
					p, err := gaia.New(id, gaia.WithRelease(release))
					if err != nil {
						t.Fatal(err)
					}

					ariAsked.Store(0)

					got, err := query(p, release)
					asked := ariAsked.Load()

					if release == gaia.DR4 {
						if err != nil || got != 1 || asked == 0 {
							t.Errorf("%d sources, %v, with ARI asked %d times; want its one", got, err, asked)
						}

						return
					}

					if _, outage := testutil.UpstreamFailure(err); err == nil || !outage || asked != 0 {
						t.Errorf("%d sources, %v, with ARI asked %d times; want an outage and ARI not asked", got, err, asked)
					}
				})
			}
		}
	}
}
