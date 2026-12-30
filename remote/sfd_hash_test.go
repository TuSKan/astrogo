package remote_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/internal/testutil"
	"github.com/TuSKan/astrogo/remote"
	"github.com/TuSKan/astrogo/skybrightness/dataset/dust"
)

// hemisphere is a dust map of one pixel, of the northern galactic hemisphere
// where nsgp is 1 and of the southern where it is -1.
func hemisphere(nsgp string) []byte {
	const block = 2880

	var b strings.Builder

	for _, card := range [][2]string{
		{"SIMPLE", "T"},
		{"BITPIX", "16"},
		{"NAXIS", "2"},
		{"NAXIS1", "1"},
		{"NAXIS2", "1"},
		{"BUNIT", "'MJy/sr '"},
		{"CTYPE1", "'GLON-ZEA'"},
		{"LAM_NSGP", nsgp},
		{"LAM_SCAL", "2"},
		{"CRPIX1", "1"},
		{"CRPIX2", "1"},
	} {
		fmt.Fprintf(&b, "%-80s", fmt.Sprintf("%-8s= %20s", card[0], card[1]))
	}

	fmt.Fprintf(&b, "%-*s", block-b.Len(), "END")
	b.Write(make([]byte, block))

	return []byte(b.String())
}

// TestADamagedDustMapIsReplacedByTheOneOnRecord: a cached hemisphere that does not
// decode is fetched again in the call that finds it, rather than failing every
// later one (#1014), and what replaces it has the hash on record.
//
// It is not parallel, for ownDustMaps.
func TestADamagedDustMapIsReplacedByTheOneOnRecord(t *testing.T) {
	ep, maps := ownDustMaps(t)
	ep.URL = testutil.FileURL(t, t.TempDir())

	src, err := remote.OpenFS(t.Context(), ep.URL)
	if err != nil {
		t.Fatal(err)
	}

	for name, body := range maps {
		if err := remote.WriteFile(t.Context(), src, name, bytes.NewReader(body)); err != nil {
			t.Fatal(err)
		}
	}

	remote.Default().SetEndpoint(ep)

	cache, prefix, err := remote.CacheDir(t.Context(), remote.SFDDustMap)
	if err != nil {
		t.Fatal(err)
	}

	damaged := prefix + ep.Files[0]
	if err := remote.WriteFile(t.Context(), cache, damaged, strings.NewReader("<html>503</html>")); err != nil {
		t.Fatal(err)
	}

	if _, err := dust.Open(t.Context()); err != nil {
		t.Fatalf("Open over a damaged hemisphere: %v", err)
	}

	assertDustMapsCached(t, maps)
}

// ownDustMaps returns the endpoint of the dust map with a cache of its own and two
// maps of this test, under the names on record, in place of those of 64 MB: their
// hashes are on record for them. The test puts it where dust asks for it, in
// remote.Default, so it is not parallel.
func ownDustMaps(t *testing.T) (ep remote.Endpoint, maps map[string][]byte) {
	t.Helper()

	registered, _ := remote.Lookup(remote.SFDDustMap)

	t.Cleanup(remote.Capture(remote.SFDDustMap).Restore)
	t.Cleanup(func() { remote.Default().SetEndpoint(registered) })

	remote.SetDataDir(testutil.FileURL(t, t.TempDir()))

	ep, _ = remote.Lookup(remote.SFDDustMap)
	ep.SHA256 = map[string]string{}

	maps = map[string][]byte{ep.Files[0]: hemisphere("1"), ep.Files[1]: hemisphere("-1")}
	for name, body := range maps {
		sum := sha256.Sum256(body)
		ep.SHA256[name] = hex.EncodeToString(sum[:])
	}

	return ep, maps
}

// assertDustMapsCached fails t unless maps are in the cache under their names.
func assertDustMapsCached(t *testing.T, maps map[string][]byte) {
	t.Helper()

	cache, prefix, err := remote.CacheDir(t.Context(), remote.SFDDustMap)
	if err != nil {
		t.Fatal(err)
	}

	for name, want := range maps {
		if got, err := fs.ReadFile(cache, prefix+name); err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s is cached as %d bytes, %v; want the %d on record", name, len(got), err, len(want))
		}
	}
}

// TestTheDustMapOpensWhileItsHostRefusesIt, as Harvard Dataverse did on 2026-12-28,
// with a 403: its mirror gives both hemispheres, under the names that are on record for
// it, and they are cached under those of the endpoint (#1382).
//
// It is not parallel, for ownDustMaps.
func TestTheDustMapOpensWhileItsHostRefusesIt(t *testing.T) {
	ep, maps := ownDustMaps(t)

	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(host.Close)

	mirror := http.NewServeMux()
	for name, body := range maps {
		mirror.HandleFunc("/maps/"+ep.Mirrors[0].Serves[name], func(w http.ResponseWriter, r *http.Request) {
			http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body))
		})
	}

	theirs := httptest.NewServer(mirror)
	t.Cleanup(theirs.Close)

	ep.URL, ep.Mirrors[0].URL = host.URL+"/", theirs.URL+"/maps/"
	remote.Default().SetEndpoint(ep)

	if _, err := dust.Open(t.Context()); err != nil {
		t.Fatalf("Open while the map's host answers 403: %v", err)
	}

	assertDustMapsCached(t, maps)
}
