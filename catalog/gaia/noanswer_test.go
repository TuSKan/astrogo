package gaia

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/catalog/resolve"
	"github.com/TuSKan/astrogo/coord"
)

// voTable is a VOTable of columns and one row of cells, or of none.
func voTable(columns []string, cells ...string) string {
	var b strings.Builder

	b.WriteString(`<?xml version="1.0"?><VOTABLE><RESOURCE type="results"><INFO name="QUERY_STATUS" value="OK"/><TABLE>`)

	for _, c := range columns {
		fmt.Fprintf(&b, `<FIELD name=%q datatype="char" arraysize="*"/>`, c)
	}

	b.WriteString("<DATA><TABLEDATA>")

	if len(cells) > 0 {
		b.WriteString("<TR><TD>" + strings.Join(cells, "</TD><TD>") + "</TD></TR>")
	}

	b.WriteString("</TABLEDATA></DATA></TABLE></RESOURCE></VOTABLE>")

	return b.String()
}

// TestABodyWithoutSourceIDIsNoAnswer: every query asks for source_id, so a
// body without that column says nothing about what the archive holds. Each of
// these was read as an answer with no source in it. A column of nearly that
// name is no better, since a row's source_id is read by exactly that name.
func TestABodyWithoutSourceIDIsNoAnswer(t *testing.T) {
	t.Parallel()

	for what, body := range map[string]string{
		"nothing":              "",
		"blank lines":          "\n \r\n\t\n",
		"a notice":             "Service temporarily unavailable, try again later.\n",
		"another CSV":          "main_id,ra,dec\nM  31,10.68,41.27\n",
		"an XML error":         "<error>down</error>",
		"another VOTable":      voTable([]string{"main_id", "ra", "dec"}, "M  31", "10.68", "41.27"),
		"a VOTable of nothing": `<VOTABLE><RESOURCE type="results"/></VOTABLE>`,
		"SOURCE_ID":            "SOURCE_ID,ra,dec\n1,10,40\n",
		"dr3_source_id":        "dr3_source_id,ra,dec\n1,10,40\n",
	} {
		if _, err := readTable(strings.NewReader(body)); !errors.Is(err, errNoSourceID) {
			t.Errorf("%s: %v, want errNoSourceID", what, err)
		}
	}
}

// TestAnAnswerOfNoRowsIsAnAnswer: a table with the column and no rows is how
// an archive says that it holds no such source.
func TestAnAnswerOfNoRowsIsAnAnswer(t *testing.T) {
	t.Parallel()

	for what, body := range map[string]string{
		"CSV":     "source_id,ra,dec\n",
		"VOTable": voTable([]string{"source_id", "ra", "dec"}),
	} {
		got, err := readTable(strings.NewReader(body))
		if err != nil || len(got.rows) != 0 {
			t.Errorf("%s: %d rows, %v; want none and no error", what, len(got.rows), err)
		}
	}
}

// TestABodyThatIsNoAnswerIsNotKept: a provider keeps its answers, so an empty
// body read as one hid the star for as long as the provider lived.
func TestABodyThatIsNoAnswerIsNotKept(t *testing.T) {
	answer := ""

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, answer)
	}))
	t.Cleanup(server.Close)

	redirect(t, server.URL)

	prov := newForTest(t)
	cone := func() (found []resolve.Target, failure error) {
		prov.ConeSearch(t.Context(), resolve.ConeRequest{
			Center: coord.NewICRS(angle.Deg(10), angle.Deg(40)), Radius: angle.Deg(1),
		})(func(target resolve.Target, err error) bool {
			if err != nil {
				failure = err

				return false
			}

			found = append(found, target)

			return true
		})

		return found, failure
	}

	if found, err := cone(); !errors.Is(err, errNoSourceID) || len(found) != 0 {
		t.Fatalf("an empty body: %d targets, %v; want errNoSourceID", len(found), err)
	}

	answer = voTable([]string{"source_id", "ra", "dec"}, "1", "10", "40")

	if found, err := cone(); err != nil || len(found) != 1 {
		t.Errorf("the archive back: %d targets, %v; want its one source", len(found), err)
	}
}

// TestAnEmptyBrightStarAnswerFailsTheCall: without its bright stars an answer
// is not DR4's, and an empty body does not say that there are none.
func TestAnEmptyBrightStarAnswerFailsTheCall(t *testing.T) {
	brightArchive(t, "", func(string) string { return dr4Header + "\n" + dr4Wezen + "\n" })

	prov, err := New("", WithRelease(DR4))
	if err != nil {
		t.Fatal(err)
	}

	got, err := resolve.Drain(prov.ConeSearch(t.Context(), resolve.ConeRequest{
		Center: coord.NewICRS(angle.Deg(107.09783307837613), angle.Deg(-26.393180703674915)), Radius: angle.Arcsec(10),
	}), 0)
	if !errors.Is(err, errNoSourceID) || len(got) != 0 {
		t.Errorf("ConeSearch = %d sources, %v; want errNoSourceID", len(got), err)
	}
}
