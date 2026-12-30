---
type: Changed — BREAKING
pr: 1403
---
**`mast.Provider` fails while MAST cannot reach SIMBAD, even where NED has the name.** It returned NED's object and no error: for the star `lam Cen`, the nebula `IC 2944`. That is now `ErrAPIError`, and is not cached. What MAST kept of SIMBAD's answers still resolves.
