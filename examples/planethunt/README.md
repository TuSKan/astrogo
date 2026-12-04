# PlanetHunt TESS light-curve search

This example is unrelated to [Planethunt](https://github.com/Kuberwastaken/planethunt), an independent transit-search project; the two share only a name, and a comparison between them is planned ([#1275](https://github.com/TuSKan/astrogo/issues/1275)). The search and the timing fit live in astrogo's `timeseries/bls` and `timeseries/transit` packages. This example adds the TESS product handling, the trial grid and the reports.

Run the fixed version 1 search on a cached TESS SPOC light-curve FITS file. From the astrogo repository root:

```sh
go -C examples run ./planethunt tess /absolute/path/to/product_lc.fits > discovery.json
```

The command reads one sector, requires barycentric TDB midpoint times in BTJD (BJD minus 2457000), selects zero-quality PDCSAP_FLUX measurements with finite positive errors, and records one-based FITS rows, cadence numbers and exclusions. It splits accepted data at gaps longer than half a day. In each segment it divides flux and error by the local median over ±0.5 day, requires at least five measurements, then subtracts one from the normalized flux.

The search uses the span T in days, trial periods from 0.5 day to min(25 days, T/2), a successive period ratio of 1 + 1/(96T), and box widths of 1, 2, 3, 4 and 6 hours. It includes the exact upper period endpoint. The configuration accepts no target ephemeris. Local maxima are ranked by BLS power, shortest period first on ties. A retained peak must drift more than the earlier retained peak’s box width over T. Half- and double-period matches are labeled by rank.

The JSON contains the input filename and SHA-256 digest, time reference, cadence, normalized exposures and their uncertainties, rejected row IDs and reasons, grid settings, and all retained peaks in rank order. `MidBTJD` is a fitted box midpoint. `Depth` is in fractional flux. `SampledCycles` counts distinct predicted boxes containing an accepted exposure midpoint. Multiple measurements of the same transit count once. This count measures sampling. Assessing each event’s significance, source attribution, and prediction of an observing window require additional evidence.

The Sector 2 control uses the MAST product for TIC 402026209. Its SHA-256 digest is `5fa487ee43dba32c196901277234570f781e3d6ff82b8b1cab777617e3f6a783`. [Download the SPOC light curve](https://stpubdata.s3.amazonaws.com/tess/public/tid/s0002/0000/0004/0202/6209/tess2018234235059-s0002-0000000402026209-0121-s_lc.fits)

## Measure individual transit midpoints

From the repository root, supply the timing configuration and one verified SPOC light curve for the same TIC.

```sh
go -C examples run ./planethunt timing planethunt/testdata/wasp4-timing.json /path/to/lightcurve.fits > timings.json
```

The WASP-4 fixture uses TIC 402026209, the frozen Sector 2+28 epoch and period, and the [TESS transit geometry from Bouma et al., Table 1](https://doi.org/10.3847/1538-3881/ab189f). Each seed is `EpochBTJD + Cycle * PeriodDays`. Only the window location depends on the seed. Each transit has its own free midpoint, depth and local linear baseline. The supplied profile uses a five-hour half-window and a 45-minute midpoint search. Detrending is the rolling median used in discovery, except that each median leaves out the exposures within the search half-width plus half the transit duration of a predicted midpoint, so no transit depresses its own baseline.

The circular, non-grazing model takes the planet/star radius ratio, scaled semimajor axis, impact parameter in stellar radii, and two quadratic limb-darkening coefficients. It averages the template over a rectangular sampling interval of width `TIMEDEL`. This approximates the combined subexposures in each SPOC cadence. Supply geometry for the actual target. Geometry and limb darkening are held fixed, so the reported errors are conditional on these choices.

Every event carries its cycle, sample count, status and coverage fractions in preceding baseline, ingress, egress and following baseline order. Each baseline check spans half a transit duration immediately outside contact. At least half of each region must be sampled. Only a `measured` event carries a midpoint. The fit withholds it with the status `insufficient coverage`, `no dip`, `search boundary` (the best midpoint lies at the search edge), `ambiguous midpoint` (a rival minimum more than an ingress away fits nearly as well), `weak depth` (under five sigma) or `unconstrained interval` (the 95% interval reaches the search edge). The command adds `discontinuous segment` for a window spanning a data gap, and `unconstrained calibrated interval` when the calibrated 95% interval reaches the search edge. A missing value is JSON null. Duplicate times or incompatible FITS or configuration metadata cause a command error. The output includes the input file and configuration hashes, cadence, target, time convention, model version, and the product's `DATA_REL` and `PROCVER`. Those two key the product to the [TESS data release notes](https://heasarc.gsfc.nasa.gov/docs/tess/data_release_notes.html), which record corrections of up to about 2 s to early sectors' timestamps on reprocessing, so a timing result names the release it was measured on.

`MidBTJD` is BJD_TDB minus 2457000. `SigmaSeconds` profiles out the depth and local line, and is the largest of three estimates: the white-noise error, scaled up by the reduced χ² when that exceeds one; a Bartlett-tapered covariance of the out-of-transit residuals at lags up to the transit duration; and bias-reduced block estimates over blocks of half, one and two ingress durations. The `transit.Template.Fit` documentation gives the details and references. `Half68Seconds` and `Half95Seconds` are empirical symmetric interval half-widths when the configuration supplies a matching cadence calibration. For another target or noise population, omit `Calibration` until it has independent validation. The published WASP-4 factors cover the simulation regime below. Absolute clock accuracy, contamination, starspots and errors in the assumed transit geometry require other evidence.

### Offline accuracy check

```sh
go test ./timeseries/...
go -C examples test ./planethunt
go -C examples test -tags=validation -count=1 -v -run '^TestTimingCalibration$' ./planethunt
```

The transit package checks its model against an independent integration of the stellar disk along chords, to within 10⁻⁵ of the depth, and its validation suite measures how often the reported sigma covers the truth in white and correlated noise. The example's benchmark, the third command, injects with the package's exposure-averaged shape, so it measures the noise, the detrending and the error estimate rather than the model. The weekly validation workflow runs it.

The benchmark injects transits with depth 2.2–2.7% into sloping flux before median detrending. It tests 20 s and 120 s sampling, 2.5% random gaps, white noise and white noise plus a five-minute correlated component with fractional RMS 0.0015. It also checks a missing ingress explicitly. Per cadence and noise group, 80 calibration seeds and 80 disjoint scoring seeds are used. For each cadence the profile takes the larger calibration factor across the two noise groups, using the 61st and 79th ordered absolute standardized errors out of 80 for the two intervals, rounded up to 0.01; those order statistics bound the 68.27th and 95th percentiles from above at about 92% and 91% confidence. The test fails if the fixture's factors are not what its calibration trials give. These conservative bounds apply to the tested signal and noise range.

The factors are 1.10 and 2.62 at 20 s, and 1.10 and 2.40 at 120 s; a correct Gaussian sigma would give 1 and 1.96. Under white noise alone the bounds are 0.83 and 1.66 at 20 s, and 0.93 and 1.81 at 120 s, so the reported sigma is conservative there. With the correlated component they are 1.09 and 2.61 at 20 s, and 1.09 and 2.40 at 120 s: the sigma runs about 10% narrow, which the factors absorb.

On the 320 held-out trials, the 68.27% and 95% intervals contained the truth 263 and 317 times. Mean errors across the four cadence and noise groups ranged from −4.15 to +3.85 s, every group's 95% confidence interval on its mean includes zero, and the widest reaches 16.1 s from zero. These measurements support conservative intervals on this benchmark. They do not establish absolute timing accuracy for a different target or instrument.
