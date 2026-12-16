package mast

import (
	"cmp"
	"context"
	"fmt"
	"io/fs"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/catalog/internal/finite"
	"github.com/TuSKan/astrogo/catalog/resolve"
	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/remote"
)

// FuzzResolveObject serves MAST's name-resolution answer from fuzzed bytes and
// resolves a name against it, so what the fuzzer decodes reaches everything
// that reads it: the content sniffing that picks XML or JSON, both decoders,
// the error status and the target built from each match (#1057).
//
// The property is the one every parser of someone else's bytes here is held
// to: it returns, and never panics. It also never yields a target alongside an
// error, every target carries the provider's own catalog name, and a target
// that claims a position has a finite one with its declination in range
// (#1080): encoding/xml and encoding/json both decode NaN and the infinities.
func FuzzResolveObject(f *testing.F) {
	f.Add(`{"resolvedCoordinate":[{"canonicalName":"M  31","ra":10.684708,"decl":41.26875}],"status":""}`)
	f.Add(`{"status":"ERROR","msg":"unresolvable"}`)
	f.Add(`{"resolvedCoordinate":[{"canonicalName":"no position"}]}`)
	f.Add(`<?xml version="1.0" encoding="UTF-8"?><ns2:resolvedItems xmlns:ns2="santa.stsci.edu">` +
		`<resolvedCoordinate><canonicalName>M  31</canonicalName><dec>41.26875</dec>` +
		`<ra>10.684708</ra></resolvedCoordinate><status></status></ns2:resolvedItems>`)
	f.Add(`<resolvedItems><resolvedCoordinate><ra>NaN</ra><dec>Inf</dec></resolvedCoordinate></resolvedItems>`)
	f.Add(`<resolvedItems><resolvedCoordinate><canonicalName>pole</canonicalName><ra>10</ra><dec>95</dec>` +
		`</resolvedCoordinate></resolvedItems>`)
	f.Add(`<`)
	f.Add(``)

	var answer atomic.Pointer[string]

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if a := answer.Load(); a != nil {
			_, _ = w.Write([]byte(*a))
		}
	}))
	f.Cleanup(server.Close)

	scope := remote.Capture(remote.MAST)
	f.Cleanup(scope.Restore)

	if err := remote.SetURL(remote.MAST, server.URL); err != nil {
		f.Fatal(err)
	}

	f.Fuzz(func(t *testing.T, body string) {
		answer.Store(&body)

		New().ResolveObject(context.Background(), resolve.ObjectRequest{Query: "M31", Limit: 10})(
			func(tgt resolve.Target, err error) bool {
				if err != nil && (tgt.ID != "" || tgt.Name != "" || tgt.HasCoord) {
					t.Errorf("ResolveObject yielded the target %q alongside %v", tgt.Name, err)
				}

				if err == nil && tgt.Catalog != "mast" {
					t.Errorf("ResolveObject yielded a target from catalog %q", tgt.Catalog)
				}

				if err == nil && tgt.HasCoord {
					ra, dec := tgt.Coord.RA().Degrees(), tgt.Coord.Dec().Degrees()
					if math.IsNaN(ra) || math.IsInf(ra, 0) || math.IsNaN(dec) || math.IsInf(dec, 0) ||
						dec < -90 || dec > 90 {
						t.Errorf("ResolveObject yielded %q with a position it cannot have: RA %v, Dec %v",
							tgt.Name, ra, dec)
					}
				}

				return true
			})
	})
}

