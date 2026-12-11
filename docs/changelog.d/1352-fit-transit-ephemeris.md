---
type: Added
pr: 1352
---
**A transit ephemeris fitted to measured midpoints.** `plan.FitTransitEphemeris` fits `plan.MeasuredTransit` midpoints (cycle, BJD_TDB instant, one-sigma error) with a weighted straight line. It returns a `plan.TransitEphemeris` whose `plan.TimingUncertainty` holds the fitted epoch–period covariance, plus the chi-square that says whether the period held. Input no line can be fitted to is `plan.ErrInvalidMeasuredTransits`.
