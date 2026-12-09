---
type: Fixed
pr: 1333
---
**`catalog/horizons` reads a lookup table to its end, and `skybrightness/dataset/dust` keeps every usable cached intensity.** A Horizons table row over 64 KiB no longer ends the table without an error. In the dust cache, an over-long line no longer drops the lines after it, and a last line cut short is dropped rather than read as a wrong intensity.
