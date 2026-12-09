---
type: Removed
pr: 1337
---
**`fits.ImageHDU.PhysicalValue` was removed.** Applied to the values `Tensor` and `Section` hold, as `Section`'s documentation said, it added an unsigned image's BZERO a second time, and it read a floating image's values as BLANK. Use `fits.ImageHDU.PhysicalValues`, which gives the physical values of any box.
