---
type: Fixed
pr: 1398
---
**A name with an apostrophe reaches JPL Horizons whole.** `catalog/horizons` sent "Cat's Eye" as `Cat` and answered with the QuikSCAT spacecraft, and "Barnard's Star" with one of Barnard's comets. `spk.CacheAPI` cut a body's name the same way.
