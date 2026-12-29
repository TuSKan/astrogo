package mast

import (
	"cmp"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/TuSKan/astrogo/catalog/resolve"
)

// serveMAST answers every Name.Lookup request with body and counts the
// requests it was asked.
func serveMAST(t *testing.T, body string) *atomic.Int32 {
	t.Helper()

	var asked atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)

	redirect(t, srv.URL)

	return &asked
}

// twoMatches is a Name.Lookup answer that resolved one name to two objects,
// in the order MAST ranks them.
const twoMatches = `{"status":"COMPLETE","resolvedCoordinate":[
	{"canonicalName":"MESSIER 031","ra":10.684,"decl":41.269},
	{"canonicalName":"MESSIER 032","ra":10.674,"decl":40.865}]}`

// TestResolveReturnsTheFirstOfSeveralMatches: Resolve answers with MAST's
// first match, and Search with all of them in MAST's order.
func TestResolveReturnsTheFirstOfSeveralMatches(t *testing.T) {
	serveMAST(t, twoMatches)

	got, err := New().Resolve(t.Context(), "M31")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}

	if got.ID != "MESSIER 031" {
		t.Errorf("Resolve = %q, want MAST's first match", got.ID)
	}

	all, err := New().Search(t.Context(), "M31")
	if err != nil {
		t.Fatalf("Search: %v", err)
	}

	if len(all) != 2 || all[0].ID != "MESSIER 031" || all[1].ID != "MESSIER 032" {
		t.Errorf("Search = %v, want both matches in MAST's order", ids(all))
	}
}

// TestResolveReportsANameMASTDoesNotKnow: an answer with no match is
// resolve.ErrNotFound from Resolve, and an empty result, not an error, from
// Search. The distinction is what lets catalog.Resolver tell "nobody knows
// it" from "somebody could not be asked".
func TestResolveReportsANameMASTDoesNotKnow(t *testing.T) {
	serveMAST(t, `{"status":"COMPLETE","resolvedCoordinate":[]}`)

	if _, err := New().Resolve(t.Context(), "no such object"); !errors.Is(err, resolve.ErrNotFound) {
		t.Errorf("Resolve = %v, want resolve.ErrNotFound", err)
	}

	all, err := New().Search(t.Context(), "no such object")
	if err != nil || len(all) != 0 {
		t.Errorf("Search = %v, %v; want no targets and no error", ids(all), err)
	}
}

// TestResolveAndSearchReportAServiceError: MAST's own error status reaches
// both callers as ErrAPIError, with its message, never as "not found".
func TestResolveAndSearchReportAServiceError(t *testing.T) {
	serveMAST(t, `{"status":"ERROR","msg":"service unavailable"}`)

	if _, err := New().Resolve(t.Context(), "M31"); !errors.Is(err, ErrAPIError) {
		t.Errorf("Resolve = %v, want ErrAPIError", err)
	}

	if _, err := New().Search(t.Context(), "M31"); !errors.Is(err, ErrAPIError) {
		t.Errorf("Search = %v, want ErrAPIError", err)
	}
}

