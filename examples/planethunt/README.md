# PlanetHunt: one Kepler star, step by step

This example is not part of [Planethunt](https://github.com/Kuberwastaken/planethunt), an independent transit-search project. It walks the star Planethunt checked, KIC 5689121, through the same steps with astrogo, and compares the numbers ([#1275](https://github.com/TuSKan/astrogo/issues/1275)). `fits/kplr` reads the Kepler products, `timeseries.Detrend` detrends the light curve, `timeseries/bls` searches it, `timeseries/vet` measures and vets the transit, and `timeseries/pixel` locates it on the pixels. The example adds the choices a pipeline makes, which rows and quarters to keep, the holdout, the trial grid and the Gaia neighbors, and prints a plain-text summary.

## Run it

From the astrogo repository root, with absolute paths, since `go -C` runs the program in `examples`:

```sh
go -C examples run ./planethunt /absolute/path/to/hlsp_kbonus-bkg_kepler_kepler_kic-005689121_kepler_v1.0_lc.fits
```

Given the target pixel files of the Kepler target whose pixels hold the star, after the light curve, it also locates the dip on them, asking the Gaia archive for the star's neighbors, so it needs the network. `-prf DIR` fits Kepler's pixel response function too, and `-ephemeris PERIOD_DAYS,MID_BTJD,DURATION_HOURS` freezes the given ephemeris instead of searching:

```sh
go -C examples run ./planethunt -prf /absolute/path/to/prf /absolute/path/to/hlsp_kbonus-bkg_kepler_kepler_kic-005689121_kepler_v1.0_lc.fits /absolute/path/to/kplr005689116-*_lpd-targ.fits.gz
go -C examples run ./planethunt -ephemeris 13.769413569662944,-2030.687110167298,2.137601300762142 /absolute/path/to/hlsp_kbonus-bkg_kepler_kepler_kic-005689121_kepler_v1.0_lc.fits
```

Every file may be plain or gzipped. The inputs are at MAST: the KBONUS-BKG light curve Planethunt's manifest names, `hlsp_kbonus-bkg_kepler_kepler_kic-005689121_kepler_v1.0_lc.fits` (SHA-256 `44980afb7843a4507c898eb1ce5d5733029a0f4658f6b96d6196db49df37c06f`); the 13 long-cadence target pixel files of KIC 5689116, `kplr005689116-*_lpd-targ.fits.gz`; and the [PRF files](https://archive.stsci.edu/missions/kepler/fpc/prf/) the Kepler Science Office released in 2011, one per CCD output, `kplrMM.O_2011265_prf.fits` for module `MM` and output `O`.

## The steps

**Read.** A KBONUS-BKG product is the light curve of a star that fell in another Kepler target's pixels. The example reads its per-quarter `LIGHTCURVE_Qn` tables, not the stitched one, because only they carry each quarter's PSF fraction, crowding, flux fraction, aperture size and CCD channel, and keeps its two extractions apart, each with its own errors: PSF photometry (`FLUX` with `FLUX_ERR`) and aperture photometry (`SAP_FLUX` with `SAP_FLUX_ERR`). `fits/kplr` requires the primary header's `TIMESYS = 'TDB'` and the `TIME` column's unit `BJD - 2454833`, and the example moves the times to BTJD, BJD − 2457000, the axis Planethunt reports in. It keeps the rows with zero `SAP_QUALITY`, a finite time and flux, a finite positive error and a non-negative cadence number, and counts the others by reason. The summary opens with the file's SHA-256 and its `HLSPVER`, `PROCVER` and `VERSION`.

**Hold out.** A quarter is usable when its PSF fraction is at least 0.5 and it has at least 300 accepted PSF rows. Of N usable quarters, the last max(2, ⌈N/4⌉) are held out before any search, as Planethunt holds them out.

**Search.** Each extraction's other quarters are detrended one quarter at a time by `timeseries.Detrend`, which divides flux and error by the median flux within ±0.5 day, never across a gap longer than half a day, needs five measurements and a positive median, and subtracts one. The search uses Planethunt's version 1 grid, which `bls.NewGrid` builds: for a span of T days, periods from 0.5 day to min(25 days, T/2), each 1 + 1/(96T) times the one before, and boxes of 1, 2, 3, 4 and 6 hours. `bls.Peaks` ranks the local maxima of its power, dropping a peak a stronger one resolves, and the summary lists each extraction's first ten. A box search also responds at a ratio m/n of a dip's period, catching the dip at one of m phases in one of every n cycles, so each listed peak names the higher-ranked ones its period is such a ratio of, with m·n up to 12, as `bls.Alias` judges it. The transits column counts the predicted boxes holding at least one accepted exposure.

**Freeze.** The PSF search's highest-ranked peak is frozen: its period, its box's fitted midpoint and its duration. The summary prints it as an `-ephemeris` value to the last digit, so a later run can start from it without searching.

**Measure the held-out quarters.** The measurement uses each extraction's usable quarters, each divided by its own median flux and not detrended. `timeseries/vet` fits each predicted transit on its own in each quarter it falls in: a box at the frozen midpoint and duration, averaged over each exposure, plus a line, over a window of half-width min(max(3D, 0.15 day), 0.23P) for duration D and period P. A transit is measured when its window holds at least 12 exposures, at least two overlapping the box, and at least four wholly a duration or more before the midpoint and four after. Each error is raised to the scatter of successive out-of-box differences divided by √2, and the depth's variance is multiplied by the fit's reduced χ² when that exceeds one. The events in the held-out quarters are combined by inverse variance, and the combined error is the larger of the formal one and a cluster-robust one that treats the events as independent.

**Vet.** Over all the usable quarters, the events are combined four ways: all of them; the odd cycles and the even ones, whose difference is given in σ; and the events half a period later, to look for a secondary eclipse. The phase controls repeat the measurement at midpoints offset by (k + 0.5)/24 of a period, skipping offsets within max(0.06, 2D/P) of the transit or of phase 0.5. An offset with at least three events is a control, and with ten controls or more the summary gives their depths' scatter, 1.4826 times the median absolute deviation, the transit depth over it, and the transit's rank, (1 + k)/(1 + n) when k of the n controls are at least as deep. The flags are Planethunt's, with three more for evidence that could not be gathered; `timeseries/vet` documents them.

The PSF fit models the star alone, while the aperture holds `FLFRCSAP` of the star's light among every other source's, so a dip on the star appears through the aperture at `FLFRCSAP` × median PSF flux / median aperture flux of its PSF depth. The summary sets that on-target ratio beside each quarter's measured aperture-to-PSF depth ratio, whose error treats the two depths as independent; they share photons, so it overstates the error.

**Locate.** The light curve's primary header names the star (`GAIAID`), its position and the target whose pixels hold it (`TPFORG`). Each target pixel file must be that target's long-cadence file, one per quarter. The example keeps the exposures with a finite time and no quality flag, and asks the Gaia archive for the sources within 30″ of the star. The star is the source with the light curve's designation, and the target the source within 2″ of the target pixel file's own position. Each source is moved with its proper motion and parallax to the quarter's median exposure time and placed on the stamp through the aperture's WCS.

`timeseries/pixel` then measures, in each quarter, a difference image, each pixel's depth from the transits it measured, and a flux-weighted centroid test, whose shift in transit is set against the shift a dip on each source would give: two degrees of freedom per quarter. A quarter needs two events for a difference image and three for a centroid test. The summary names the source in each difference image's deepest pixel. Flux contrast is in V, since astrogo's Gaia provider returns no G magnitude.

**Fit the PRF.** With `-prf`, each quarter's difference image is also fitted with Kepler's pixel response function from the file for the module and output the target pixel file names. `fits/kplr` blends the file's five images for each stamp as lightkurve's `KeplerPRF` does. An offset of at most half a pixel each way first corrects the stamp's WCS, the one that best fits the stamp's median image with the PRFs of the star and the target. Each source's PRF is then fitted with a constant at its corrected place, and once more with its place free, which the summary measures from the star. A source's PRF χ² sums its fits over the quarters, if every one of them fitted it.

## KIC 5689121

Searching, with the 13 target pixel files and the PRF files, the walk-through takes 132 to 137 s on 16 threads and prints:

```text
KIC 5689121, Gaia DR3 2103792461826460288, in the pixels of KIC 5689116
  hlsp_kbonus-bkg_kepler_kepler_kic-005689121_kepler_v1.0_lc.fits
  SHA-256 44980afb7843a4507c898eb1ce5d5733029a0f4658f6b96d6196db49df37c06f
  HLSPVER V1.0, PROCVER 2.0.9, VERSION 1.1.2
  50531 rows in 13 quarters: 1-4, 6-8, 10-12, 14-16
  PSF photometry, FLUX with FLUX_ERR: 46523 rows kept; rejected 4008 for a quality flag
  aperture photometry, SAP_FLUX with SAP_FLUX_ERR: 46523 rows kept; rejected 4008 for a quality flag

Usable quarters, with a PSF fraction of at least 0.5 and 300 PSF rows: 1-4, 6-8, 10-12, 14-16
Held out before any search, the last max(2, ⌈N/4⌉): 12, 14-16

Searching the PSF photometry of quarters 1-4, 6-8, 10-11: 31557 rows detrended
  966.8 days from BTJD -2035.4872, 363094 periods from 0.50 to 25.00 days, boxes of 1, 2, 3, 4, 6 hours
  rank   period (d)  box (h)    depth (ppm)     power  transits  aliases
     1    13.769496     2.00      2069 ± 58     649.4        51
     2     6.884607     2.00      1092 ± 41     352.2        98  1/2 of 1
     3    13.772166     6.00       812 ± 33     301.8        51
     4     6.885349     3.00       756 ± 34     251.7        98  1/2 of 3
     5     0.533494     6.00        124 ± 9     182.6      1325
     6     2.753904     2.00       492 ± 26     181.3       253  1/5 of 1, 2/5 of 2, 1/5 of 3, 2/5 of 4
     7    20.653790     2.00      1357 ± 72     176.3        32  3/2 of 1, 3/1 of 2, 3/2 of 3, 3/1 of 4
     8     6.886239     6.00       438 ± 24     169.2        99  1/2 of 3
     9     1.967064     2.00       395 ± 22     166.0       354  1/7 of 1, 1/7 of 3
    10     0.532718     6.00        117 ± 9     162.7      1324

Searching the aperture photometry of quarters 1-4, 6-8, 10-11: 31557 rows detrended
  966.8 days from BTJD -2035.4872, 363094 periods from 0.50 to 25.00 days, boxes of 1, 2, 3, 4, 6 hours
  rank   period (d)  box (h)    depth (ppm)     power  transits  aliases
     1    13.769496     2.00      1339 ± 47     408.1        51
     2     6.884756     2.00       685 ± 34     210.7        98  1/2 of 1
     3     6.885349     3.00       494 ± 28     163.5        98
     4    13.773799     6.00       448 ± 28     131.2        50
     5     2.753904     2.00       343 ± 22     130.4       253  1/5 of 1, 2/5 of 2, 2/5 of 3
     6     0.533494     6.00         81 ± 7     114.4      1325
     7    20.654458     2.00       841 ± 59     102.5        32  3/2 of 1, 3/1 of 2, 3/1 of 3
     8     6.886462     6.00       271 ± 20      97.6        99  1/2 of 4
     9     5.507742     2.00       417 ± 30      97.2       124  2/5 of 1, 2/1 of 5
    10    20.656460     3.00       665 ± 49      94.2        32  3/1 of 3, 3/2 of 4, 3/1 of 8

Frozen ephemeris, the PSF search's highest-ranked peak: 13.769496 days from BTJD -2030.6830, a 2.00-hour box
  -ephemeris 13.769495720834867,-2030.6830035643964,2

Held-out quarters 12, 14-16, measured at the frozen ephemeris:
  PSF       22 events, depth 1815.8 ± 149.1 ppm, SNR 12.2 (white error 134.7, cluster error 149.1)
  aperture  22 events, depth 1189.1 ± 202.9 ppm, SNR 5.9 (white error 107.4, cluster error 202.9)

Vetted at the frozen ephemeris over the usable quarters:
  PSF       69 events, depth 2148.8 ± 104.2 ppm, SNR 20.6
            odd − even 0.11σ, secondary -87.5 ± 96.7 ppm
            20 phase controls of 20 offsets: scatter 87.2 ppm, depth 24.7 times it, rank 1/21
            flags: none
  aperture  69 events, depth 1423.7 ± 107.4 ppm, SNR 13.3
            odd − even 0.35σ, secondary -23.2 ± 64.6 ppm
            20 phase controls of 20 offsets: scatter 80.9 ppm, depth 17.6 times it, rank 1/21
            flags: none
  The aperture shows 0.663 ± 0.059 of the PSF depth.
  A dip on the star would show the on-target ratio of it, FLFRCSAP × median PSF flux / median aperture flux:
  quarter  on-target     aperture/PSF
        1      0.736    0.606 ± 0.253
        2      0.548    0.424 ± 0.093
        3      0.894    0.821 ± 0.153
        4      1.024    0.883 ± 0.117
        6      0.551    0.482 ± 0.116
        7      0.657    0.632 ± 0.135
        8      1.034    0.847 ± 0.206
       10      0.969    0.884 ± 0.323
       11      0.890    0.871 ± 0.232
       12      0.964    0.894 ± 0.206
       14      0.558    0.366 ± 0.201
       15      0.879    0.845 ± 0.175
       16      1.025    0.955 ± 0.151

Located on the pixels of KIC 5689116 at the frozen ephemeris:
  quarter  exposures  events  pixels  deepest pixel holds  centroid test  free PRF fit from the star
        1       1450       2      20  the star                         -  1.81 pixels
        2       3690       6      20  the star                  6 events  0.42 pixels
        3       3876       5      23  the star                  6 events  0.03 pixels
        4       3844       5      20  the star                  5 events  0.13 pixels
        6       3976       6      20  the star                  6 events  0.41 pixels
        7       3931       7      23  the star                  7 events  0.12 pixels
        8       2956       5      20  the star                  4 events  0.16 pixels
       10       3950       7      20  the star                  7 events  0.39 pixels
       11       3884       5      23  the star                  6 events  0.03 pixels
       12       3267       6      20  the star                  6 events  0.21 pixels
       14       4051       5      20  the star                  6 events  0.10 pixels
       15       4213       6      23  the star                  6 events  0.07 pixels
       16       3435       5      20  the star                  5 events  0.15 pixels
  Gaia source                     sep (″)      ΔV  centroid χ²       Δχ²    PRF χ²       Δχ²
  Gaia DR3 2103792461826460288       0.00   +0.00         50.2       0.0     197.3       0.0  the star
  Gaia DR3 2103792427466721792       7.10   -1.50       1011.3     961.1     979.4     782.1  the target
  Gaia DR3 2103792393102276480      14.68   +2.86       5392.5    5342.3     971.9     774.6
  Gaia DR3 2103792393108242176      16.37   +2.50       6740.7    6690.5     963.5     766.2
  Gaia DR3 2103792427462012544      17.94   +3.45       6490.3    6440.1     938.1     740.7
  Gaia DR3 2103792427462012032      18.96   +3.80       6673.8    6623.6     933.5     736.2
  Gaia DR3 2103792461821756544      22.27   +3.16      10744.4   10694.2     974.5     777.1
  Gaia DR3 2103792393102280576      28.32   +4.09      16832.9   16782.7         -         -
  The centroid test has 24 degrees of freedom; no shift at all gives χ² 527.0.
```

All 13 quarters are usable, so quarters 12, 14, 15 and 16 are held out, as Planethunt holds them out. Both extractions rank 13.769496 days with a 2-hour box first. Below it, the listed peaks are 13.77 days or its half fitted with longer boxes, which the drift rule keeps apart; its ratios 1/2, 1/5 and 3/2, with 1/7 by PSF and 2/5 through the aperture; and periods near 0.533 day fitted with 6-hour boxes, no more than 124 ppm deep.

The frozen midpoint is 5.9 minutes after Planethunt's, and the period 0.000082 day, 7.1 s a cycle, longer. In the held-out quarters it measures the same 22 events as Planethunt's ephemeris, about 6% shallower in both extractions. Every quarter's deepest pixel holds the star, and the star's PRF fits best; in quarter 1, with two events, the free PRF fit lands 1.81 pixels from the star, and in the other quarters 0.03 to 0.42 pixel.

### At Planethunt's ephemeris

Planethunt froze 13.769413569662944 days from BTJD −2030.687110167298 with a 2.1376-hour box. Given it, with `-ephemeris 13.769413569662944,-2030.687110167298,2.137601300762142`, the walk-through searches nothing and, with the same target pixel and PRF files, takes 12 s. In the held-out quarters:

| Extraction | Events | Depth (ppm) | White error | Cluster error |
| :--- | ---: | ---: | ---: | ---: |
| PSF | 22 | 1928.9 ± 158.7 | 129.5 | 158.7 |
| Aperture | 22 | 1264.6 ± 216.4 | 101.8 | 216.4 |

These agree with Planethunt's pilot for the PSF extraction, and with its independent audit, which uses the aperture's own errors, for the aperture extraction, within 1.2 × 10⁻¹² relative. Every event's depth and error agrees within 1.1 × 10⁻¹¹ of the event's error. The pilot measured the aperture with the PSF errors and gives 1369 ± 198 ppm.

Vetted over all 13 quarters:

| Extraction | Events | Depth (ppm) | Odd − even | Secondary (ppm) | Controls | Depth / scatter | Rank |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| PSF | 70 | 2165.3 ± 98.3 | 0.04σ | −70.3 ± 87.4 | 20 | 25.3 | 1/21 |
| Aperture | 70 | 1438.5 ± 104.8 | 0.63σ | 17.5 ± 58.6 | 20 | 17.2 | 1/21 |

Neither extraction raises a flag. The numbers agree with Planethunt's pilot for the PSF extraction and with its independent audit for the aperture extraction: every combination's depths, errors and SNRs within 10⁻¹⁰ relative, each control's and each quarter's included; every leave-one-out SNR within 3 × 10⁻⁹ relative, the largest differences falling on values near zero; the odd-even difference within 10⁻¹⁰; each of the 70 events within 3 × 10⁻¹¹ of its error; and the same flags. The aperture-to-PSF ratio follows the on-target one quarter by quarter, with a correlation of 0.96 across the 13 quarters, and every quarter's ratio falls below its on-target value, by 0.04 to 1.4 times its error: scaling the on-target ratios to fit gives 0.889 ± 0.049, with χ² = 2.1 for 12 degrees of freedom, so the aperture dips about 11% less than a dip on the star predicts.

Located, every quarter gives a difference image, and every quarter but the first, with two events in 1,450 exposures, a centroid test: 24 degrees of freedom. In all 13 difference images the deepest pixel holds the star.

| Gaia DR3 source | Separation (″) | ΔV | Centroid χ² | Δχ² | PRF χ² | PRF Δχ² |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: |
| 2103792461826460288, the star | 0 | 0 | 41.0 | 0 | 201.1 | 0 |
| 2103792427466721792, the target | 7.10 | −1.50 | 901.5 | 860.5 | 1,000.0 | 798.9 |
| five others | 14.7 to 22.3 | +2.50 to +3.80 | 3,938 to 10,746 | 3,897 to 10,705 | 949.7 to 992.4 | 748.7 to 791.4 |
| 2103792393102280576 | 28.3 | +4.09 | 17,390 | 17,349 | — | — |

The star accounts for the measured centroid shifts with χ² = 41.0 for 24 degrees of freedom; no shift at all gives 467.1, and the target, four times brighter, 860.5 more than the star. Its PRF fits the 13 difference images with χ² = 201.1 for 246 degrees of freedom, and, freed, the PRF lands 0.03 to 0.38 pixel from it in every quarter. The source 28.3″ away is fitted in no quarter: its PRF reaches no valid pixel.

The difference images agree with Planethunt's `pixel_localize.py`, its part before any pixel response function is fitted, run on the same files: the same events and valid pixels in every quarter, each pixel's combined depth and each event's depth within 3.0 × 10⁻¹¹ of its error. Planethunt's centroid test, `kcentroid_tpf.py`, ran at its own fitted ephemeris, 13.769448251493595 days from BTJD −1369.7545693539214 with a 2.2-hour box. There, every quarter's measurements agree within 4 × 10⁻¹² relative, the same eight sources are found, and with Planethunt's positions, Gaia's at J2016 without proper motion, the star's χ² is Planethunt's 43.913 and the target's its 978.477. Moving the sources to each quarter moves them by up to 0.02 pixel, which gives 44.2 and 966.6: a Δχ² of 922.4 against Planethunt's 934.6.

Given the same positions, the PRF fits agree with Planethunt's script run with SciPy's `least_squares` tolerances tightened to 10⁻¹⁴ and its PRF blended in double precision: every offset within 4 × 10⁻⁹ pixel; over the 91 source fits, each χ² within 1.1 × 10⁻⁷, each amplitude within 8.3 × 10⁻⁷ of its error and each error within 1.3 × 10⁻⁶ of SciPy's; and each free place within 7.9 × 10⁻⁸ pixel, its χ² never more than 8.4 × 10⁻¹¹ above SciPy's. Lightkurve blends in single precision, which moves the target's summed Δχ² by 1.2 × 10⁻⁵, less than Planethunt's default tolerances move it, 3.2 × 10⁻⁵. Planethunt places the sources at their Gaia positions at J2016, without proper motion, where its script gives the 799.198 it reports. Moving them to each quarter gives 798.913, from Planethunt's script and this example alike.
