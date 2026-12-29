# One Gaia DR3 cone, four ways

This directory holds the answer ARI Heidelberg's Gaia TAP service
(`https://gaia.ari.uni-heidelberg.de/tap/sync`) gave on 2026-12-01 to one
query, `query.adql`, asked four times with a different `FORMAT`:

| file | `FORMAT` | serialization |
| --- | --- | --- |
| `binary.xml` | `votable` | VOTable BINARY |
| `binary2.xml` | `votable/b2` | VOTable BINARY2 |
| `tabledata.xml` | `votable/td` | VOTable TABLEDATA |
| `answer.csv` | `csv` | CSV |

The query is `catalog/gaia`'s own cone search: the twelve sources nearest
Barnard's star at Gaia DR3's epoch, each joined to its Hipparcos-2 and Tycho-2
best neighbors. Barnard's star is the only one with either, so the identifier
columns are null in the other eleven rows. Three of the faint sources have
two-parameter solutions with no proper motion or parallax. So every type in the
answer, `long`, `double`, `float`, `int`, `short` and `char`, appears both with
a value and as a null.

`TestBinaryMatchesTheArchivesOtherRenderings` requires both binary decodings to
hold, cell for cell, what the archive wrote in TABLEDATA and in CSV. The four
are the same rows, written independently of this package. The only change made
to them is the line endings, normalized to LF.

They cannot be fetched again: ARI dropped DR3 when it published DR4 on
2026-12-02, and answers this query 400 "Unknown table". They were fetched with:

```sh
for f in votable votable/b2 votable/td csv; do
  curl -s --data-urlencode REQUEST=doQuery --data-urlencode LANG=ADQL \
    --data-urlencode "FORMAT=$f" --data-urlencode QUERY@query.adql \
    https://gaia.ari.uni-heidelberg.de/tap/sync
done
```

This work has made use of data from the European Space Agency (ESA) mission
Gaia (https://www.cosmos.esa.int/gaia), processed by the Gaia Data Processing
and Analysis Consortium (DPAC, https://www.cosmos.esa.int/web/gaia/dpac/consortium),
served by the Astronomisches Rechen-Institut, Heidelberg. Gaia data are
released under CC BY-SA 3.0 IGO.
