---
type: Fixed
pr: 1307
---
**`catalog.Resolver` merges what its identifier resolvers and cone searchers answer in their registration order**, not in the order they happened to answer, so a merged target's name and designation no longer change from one call to the next. A merged target's aliases now hold every member's designation, so a star both Gaia releases hold keeps both.
