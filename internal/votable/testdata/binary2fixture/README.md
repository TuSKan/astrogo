# Astropy reference table for the BINARY2 decoder

Generates `../binary2.xml`, a BINARY2 VOTable written by `astropy.io.votable`, and `../binary2_expected.json`, Astropy's reading of it. `internal/votable/binary2_test.go` compares the Go decoder against both.

```bash
cd internal/votable/testdata/binary2fixture
uv run generate.py
```

`uv.lock` pins the toolchain, and the JSON records the Astropy version. Python is here for the reason `coord/testdata/rvfixture` gives: there is no route to Astropy's answer from Go, and ordinary `go test ./...` needs neither Python nor `uv`.

## What the table covers

- **Every primitive datatype:** boolean, unsignedByte, short, int, long, float, double, char, unicodeChar, floatComplex, doubleComplex.
- **Nulls** on scalars and strings, set through BINARY2's per-row null mask.
- **Fixed arrays:** `3`, a two-dimensional `2x3`, and a fixed-length string `char[8]`.
- **Variable arrays:** `*` of doubles, ints, booleans and strings, and a two-dimensional `3x*`, whose count is the number of triples, not of elements.

VOTable's first dimension varies fastest, so arraysize `2x3` is numpy shape (3, 2). Flattened in C order, that is the stream's own order, which is how the decoder writes an array's elements.

## Where Astropy's reader is not the reference

Astropy's writer sets the BINARY2 null flag for every masked cell. Its reader honors the flag except on char and unicodeChar fields, whose value it returns regardless. VOTable 1.4 says a set flag makes the field null, so those cells are null in the JSON. `reader_ignored_null` lists each one with what Astropy read, and the test requires every such cell to be a string field.
