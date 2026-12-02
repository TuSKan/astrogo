---
type: Fixed
pr: 1302
---
**`fits.ExtractWCS` ignored LONPOLE and LATPOLE**, so a header stating a non-default rotation was read with the default. Both are now read as Calabretta & Greisen (2002) define them, and a pair that admits no rotation for the reference point is refused with `fits.ErrWCSMalformedKeyword`.