// xmlAnswer is a Name.Lookup answer in the XML that MAST sends for the JSON it
// was asked for: objects, and a status.
func xmlAnswer(objects, status string) string {
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><ns2:resolvedItems xmlns:ns2="santa.stsci.edu">` +
		objects + `<status>` + status + `</status></ns2:resolvedItems>`
}

// The two statuses MAST gave on 2026-12-25, with SIMBAD out: for a name it had
// to ask another service for, and for one it had kept.
const (
	simbadOut     = "SantaError: Unable to connect to SimbadCFA Service, SantaWarning: Disabled resolver SIMBAD"
	simbadRetired = "SantaWarning: Disabled resolver SIMBAD"
)

// TestMASTsOwnOutageIsNotAnUnknownName: MAST asks SIMBAD for a name, and
// reports that it could not in the status of a 200 without an object. That was
// read, and kept, as MAST holding no such name.
func TestMASTsOwnOutageIsNotAnUnknownName(t *testing.T) {
	answer := xmlAnswer("", simbadOut)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(srv.Close)

	redirect(t, srv.URL)

	p := New()

	for _, outage := range []string{answer, `{"status":"` + simbadOut + `","resolvedCoordinate":[]}`} {
		answer = outage

		if _, err := p.Resolve(t.Context(), "Merope"); !errors.Is(err, ErrAPIError) || errors.Is(err, resolve.ErrNotFound) ||
			!strings.Contains(err.Error(), "SimbadCFA") {
			t.Errorf("Resolve = %v, want ErrAPIError with MAST's status", err)
		}

		if all, err := p.Search(t.Context(), "Merope"); !errors.Is(err, ErrAPIError) || len(all) != 0 {
			t.Errorf("Search = %v, %v; want ErrAPIError", ids(all), err)
		}
	}

	answer = xmlAnswer("", simbadRetired)

	if _, err := New().Resolve(t.Context(), "Merope"); !errors.Is(err, resolve.ErrNotFound) {
		t.Errorf("a warning alone: Resolve = %v, want resolve.ErrNotFound", err)
	}

	answer = xmlAnswer(`<resolvedCoordinate><canonicalName>*  23 Tau</canonicalName><dec>23.9483589381167</dec>`+
		`<ra>56.5816078630671</ra></resolvedCoordinate>`, simbadRetired)

	if got, err := p.Resolve(t.Context(), "Merope"); err != nil || got.ID != "*  23 Tau" {
		t.Errorf("MAST back: Resolve = %q, %v; want the star", got.ID, err)
	}
}

// matchFrom is one object of a Name.Lookup answer, from service and named after
// it, in XML and in JSON. No service is an answer that names none.
func matchFrom(service string) (name, asXML, asJSON string) {
	name = strings.TrimSpace(service + " object")
	asXML = `<resolvedCoordinate><canonicalName>` + name + `</canonicalName><dec>-63.37</dec><ra>173.95</ra>`
	asJSON = `{"canonicalName":"` + name + `","ra":173.95,"decl":-63.37`

	if service != "" {
		asXML += `<resolver>` + service + `</resolver>`
		asJSON += `,"resolver":"` + service + `"`
	}

	return name, asXML + `</resolvedCoordinate>`, asJSON + `}`
}

// TestAnObjectInSIMBADsPlaceIsAnError: while MAST cannot reach SIMBAD, it passes
// on what another service has for a name, which can be another object: for the
// star lam Cen, NED's nebula IC 2944 (#1395). An object that SIMBAD gave, and any
// object while SIMBAD answers, is returned.
func TestAnObjectInSIMBADsPlaceIsAnError(t *testing.T) {
	const nedOut = "SantaError: Unable to connect to NED Service"

	for _, tc := range []struct {
		name, status string
		services     []string // of each object, in MAST's order
		want         []string // those whose object is returned; none is an error
	}{
		{"NED's, SIMBAD out", simbadOut, []string{"NED"}, nil},
		{"VizieR's, SIMBAD out", simbadOut, []string{"VIZIER"}, nil},
		{"nobody's, SIMBAD out", simbadOut, []string{""}, nil},
		{"NED's and VizieR's, SIMBAD out", simbadOut, []string{"NED", "VIZIER"}, nil},
		{"VizieR's, NED and SIMBAD out", nedOut + ", " + simbadOut, []string{"VIZIER"}, nil},
		{"VizieR's, SIMBAD and NED out", simbadOut + ", " + nedOut, []string{"VIZIER"}, nil},
		{"none, NED out", nedOut, nil, nil},
		{"SIMBAD's, its mirror out", simbadOut, []string{"SIMBAD"}, []string{"SIMBAD"}},
		{"the mirror's, the mirror out", simbadOut, []string{"SIMBADCFA"}, []string{"SIMBADCFA"}},
		{"NED's and SIMBAD's, SIMBAD out", simbadOut, []string{"NED", "SIMBAD"}, []string{"SIMBAD"}},
		{"SIMBAD's and NED's, SIMBAD out", simbadOut, []string{"SIMBAD", "NED"}, []string{"SIMBAD"}},
		{"SIMBAD's, NED out", nedOut, []string{"SIMBAD"}, []string{"SIMBAD"}},
		{"NED's, a warning alone", simbadRetired, []string{"NED"}, []string{"NED"}},
		{"NED's, another service out", "SantaError: Unable to connect to VizieR Service, " + simbadRetired, []string{"NED"}, []string{"NED"}},
		{"NED's and SIMBAD's, all well", "", []string{"NED", "SIMBAD"}, []string{"NED", "SIMBAD"}},
	} {
		names, asXML, asJSON := make([]string, len(tc.services)), make([]string, len(tc.services)), make([]string, len(tc.services))
		for i, service := range tc.services {
			names[i], asXML[i], asJSON[i] = matchFrom(service)
		}

		for shape, answer := range map[string]string{
			"XML":  xmlAnswer(strings.Join(asXML, ""), tc.status),
			"JSON": `{"status":"` + tc.status + `","resolvedCoordinate":[` + strings.Join(asJSON, ",") + `]}`,
		} {
			t.Run(tc.name+", "+shape, func(t *testing.T) {
				asked := serveMAST(t, answer)
				p := New()

				got, err := p.Resolve(t.Context(), "lam Cen")
				all, searchErr := p.Search(t.Context(), "lam Cen")

				if len(tc.want) > 0 {
					want := make([]string, len(tc.want))
					for i, service := range tc.want {
						want[i], _, _ = matchFrom(service)
					}

					if err != nil || got.ID != want[0] || !got.HasCoord {
						t.Errorf("Resolve = %q, %v; want %q with its position", got.ID, err, want[0])
					}

					if searchErr != nil || !slices.Equal(ids(all), want) {
						t.Errorf("Search = %q, %v; want %q", ids(all), searchErr, want)
					}

					return
				}

				said := []string{tc.status}
				if len(names) > 0 {
					said = append(said, names[0], cmp.Or(tc.services[0], "another service"))
				}

				for _, err := range []error{err, searchErr} {
					if !errors.Is(err, ErrAPIError) || errors.Is(err, resolve.ErrNotFound) {
						t.Fatalf("Resolve = %q and Search = %q: %v; want ErrAPIError", got.ID, ids(all), err)
					}

					for _, want := range said {
						if !strings.Contains(err.Error(), want) {
							t.Errorf("%v does not say %q", err, want)
						}
					}
				}

				// The iterator does not give the object before the error.
				yields := 0

				p.ResolveObject(t.Context(), resolve.ObjectRequest{Query: "lam Cen"})(func(got resolve.Target, err error) bool {
					yields++

					if got.ID != "" || !errors.Is(err, ErrAPIError) {
						t.Errorf("ResolveObject yields %q, %v; want ErrAPIError alone", got.ID, err)
					}

					return true
				})

				if yields != 1 {
					t.Errorf("ResolveObject yields %d times, want once", yields)
				}

				// The outage is not kept: the name is asked for again.
				if n := asked.Load(); n != 3 {
					t.Errorf("MAST was asked %d times by three calls, want three", n)
				}
			})
		}
	}
}

// TestAResolvedNameIsAskedOnce: a provider keeps what MAST answered, so the
// same name asked again, however it is spelled, is served without a second
// request, and with the same answer.
func TestAResolvedNameIsAskedOnce(t *testing.T) {
	asked := serveMAST(t, twoMatches)
	p := New()

	first, err := p.Search(t.Context(), "M31")
	if err != nil {
		t.Fatalf("first Search: %v", err)
	}

	// resolve.Normalize folds case, spaces and "Messier" into one key.
	again, err := p.Search(t.Context(), "  messier 31 ")
	if err != nil {
		t.Fatalf("second Search: %v", err)
	}

	if n := asked.Load(); n != 1 {
		t.Errorf("MAST was asked %d times for one name, want once", n)
	}

	if len(again) != len(first) || again[0].ID != first[0].ID {
		t.Errorf("the repeat answered %v, the first %v", ids(again), ids(first))
	}
}

// TestResolveObjectStopsWhenTheCallerDoes: a caller that stops after the
// first target is given no more, and what MAST answered is still kept whole
// for the next caller.
func TestResolveObjectStopsWhenTheCallerDoes(t *testing.T) {
	asked := serveMAST(t, twoMatches)
	p := New()

	var seen int

	for _, err := range p.ResolveObject(t.Context(), resolve.ObjectRequest{Query: "M31"}) {
		if err != nil {
			t.Fatalf("ResolveObject: %v", err)
		}

		seen++

		break
	}

	if seen != 1 {
		t.Errorf("the iterator yielded %d targets after the caller stopped at one", seen)
	}

	all, err := p.Search(t.Context(), "M31")
	if err != nil {
		t.Fatalf("Search: %v", err)
	}

	if len(all) != 2 || asked.Load() != 1 {
		t.Errorf("after an early stop the kept answer has %d targets and MAST was asked %d times; want 2 and once",
			len(all), asked.Load())
	}
}

// TestResolveReportsATruncatedAnswer: a body cut short of its declared length
// is a read error, not a shorter document to decode.
func TestResolveReportsATruncatedAnswer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(twoMatches)))
		_, _ = io.WriteString(w, twoMatches[:len(twoMatches)/2])
	}))
	t.Cleanup(srv.Close)

	redirect(t, srv.URL)

	if _, err := New().Resolve(t.Context(), "M31"); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("Resolve = %v, want the truncation reported as io.ErrUnexpectedEOF", err)
	}
}

// ids lists the targets' IDs for a failure message.
func ids(ts []resolve.Target) []string {
	out := make([]string, len(ts))
	for i, t := range ts {
		out[i] = t.ID
	}

	return out
}
