---
type: Changed
pr: 1300
---
**`fits`'s WCS is checked against published values instead of an Astropy table**: Calabretta & Greisen (2002)'s worked examples, Snyder (1987)'s map-projection examples, WCSLIB 8.10's own SIP and TPV test output, and closed forms of the projections. Every point agrees within the source's printed rounding, 7 mas at worst. The Python generator and its 731-point table were removed.
