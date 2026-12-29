package remote_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"strings"
	"testing"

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
// The hashes on record are of two maps of 64 MB, so the test puts those of its own
// in their place. It is not parallel, since it does so in remote.Default, which
// dust asks.
func TestADamagedDustMapIsReplacedByTheOneOnRecord(t *testing.T) {
	registered, _ := remote.Lookup(remote.SFDDustMap)

	t.Cleanup(remote.Capture(remote.SFDDustMap).Restore)
	t.Cleanup(func() { remote.Default().SetEndpoint(registered) })

	remote.SetDataDir(testutil.FileURL(t, t.TempDir()))

	ep := registered
	ep.URL, ep.SHA256 = testutil.FileURL(t, t.TempDir()), map[string]string{}

	src, err := remote.OpenFS(t.Context(), ep.URL)
	if err != nil {
		t.Fatal(err)
	}

	maps := map[string][]byte{ep.Files[0]: hemisphere("1"), ep.Files[1]: hemisphere("-1")}
	for name, body := range maps {
		sum := sha256.Sum256(body)
		ep.SHA256[name] = hex.EncodeToString(sum[:])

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

	for name, want := range maps {
		if got, err := fs.ReadFile(cache, prefix+name); err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s is cached as %d bytes, %v; want the %d on record", name, len(got), err, len(want))
		}
	}
}
