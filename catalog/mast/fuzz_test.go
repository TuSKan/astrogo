package mast

import (
	"context"
	"fmt"
	"io/fs"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/TuSKan/astrogo/catalog/resolve"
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
// WASP-4's TESS light curves from it, through the decoder, the status and
// paging checks and the row checks.
//
// The property: it returns and never panics, gives no light curve alongside
// an error, and every light curve it gives is WASP-4's, in a sector and at an
// exposure, at a valid path under the sector's directory for the star, in
// order. The path matters most: it becomes a cache key, which a name from
// the answer must not lead out of.
func FuzzTESSLightCurves(f *testing.F) {
	f.Add(`{"status":"COMPLETE","msg":"","data":[{"sequence_number":2,"t_exptime":120,` +
		`"dataURL":"mast:TESS/product/tess2018234235059-s0002-0000000402026209-0121-s_lc.fits",` +
		`"target_name":"402026209"}],"paging":{"rowsFiltered":1}}`)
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
		if err != nil {
			if curves != nil {
				t.Errorf("TESSLightCurves gave %d light curves alongside %v", len(curves), err)
			}

			return
		}

		for i, c := range curves {
			dir := fmt.Sprintf("s%04d/0000/0004/0202/6209/", c.Sector)
			file, inDir := strings.CutPrefix(c.Name, dir)

			if c.TIC != wasp4 || c.Sector <= 0 || !(c.Exposure > 0) || math.IsInf(c.Exposure.Seconds(), 0) {
				t.Errorf("light curve %+v is not one of WASP-4's, in a sector at an exposure", c)
			}

			if !inDir || !fs.ValidPath(c.Name) || strings.ContainsAny(file, "/\\") || file == "." || file == ".." {
				t.Errorf("light curve %+v is not at a file in %s", c, dir)
			}

			if i > 0 && (curves[i-1].Sector > c.Sector || curves[i-1].Sector == c.Sector && curves[i-1].Exposure > c.Exposure) {
				t.Errorf("light curves %+v and %+v are out of order", curves[i-1], c)
			}
		}
	})
}
