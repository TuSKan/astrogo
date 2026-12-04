---
type: Changed
pr: 1324
---
**`bls.Search` folds and orders each period's phases in linear time,** with a radix sort on the folded times' bits and an exact remainder in place of `math.Mod`, giving the same trials bit for bit. A search of 65,536 exposures takes half the time it did.
