---
type: Fixed
pr: 1376
---
**`Site.WithTimeZone` and `Site.WithHorizon` dropped the height set by `WithHorizonHeight`**, so choosing a time zone for a site 2000 m above its horizon moved sunrise and sunset by 6 minutes. Both now copy every field of the site.
