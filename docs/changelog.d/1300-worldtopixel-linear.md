---
type: Fixed
pr: 1300
---
**`fits.WCS.WorldToPixel` panicked on a WCS with no celestial axes**, such as a spectrum, and inverted linear axes without PC, so a rotated or skewed pair read back to the wrong pixel. It now inverts the linear axes, PC included.
