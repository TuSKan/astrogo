---
type: Added
pr: 1308
---
**A Gaia DR4 provider reads the brightest stars**, which DR4's gaia_source leaves out or keeps without parallax and proper motion, from DR4's full bright-star solutions. `gaia.Provider.ConeSearch` and `gaia.Provider.ResolveIdentifiers` place a source a solution was matched to by the solution's astrometry, and return a solution matched to none as a target of its own.
