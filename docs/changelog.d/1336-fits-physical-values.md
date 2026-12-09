---
type: Added
pr: 1336
---
**`fits.ImageHDU.PhysicalValues` returns the physical values of a box of an image**, BZERO + BSCALE·stored with NaN for an integer image's BLANK, and an unsigned image's offset applied once. An image opened lazily reads only the box, and a caller needs no Arrow types.
