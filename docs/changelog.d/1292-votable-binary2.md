---
type: Added
pr: 1292
---
**VOTable responses in BINARY2 are read**, the serialization Gaia DR4's DataLink epoch products use, decoded into the same text rows TABLEDATA gives and checked cell by cell against Astropy's reading of a table of every datatype and array shape; a malformed stream is an error rather than rows out of step with their columns.
