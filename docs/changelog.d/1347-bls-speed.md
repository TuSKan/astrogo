---
type: Changed
pr: 1347
---
**`bls.Search` sums the measurements that share both phase bins before it searches a period's boxes,** so each duration's sweep runs over those groups instead of every measurement, and it takes the sums outside a box from compensated prefix and suffix sums. A search of 65,536 Kepler exposures takes a quarter to two fifths of the time it did, and its trials agree with the previous ones to rounding rather than bit for bit.
