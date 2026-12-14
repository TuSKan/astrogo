// Package votable reads the tabular payload of an IVOA VOTable.
//
// # Why this exists
//
// TAP services are required to serve VOTable and are only encouraged to serve
// anything else, so a client that can read one format can talk to all of them
// and a client that reads CSV can talk to the subset that offers it. Gaia@AIP
// is outside that subset on its synchronous endpoint: it answers VOTable
// whatever FORMAT or RESPONSEFORMAT asks for, verified against the live
// service for csv and text/csv alike. Reading VOTable is what lets a provider
// treat one archive as a drop-in for another.
//
// # What it deliberately does not do
//
// This reads TABLEDATA, values as text in document order, and the two binary
// serializations, decoded into the same text: a number in the shortest form
// that reads back to it exactly, an array's elements separated by spaces in the
// stream's order, and a null as an empty value. BINARY2 is what ESA's Gaia
// archive writes for a VOTable, its TAP answers and its DataLink epoch products
// alike, and BINARY what ARI Heidelberg's Gaia mirror writes, so a provider
// asking every mirror for "votable" reads each answer. Both are checked against
// the same rows as ARI renders them in TABLEDATA and in CSV, BINARY2 also
// against a Gaia DR4 epoch-astrometry product as ESA renders it in TABLEDATA,
// and every datatype against bytes written from the specification. The FITS serialization, and a
// stream fetched by href or gzipped, are not read: FITS produces a table with
// no rows, and such a stream an error, rather than a wrong table.
//
// Values are returned as strings for the same reason: the caller knows which
// column is a magnitude and which is an identifier, and a reader that guessed
// would have to invent a policy for the ones it got wrong.
package votable

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
)

// ErrQueryFailed reports that the service returned an error inside a
// well-formed document.
//
// This is the failure mode a status code cannot catch. A TAP service that
// rejects a query still answers 200 with a VOTable whose QUERY_STATUS is
// ERROR and whose text is the message, so a reader that ignored it would
// report an empty result for a query that was never run — the difference
// between "this field holds no sources" and "your ADQL does not parse".
var ErrQueryFailed = errors.New("votable: the service reported a query error")

// ErrNoFields reports rows parsed from a document that declares no columns.
//
// A VOTable's TABLEDATA cells align to its FIELD declarations by position, so
// a table with rows and no fields has nothing any caller can address: every
// [Table.Value] returns empty, and a consumer building targets from it produces
// none. That is indistinguishable from a query that legitimately matched
// nothing, which is the wrong answer to give about a response that was not a
// VOTable at all.
//
// The parser is a flat token walk and does not require TABLEDATA to sit inside
// a TABLE, and it runs with Strict = false so that unmatched end tags do not
// stop it -- both deliberate, because services vary and a partly-odd document
// that still carries the results is worth reading. The cost is that markup with
// no field declarations reaches the row loop, which FuzzRead found in about a
// second with the input `<TABLEDATA><TR>0</A>`.
//
// This package has been caught by content confusion once already: the Gaia
// path requested CSV, the endpoint answered VOTable regardless, and every
// tagged test failed on an XML document handed to a CSV reader. Returning an
// error here is what makes the reverse visible.
var ErrNoFields = errors.New("votable: rows were parsed but the document declares no fields")

// ErrNotVOTable reports that the service answered with a web page rather than
// a VOTable.
//
// Archives serve HTML for their own failures — a maintenance notice, a load
// shedder, a login wall — and they serve it with a 200, so nothing before the
// parser can tell. What reaches [Read] is a document whose first element is
// <html>, and what came out of it before this existed was "XML syntax error on
// line 161: unexpected end element </div>", which reads as a corrupt result
// set rather than as an archive that is down.
//
// The distinction is the one this package already draws twice: [ErrQueryFailed]
// separates a rejected query from an empty field, and the tagged suites skip
// rather than fail when a front end accepts a connection and stops answering.
// A web page is that same condition wearing different clothes, and a caller
// that cannot see it either reports somebody else's outage as astrogo's bug or
// fails a build over it.
var ErrNotVOTable = errors.New("votable: the service answered with a web page, not a VOTable")

// Table is one result table: the field names in order, and the rows beneath
// them.
type Table struct {
	// Fields are the column names, in the order the values appear.
	Fields []string

	// Rows holds one slice of values per row, aligned to Fields. A row
	// shorter than Fields is possible when the service omits trailing empty
	// cells, so index through Column rather than assuming a length.
	Rows [][]string

	// Truncated records that the service reported QUERY_STATUS OVERFLOW: the
	// result hit a server-side limit and is a partial answer. Worth having
	// because a truncated result and a complete one are indistinguishable by
	// inspection, and a caller comparing two services would otherwise compare
	// two arbitrary subsets.
	Truncated bool

	// Params holds the value of each PARAM declared before the first table's
	// rows, by name, or by ID when it has no name: what a document states
	// once for every row, as ESA's Gaia DataLink products state their source
	// and its reference point. Of two PARAMs with one name the first is kept.
	// A PARAM after the rows belongs to whatever follows the result, such as
	// a TAP answer's description of its DataLink service, and is not read.
	Params map[string]string
}

// Column returns the index of a named field, and whether it is present.
func (t *Table) Column(name string) (int, bool) {
	for i, f := range t.Fields {
		if f == name {
			return i, true
		}
	}

	return 0, false
}

// Value returns one cell by field name, empty when the row is short or the
// field is absent.
func (t *Table) Value(row []string, name string) string {
	i, ok := t.Column(name)
	if !ok || i >= len(row) {
		return ""
	}

	return row[i]
}

