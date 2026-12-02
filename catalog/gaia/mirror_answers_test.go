package gaia

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/catalog/resolve"
	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/remote"
)

// TestConeSearchReadsEveryMirrorsAnswer serves this provider ARI Heidelberg's
// real answer to its own cone query around Barnard's star, in the three
// serializations the archives answer "votable" with: BINARY, as ARI writes it,
// BINARY2, as ESA does, and TABLEDATA, as Gaia@AIP does. Each gives the same
// twelve sources, Barnard's star first with its Hipparcos-2 and Tycho-2
// identifiers and the other eleven with none. BINARY marks those nulls with
// each field's declared null, which read as a value would name the source
// "HIP -2147483648".
func TestConeSearchReadsEveryMirrorsAnswer(t *testing.T) {
	for _, name := range []string{"binary", "binary2", "tabledata"} {
		t.Run(name, func(t *testing.T) {
			// internal/votable's fixture, the same rows in each serialization.
			body, err := os.ReadFile(filepath.Join("..", "..", "internal", "votable", "testdata", "ari_cone", name+".xml"))
			if err != nil {
				t.Fatal(err)
			}

			serveArchive(t, DefaultEndpoint, string(body))

			req := resolve.ConeRequest{
				Center: coord.NewICRS(angle.Deg(269.44850252543), angle.Deg(4.73942005111)),
				Radius: angle.Deg(0.01),
				Limit:  12,
			}

			var got []resolve.Target

			for tar, err := range newForTest(t).ConeSearch(context.Background(), req) {
				if err != nil {
					t.Fatalf("ConeSearch: %v", err)
				}

				got = append(got, tar)
			}

			if len(got) != 12 {
				t.Fatalf("%d sources, want the archive's 12", len(got))
			}

			if barnard := got[0]; barnard.ID != "4472832130942575872" ||
				!slices.Equal(barnard.Aliases, []string{"HIP 87937", "TYC 425-2502-1"}) {
				t.Errorf("first source %s with aliases %q, want Barnard's star with HIP 87937 and TYC 425-2502-1",
					barnard.ID, barnard.Aliases)
			}

			for _, tar := range got[1:] {
				if len(tar.Aliases) != 0 {
					t.Errorf("Gaia DR3 %s has aliases %q; the archive gave it no counterpart", tar.ID, tar.Aliases)
				}
			}
		})
	}
}

// TestEveryArchiveFallsBackToTheOthers: Gaia@AIP's endpoint and ESA's each
// have the other archives as mirrors, so the two cover the same hosts, and a
// host added to one is added to the other.
func TestEveryArchiveFallsBackToTheOthers(t *testing.T) {
	t.Parallel()

	hosts := func(id remote.EndpointID) []string {
		ep, ok := remote.Lookup(id)
		if !ok {
			t.Fatalf("%s is not registered", id)
		}

		all := append([]string{ep.URL}, ep.Mirrors...)
		slices.Sort(all)

		return all
	}

	aip, esa := hosts(remote.GaiaAIP), hosts(remote.GaiaTAP)

	if len(aip) < 3 || !slices.Equal(aip, esa) {
		t.Errorf("Gaia@AIP and its mirrors are %v, ESA and its mirrors %v; want the same three or more", aip, esa)
	}
}

// TestARIIsAskedLast: ARI Heidelberg serves DR4 alone, and answers a DR3
// query 400 "Unknown table". A 400 is an answer, so a mirror after ARI would
// never be asked: with Gaia@AIP not serving, a DR3 query would stop at ARI's
// refusal rather than reach ESA, which serves DR3. Every Gaia archive's
// endpoint therefore asks ARI last.
func TestARIIsAskedLast(t *testing.T) {
	t.Parallel()

	const ari = "https://gaia.ari.uni-heidelberg.de/tap/sync"

	for _, id := range []remote.EndpointID{remote.GaiaAIP, remote.GaiaTAP} {
		ep, ok := remote.Lookup(id)
		if !ok {
			t.Fatalf("%s is not registered", id)
		}

		if len(ep.Mirrors) == 0 || ep.Mirrors[len(ep.Mirrors)-1] != ari {
			t.Errorf("%s's mirrors are %v; want ARI Heidelberg last", id, ep.Mirrors)
		}
	}
}

// TestConeSearchSaysABinaryAnswerWasCut: ESA answers "votable" in BINARY2, and
// its QUERY_STATUS OVERFLOW after the table still says the answer was cut.
func TestConeSearchSaysABinaryAnswerWasCut(t *testing.T) {
	row := []byte{0} // no null flags
	row = binary.BigEndian.AppendUint64(row, 1)
	row = binary.BigEndian.AppendUint64(row, math.Float64bits(10.1))
	row = binary.BigEndian.AppendUint64(row, math.Float64bits(40.1))

	serveArchive(t, DefaultEndpoint, `<?xml version="1.0"?>
<VOTABLE version="1.4"><RESOURCE type="results">
<TABLE><FIELD name="source_id" datatype="long"/><FIELD name="ra" datatype="double"/><FIELD name="dec" datatype="double"/>
<DATA><BINARY2><STREAM encoding="base64">`+base64.StdEncoding.EncodeToString(row)+`</STREAM></BINARY2></DATA></TABLE>
<INFO name="QUERY_STATUS" value="OVERFLOW"/>
</RESOURCE></VOTABLE>`)

	got, err := drainCone(newForTest(t), 2)
	if got != 1 || !errors.Is(err, resolve.ErrTruncated) {
		t.Errorf("%d sources, last error %v; want 1 and resolve.ErrTruncated", got, err)
	}
}
