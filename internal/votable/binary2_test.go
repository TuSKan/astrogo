package votable_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/TuSKan/astrogo/internal/votable"
)

// binary2Fixture is testdata/binary2_expected.json: Astropy's reading of the
// BINARY2 table it wrote to testdata/binary2.xml.
type binary2Fixture struct {
	SchemaVersion int `json:"schema_version"`
	Generator     struct {
		Astropy string `json:"astropy"`
	} `json:"generator"`
	Fields []struct {
		Name     string `json:"name"`
		Datatype string `json:"datatype"`
	} `json:"fields"`
	Rows []map[string]any `json:"rows"`

	// ReaderIgnoredNull lists the cells Astropy wrote null but its reader
	// returned a value for, which VOTable 1.4 does not allow: a set null
	// flag makes the field null. Rows holds null for each.
	ReaderIgnoredNull []struct {
		Row   int    `json:"row"`
		Field string `json:"field"`
	} `json:"reader_ignored_null"`
}

// TestBinary2MatchesAstropy decodes a BINARY2 table Astropy wrote, with every
// datatype, nulls, fixed arrays in one and two dimensions and variable-length
// ones, and requires each cell to hold what Astropy reads back: the same
// integer, the same float at the field's precision, the same string, and an
// empty cell where Astropy has a null.
func TestBinary2MatchesAstropy(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile("testdata/binary2_expected.json")
	if err != nil {
		t.Fatalf("%v\n  regenerate with: cd internal/votable/testdata/binary2fixture && uv run generate.py", err)
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber() // a long near 9e18 does not survive float64

	var want binary2Fixture
	if err := dec.Decode(&want); err != nil {
		t.Fatal(err)
	}

	xmlDoc, err := os.ReadFile("testdata/binary2.xml")
	if err != nil {
		t.Fatal(err)
	}

	got, err := votable.Read(bytes.NewReader(xmlDoc))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}

	if len(got.Rows) != len(want.Rows) || len(got.Fields) != len(want.Fields) {
		t.Fatalf("%d rows of %d fields, want %d of %d (Astropy %s)",
			len(got.Rows), len(got.Fields), len(want.Rows), len(want.Fields), want.Generator.Astropy)
	}

	types := map[string]string{}

	for r, row := range got.Rows {
		for _, f := range want.Fields {
			types[f.Name] = f.Datatype

			cell := got.Value(row, f.Name)
			if msg := compareCell(f.Datatype, cell, want.Rows[r][f.Name]); msg != "" {
				t.Errorf("row %d, %s (%s): got %q, %s", r, f.Name, f.Datatype, cell, msg)
			}
		}
	}

	// Astropy's reader ignores the null flag on strings and nowhere else.
	// Any other field listed means it has changed, and this account with it.
	for _, c := range want.ReaderIgnoredNull {
		if dt := types[c.Field]; dt != "char" && dt != "unicodeChar" {
			t.Errorf("Astropy's reader ignored the null flag on row %d, %s, a %s field: revisit this test's account of it",
				c.Row, c.Field, dt)
		}
	}
}

// compareCell reports how cell, as Read gives it, differs from Astropy's value
// for a field of datatype dt, or "" when they agree.
func compareCell(dt, cell string, want any) string {
	if want == nil {
		if cell != "" {
			return "want null"
		}

		return ""
	}

	var elems []any

	switch w := want.(type) {
	case []any:
		elems = flatten(w)
	case string:
		if cell != w {
			return "want " + strconv.Quote(w)
		}

		return ""
	default:
		elems = []any{w}
	}

	if dt == "floatComplex" || dt == "doubleComplex" {
		dt = strings.TrimSuffix(strings.TrimSuffix(dt, "Complex"), "Complex")
	}

	got := strings.Fields(cell)
	if len(got) != len(elems) {
		return "want " + strconv.Itoa(len(elems)) + " values"
	}

	for k, e := range elems {
		if !sameValue(dt, got[k], e) {
			return fmt.Sprintf("value %d is not Astropy's %v", k, e)
		}
	}

	return ""
}