// Read parses the first table in a VOTable document.
//
// The first, not every one: a TAP response carries the result in a RESOURCE of
// type "results" and may carry further RESOURCEs of type "meta" describing
// DataLink services. Those hold PARAMs and GROUPs rather than a TABLEDATA, so
// stopping at the first table that has rows takes the result and ignores the
// service description. Reading to the end and keeping the last table would
// pick up whichever came last, which is a different thing on a different day.
func Read(r io.Reader) (*Table, error) {
	dec := xml.NewDecoder(r)
	dec.Strict = false

	table := &Table{}

	var (
		inData   bool
		sawStart bool
		inTD     bool
		gotRows  bool
		row      []string
		cell     strings.Builder
		status   string
		statusMu strings.Builder

		// depth counts the RESOURCEs open around the current element, and
		// tableDepth is depth where the first table's data ended, -1 until
		// it has. Reading continues to the end of that RESOURCE, because a
		// TAP service writes QUERY_STATUS OVERFLOW after the table, not
		// before it (#773).
		depth      int
		tableDepth = -1

		// bin follows the fields and a BINARY or BINARY2 stream, when the
		// table has one.
		bin binaryReader
	)

	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			return nil, fmt.Errorf("votable: %w", err)
		}

		switch t := tok.(type) {
		case xml.StartElement:
			name := local(t.Name.Local)

			if !sawStart {
				sawStart = true

				// Checked on the first element only, and against the one
				// name that cannot appear at a VOTable's root. Walking
				// further is pointless: the rest of the document is a web
				// page, and whatever it eventually fails on says nothing
				// about the query.
				if name == "html" {
					return nil, ErrNotVOTable
				}
			}

			switch name {
			case "resource":
				depth++

			case "info":
				// QUERY_STATUS carries the outcome in an attribute and the
				// detail, when there is one, in the element's own text.
				if attr(t, "name") == "QUERY_STATUS" {
					status = attr(t, "value")

					statusMu.Reset()
				}

			case "field":
				// Only before any rows, and only the first table's: a second
				// table's fields must not be appended to the first's header.
				if !gotRows && tableDepth < 0 {
					name := nameOrID(t)
					table.Fields = append(table.Fields, name)
					bin.field(t, name)
				}

			case "param":
				// Only the first table's, and only before its rows, as for
				// its fields.
				if !gotRows && tableDepth < 0 {
					table.keepParam(t)
				}

			case "values":
				bin.values(t)

			case "binary", "binary2", "stream":
				if err := bin.start(t, name, tableDepth < 0); err != nil {
					return nil, err
				}

			case "tabledata":
				// Only the first table: a later one belongs to another
				// RESOURCE and is not the result.
				if tableDepth < 0 {
					inData = true
				}

			case "tr":
				if inData {
					row = make([]string, 0, len(table.Fields))
				}

			case "td":
				if inData {
					inTD = true

					cell.Reset()
				}
			}

		case xml.CharData:
			switch {
			case inTD:
				cell.Write(t)
			case bin.inStream:
				bin.stream.Write(t)
			case status != "" && status != "OK":
				statusMu.Write(t)
			}

		case xml.EndElement:
			switch local(t.Name.Local) {
			case "td":
				if inTD {
					row = append(row, strings.TrimSpace(cell.String()))
					inTD = false
				}

			case "tr":
				if inData {
					table.Rows = append(table.Rows, row)
					gotRows = true
					row = nil
				}

			case "tabledata":
				if inData {
					// The first table with rows is the result; anything after
					// it describes a service rather than answering a query.
					// The rest of its own RESOURCE is still read, for the
					// QUERY_STATUS that follows the table.
					inData = false
					tableDepth = depth
				}

			case "field":
				bin.inField = false

			case "stream", "binary", "binary2":
				rows, ended, err := bin.end(local(t.Name.Local))
				if err != nil {
					return nil, err
				}

				table.Rows = append(table.Rows, rows...)
				gotRows = gotRows || len(rows) > 0

				// The first table's data ended, as tabledata's end marks it.
				if ended {
					tableDepth = depth
				}

			case "resource":
				if tableDepth >= 0 && depth == tableDepth {
					return finish(table, status, statusMu.String())
				}

				depth--
			}
		}
	}

	return finish(table, status, statusMu.String())
}

// finish applies the reported query status to an otherwise complete table.
func finish(t *Table, status, detail string) (*Table, error) {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "ERROR":
		msg := strings.TrimSpace(detail)
		if msg == "" {
			msg = "no detail given"
		}

		return nil, fmt.Errorf("%w: %s", ErrQueryFailed, msg)

	case "OVERFLOW":
		t.Truncated = true
	}

	// Rows with no columns to align to are not a result. A table with neither
	// is: an empty answer, or a metadata-only resource, both ordinary.
	if len(t.Rows) > 0 && len(t.Fields) == 0 {
		return nil, fmt.Errorf("%w: %d row(s)", ErrNoFields, len(t.Rows))
	}

	return t, nil
}

// local lowercases an element name so the reader does not depend on the case
// a service happens to use. VOTable names them in upper case; nothing
// guarantees every service does.
func local(name string) string { return strings.ToLower(name) }

// attr returns a named attribute, matching on the local name so a namespace
// prefix does not hide it.
func attr(e xml.StartElement, name string) string {
	for _, a := range e.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}

	return ""
}

// nameOrID is a FIELD's or PARAM's name, or its ID when it has no name.
func nameOrID(e xml.StartElement) string {
	if name := attr(e, "name"); name != "" {
		return name
	}

	return attr(e, "ID")
}

// keepParam records a PARAM's value in t.Params, unless a PARAM by its name
// came first.
func (t *Table) keepParam(e xml.StartElement) {
	name := nameOrID(e)
	if _, seen := t.Params[name]; seen {
		return
	}

	if t.Params == nil {
		t.Params = map[string]string{}
	}

	t.Params[name] = attr(e, "value")
}
