"""Generate BINARY2 VOTables and Astropy's reading of them for internal/votable.

Writes ../binary2.xml (the table, serialized BINARY2 by Astropy) and
../binary2_expected.json (every cell as Astropy reads it back), which
internal/votable/binary2_test.go compares the Go decoder against.

    uv run generate.py

Why Astropy: internal/votable read TABLEDATA only, and its package doc asks
that a further serialization be written against a real example of it, not a
guess at the specification. astropy.io.votable is the reference reader and
writer most archives are tested against, so it supplies both the example and
an independent reading of it.

The table covers every primitive datatype, nulls in each (BINARY2's per-row
null mask), fixed arrays in one and two dimensions, and variable-length
arrays, including a two-dimensional one whose last dimension varies.
"""

import json
import platform
import sys

import astropy
import numpy as np
from astropy.io.votable import parse
from astropy.io.votable.tree import Field, Resource, Table, VOTableFile

OUT_XML = "../binary2.xml"
OUT_JSON = "../binary2_expected.json"

# name, datatype, arraysize (None for a scalar)
FIELDS = [
    ("b", "boolean", None),
    ("ub", "unsignedByte", None),
    ("s", "short", None),
    ("i", "int", None),
    ("l", "long", None),
    ("f", "float", None),
    ("d", "double", None),
    ("c", "char", None),
    ("str8", "char", "8"),
    ("vstr", "char", "*"),
    ("ustr", "unicodeChar", "*"),
    ("fc", "floatComplex", None),
    ("dc", "doubleComplex", None),
    ("d3", "double", "3"),
    ("s2x3", "short", "2x3"),
    ("vd", "double", "*"),
    ("vi", "int", "*"),
    ("v3d", "double", "3x*"),
    ("vb", "boolean", "*"),
]

ROWS = 4


def value(name, row):
    """The value of field name in row, and whether it is null.

    Nulls fall on scalars and strings, spread across rows and fields: those are
    what BINARY2's per-row null mask flags. Astropy will not write a masked
    numeric array without a declared null value, which is TABLEDATA's
    convention, not the mask's.
    """
    arraysize = {n: a for n, _, a in FIELDS}[name]
    datatype = {n: d for n, d, _ in FIELDS}[name]
    nullable = arraysize is None or datatype in ("char", "unicodeChar")
    null = nullable and (row + len(name)) % 4 == 0
    v = {
        "b": row % 2 == 0,
        "ub": 250 + row,
        "s": -32000 + 1000 * row,
        "i": -2_000_000_000 + 7 * row,
        "l": 9_000_000_000_000_000_000 // (row + 1) - 1,
        "f": np.float32(1.5e-7 * (row + 1)),
        "d": 1.0 / 3.0 * 10 ** (row * 5 - 6),
        "c": "abcd"[row],
        "str8": ["Gaia", "DR4 n", "", "eight ch"][row],
        "vstr": ["", "x", "variable", "length string"][row],
        "ustr": ["", "é", "αβ", "plain"][row],
        "fc": complex(row + 0.5, -row),
        "dc": complex(1e300 / (row + 1), 1e-300 * (row + 1)),
        "d3": [row, row + 0.25, -row - 0.5],
        # VOTable's first dimension varies fastest, so arraysize 2x3 is numpy
        # shape (3, 2): three pairs. Flattened in C order that is the stream's
        # own order.
        "s2x3": [[row, -row], [row + 1, -row - 1], [row + 2, -row - 2]],
        # Variable-length cells are masked arrays with a full per-element
        # mask, which Astropy's writer iterates beside the values.
        "vd": unmasked(np.array([0.1 * k for k in range(row * 2)], dtype=np.float64)),
        "vi": unmasked(np.array([k - row for k in range(row + 1)], dtype=np.int32)),
        "v3d": unmasked(np.array([[k, k + 0.5, k + 0.75] for k in range(row)], dtype=np.float64).reshape(-1, 3)),
        "vb": unmasked(np.array([k % 2 == 1 for k in range(row + 1)], dtype=bool)),
    }[name]
    return v, null


