---
type: Added
pr: 1306
---
**`catalog/gaia` reads Gaia DR4** with `gaia.WithRelease(gaia.DR4)`; DR3 stays the default. A DR4 row is read as `Gaia DR4 n` at its own J2017.5 epoch, with V from DR4's own relation, `magnitude.GaiaDR4ToJohnsonV`, and a DR3 source ID resolves through ESA's DR3 cross-match to its probable DR4 match.
