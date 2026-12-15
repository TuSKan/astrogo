package votable_test

import (
	"bytes"
	"encoding/base64"
	"encoding/csv"
	"encoding/xml"
	"errors"
	"io"
	"maps"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/TuSKan/astrogo/internal/votable"
)

// binaryDoc wraps fields and the base64 of stream in a minimal VOTable whose
// data is serialization: "BINARY" or "BINARY2".
func binaryDoc(serialization, fields string, stream []byte) string {
	return `<VOTABLE><RESOURCE type="results"><TABLE>` + fields + `<DATA><` + serialization +
		`><STREAM encoding="base64">` + base64.StdEncoding.EncodeToString(stream) +
		`</STREAM></` + serialization + `></DATA></TABLE></RESOURCE></VOTABLE>`
}

// binary2Doc is binaryDoc for BINARY2, with the stream already in base64.
func binary2Doc(fields, stream string) string {
	return `<VOTABLE><RESOURCE type="results"><TABLE>` + fields +
		`<DATA><BINARY2><STREAM encoding="base64">` + stream + `</STREAM></BINARY2></DATA></TABLE></RESOURCE></VOTABLE>`
}

// TestBinaryReadsEveryDatatype decodes one value of each VOTable datatype and
// array shape from bytes written out of the VOTable 1.4 specification: big
// endian, IEEE 754 floats, UTF-16 unicodeChar, bits packed most significant
// first, and a variable array's 4-byte count of its last dimension's units.
// Each is read as a BINARY row and as a BINARY2 row, which differ only in the
// null flags leading the latter.
func TestBinaryReadsEveryDatatype(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, field string
		value       []byte
		want        string
	}{
		{"boolean true", `datatype="boolean"`, []byte{'T'}, "T"},
		{"boolean false, lower case", `datatype="boolean"`, []byte{'f'}, "F"},
		{"boolean as a digit", `datatype="boolean"`, []byte{'1'}, "T"},
		{"boolean with no value", `datatype="boolean"`, []byte{'?'}, ""},
		{"boolean array with no value inside", `datatype="boolean" arraysize="3"`, []byte{'T', ' ', 'F'}, "T ? F"},
		{"bits, most significant first", `datatype="bit" arraysize="10"`, []byte{0b1010_0000, 0b1100_0000}, "1 0 1 0 0 0 0 0 1 1"},
		{"a variable bit array counts bits", `datatype="bit" arraysize="*"`, []byte{0, 0, 0, 3, 0b1010_0000}, "1 0 1"},
		{"unsignedByte", `datatype="unsignedByte"`, []byte{0xff}, "255"},
		{"short", `datatype="short"`, []byte{0xff, 0xfe}, "-2"},
		{"short at its largest", `datatype="short"`, []byte{0x7f, 0xff}, "32767"},
		{"int at its smallest", `datatype="int"`, []byte{0x80, 0, 0, 0}, "-2147483648"},
		{"long at its largest", `datatype="long"`, []byte{0x7f, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, "9223372036854775807"},
		{"long at its smallest", `datatype="long"`, []byte{0x80, 0, 0, 0, 0, 0, 0, 0}, "-9223372036854775808"},
		{"char padded with NUL", `datatype="char" arraysize="8"`, []byte{'M', '3', '1', 0, 0, 0, 0, 0}, "M31"},
		{"char of variable length", `datatype="char" arraysize="*"`, append([]byte{0, 0, 0, 10}, "425-2502-1"...), "425-2502-1"},
		{"unicodeChar padded with NUL", `datatype="unicodeChar" arraysize="4"`, []byte{0, 'a', 0, 'b', 0, 0, 0, 0}, "ab"},
		{"unicodeChar beyond ASCII", `datatype="unicodeChar" arraysize="2"`, []byte{0x00, 0xe9, 0x20, 0xac}, "é€"},
		{"unicodeChar surrogate pair", `datatype="unicodeChar" arraysize="2"`, []byte{0xd8, 0x3d, 0xde, 0x00}, "\U0001F600"},
		{"float", `datatype="float"`, []byte{0x3f, 0xc0, 0, 0}, "1.5"},
		{"float at its own precision", `datatype="float"`, []byte{0x3d, 0xcc, 0xcc, 0xcd}, "0.1"},
		{"float NaN and infinity in an array", `datatype="float" arraysize="2"`, []byte{0x7f, 0xc0, 0, 0, 0xff, 0x80, 0, 0}, "NaN -Inf"},
		{"double", `datatype="double"`, []byte{0x3f, 0xb9, 0x99, 0x99, 0x99, 0x99, 0x99, 0x9a}, "0.1"},
		{"double pi", `datatype="double"`, []byte{0x40, 0x09, 0x21, 0xfb, 0x54, 0x44, 0x2d, 0x18}, "3.141592653589793"},
		{"double infinity", `datatype="double"`, []byte{0x7f, 0xf0, 0, 0, 0, 0, 0, 0}, "+Inf"},
		{"floatComplex", `datatype="floatComplex"`, []byte{0x3f, 0xc0, 0, 0, 0xc0, 0, 0, 0}, "1.5 -2"},
		{"doubleComplex", `datatype="doubleComplex"`, []byte{0x3f, 0xf0, 0, 0, 0, 0, 0, 0, 0xbf, 0xf0, 0, 0, 0, 0, 0, 0}, "1 -1"},
		{"a fixed array", `datatype="short" arraysize="3"`, []byte{0, 1, 0, 2, 0xff, 0xff}, "1 2 -1"},
		{"a fixed array in two dimensions", `datatype="int" arraysize="2x3"`,
			[]byte{0, 0, 0, 1, 0, 0, 0, 2, 0, 0, 0, 3, 0, 0, 0, 4, 0, 0, 0, 5, 0, 0, 0, 6}, "1 2 3 4 5 6"},
		{"a variable array", `datatype="int" arraysize="*"`, []byte{0, 0, 0, 2, 0, 0, 0, 5, 0xff, 0xff, 0xff, 0xfb}, "5 -5"},
		{"a variable array with a limit", `datatype="unsignedByte" arraysize="4*"`, []byte{0, 0, 0, 2, 1, 2}, "1 2"},
		{"an empty variable array", `datatype="int" arraysize="*"`, []byte{0, 0, 0, 0}, ""},
		// The count is of triples, the last dimension's units: two of them.
		{"a variable array of fixed units", `datatype="float" arraysize="3x*"`, []byte{
			0, 0, 0, 2,
			0x3f, 0x80, 0, 0, 0x40, 0, 0, 0, 0x40, 0x40, 0, 0,
			0x40, 0x80, 0, 0, 0x40, 0xa0, 0, 0, 0x40, 0xc0, 0, 0,
		}, "1 2 3 4 5 6"},
	} {
		field := `<FIELD name="v" ` + tc.field + `/>`

		for serialization, row := range map[string][]byte{
			"BINARY":  tc.value,
			"BINARY2": append([]byte{0}, tc.value...), // no null flag set
		} {
			got, err := votable.Read(strings.NewReader(binaryDoc(serialization, field, row)))
			if err != nil {
				t.Errorf("%s, %s: %v", tc.name, serialization, err)

				continue
			}

			if len(got.Rows) != 1 || got.Rows[0][0] != tc.want {
				t.Errorf("%s, %s: rows %q, want [[%q]]", tc.name, serialization, got.Rows, tc.want)
			}
		}
	}
}