def unmasked(a):
    """a as a masked array with every element present."""
    return np.ma.array(a, mask=np.zeros(a.shape, dtype=bool))


def build():
    votable = VOTableFile()
    resource = Resource()
    votable.resources.append(resource)
    table = Table(votable)
    resource.tables.append(table)

    for name, datatype, arraysize in FIELDS:
        kw = {"name": name, "datatype": datatype}
        if arraysize is not None:
            kw["arraysize"] = arraysize
        table.fields.append(Field(votable, **kw))

    table.create_arrays(ROWS)

    for row in range(ROWS):
        for name, _, _ in FIELDS:
            v, null = value(name, row)
            if isinstance(v, np.ma.MaskedArray):
                # An object column; assigning through the masked view would
                # store only the bare data and drop the cell's own mask.
                table.array.data[name][row] = v
            else:
                table.array[name][row] = v
            table.array.mask[name][row] = null

    table.format = "binary2"
    votable.to_xml(OUT_XML)

    # Astropy writes the host's line ending; LF keeps a regeneration on
    # Windows byte-identical to one anywhere else.
    with open(OUT_XML, encoding="utf-8", newline="") as f:
        doc = f.read()
    with open(OUT_XML, "w", encoding="utf-8", newline="") as f:
        f.write(doc.replace("\r\n", "\n"))


def cell(v, masked):
    """A cell as Astropy reads it, as JSON: null when masked."""
    if masked is True or (isinstance(masked, np.ndarray) and masked.size and masked.all() and masked.ndim == 0):
        return None
    if isinstance(v, np.ma.MaskedArray):
        v = v.filled(np.nan) if v.dtype.kind in "fc" else v.data
    if isinstance(v, (np.ndarray, list)):
        return [cell(x, False) for x in np.asarray(v, dtype=object).tolist()] if np.asarray(v).dtype.kind != "O" else [cell(x, False) for x in v]
    if isinstance(v, (bytes, np.bytes_)):
        return v.decode("ascii")
    if isinstance(v, (str, np.str_)):
        return str(v)
    if isinstance(v, (bool, np.bool_)):
        return bool(v)
    if isinstance(v, (complex, np.complexfloating)):
        return [float(v.real), float(v.imag)]
    if isinstance(v, (np.floating, float)):
        return float(v)
    if isinstance(v, (np.integer, int)):
        return int(v)
    return v


def main():
    build()

    table = parse(OUT_XML).get_first_table()
    rows = []

    # Astropy's writer sets the BINARY2 null flag for every masked cell, and
    # its reader honors the flag except on char and unicodeChar fields, whose
    # value it returns regardless. VOTable 1.4 says a set flag makes the field
    # null, so a cell written null is null here, and each one Astropy's reader
    # disagrees on is listed.
    reader_ignored_null = []

    for r in range(ROWS):
        row = {}
        for name, _, _ in FIELDS:
            v = table.array[name][r]
            masked = table.array.mask[name][r]
            if isinstance(masked, np.ndarray) and masked.shape == ():
                masked = bool(masked)
            if isinstance(masked, np.ndarray):
                masked = bool(masked.all()) if masked.size else False
            row[name] = cell(v, bool(masked))

            if value(name, r)[1] and row[name] is not None:
                reader_ignored_null.append({"row": r, "field": name, "astropy_read": row[name]})
                row[name] = None
        rows.append(row)

    doc = {
        "schema_version": 1,
        "generator": {"astropy": astropy.__version__, "numpy": np.__version__, "python": platform.python_version()},
        "fields": [{"name": n, "datatype": d, "arraysize": a} for n, d, a in FIELDS],
        "rows": rows,
        "reader_ignored_null": reader_ignored_null,
    }

    with open(OUT_JSON, "w", encoding="utf-8", newline="\n") as f:
        json.dump(doc, f, indent=1, ensure_ascii=False)
        f.write("\n")

    print(f"wrote {ROWS} rows of {len(FIELDS)} fields; astropy {astropy.__version__}", file=sys.stderr)


if __name__ == "__main__":
    main()