// sameValue compares one element exactly, at the precision of its datatype.
func sameValue(dt, got string, want any) bool {
	switch w := want.(type) {
	case bool:
		return got == map[bool]string{true: "T", false: "F"}[w]
	case json.Number:
		switch dt {
		case "float":
			g, err1 := strconv.ParseFloat(got, 32)
			e, err2 := strconv.ParseFloat(w.String(), 64)

			return err1 == nil && err2 == nil && float32(g) == float32(e)
		case "double":
			g, err1 := strconv.ParseFloat(got, 64)
			e, err2 := strconv.ParseFloat(w.String(), 64)

			return err1 == nil && err2 == nil && g == e
		default:
			return got == w.String()
		}
	}

	return false
}

// flatten lists a nested array's elements in C order, which is the stream's.
func flatten(a []any) []any {
	var out []any

	for _, v := range a {
		if inner, ok := v.([]any); ok {
			out = append(out, flatten(inner)...)
		} else {
			out = append(out, v)
		}
	}

	return out
}

// binary2Doc wraps fields and a base64 stream in a minimal VOTable.
func binary2Doc(fields, stream string) string {
	return `<VOTABLE><RESOURCE type="results"><TABLE>` + fields +
		`<DATA><BINARY2><STREAM encoding="base64">` + stream + `</STREAM></BINARY2></DATA></TABLE></RESOURCE></VOTABLE>`
}

// TestBinary2RefusesAStreamItCannotRead: a stream cut mid-row, a count larger
// than what remains, rows with no fields, an unknown datatype and a stream
// fetched from elsewhere are ErrMalformedStream, never rows out of step with
// their columns or a huge allocation sized from a count.
func TestBinary2RefusesAStreamItCannotRead(t *testing.T) {
	t.Parallel()

	b64 := base64.StdEncoding.EncodeToString
	intField := `<FIELD name="v" datatype="int" arraysize="*"/>`

	for _, tc := range []struct {
		name, doc string
	}{
		{"a row cut short", binary2Doc(`<FIELD name="i" datatype="int"/>`, b64([]byte{0, 0, 0}))},
		{"a count of two billion", binary2Doc(intField, b64([]byte{0, 0x7f, 0xff, 0xff, 0xff, 0, 0, 0, 1}))},
		{"a negative count", binary2Doc(intField, b64([]byte{0, 0xff, 0xff, 0xff, 0xff}))},
		{"rows and no fields", binary2Doc(``, b64([]byte{0, 1, 2}))},
		{"an unknown datatype", binary2Doc(`<FIELD name="x" datatype="quaternion"/>`, b64([]byte{0, 1}))},
		// A row the arraysize aside would read: a count of none.
		{"a variable arraysize whose limit is not a number", binary2Doc(`<FIELD name="x" datatype="int" arraysize="a*"/>`, b64([]byte{0, 0, 0, 0, 0}))},
		{"a fixed dimension that is not a number", binary2Doc(`<FIELD name="x" datatype="int" arraysize="ax3"/>`, b64([]byte{0, 1}))},
		// 2^64 elements, which wraps to none in an int unless refused first.
		{"an arraysize past 64 bits", binary2Doc(`<FIELD name="x" datatype="int" arraysize="65536x65536x65536x65536"/>`, b64([]byte{0, 1}))},
		{"a null mask cut short", binary2Doc(strings.Repeat(`<FIELD name="b" datatype="unsignedByte"/>`, 9), b64([]byte{0}))},
		{"a count cut short", binary2Doc(intField, b64([]byte{0, 0, 0}))},
		{"a bit array cut short", binary2Doc(`<FIELD name="f" datatype="bit" arraysize="16"/>`, b64([]byte{0, 1}))},
		{"base64 that is not", binary2Doc(`<FIELD name="i" datatype="int"/>`, "!!!!")},
		{"a stream fetched elsewhere", strings.Replace(binary2Doc(`<FIELD name="i" datatype="int"/>`, ""),
			`encoding="base64"`, `href="http://example.org/s"`, 1)},
		{"a gzipped stream", strings.Replace(binary2Doc(`<FIELD name="i" datatype="int"/>`, ""),
			`encoding="base64"`, `encoding="gzip"`, 1)},
	} {
		if got, err := votable.Read(strings.NewReader(tc.doc)); !errors.Is(err, votable.ErrMalformedStream) {
			t.Errorf("%s: table %v, err %v, want ErrMalformedStream", tc.name, got, err)
		}
	}
}

