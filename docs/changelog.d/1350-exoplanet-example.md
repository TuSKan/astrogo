---
type: Changed
pr: 1350
---
**`examples/planethunt` is now `examples/26_exoplanet`, two programs that take no arguments**: `kepler-6b` finds Kepler-6 b without being told of it and sets its ephemeris beside the NASA Exoplanet Archive's, and `kic-5689121` walks a star the archive lists nothing for. Each fetches its Kepler files through `remote`, searches, holds out, vets and locates the transit, and prints a plain-text summary. The separate commands and JSON reports, the TESS search and the WASP-4 b timing fixture with its weekly validation run were removed.
