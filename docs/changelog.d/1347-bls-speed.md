---
type: Changed
pr: 1347
---
**`bls.Search` sums the measurements that share both phase bins before it searches a period's boxes,** so each duration's sweep runs over those groups instead of every measurement, and it takes the sums outside a box from compensated prefix and suffix sums. A search of 65,536 exposures at Kepler's cadence takes 26% to 43% of the time it did, and its trials agree with the previous ones to rounding rather than bit for bit.
