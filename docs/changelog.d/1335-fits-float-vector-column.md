---
type: Added
pr: 1335
---
**`fits.BintableHDU.GetFloatVectorColumn` reads a column holding a vector per row as one float64 slice per row**, NaN for an undefined element or row, so a target pixel file's images or a table of spectra need no Arrow types.