// TestBinaryMatchesTheArchivesOtherRenderings reads one Gaia DR3 cone as ARI
// Heidelberg's TAP service wrote it four ways for the same query: BINARY,
// asked for as "votable", BINARY2, TABLEDATA and CSV (testdata/ari_cone).
// Every cell of both binary decodings holds what the archive wrote in
// TABLEDATA, read by this package's text path, and in CSV, read by
// encoding/csv: the same long and short, the same float at 32 bits and double
// at 64, the same string, and a null where the archive has one. The cone holds
// a null of each of those types, BINARY2 flagging it and BINARY writing the
// field's declared null or NaN.
func TestBinaryMatchesTheArchivesOtherRenderings(t *testing.T) {
	t.Parallel()

	want := readCSV(t, "testdata/ari_cone/answer.csv")
	types := fieldTypes(t, "testdata/ari_cone/binary2.xml")

	for _, name := range []string{"binary", "binary2", "tabledata"} {
		f, err := os.Open("testdata/ari_cone/" + name + ".xml")
		if err != nil {
			t.Fatal(err)
		}

		got, err := votable.Read(f)

		_ = f.Close()

		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}

		if !slices.Equal(got.Fields, want[0]) || len(got.Rows) != len(want)-1 {
			t.Fatalf("%s: %d rows of %v, want %d of %v", name, len(got.Rows), got.Fields, len(want)-1, want[0])
		}

		for r, row := range got.Rows {
			for c, field := range got.Fields {
				if !sameCell(types[field], row[c], want[r+1][c]) {
					t.Errorf("%s, row %d, %s (%s): %q, the CSV has %q", name, r, field, types[field], row[c], want[r+1][c])
				}
			}
		}
	}

	// The fixture is worth what it covers: a null of every type it has, and
	// the identifiers present in Barnard's star's row.
	header := want[0]

	for _, col := range []string{"parallax", "pmra_error", "hip_id", "hip_xm_flag", "tyc_id"} {
		c := slices.Index(header, col)
		if !slices.ContainsFunc(want[1:], func(row []string) bool { return row[c] == "" }) {
			t.Errorf("the fixture holds no null %s, which this test is for", col)
		}
	}

	if barnard := want[1]; barnard[slices.Index(header, "hip_id")] != "87937" ||
		barnard[slices.Index(header, "tyc_id")] != "425-2502-1" {
		t.Errorf("the fixture's first row is not Barnard's star, HIP 87937 and TYC 425-2502-1: %q", barnard)
	}
}

