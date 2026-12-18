---
type: Fixed
pr: 1369
---
**`kplr.ReadBonusLightCurve` refused the light curve of every star outside the Kepler Input Catalog**, whose blank KEPLERID did not parse. It now reads `KeplerID` 0 when GAIAID names the star.
