---
type: Fixed
pr: 1300
---
**A TAN, SIN, ARC or STG image centered on the north celestial pole was read turned 180° in right ascension.** At CRVAL2 = 90 the default LONPOLE is 0, as Calabretta & Greisen (2002) and WCSLIB define it, and `fits.WCS.PixelToWorld` and `fits.WCS.WorldToPixel` now use it.
