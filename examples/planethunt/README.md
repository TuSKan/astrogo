# PlanetHunt TESS light-curve search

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

The WASP-4 fixture uses TIC 402026209, the frozen Sector 2+28 epoch and period, and the [TESS transit geometry from Bouma et al., Table 1](https://doi.org/10.3847/1538-3881/ab189f). Each seed is `EpochBTJD + Cycle * PeriodDays`. Only the window location depends on the seed. Each transit has its own free midpoint, depth and local linear baseline. The supplied profile uses a five-hour half-window and a 45-minute midpoint search. The shared preprocessing is the same rolling median used in discovery.

The circular, non-grazing model takes the planet/star radius ratio, scaled semimajor axis, impact parameter in stellar radii, and two quadratic limb-darkening coefficients. It averages the template over a rectangular sampling interval of width `TIMEDEL`. This approximates the combined subexposures in each SPOC cadence. Supply geometry for the actual target. Geometry and brightness coefficients are held fixed, so the reported errors are conditional on these choices.

Every event carries its cycle, sample count, status and coverage fractions in preceding baseline, ingress, egress and following baseline order. Each baseline check spans half a transit duration immediately outside contact. At least half of each region must be sampled. Unsupported depths, ambiguous minima, search-edge solutions and insufficiently constrained intervals withhold the midpoint. A missing value is JSON null. Duplicate times or incompatible FITS or configuration metadata cause a command error. The output includes the input file and configuration hashes, cadence, target, time convention and model version.

`MidBTJD` is BJD_TDB minus 2457000. `SigmaSeconds` includes local-line and depth uncertainty, residual variance, 5/10/20-minute blocks and a tapered covariance estimate from out-of-transit photometry. `Half68Seconds` and `Half95Seconds` are empirical symmetric interval half-widths when the configuration supplies a matching cadence calibration. For another target or noise population, omit `Calibration` until it has independent validation. The published WASP-4 factors cover the simulation regime below. Absolute clock accuracy, contamination, starspots and errors in the assumed transit geometry require other evidence.

### Offline accuracy check

```sh
go test ./timeseries/...
go -C examples test ./planethunt
```

Set `PLANETHUNT_TIMING_VALIDATION=1` and run `go -C examples test -count=1 -v ./planethunt` for the full deterministic injection benchmark. It reports the midpoint error and model sigma per trial. The independent JSON fixture contains stellar-disc brightness integrated along Cartesian chords with 72 spatial and 32 temporal Gauss–Legendre nodes, sampled every two seconds. Go uses an annular integral and interpolates its antiderivative to average over each exposure.

The benchmark injects transits with depth 2.2–2.7% into sloping flux before median detrending. It tests 20 s and 120 s sampling, 2.5% random gaps, white noise and white noise plus a five-minute correlated component with fractional RMS 0.0015. It also checks a missing ingress explicitly. Per cadence and noise group, 80 calibration seeds and 80 disjoint scoring seeds are used. For each cadence the profile takes the larger calibration factor across the two noise groups, using the 61st and 79th ordered absolute standardized errors out of 80 for the two intervals, rounded up to 0.01. These conservative bounds apply to the tested signal and noise range.

On the 320 held-out trials, the 68% and 95% intervals contained the truth 246 and 315 times respectively. Mean errors across the four cadence/noise groups ranged from −4.15 to +3.85 seconds. The largest groupwise 95% confidence limit on the magnitude of the mean bias reached 16.3 seconds. These measurements support conservative intervals on this benchmark. They do not establish absolute ten-second timing accuracy for a different target or instrument.

The five-sector WASP-4 replay measured 18, 14, 15, 15 and 15 events in Sectors 2, 28, 29, 69 and 96 respectively. Sector 69 cycle 1366 had 20% post-transit baseline coverage and was withheld.