// TestBinary2MatchesESAsEpochAstrometry reads one Gaia DR4 epoch-astrometry
// product, Barnard's star's, as ESA's DataLink service wrote it in BINARY2 and
// in TABLEDATA (testdata/esa_epoch_astrometry). Every cell of the BINARY2
// decoding holds, element by element, what ESA wrote in TABLEDATA. Each row is
// one transit, and most of its fields are variable arrays with one element per
// CCD: long, double, float, short and boolean. The product also holds arrays
// empty in every row, a NaN inside an array, and null scalars.
func TestBinary2MatchesESAsEpochAstrometry(t *testing.T) {
	t.Parallel()

	const dir = "testdata/esa_epoch_astrometry/"

	want := readTable(t, dir+"tabledata.xml")
	got := readTable(t, dir+"binary2.xml")
	types := fieldTypes(t, dir+"binary2.xml")

	if !slices.Equal(got.Fields, want.Fields) || len(got.Rows) != len(want.Rows) {
		t.Fatalf("BINARY2 has %d rows of %v, TABLEDATA %d of %v", len(got.Rows), got.Fields, len(want.Rows), want.Fields)
	}

	for r := range got.Rows {
		for _, field := range got.Fields {
			g, w := got.Value(got.Rows[r], field), want.Value(want.Rows[r], field)
			if !sameCell(types[field], g, w) {
				t.Errorf("row %d, %s (%s): %q, TABLEDATA has %q", r, field, types[field], g, w)
			}
		}
	}

	// The fixture is worth what it covers: an array of more than one element
	// of each datatype the product has, an empty array, a NaN inside an array
	// and a null scalar.
	some := func(field string, holds func(string) bool) bool {
		return slices.ContainsFunc(want.Rows, func(row []string) bool { return holds(want.Value(row, field)) })
	}

	for field, dt := range map[string]string{
		"obs_time_tcb":     "long",
		"scan_pos_angle":   "double",
		"colour_factor_al": "float",
		"ccd_proc_flags":   "short",
		"used_by_agis_al":  "boolean",
	} {
		if types[field] != dt || !some(field, func(v string) bool { return len(strings.Fields(v)) > 1 }) {
			t.Errorf("the fixture holds no %s array %s of more than one element, which this test is for", dt, field)
		}
	}

	if !some("centroid_pos_ac", func(v string) bool { return v == "" }) {
		t.Error("the fixture holds no empty centroid_pos_ac, which this test is for")
	}

	if !some("source_dist_to_last_ci", func(v string) bool { return slices.Contains(strings.Fields(v), "NaN") }) {
		t.Error("the fixture holds no NaN inside source_dist_to_last_ci, which this test is for")
	}

	if !some("zeta", func(v string) bool { return v == "" }) {
		t.Error("the fixture holds no null zeta, which this test is for")
	}

	// The product states its source and the reference point once, as PARAMs,
	// the same in both serializations.
	if !maps.Equal(got.Params, want.Params) {
		t.Errorf("BINARY2 Params %q, TABLEDATA %q", got.Params, want.Params)
	}

	for name, value := range map[string]string{
		"release":     "Gaia DR4",
		"source_id":   "4472832822427129472",
		"solution_id": "2888461026632663040",
		"ra0":         "269.448167362794",
		"dec0":        "4.743738144628498",
	} {
		if got.Params[name] != value {
			t.Errorf("PARAM %s is %q, want %q", name, got.Params[name], value)
		}
	}
}

