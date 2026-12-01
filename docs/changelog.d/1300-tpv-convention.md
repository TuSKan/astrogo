---
type: Fixed
pr: 1300
---
**`fits.ExtractWCS` misread TPV headers.** `CTYPE1 = 'RA---TPV'`, the registered form SCAMP writes, was read as linear axes. PV2 was evaluated with ξ and η exchanged, and PV1_1 and PV2_1 did not default to 1, so WCSLIB's TPV test header came back several arcminutes out. TPV now follows the FITS registry's definition, `fits.WCS.SetTPV`'s pv2 included, and the polynomial is summed in a fixed order so a pixel gives the same bits on every call.
