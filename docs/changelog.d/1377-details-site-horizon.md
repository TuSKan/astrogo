---
type: Fixed
pr: 1377
---
**`GetDetails` ignored `WithHorizonHeight` and `WithHorizonRefraction`**, so its rise and set were minutes from the ones `SunEvents` reports for a site on a mountain. Pass the site in the new `DetailOverrides.Site` to have them on its horizon; one that is not where the `Context` is returns `ErrSiteElsewhere`.