// FuzzTESSLightCurves serves MAST's CAOM answer from fuzzed bytes and lists
// from it WASP-4's TESS light curves, and those within 1° of WASP-4, through
// the decoder, the status and paging checks and the row checks.
//
// The property: each returns and never panics, gives no light curve
// alongside an error, and every light curve it gives is of a star in a
// sector and at an exposure, at a valid path under the sector's directory
// for the star, at a position in the cone, in order; the star is WASP-4 for
// the first. The path matters most: it becomes a cache key, which a name
// from the answer must not lead out of.
func FuzzTESSLightCurves(f *testing.F) {
	f.Add(`{"status":"COMPLETE","msg":"","data":[{"sequence_number":2,"t_exptime":120,` +
		`"dataURL":"mast:TESS/product/tess2018234235059-s0002-0000000402026209-0121-s_lc.fits",` +
		`"target_name":"402026209","s_ra":353.562857592931,"s_dec":-42.06140263014}],"paging":{"rowsFiltered":1}}`)
	f.Add(`{"status":"COMPLETE","msg":"","data":[{"sequence_number":28,"t_exptime":20,` +
		`"dataURL":"mast:TESS/product/tess2020212050318-s0028-0000000144276409-0190-a_fast-lc.fits",` +
		`"target_name":"144276409","s_ra":353.71077889389,"s_dec":-42.0910176976947},` +
		`{"sequence_number":28,"t_exptime":120,` +
		`"dataURL":"mast:TESS/product/tess2020212050318-s0028-0000000402026209-0190-s_lc.fits",` +
		`"target_name":"402026209","s_ra":353.562857592931,"s_dec":-42.06140263014}],"paging":{"rowsFiltered":2}}`)
	f.Add(`{"status":"COMPLETE","msg":"","data":[{"sequence_number":28,"t_exptime":120,` +
		`"dataURL":"mast:TESS/product/tess2020212050318-s0028-0000000144276409-0190-s_lc.fits",` +
		`"target_name":"144276409","s_ra":null,"s_dec":95}],"paging":{"rowsFiltered":1}}`)
	f.Add(`{"status":"COMPLETE","msg":"","data":[{"sequence_number":36,"t_exptime":120,` +
		`"dataURL":"mast:TESS/product/tess2018206190142-s0001-s0036-0000000402026209-00471_dvt.fits",` +
		`"target_name":"402026209"}],"paging":{"rowsFiltered":1}}`)
	f.Add(`{"status":"COMPLETE","msg":"","data":[{"sequence_number":2,"t_exptime":120,` +
		`"dataURL":"mast:TESS/product/../tess-s0002-0000000402026209-_lc.fits","target_name":"402026209"}]}`)
	f.Add(`{"status" : "COMPLETE","msg" : "","data":[],"paging":{"rowsFiltered":0}}`)
	f.Add(`{"status" : "ERROR","msg" : "Request failed."}`)
	f.Add(`{"status":"EXECUTING"}`)
	f.Add(`{`)
	f.Add(``)

	var answer atomic.Pointer[string]

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if a := answer.Load(); a != nil {
			_, _ = w.Write([]byte(*a))
		}
	}))
	f.Cleanup(server.Close)

	scope := remote.Capture(remote.MAST)
	f.Cleanup(scope.Restore)

	if err := remote.SetURL(remote.MAST, server.URL); err != nil {
		f.Fatal(err)
	}

	f.Fuzz(func(t *testing.T, body string) {
		answer.Store(&body)

		curves, err := TESSLightCurves(context.Background(), wasp4)
		checkFuzzedCurves(t, "TESSLightCurves", curves, err)

		for _, c := range curves {
			if c.TIC != wasp4 {
				t.Errorf("light curve %+v is not one of WASP-4's", c)
			}
		}

		curves, err = TESSLightCurvesWithin(context.Background(), wasp4Position, angle.Deg(1))
		checkFuzzedCurves(t, "TESSLightCurvesWithin", curves, err)

		for _, c := range curves {
			if sep := coord.Separation(wasp4Position, c.Position); !(sep.Degrees() <= 1) {
				t.Errorf("light curve %+v is %v from the cone's center", c, sep)
			}
		}
	})
}

// checkFuzzedCurves checks what a listing gave from a fuzzed answer: no
// light curve alongside an error, and each of a star in a sector and at an
// exposure, at a file in the sector's directory for the star, in order.
func checkFuzzedCurves(t *testing.T, name string, curves []TESSLightCurve, err error) {
	t.Helper()

	if err != nil {
		if curves != nil {
			t.Errorf("%s gave %d light curves alongside %v", name, len(curves), err)
		}

		return
	}

	for i, c := range curves {
		padded := fmt.Sprintf("%016d", c.TIC)
		dir := fmt.Sprintf("s%04d/%s/%s/%s/%s/", c.Sector, padded[0:4], padded[4:8], padded[8:12], padded[12:16])
		file, inDir := strings.CutPrefix(c.Name, dir)

		if c.TIC <= 0 || c.Sector <= 0 || !(c.Exposure > 0) || math.IsInf(c.Exposure.Seconds(), 0) {
			t.Errorf("%s: light curve %+v is not a star's, in a sector at an exposure", name, c)
		}

		if !inDir || !fs.ValidPath(c.Name) || strings.ContainsAny(file, "/\\") || file == "." || file == ".." {
			t.Errorf("%s: light curve %+v is not at a file in %s", name, c, dir)
		}

		if c.Position.Validate() != nil || !finite.Is(c.Position.RA().Degrees()) {
			t.Errorf("%s: light curve %+v is at no position", name, c)
		}

		if i > 0 {
			a := curves[i-1]
			if cmp.Or(cmp.Compare(a.TIC, c.TIC), cmp.Compare(a.Sector, c.Sector), cmp.Compare(a.Exposure, c.Exposure)) > 0 {
				t.Errorf("%s: light curves %+v and %+v are out of order", name, a, c)
			}
		}
	}
}
