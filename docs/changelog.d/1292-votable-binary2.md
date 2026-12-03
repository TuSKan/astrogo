---
type: Added
pr: 1292
---
**VOTable responses in BINARY and BINARY2 are read**, the serializations ESA's Gaia archive and ARI Heidelberg's answer with, decoded into the same text rows TABLEDATA gives. They are checked cell by cell against the same Gaia rows as ARI writes them in TABLEDATA and CSV, and every datatype against bytes written from the specification. A malformed stream is an error rather than rows out of step with their columns.