// readTable reads a VOTable file with this package.
func readTable(t *testing.T, path string) *votable.Table {
	t.Helper()

	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = f.Close() }()

	table, err := votable.Read(f)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}

	return table
}

// readCSV reads a CSV file whole, its header first.
func readCSV(t *testing.T, path string) [][]string {
	t.Helper()

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	rows, err := csv.NewReader(bytes.NewReader(raw)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}

	return rows
}

// fieldTypes reads each FIELD's datatype from a VOTable file, by name.
func fieldTypes(t *testing.T, path string) map[string]string {
	t.Helper()

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	types := map[string]string{}
	dec := xml.NewDecoder(bytes.NewReader(raw))

	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return types
		}

		if err != nil {
			t.Fatal(err)
		}

		if el, ok := tok.(xml.StartElement); ok && el.Name.Local == "FIELD" {
			var name, datatype string

			for _, a := range el.Attr {
				switch a.Name.Local {
				case "name":
					name = a.Value
				case "datatype":
					datatype = a.Value
				}
			}

			types[name] = datatype
		}
	}
}

// sameCell compares one cell exactly at the precision of datatype dt, element
// by element: a float as the 32-bit value both texts round to, a double as the
// 64-bit one, a NaN as equal to a NaN, a boolean by its value whichever
// spelling each text uses, and anything else as text. A char or unicodeChar
// cell is one string, spaces included.
func sameCell(dt, got, want string) bool {
	if dt == "char" || dt == "unicodeChar" {
		return got == want
	}

	return slices.EqualFunc(strings.Fields(got), strings.Fields(want), func(g, w string) bool {
		return sameElement(dt, g, w)
	})
}

// sameElement compares one element of datatype dt, as sameCell does.
func sameElement(dt, got, want string) bool {
	switch dt {
	case "boolean":
		return truth(got) == truth(want)
	case "float", "double":
		bits := 64
		if dt == "float" {
			bits = 32
		}

		g, err1 := strconv.ParseFloat(got, bits)
		w, err2 := strconv.ParseFloat(want, bits)

		return err1 == nil && err2 == nil && (g == w || (math.IsNaN(g) && math.IsNaN(w)))
	default:
		return got == want
	}
}

// truth spells a boolean one way. The VOTable specification lets TABLEDATA
// write true as T, t, 1 or true in any case, and false as F, f, 0 or false,
// and ESA's epoch products use two of them: F for a scalar and false inside an
// array.
func truth(s string) string {
	switch strings.ToLower(s) {
	case "t", "1", "true":
		return "T"
	case "f", "0", "false":
		return "F"
	default:
		return s
	}
}

