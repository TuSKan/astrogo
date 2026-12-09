---
type: Added
pr: 1336
---
**`fits.ImageHDU.PhysicalValues` returns every pixel of an image as BZERO + BSCALE·stored**, NaN for an integer image's BLANK, from an image read whole or opened lazily, with an unsigned image's offset applied once, so a caller needs no Arrow types to read one.
