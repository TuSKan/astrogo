---
type: Fixed
pr: 1335
---
**An integer vector column whose row began with its `TNULLn` value read back undefined in every element of that row.** `fits.Read` now marks only that element undefined.
