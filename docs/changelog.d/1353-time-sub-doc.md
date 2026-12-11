---
type: Fixed
pr: 1353
---
**`epoch.Time.Sub`'s doc now matches what it does.** It said both epochs always go through TT. Two epochs in one uniform scale are in fact subtracted as they are: two TDB epochs give the TDB interval, not the TT one. Only a mixed pair, or two UTC or UT1 epochs, go through TT. The behavior is unchanged.
