# PlanetHunt TESS and Kepler light-curve search

This example is unrelated to [Planethunt](https://github.com/Kuberwastaken/planethunt), an independent transit-search project; the two share only a name, and a comparison between them is under way ([#1275](https://github.com/TuSKan/astrogo/issues/1275)). The search, the timing fit, the fixed-ephemeris vetting and the pixel-level localization live in astrogo's `timeseries/bls`, `timeseries/transit`, `timeseries/vet` and `timeseries/pixel` packages, over the light curve and ephemeris that package `timeseries` defines, and `fits/tess` and `fits/kplr` read the mission products. This example adds the choices a pipeline makes: which rows and quarters to keep, the detrending, the holdout split, the trial grid and its aliases, the Gaia neighbors, and the reports. Every file it reads may be plain or gzipped.

Run the fixed version 1 search on a cached TESS SPOC light-curve FITS file. From the astrogo repository root:

```sh
go -C examples run ./planethunt tess /absolute/path/to/product_lc.fits > discovery.json
```

The command reads one sector with `fits/tess`, which requires barycentric TDB midpoint times in BTJD (BJD minus 2457000) and refuses a product whose cadence numbers or quality flags are not integers, then selects zero-quality PDCSAP_FLUX measurements with finite positive errors, and records one-based FITS rows, cadence numbers and exclusions. It splits accepted data at gaps longer than half a day. In each segment `timeseries.Detrend` divides flux and error by the local median over ±0.5 day, requires at least five measurements and a positive median, then subtracts one from the normalized flux.

The search uses the span T in days, trial periods from 0.5 day to min(25 days, T/2), a successive period ratio of 1 + 1/(96T), and box widths of 1, 2, 3, 4 and 6 hours: `bls.NewGrid`'s grid for those bounds and widths. It includes the exact upper period endpoint. The configuration accepts no target ephemeris. `bls.Peaks` ranks local maxima by BLS power, shortest period first on ties. A retained peak must drift more than the earlier retained peak’s box width over T. A box search also responds at a ratio m/n of a dip's period: it catches the dip at one of m phases in one of every n cycles, so the power falls as about 1/(m·n). Each peak's `Aliases` lists the higher-ranked peaks whose period its own is within such a ratio of, with m·n up to 12, by the same drift rule, as `bls.Alias` judges it: each such rank with its simplest matching ratio.

The JSON contains the input filename and SHA-256 digest, time reference, cadence, normalized exposures and their uncertainties, rejected row IDs and reasons, grid settings, and all retained peaks in rank order. `MidBTJD` is a fitted box midpoint. `Depth` is in fractional flux. `SampledCycles` counts distinct predicted boxes containing an accepted exposure midpoint. Multiple measurements of the same transit count once. This count measures sampling. Assessing each event’s significance, source attribution, and prediction of an observing window require additional evidence.

The Sector 2 control uses the MAST product for TIC 402026209. Its SHA-256 digest is `5fa487ee43dba32c196901277234570f781e3d6ff82b8b1cab777617e3f6a783`. [Download the SPOC light curve](https://stpubdata.s3.amazonaws.com/tess/public/tid/s0002/0000/0004/0202/6209/tess2018234235059-s0002-0000000402026209-0121-s_lc.fits)

## Search a Kepler Bonus Background light curve

The `kepler` command reads a KBONUS-BKG product, the light curve of a star that fell in another Kepler target's pixels, and searches its two extractions separately: PSF photometry (`FLUX` with `FLUX_ERR`) and aperture photometry (`SAP_FLUX` with `SAP_FLUX_ERR`). Each extraction keeps its own error column. From the astrogo repository root:

```sh
go -C examples run ./planethunt kepler /absolute/path/to/hlsp_kbonus-bkg_kepler_kepler_kic-005689121_kepler_v1.0_lc.fits 13.77 > kepler.json
```

It reads the per-quarter `LIGHTCURVE_Qn` tables, not the stitched one, because only they carry each quarter's PSF fraction, crowding, flux fraction, aperture size and CCD channel. KBONUS tables carry no `TIMEREF` or `BJDREFI` keywords: `fits/kplr` requires the primary header's `TIMESYS = 'TDB'` and the `TIME` column's unit `BJD - 2454833`, and the example converts to BTJD by subtracting 2167 days so that Kepler and TESS reports share one time axis. Rows follow the TESS rules: zero `SAP_QUALITY`, finite time and flux, a finite positive error and a non-negative cadence number. Every row and rejection carries its quarter and its one-based row in that quarter's table. Each quarter is normalized on its own, since quarters differ in aperture and flux scale, and then split at gaps as above.

The search is the same version 1 grid as for TESS, over the whole span of usable quarters, without the reported period. The optional last argument is a period to locate among the ranked peaks after the search. A peak matches within half a unit of the argument's last decimal place, so `13.77` matches within 0.005 day, plus half the grid's local spacing. The report gives the highest-ranked match and any others at the period itself, marking a period outside the grid and giving the nearest peak when nothing matches. It does the same at each alias ratio whose best match ranks among the listed peaks, so it shows when an alias outranks the period. It lists the top 25 peaks of each extraction, with their aliases among them; a multi-year baseline retains tens of thousands of distinct local maxima, and within a reported period's rounding nearly every ratio matches one of them somewhere down the ranking.

### KIC 5689121

The product Planethunt's manifest names, `hlsp_kbonus-bkg_kepler_kepler_kic-005689121_kepler_v1.0_lc.fits` (SHA-256 `44980afb7843a4507c898eb1ce5d5733029a0f4658f6b96d6196db49df37c06f`, `HLSPVER` V1.0, `PROCVER` 2.0.9), holds 50,531 rows in 13 quarters: 1–4, 6–8, 10–12 and 14–16. The star, Gaia DR3 2103792461826460288, lies in the pixels of KIC 5689116's target (`TPFORG`). Nonzero `SAP_QUALITY` rejects 4,008 rows, leaving 46,523 in each extraction. Searched over 535,711 periods without the reported value, both extractions rank 13.77 days first:

| Extraction | Period (d) | Box | Depth (ppm) | Power | Sampled cycles |
| :--- | ---: | ---: | ---: | ---: | ---: |
| PSF | 13.769541 | 2 h | 1954 ± 48 | 831 | 74 |
| Aperture | 13.769441 | 2 h | 1255 ± 39 | 517 | 74 |

Below them, the listed peaks are mostly ratios of 13.77 days, which the report locates and labels as aliases. In the PSF search, 1/2 ranks second, then 1/5, 1/3, 1/7, 3/2 and 1/4 from fourth to eighth, with 2/5, 2/3 and 1/8 further down. The aperture search ranks the same ratios, 1/5 third, with 1/11 ninth and 1/10 fourteenth. Most other listed peaks fit those periods with longer boxes, which the drift rule keeps apart. The rest are periods from 0.53 to 0.73 days fitted with 6-hour boxes, no more than 106 ppm deep, and 10.43 days in both searches, with 10.38 days and its double, 20.77, in the aperture search.

The aperture depth is shallower, as it is in Planethunt's measurements; the next section measures both on held-out quarters. Searching both extractions takes 1,961 s on 16 threads of an i9-11980HK.

## Measure held-out Kepler quarters

The `holdout` command reproduces Planethunt's held-out measurement of a KBONUS-BKG light curve: it reserves quarters before any search, freezes an ephemeris, and measures every predicted transit in the reserved quarters. Without an ephemeris it freezes its own discovery search's; given a period in days, a midpoint in BTJD and a box duration in hours, it searches nothing. From the astrogo repository root:

```sh
go -C examples run ./planethunt holdout /absolute/path/to/hlsp_kbonus-bkg_kepler_kepler_kic-005689121_kepler_v1.0_lc.fits > holdout.json
go -C examples run ./planethunt holdout /absolute/path/to/hlsp_kbonus-bkg_kepler_kepler_kic-005689121_kepler_v1.0_lc.fits 13.769413569662944 -2030.687110167298 2.137601300762142 > holdout-given.json
```

A quarter is usable when its PSF fraction is at least 0.5 and it has at least 300 accepted PSF rows. Of N usable quarters, the last max(2, ⌈N/4⌉) are held out. The discovery search runs on each extraction's other quarters, as `kepler` runs on all of them, and the PSF search's highest-ranked peak is frozen: its period, midpoint and box.

The measurement uses each extraction's usable quarters, each divided by its own median flux and not detrended, with that extraction's own errors. Each predicted transit is fitted on its own in each quarter it falls in: a box at the frozen midpoint and duration, averaged over each exposure, plus an intercept and slope, over a window of half-width min(max(3D, 0.15 day), 0.23P) for duration D and period P. A transit is measured when its window holds at least 12 exposures, at least two overlapping the box, and at least four wholly a duration or more before the midpoint and four after. Each error is raised to the scatter of successive out-of-box differences divided by √2, and the depth's variance is multiplied by the fit's reduced χ² when that exceeds one. The events in held-out quarters are combined by inverse variance. The combined error is the larger of the formal one and a cluster-robust one that treats the events as independent.

### KIC 5689121 held out

The file's 13 quarters are all usable, so quarters 12, 14, 15 and 16 are held out, as Planethunt holds them out. At Planethunt's frozen ephemeris, 13.769413569662944 days from BTJD −2030.687110167298 with a 2.1376-hour box:

| Extraction | Events | Depth (ppm) | White error | Cluster error |
| :--- | ---: | ---: | ---: | ---: |
| PSF | 22 | 1928.9 ± 158.7 | 129.5 | 158.7 |
| Aperture | 22 | 1264.6 ± 216.4 | 101.8 | 216.4 |

These agree with Planethunt's pilot for the PSF extraction, and with its independent audit, which uses the aperture's own errors, for the aperture extraction, within 1.2 × 10⁻¹² relative. Every event's depth and error agrees within 1.1 × 10⁻¹¹ of the event's error. The pilot measured the aperture with the PSF errors and gives 1369 ± 198 ppm. Quarter 14 is the shallowest in both extractions: 1374 ± 253 ppm by PSF and 495 ± 149 ppm through the aperture, against 1923 to 2238 and 1693 to 2153 ppm in the other held-out quarters.

The discovery search covers the nine discovery quarters, 966.8 days, with 363,094 periods, and ranks 13.769496 days with a 2-hour box first in both extractions. Its frozen midpoint is 5.9 minutes after Planethunt's and its period 0.000082 day longer, so the held-out boxes fall 14 to 18 minutes after Planethunt's. They measure the same 22 events, 6% shallower in both: 1815.8 ± 149.1 ppm by PSF and 1189.1 ± 202.9 ppm through the aperture. The searches and the measurement take 525 s on the same 16 threads, with the linear-time phase fold of [#1324](https://github.com/TuSKan/astrogo/pull/1324).

## Vet a transit at a fixed ephemeris

The `vet` command reproduces Planethunt's fixed-ephemeris vetting of a KBONUS-BKG light curve. Given a period in days, a midpoint in BTJD and a box duration in hours, it searches nothing. From the astrogo repository root:

```sh
go -C examples run ./planethunt vet /absolute/path/to/hlsp_kbonus-bkg_kepler_kepler_kic-005689121_kepler_v1.0_lc.fits 13.769413569662944 -2030.687110167298 2.137601300762142 > vet.json
```

It fits every predicted transit in each extraction's usable quarters, as `holdout` fits the held-out ones, and combines the events four ways: all of them; the odd cycles and the even ones, whose difference over its error is `OddEvenSigma`; and the events half a period later, fitted with the transit's duration, to look for a secondary eclipse. The phase controls repeat the measurement at midpoints offset by (k + 0.5)/24 of a period, skipping offsets within max(0.06, 2D/P) of the transit or of phase 0.5, and drop the exposures within a duration of a real transit once each window has been counted. An offset with at least three events is a control. With ten controls or more, the report gives their depths' scatter, 1.4826 times the median absolute deviation, the transit depth over it, and the transit's rank, (1 + k)/(1 + n) when k of the n controls are at least as deep.

The flags are Planethunt's: fewer than three events, one event holding more than half of the inverse-variance-weighted positive depth, no fit or a combined SNR under 5, odd and even depths more than 3σ apart, and a secondary above 3σ. Three more mark evidence the command could not gather: no odd or no even cycle, no event at phase 0.5, and too few controls to rank the transit.

The report then sets the two extractions side by side. The PSF fit models the star alone, while the aperture holds `FLFRCSAP` of the star's light among every other source's, so a dip on the star appears through the aperture at `FLFRCSAP` × median PSF flux / median aperture flux of its PSF depth, each quarter's `OnTargetRatio`. Each quarter's measured aperture-to-PSF depth ratio stands beside it, and each season's, whose quarters put the star on the same pixels. The ratio's error treats the two depths as independent, but they share photons, so it overstates the error.

### KIC 5689121 vetted

At Planethunt's frozen ephemeris, over all 13 quarters:

| Extraction | Events | Depth (ppm) | Odd − even | Secondary (ppm) | Controls | Depth / scatter | Rank |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| PSF | 70 | 2165.3 ± 98.3 | 0.04σ | −70.3 ± 87.4 | 20 | 25.3 | 1/21 |
| Aperture | 70 | 1438.5 ± 104.8 | 0.63σ | 17.5 ± 58.6 | 20 | 17.2 | 1/21 |

All 20 offsets hold at least three events, and no control comes within 138.8 ppm of the transit by PSF or 88.3 ppm through the aperture. Neither extraction raises a flag. The numbers agree with Planethunt's pilot for the PSF extraction and with its independent audit for the aperture extraction: every combination's depths, errors and SNRs within 10⁻¹⁰ relative, including each control's, each quarter's and each season's; every leave-one-out SNR within 3 × 10⁻⁹ relative, the largest differences falling on values near zero; `OddEvenSigma` within 10⁻¹⁰; each of the 70 events within 3 × 10⁻¹¹ of its error; and the same flags.

The aperture-to-PSF ratio follows the on-target one quarter by quarter, with a correlation of 0.96 across the 13 quarters. Through the apertures of quarters 2, 6 and 14, which take in the most light from other sources (on-target 0.55 to 0.56), the aperture holds 0.36 to 0.48 of the PSF depth; where the on-target ratio is 0.88 to 1.03, it holds 0.80 to 0.97. Every quarter's ratio falls below its on-target value, by 0.04 to 1.4 times its error. Scaling the on-target ratios to fit gives 0.889 ± 0.049, with χ² = 2.1 for 12 degrees of freedom: the aperture dips about 11% less than a dip on the star predicts.

## Locate the dip on the pixels

The `localize` command reproduces Planethunt's pixel-level localization of a KBONUS-BKG dip. It reads the target pixel files of the Kepler target whose pixels hold the star with `fits/kplr`, measures a difference image and a flux-weighted centroid test in each quarter with `timeseries/pixel`, and scores every Gaia DR3 source within 30″ of the star as the dip's origin. Given a period in days, a midpoint in BTJD and a box duration in hours, it searches nothing. From the astrogo repository root:

```sh
go -C examples run ./planethunt localize /absolute/path/to/hlsp_kbonus-bkg_kepler_kepler_kic-005689121_kepler_v1.0_lc.fits 13.769413569662944 -2030.687110167298 2.137601300762142 /absolute/path/to/kplr005689116-*_lpd-targ.fits.gz > localize.json
```

The light curve's primary header names the star (`GAIAID`), its position (`RA_OBJ`, `DEC_OBJ`) and the target whose pixels hold it (`TPFORG`). Each target pixel file must be that target's long-cadence file, one per quarter, plain or gzipped. The command keeps the exposures with a finite time and no quality flag, and asks the Gaia archive for the sources within 30″ of the star, so it needs the network. The star is the source with the light curve's designation, and the target is the source within 2″ of the target pixel file's own position. Each source is moved with its proper motion and parallax to the quarter's median exposure time and placed on the stamp through the aperture's WCS, in 0-based columns and rows.

The difference image fits each predicted transit in each pixel measured in more than 90% of the exposures, with the box, line, error floor and χ² inflation `holdout` uses, over the exposures within 0.4 day of the midpoint. A transit is measured when that window holds at least 15 exposures, two overlapping the box, and four more than a duration before the midpoint and four after; a pixel needs 12 measured exposures in it. The events are combined by inverse variance, with Planethunt's cluster-robust error, which divides by N − 1 for all N events, even those that did not measure the pixel. A quarter needs two events.

The centroid test sums the pixels measured in every exposure with a positive median flux. Against a line fitted to each event's exposures more than half a duration and 0.03 day from the midpoint, it measures the fractional dip of the sum and the shift of its centroid over the exposures within 0.4 duration of the midpoint, and needs three events with two exposures in transit and eight out. A dip on a source at x shifts the centroid by −depth × (x − center), to first order, and each source's χ² compares that with the measured shift, two degrees of freedom per quarter. Flux contrast is in V, since astrogo's Gaia provider returns no G magnitude: `DeltaV` and `FluxRatio` set each source against the star.

### KIC 5689121 localized

The 13 long-cadence target pixel files of KIC 5689116 from MAST, `kplr005689116-*_lpd-targ.fits.gz`, cover the light curve's 13 quarters. At the vet ephemeris above, every quarter gives a difference image, and every quarter but the first, with two events in 1,450 exposures, gives a centroid test: 24 degrees of freedom. In all 13 difference images the deepest pixel is the one holding the star, whose position lies 0.16 to 0.52 pixel from its center, while the target lies 1.3 to 2.3 pixels away.

| Gaia DR3 source | Separation (″) | ΔV | Centroid χ² | Δχ² |
| :--- | ---: | ---: | ---: | ---: |
| 2103792461826460288, the star | 0 | 0 | 41.0 | 0 |
| 2103792427466721792, the target | 7.10 | −1.50 | 901.5 | 860.5 |
| six others | 14.7 to 28.3 | +2.50 to +4.09 | 3,938 to 17,390 | 3,897 to 17,349 |

The star accounts for the measured shifts with χ² = 41.0 for 24 degrees of freedom; no shift at all gives 467.1, and the target, four times brighter, 860.5 more than the star.

The difference images agree with Planethunt's `pixel_localize.py`, its part before any pixel response function is fitted, run on the same files: the same events and valid pixels in every quarter, each pixel's combined depth and each event's depth within 3.0 × 10⁻¹¹ of its error. Planethunt's centroid test, `kcentroid_tpf.py`, ran at its own fitted ephemeris, 13.769448251493595 days from BTJD −1369.7545693539214 with a 2.2-hour box. There, every quarter's measurements agree within 4 × 10⁻¹² relative, the same eight sources are found, and with Planethunt's positions, Gaia's at J2016 without proper motion, the star's χ² is Planethunt's 43.913 and the target's its 978.477. Moving the sources to each quarter moves them by up to 0.02 pixel, which gives 44.2 and 966.6: a Δχ² of 922.4 against Planethunt's 934.6. Planethunt goes on to fit Kepler's pixel response function to the difference images, which `-prf` does.

### Fit Kepler's pixel response function

Given `-prf DIR`, before the light curve, `localize` also fits Kepler's pixel response function (PRF) to each quarter's difference image, as Planethunt's `pixel_localize.py` does. `DIR` holds the PRF files the Kepler Science Office released in 2011, one per CCD output, from [MAST](https://archive.stsci.edu/missions/kepler/fpc/prf/): `kplrMM.O_2011265_prf.fits` for module `MM` and output `O`, plain or gzipped, which `fits/kplr` reads. Each target pixel file names its own with `MODULE` and `OUTPUT`, and the file's primary header must name the same module, output and channel.

```sh
go -C examples run ./planethunt localize -prf /absolute/path/to/prf /absolute/path/to/hlsp_kbonus-bkg_kepler_kepler_kic-005689121_kepler_v1.0_lc.fits 13.769413569662944 -2030.687110167298 2.137601300762142 /absolute/path/to/kplr005689116-*_lpd-targ.fits.gz > localize.json
```

Each file holds five images of the PRF, measured near the output's four corners and its center. `fits/kplr` blends them for each stamp as lightkurve's `KeplerPRF` does: it weights each image by the inverse of its distance from the stamp's center, scales the blend to integrate to 1, and interpolates it with the bicubic spline FITPACK fits through it with no smoothing, SciPy's `RectBivariateSpline`, which holds the value at the grid's edge beyond it. A source's template is that PRF at each pixel's center, and its amplitude is the source's dip in e⁻/s summed over the whole PRF.

In each quarter, `timeseries/pixel` fits the PRF. An offset of at most half a pixel each way corrects the stamp's WCS: the one that best fits the stamp's median image with the PRFs of the star and the target and a constant, each pixel weighted by its median error. Each source's PRF is then fitted with a constant at its corrected place to the combined depths, weighted by their errors, wherever the PRF reaches a valid pixel's center within its grid, and the PRF is fitted once more with its place free, from the star's, between two pixels before the stamp's first column and row and two past its last. `PRFChi2` sums each source's fit over the quarters, if every one of them fitted it, and `PRFDeltaChi2` sets it against the star's.

Kepler's PRF files for modules 3, 11, 15 and 23, output 2 each, cover KIC 5689116's 13 quarters, and every quarter is fitted.

| Gaia DR3 source | Separation (″) | PRF χ² | PRF Δχ² |
| :--- | ---: | ---: | ---: |
| 2103792461826460288, the star | 0 | 201.1 | 0 |
| 2103792427466721792, the target | 7.10 | 1,000.0 | 798.9 |
| five others | 14.7 to 22.3 | 949.7 to 992.4 | 748.7 to 791.4 |

The star's PRF fits the 13 difference images with χ² = 201.1 for 246 degrees of freedom. Its amplitude, combined by inverse variance, is 8.79 ± 0.31 e⁻/s, and the target's 0.16 ± 0.33. Freed, the PRF lands 0.03 to 0.38 pixel from the star in every quarter, and 1.4 to 2.1 pixels from the target. The WCS offsets are at most 0.041 pixel. The source 28.3″ away is fitted in no quarter: its PRF reaches no valid pixel.

Given the same positions, the fits agree with Planethunt's script run with SciPy's `least_squares` tolerances tightened to 10⁻¹⁴ and its PRF blended in double precision: every offset within 4 × 10⁻⁹ pixel; over the 91 source fits, each χ² within 1.1 × 10⁻⁷, each amplitude within 8.3 × 10⁻⁷ of its error and each error within 1.3 × 10⁻⁶ of SciPy's; and each free place within 7.9 × 10⁻⁸ pixel, its χ² never more than 8.4 × 10⁻¹¹ above SciPy's. Lightkurve blends in single precision, which moves the target's summed Δχ² by 1.2 × 10⁻⁵, less than Planethunt's default tolerances move it, 3.2 × 10⁻⁵. Planethunt places the sources at their Gaia positions at J2016, without proper motion, where its script gives the 799.198 it reports. Moving them to each quarter gives 798.913, from Planethunt's script and this command alike.

## Measure individual transit midpoints

From the repository root, supply the timing configuration and one verified SPOC light curve for the same TIC.

```sh
go -C examples run ./planethunt timing planethunt/testdata/wasp4-timing.json /path/to/lightcurve.fits > timings.json
```

The WASP-4 fixture uses TIC 402026209, the frozen Sector 2+28 epoch and period, and the [TESS transit geometry from Bouma et al., Table 1](https://doi.org/10.3847/1538-3881/ab189f). Each seed is `EpochBTJD + Cycle * PeriodDays`. Only the window location depends on the seed. Each transit has its own free midpoint, depth and local linear baseline. The supplied profile uses a five-hour half-window and a 45-minute midpoint search. Detrending is the rolling median used in discovery, except that each median leaves out the exposures within the search half-width plus half the transit duration of a predicted midpoint, so no transit depresses its own baseline.

The circular, non-grazing model takes the planet/star radius ratio, scaled semimajor axis, impact parameter in stellar radii, and two quadratic limb-darkening coefficients. It averages the template over a rectangular sampling interval of width `TIMEDEL`. This approximates the combined subexposures in each SPOC cadence. Supply geometry for the actual target. Geometry and limb darkening are held fixed, so the reported errors are conditional on these choices.

Every event carries its cycle, sample count, status and coverage fractions in preceding baseline, ingress, egress and following baseline order. Each baseline check spans half a transit duration immediately outside contact. At least half of each region must be sampled. Only a `measured` event carries a midpoint. The fit withholds it with the status `insufficient coverage` (also when no trial midpoint's transit is sampled, as in a data gap, since neither a dip nor its absence can be judged there), `no dip` (a sampled transit, but no trial midpoint fits a positive depth), `search boundary` (the best midpoint lies at the search edge), `ambiguous midpoint` (a rival minimum more than an ingress away fits nearly as well), `weak depth` (under five sigma) or `unconstrained interval` (the 95% interval reaches the search edge). The command adds `discontinuous segment` for a window spanning a data gap, and `unconstrained calibrated interval` when the calibrated 95% interval reaches the search edge. A missing value is JSON null. Duplicate times or incompatible FITS or configuration metadata cause a command error. The output includes the input file and configuration hashes, cadence, target, time convention, model version, and the product's `DATA_REL` and `PROCVER`. Those two key the product to the [TESS data release notes](https://heasarc.gsfc.nasa.gov/docs/tess/data_release_notes.html), which record corrections of up to about 2 s to early sectors' timestamps on reprocessing, so a timing result names the release it was measured on.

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

On the 320 held-out trials, the 68.27% and 95% intervals contained the truth 247 and 315 times. Mean errors across the four cadence and noise groups ranged from −4.15 to +3.85 s, every group's 95% confidence interval on its mean includes zero, and the widest reaches 16.1 s from zero. These measurements support conservative intervals on this benchmark. They do not establish absolute timing accuracy for a different target or instrument.

### Five-sector WASP-4 replay

The timing command, run with the WASP-4 profile on the SPOC 120 s light curves of five sectors from MAST:

| Sector | Product | SHA-256 | `DATA_REL` | Windows | Measured |
| ---: | :--- | :--- | ---: | ---: | ---: |
| 2 | `tess2018234235059-s0002-0000000402026209-0121-s_lc.fits` | `5fa487ee43dba32c196901277234570f781e3d6ff82b8b1cab777617e3f6a783` | 42 | 20 | 18 |
| 28 | `tess2020212050318-s0028-0000000402026209-0190-s_lc.fits` | `38d6cc7826e61450ddb7c1f9330d398c6910a11d2647fc6bf529aea0ea731fc4` | 41 | 17 | 14 |
| 29 | `tess2020238165205-s0029-0000000402026209-0193-s_lc.fits` | `96b0306bd6ffdc043882633da1a21d0d9f425d13eacda32cb0dd86cf0662fc53` | 43 | 19 | 15 |
| 69 | `tess2023237165326-s0069-0000000402026209-0264-s_lc.fits` | `c04a54544fecca077af3d2b7ce68c9e9fa2b5c3a57e792dfd2200dc3ee2608f9` | 96 | 18 | 15 |
| 96 | `tess2025232030459-s0096-0000000402026209-0293-s_lc.fits` | `d1ace67edeacd6e2f75bea99a6604851ebf33513ddbc63fa2913503a048ef0d6` | 131 | 18 | 15 |

Every window withheld is `insufficient coverage`, at a gap in the data or the end of a sector. Sector 2's cycle 9, for one, has exposures only from 5.0 to 1.7 hours before its predicted midpoint, and Sector 69's cycle 1366 has 20% of its post-transit baseline sampled.

A linear ephemeris fitted by weighted least squares to the 77 midpoints, with each `Half68Seconds` as its error, gives a period of 1.338230986 d ± 6.6 ms and χ²/dof = 46.3/75 = 0.62. On real TESS photometry, as on the injections, the calibrated intervals are wide rather than narrow. A quadratic ephemeris gives a period change of −2.9 ± 6.9 ms/yr, consistent with zero: TESS alone, over these seven years, does not resolve one at that level. Against the profile's frozen Sector 2+28 ephemeris, Sectors 69 and 96 arrive 32 ± 11 s and 30 ± 10 s early, which the fitted period absorbs.