// TestBinary2ReadsWhatAstropyDoesNotWrite: values the fixture cannot carry, as
// the specification sets them out. A boolean with no value is "" alone and "?"
// within an array, a fixed-length unicodeChar string ends at its NUL padding,
// and a variable bit array is its count of bits. A BINARY2 table after the
// first one is not the result, as a second TABLEDATA table is not.
func TestBinary2ReadsWhatAstropyDoesNotWrite(t *testing.T) {
	t.Parallel()

	fields := `<FIELD name="b" datatype="boolean"/>` +
		`<FIELD name="bs" datatype="boolean" arraysize="3"/>` +
		`<FIELD name="u" datatype="unicodeChar" arraysize="4"/>` +
		`<FIELD name="bits" datatype="bit" arraysize="*"/>`

	row := []byte{
		0,             // null mask: nothing null
		'?',           // a boolean with no value
		'T', ' ', 'F', // and one inside an array
		0, 'a', 0, 'b', 0, 0, 0, 0, // "ab", NUL-padded to four characters
		0, 0, 0, 3, 0b1010_0000, // three bits
	}

	got, err := votable.Read(strings.NewReader(binary2Doc(fields, base64.StdEncoding.EncodeToString(row))))
	if err != nil {
		t.Fatal(err)
	}

	if want := []string{"", "T ? F", "ab", "1 0 1"}; len(got.Rows) != 1 || strings.Join(got.Rows[0], "|") != strings.Join(want, "|") {
		t.Errorf("rows %q, want [%q]", got.Rows, want)
	}

	// A first table in TABLEDATA, then a second in BINARY2 within the same
	// RESOURCE, which Read walks to its end for the QUERY_STATUS that may
	// follow: the second table's stream does not add rows.
	second := `<VOTABLE><RESOURCE type="results"><TABLE><FIELD name="n" datatype="int"/>` +
		`<DATA><TABLEDATA><TR><TD>1</TD></TR></TABLEDATA></DATA></TABLE>` +
		`<TABLE><FIELD name="m" datatype="int"/><DATA><BINARY2>` +
		`<STREAM encoding="base64">` + base64.StdEncoding.EncodeToString([]byte{0, 0, 0, 0, 9}) +
		`</STREAM></BINARY2></DATA></TABLE></RESOURCE></VOTABLE>`

	got, err = votable.Read(strings.NewReader(second))
	if err != nil {
		t.Fatal(err)
	}

	if len(got.Rows) != 1 || got.Value(got.Rows[0], "n") != "1" {
		t.Errorf("a second table in BINARY2 changed the result: rows %q", got.Rows)
	}
}

// TestBinary2ReadsBitsAndKeepsStep: a bit array is packed most significant
// first, and a null field still occupies its bytes, so the field after it is
// read from the right place.
func TestBinary2ReadsBitsAndKeepsStep(t *testing.T) {
	t.Parallel()

	fields := `<FIELD name="flags" datatype="bit" arraysize="10"/>` +
		`<FIELD name="skipped" datatype="int"/>` +
		`<FIELD name="after" datatype="short"/>`

	// Null mask 0b0100_0000 marks field 1 null; its four bytes are still there.
	row := []byte{0x40, 0b1010_0000, 0b1100_0000, 0, 0, 0, 7, 0xff, 0xfe}

	got, err := votable.Read(strings.NewReader(binary2Doc(fields, base64.StdEncoding.EncodeToString(row))))
	if err != nil {
		t.Fatal(err)
	}

	if want := [][]string{{"1 0 1 0 0 0 0 0 1 1", "", "-2"}}; len(got.Rows) != 1 ||
		strings.Join(got.Rows[0], "|") != strings.Join(want[0], "|") {
		t.Errorf("rows %q, want %q", got.Rows, want)
	}
}