// TestBinaryNullIsTheDeclaredValue: a BINARY row carries no null flags, so a
// field's null is the one it declares: its VALUES null for an integer, and NaN
// for a float, as the VOTable specification sets them. An array's elements are
// kept as written, as TABLEDATA writes them. A VALUES that is not an integer,
// or that belongs to a PARAM, marks nothing. In BINARY2 the null flags alone
// decide, so the same bytes read there as values.
func TestBinaryNullIsTheDeclaredValue(t *testing.T) {
	t.Parallel()

	fields := `<FIELD name="s" datatype="short"><VALUES null=" -32768"/></FIELD>` +
		`<FIELD name="i" datatype="int"><VALUES null='-2147483648'/></FIELD>` +
		`<FIELD name="l" datatype="long"><VALUES null="-9223372036854775808"/></FIELD>` +
		`<FIELD name="f" datatype="float"/>` +
		`<FIELD name="d" datatype="double"/>` +
		`<FIELD name="a" datatype="int" arraysize="2"><VALUES null="-2147483648"/></FIELD>` +
		`<FIELD name="v" datatype="int" arraysize="*"><VALUES null="-2147483648"/></FIELD>` +
		`<FIELD name="bad" datatype="int"><VALUES null="five"/></FIELD>` +
		`<PARAM name="p" datatype="int" value="5"><VALUES null="5"/></PARAM>`

	nulls := []byte{
		0x80, 0, // s
		0x80, 0, 0, 0, // i
		0x80, 0, 0, 0, 0, 0, 0, 0, // l
		0x7f, 0xc0, 0, 0, // f, NaN
		0x7f, 0xf8, 0, 0, 0, 0, 0, 0, // d, NaN
		0x80, 0, 0, 0, 0, 0, 0, 1, // a
		0, 0, 0, 1, 0x80, 0, 0, 0, // v, one element
		0, 0, 0, 5, // bad
	}
	values := []byte{
		0, 1,
		0, 0, 0, 2,
		0, 0, 0, 0, 0, 0, 0, 3,
		0x3f, 0xc0, 0, 0,
		0x3f, 0xe0, 0, 0, 0, 0, 0, 0,
		0, 0, 0, 3, 0, 0, 0, 4,
		0, 0, 0, 0,
		0, 0, 0, 6,
	}

	got, err := votable.Read(strings.NewReader(binaryDoc("BINARY", fields, append(slices.Clone(nulls), values...))))
	if err != nil {
		t.Fatal(err)
	}

	want := [][]string{
		{"", "", "", "", "", "-2147483648 1", "-2147483648", "5"},
		{"1", "2", "3", "1.5", "0.5", "3 4", "", "6"},
	}

	if !slices.EqualFunc(got.Rows, want, slices.Equal) {
		t.Errorf("BINARY rows %q, want %q", got.Rows, want)
	}

	got, err = votable.Read(strings.NewReader(binaryDoc("BINARY2", fields, append([]byte{0}, nulls...))))
	if err != nil {
		t.Fatal(err)
	}

	if want := []string{"-32768", "-2147483648", "-9223372036854775808", "NaN", "NaN", "-2147483648 1", "-2147483648", "5"}; len(got.Rows) != 1 ||
		!slices.Equal(got.Rows[0], want) {
		t.Errorf("BINARY2 rows %q, want [%q]", got.Rows, want)
	}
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
		{"a BINARY row cut short", binaryDoc("BINARY", `<FIELD name="i" datatype="int"/>`, []byte{0, 0, 0, 1, 0, 0})},
		// Without null flags a row can take no bytes, and would be read
		// forever.
		{"BINARY rows of no bytes", binaryDoc("BINARY", `<FIELD name="z" datatype="int" arraysize="0"/>`, []byte{1, 2, 3})},
	} {
		if got, err := votable.Read(strings.NewReader(tc.doc)); !errors.Is(err, votable.ErrMalformedStream) {
			t.Errorf("%s: table %v, err %v, want ErrMalformedStream", tc.name, got, err)
		}
	}
}

// TestBinaryAfterTheFirstTableIsNotRead: a first table in TABLEDATA, then a
// second in BINARY or BINARY2 within the same RESOURCE, which Read walks to its
// end for the QUERY_STATUS that may follow: the second table's stream does not
// add rows, as a second TABLEDATA table does not.
func TestBinaryAfterTheFirstTableIsNotRead(t *testing.T) {
	t.Parallel()

	for serialization, stream := range map[string][]byte{
		"BINARY":  {0, 0, 0, 9},
		"BINARY2": {0, 0, 0, 0, 9},
	} {
		doc := `<VOTABLE><RESOURCE type="results"><TABLE><FIELD name="n" datatype="int"/>` +
			`<DATA><TABLEDATA><TR><TD>1</TD></TR></TABLEDATA></DATA></TABLE>` +
			`<TABLE><FIELD name="m" datatype="int"/><DATA><` + serialization +
			`><STREAM encoding="base64">` + base64.StdEncoding.EncodeToString(stream) +
			`</STREAM></` + serialization + `></DATA></TABLE></RESOURCE></VOTABLE>`

		got, err := votable.Read(strings.NewReader(doc))
		if err != nil {
			t.Fatalf("%s: %v", serialization, err)
		}

		if len(got.Rows) != 1 || got.Value(got.Rows[0], "n") != "1" {
			t.Errorf("a second table in %s changed the result: rows %q", serialization, got.Rows)
		}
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
