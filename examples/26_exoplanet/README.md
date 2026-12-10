# Exoplanet: finding a planet in Kepler data

Two programs take a Kepler star from the files MAST holds to a transit that has been searched for, measured, vetted and located on the pixels, and only then ask the [NASA Exoplanet Archive](https://exoplanetarchive.ipac.caltech.edu/) what it lists for the star. `kepler-6b` walks Kepler-6, KIC 10874614, whose planet the archive lists as confirmed, so the walk is checked against a known answer. `kic-5689121` walks KIC 5689121, a star the archive lists nothing for.

The walk is given only the star's KIC number. `fits/kplr` reads the Kepler products, `timeseries.Detrend` detrends the light curve, `timeseries/bls` searches it, `timeseries/vet` measures and vets the transit, and `timeseries/pixel` locates it on the pixels. The example adds the choices a pipeline makes, which rows and quarters to keep, the holdout, the trial grid and the Gaia neighbors, and prints a plain-text summary.

## Run it

From the astrogo repository root:

```sh
go -C examples run ./26_exoplanet/kepler-6b
go -C examples run ./26_exoplanet/kic-5689121
```

Each program fetches its files through `remote` once, into astrogo's cache, logging each download: the star's KBONUS-BKG light curve from `remote.KBONUSBKG`; the long-cadence target pixel files of the Kepler target whose pixels hold the star, one per quarter, from `remote.KeplerTargetPixels`; and the pixel response function files the Kepler Science Office released in 2011, one for each CCD output those quarters fell on, from `remote.KeplerPRF`. They come to about 60 MB for Kepler-6 and 55 MB for KIC 5689121, the four PRF files, 24 MB, shared between them. Every run asks the Gaia archive for the star's neighbors and the NASA Exoplanet Archive for its Kepler objects of interest.

## The steps

**Read.** A KBONUS-BKG product is the light curve of a star in a Kepler target's pixels, the target itself or another star that fell in them. The example reads its per-quarter `LIGHTCURVE_Qn` tables, not the stitched one, because only they carry each quarter's PSF fraction, crowding, flux fraction, aperture size and CCD channel, and keeps its two extractions apart, each with its own errors: PSF photometry (`FLUX` with `FLUX_ERR`) and aperture photometry (`SAP_FLUX` with `SAP_FLUX_ERR`). `fits/kplr` requires the primary header's `TIMESYS = 'TDB'` and the `TIME` column's unit `BJD - 2454833`, and the example moves the times to BTJD, BJD − 2457000. It keeps the rows with zero `SAP_QUALITY`, a finite time and flux, a finite positive error and a non-negative cadence number, and counts the others by reason. The summary opens with the file's SHA-256 and its `HLSPVER`, `PROCVER` and `VERSION`.

**Hold out.** A quarter is usable when its PSF fraction is at least 0.5 and it has at least 300 accepted PSF rows. Of N usable quarters, the last max(2, ⌈N/4⌉) are held out before any search.

**Search.** Each extraction's other quarters are detrended one quarter at a time by `timeseries.Detrend`, which divides flux and error by the median flux within ±0.5 day, never across a gap longer than half a day, needs five measurements and a positive median, and subtracts one. The search's grid is the one `bls.NewGrid` builds: for a span of T days, periods from 0.5 day to min(25 days, T/2), each 1 + 1/(96T) times the one before, so that a transit drifts by a quarter of an hour over the span from one period to the next, and boxes of 1, 2, 3, 4 and 6 hours. `bls.Peaks` ranks the local maxima of its power, dropping a peak a stronger one resolves, and the summary lists each extraction's first ten. A box search also responds at a ratio m/n of a dip's period, catching the dip at one of m phases in one of every n cycles, so each listed peak names the higher-ranked ones its period is such a ratio of, with m·n up to 12, as `bls.Alias` judges it. The transits column counts the predicted boxes holding at least one accepted exposure.

**Freeze.** The PSF search's highest-ranked peak is frozen: its period, its box's fitted midpoint and its duration.

**Measure the held-out quarters.** The measurement uses each extraction's usable quarters, each divided by its own median flux and not detrended. `timeseries/vet` fits each predicted transit on its own in each quarter it falls in: a box at the frozen midpoint and duration, averaged over each exposure, plus a line, over a window of half-width min(max(3D, 0.15 day), 0.23P) for duration D and period P. A transit is measured when its window holds at least 12 exposures, at least two overlapping the box, and at least four wholly a duration or more before the midpoint and four after. Each error is raised to the scatter of successive out-of-box differences divided by √2, and the depth's variance is multiplied by the fit's reduced χ² when that exceeds one. The events in the held-out quarters are combined by inverse variance, and the combined error is the larger of the formal one and a cluster-robust one that treats the events as independent.

**Vet.** Over all the usable quarters, the events are combined four ways: all of them; the odd cycles and the even ones, whose difference is given in σ; and the events half a period later, to look for a secondary eclipse. The phase controls repeat the measurement at midpoints offset by (k + 0.5)/24 of a period, skipping offsets within max(0.06, 2D/P) of the transit or of phase 0.5. An offset with at least three events is a control, and with ten controls or more the summary gives their depths' scatter, 1.4826 times the median absolute deviation, the transit depth over it, and the transit's rank, (1 + k)/(1 + n) when k of the n controls are at least as deep. Six flags weigh against the candidate and three more say a test could not be made; `timeseries/vet` documents them.

The PSF fit models the star alone, while the aperture holds `FLFRCSAP` of the star's light among every other source's, so a dip on the star appears through the aperture at `FLFRCSAP` × median PSF flux / median aperture flux of its PSF depth. The summary sets that on-target ratio beside each quarter's measured aperture-to-PSF depth ratio, whose error treats the two depths as independent; they share photons, so it overstates the error.

**Locate.** The light curve's primary header names the star (`GAIAID`), its position and the target whose pixels hold it (`TPFORG`), whose long-cadence target pixel file the example fetches for each usable quarter. It keeps the exposures with a finite time and no quality flag, and asks the Gaia archive for the sources within 30″ of the star. The star is the source with the light curve's designation, and the target the source within 2″ of the target pixel file's own position. Each source is moved with its proper motion and parallax to the quarter's median exposure time and placed on the stamp through the aperture's WCS.

`timeseries/pixel` then measures, in each quarter, a difference image, each pixel's depth from the transits it measured, and a flux-weighted centroid test, whose shift in transit is set against the shift a dip on each source would give: two degrees of freedom per quarter. A quarter needs two events for a difference image and three for a centroid test. The summary names the source nearest the center of each difference image's deepest pixel, with its distance: a source within half a pixel each way is in the pixel, and a star near a pixel's edge shares its dip with the pixel across it, which may then be the deeper. Flux contrast is in V, since astrogo's Gaia provider returns no G magnitude.

**Fit the PRF.** Each quarter's difference image is also fitted with Kepler's pixel response function from the file for the module and output the target pixel file names. `fits/kplr` blends the file's five images for each stamp as lightkurve's `KeplerPRF` does. An offset of at most half a pixel each way first corrects the stamp's WCS, the one that best fits the stamp's median image with the PRFs of the star and the target. Each source's PRF is then fitted with a constant at its corrected place, and once more with its place free, which the summary measures from the star. A source's PRF χ² sums its fits over the quarters, if every one of them fitted it.

**Ask the archive.** Only now does the walk ask the NASA Exoplanet Archive's TAP service, `remote.ExoplanetArchive`, for the Kepler objects of interest its cumulative KOI table lists for the star's KIC number, each with its disposition, period, midpoint, duration and depth. The frozen ephemeris predicts a KOI's transits when its midpoint falls within half the KOI's duration of one of the KOI's, and the two drift apart by no more than that duration over the searched span, the rule by which `bls.Peaks` tells one peak from another. Otherwise the summary names the simplest ratio of the KOI's period the frozen one is, if `bls.Alias` finds one. The period difference is set beside the step of the search's period grid, below which the search cannot tell two periods apart.

## Kepler-6 b

Kepler-6 was a Kepler target, so its KBONUS-BKG light curve is made from its own pixels. With its files cached, the walk takes about 90 s on 16 threads and prints:

```text
KIC 10874614, Gaia DR3 2086636884980514304, in the pixels of KIC 10874614
  hlsp_kbonus-bkg_kepler_kepler_kic-010874614_kepler_v1.0_lc.fits
  SHA-256 777944fac06f08845908e123986720b36d1e44ed5fe2fec75ed2da6191ff736f
  HLSPVER V1.0, PROCVER 2.0.9, VERSION 1.1.2
  27374 rows in 8 quarters: 0-1, 3, 6, 9-10, 13, 16
  PSF photometry, FLUX with FLUX_ERR: 24379 rows kept; rejected 2995 for a quality flag
  aperture photometry, SAP_FLUX with SAP_FLUX_ERR: 24379 rows kept; rejected 2995 for a quality flag

Usable quarters, with a PSF fraction of at least 0.5 and 300 PSF rows: 0-1, 3, 6, 9-10, 13, 16
Held out before any search, the last max(2, ⌈N/4⌉): 13, 16

Searching the PSF photometry of quarters 0-1, 3, 6, 9-10: 17453 rows detrended
  879.7 days from BTJD -2046.4614, 330390 periods from 0.50 to 25.00 days, boxes of 1, 2, 3, 4, 6 hours
  rank   period (d)  box (h)    depth (ppm)     power  transits  aliases
     1     3.234710     3.00       9582 ± 5  1657034.6       124
     2     1.617344     3.00       4847 ± 4  838237.4       251  1/2 of 1
     3     6.469385     3.00       9422 ± 7  805735.5        63  2/1 of 1, 4/1 of 2
     4     1.078235     3.00       3299 ± 3  571130.2       370  1/3 of 1, 2/3 of 2, 1/6 of 3
     5     9.704148     3.00       9291 ± 9  538398.8        43  3/1 of 1, 6/1 of 2, 3/2 of 3, 9/1 of 4
     6     0.808677     3.00       2474 ± 3  428533.6       494  1/4 of 1, 1/2 of 2, 1/8 of 3, 3/4 of 4, 1/12 of 5
     7    12.938853     3.00      9350 ± 10  405971.7        32  4/1 of 1, 8/1 of 2, 2/1 of 3, 12/1 of 4, 4/3 of 5
     8     0.646937     3.00       1970 ± 3  339947.8       618  1/5 of 1, 2/5 of 2, 1/10 of 3
     9    16.173663     3.00      9300 ± 11  329839.5        26  5/1 of 1, 10/1 of 2, 5/2 of 3
    10     0.539114     3.00       1645 ± 3  282046.0       743  1/6 of 1, 1/3 of 2, 1/12 of 3, 1/2 of 4, 2/3 of 6

Searching the aperture photometry of quarters 0-1, 3, 6, 9-10: 17453 rows detrended
  879.7 days from BTJD -2046.4614, 330390 periods from 0.50 to 25.00 days, boxes of 1, 2, 3, 4, 6 hours
  rank   period (d)  box (h)    depth (ppm)     power  transits  aliases
     1     3.234710     3.00       9483 ± 4  2587686.2       124
     2     1.617344     3.00       4790 ± 3  1305930.9       251  1/2 of 1
     3     6.469385     3.00       9322 ± 6  1262248.7        63  2/1 of 1, 4/1 of 2
     4     1.078235     3.00       3242 ± 3  879596.9       370  1/3 of 1, 2/3 of 2, 1/6 of 3
     5     9.704148     3.00       9195 ± 7  838849.3        43  3/1 of 1, 6/1 of 2, 3/2 of 3, 9/1 of 4
     6     0.808677     3.00       2435 ± 2  661398.1       494  1/4 of 1, 1/2 of 2, 1/8 of 3, 3/4 of 4, 1/12 of 5
     7    12.938853     3.00       9246 ± 8  630590.9        32  4/1 of 1, 8/1 of 2, 2/1 of 3, 12/1 of 4, 4/3 of 5
     8     0.646937     3.00       1929 ± 2  519681.7       618  1/5 of 1, 2/5 of 2, 1/10 of 3
     9    16.173663     3.00       9221 ± 9  515822.6        26  5/1 of 1, 10/1 of 2, 5/2 of 3
    10     0.539114     3.00       1619 ± 2  435232.2       743  1/6 of 1, 1/3 of 2, 1/12 of 3, 1/2 of 4, 2/3 of 6

Frozen ephemeris, the PSF search's highest-ranked peak: 3.2347098 days from BTJD -2045.51554, a 3.00-hour box

Held-out quarters 13, 16, measured at the frozen ephemeris:
  PSF       48 events, depth 9967.9 ± 40.5 ppm, SNR 246.0 (white error 28.0, cluster error 40.5)
  aperture  48 events, depth 9874.7 ± 32.1 ppm, SNR 307.1 (white error 25.1, cluster error 32.1)

Vetted at the frozen ephemeris over the usable quarters:
  PSF       171 events, depth 10134.1 ± 30.6 ppm, SNR 331.6
            odd − even 0.77σ, secondary -7.7 ± 7.6 ppm
            16 phase controls of 16 offsets: scatter 10.1 ppm, depth 1004.2 times it, rank 1/17
            flags: none
  aperture  171 events, depth 9962.0 ± 16.0 ppm, SNR 621.9
            odd − even 0.22σ, secondary 10.8 ± 4.9 ppm
            16 phase controls of 16 offsets: scatter 9.0 ppm, depth 1111.9 times it, rank 1/17
            flags: none
  The aperture shows 0.983 ± 0.003 of the PSF depth.
  A dip on the star would show the on-target ratio of it, FLFRCSAP × median PSF flux / median aperture flux:
  quarter  on-target     aperture/PSF
        0      0.961    0.992 ± 0.019
        1      0.905    0.975 ± 0.013
        3      0.909    0.986 ± 0.005
        6      0.928    0.983 ± 0.010
        9      0.895    0.981 ± 0.005
       10      0.934    0.972 ± 0.009
       13      0.895    0.983 ± 0.006
       16      1.018    0.999 ± 0.008

Located on the pixels of KIC 10874614 at the frozen ephemeris:
  quarter  exposures  events  pixels  nearest the deepest pixel    centroid test  free PRF fit from the star
        0        442       3      67  the star, 0.49 pixels             3 events  0.07 pixels
        1       1405       9      60  the star, 0.51 pixels             9 events  0.06 pixels
        3       3796      27      68  the star, 0.37 pixels            27 events  0.10 pixels
        6       3717      27      61  the star, 0.60 pixels            27 events  0.11 pixels
        9       4348      30      60  the star, 0.53 pixels            30 events  0.03 pixels
       10       3745      27      61  the star, 0.60 pixels            27 events  0.10 pixels
       13       3823      25      60  the star, 0.49 pixels            27 events  0.02 pixels
       16       3103      23      62  the star, 0.38 pixels            23 events  0.02 pixels
  Gaia source                     sep (″)      ΔV  centroid χ²       Δχ²    PRF χ²       Δχ²
  Gaia DR3 2086636884980514304       0.00   +0.00        684.9       0.0   13227.6       0.0  the star
  Gaia DR3 2086636884980516352       4.08   +3.73     507606.4  506921.5  219078.8  205851.2
  Gaia DR3 2086636880679498368      11.86   +6.14    4490478.8  4489793.9  268290.7  255063.1
  Gaia DR3 2086636781896286848      18.81   +7.80   10762810.5  10762125.6  268666.5  255438.9
  Gaia DR3 2086636781896284032      23.05   +8.31   16235143.4  16234458.5  268576.4  255348.8
  Gaia DR3 2086636781896289920      25.16   +7.53   19975637.5  19974952.6  267754.2  254526.6
  Gaia DR3 2086636983758720384      28.42   +7.51   24582420.9  24581736.0  267703.4  254475.8
  Gaia DR3 2086636919335289344      29.58   +7.53   26970536.6  26969851.7  267944.8  254717.2
  The centroid test has 16 degrees of freedom; no shift at all gives χ² 448.3.

The NASA Exoplanet Archive's cumulative KOI table, for KIC 10874614:
  K00017.01, Kepler-6 b, CONFIRMED: 3.234699282 ± 0.000000119 days from BTJD -2045.513429 ± 0.000029, a 3.59-hour transit 10559 ppm deep
  The frozen ephemeris predicts K00017.01's transits.
  Its period is 0.0000105 days longer than the archive's, within the 0.0000383-day step of the search's period grid there.
  Its midpoint is 3.0 minutes earlier than the archive's prediction for the same transit.
```

Of the eight quarters the KBONUS-BKG product holds, quarters 13 and 16 are held out. Both extractions rank 3.234710 days with a 3-hour box first, and every peak listed below it is a ratio of it: a half, twice, a third, three times, and so on to a sixth.

In the held-out quarters the frozen ephemeris measures 48 events, 9967.9 ± 40.5 ppm deep by PSF photometry, an SNR of 246. Over all eight quarters neither extraction raises a flag: the odd and even cycles differ by 0.77σ at most, and the strongest sign of a secondary eclipse, 10.8 ± 4.9 ppm through the aperture, is 2.2σ. The aperture shows 0.983 ± 0.003 of the PSF depth, 0.03 to 0.09 more than the on-target ratio in seven of the eight quarters, well beyond their errors, and 0.02 less in quarter 16. For a star this bright the ratio is limited by its inputs, the pipeline's flux fraction and the two median fluxes, not by its noise, and the pixels say where the dip is.

Kepler-6 is its own target, so the star and the target are one source. In every quarter the source nearest the deepest pixel is the star, 0.37 to 0.60 pixel from its center: the star sits near a corner of four pixels, and the deepest of them changes from quarter to quarter. The PRF fits the star best, every other source by at least 205,851 more, and, freed, lands 0.02 to 0.11 pixel from it. The centroid test picks the star too, every other source worse by at least 506,921, but its χ² for the star, 684.9 for 16 degrees of freedom, is above the 448.3 of no shift at all. At a depth of 1% the shifts are measured to a few 10⁻⁵ pixel, and the test predicts each as the depth times the star's distance from the light's centroid, so a few hundredths of a pixel in the star's place, as much as the WCS and the flux-weighted centroid's point-source model are good for, decides the star's χ².

Only then does the walk ask the archive, which lists one KOI for the star, K00017.01, confirmed as Kepler-6 b. The frozen ephemeris predicts its transits: the period is 0.0000105 day longer than the archive's, less than the 0.0000383-day step of the search's grid there, and the midpoint 3.0 minutes earlier. The box depths, 9582 ppm from the search and 10134.1 ± 30.6 ppm from the vetting, fall a few percent below the archive's 10559 ppm, since a box averages over a limb-darkened transit's rounded bottom.

## KIC 5689121

KIC 5689121 was not a Kepler target. Its light fell in the pixels of KIC 5689116, and its Kepler light curve is the KBONUS-BKG product made from them, so Kepler's own transit search never saw it. With its files cached, the walk takes about 130 s on 16 threads and prints:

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

Frozen ephemeris, the PSF search's highest-ranked peak: 13.7694957 days from BTJD -2030.68300, a 2.00-hour box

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
  quarter  exposures  events  pixels  nearest the deepest pixel    centroid test  free PRF fit from the star
        1       1450       2      20  the star, 0.48 pixels                    -  1.81 pixels
        2       3690       6      20  the star, 0.18 pixels             6 events  0.42 pixels
        3       3876       5      23  the star, 0.52 pixels             6 events  0.03 pixels
        4       3844       5      20  the star, 0.25 pixels             5 events  0.13 pixels
        6       3976       6      20  the star, 0.17 pixels             6 events  0.41 pixels
        7       3931       7      23  the star, 0.51 pixels             7 events  0.12 pixels
        8       2956       5      20  the star, 0.26 pixels             4 events  0.16 pixels
       10       3950       7      20  the star, 0.16 pixels             7 events  0.39 pixels
       11       3884       5      23  the star, 0.50 pixels             6 events  0.03 pixels
       12       3267       6      20  the star, 0.33 pixels             6 events  0.21 pixels
       14       4051       5      20  the star, 0.16 pixels             6 events  0.10 pixels
       15       4213       6      23  the star, 0.50 pixels             6 events  0.07 pixels
       16       3435       5      20  the star, 0.34 pixels             5 events  0.15 pixels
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

The NASA Exoplanet Archive's cumulative KOI table lists no Kepler object of interest for KIC 5689121.
```

All 13 quarters are usable, so quarters 12, 14, 15 and 16 are held out. Both extractions rank 13.769496 days with a 2-hour box first. Below it, the listed peaks are 13.77 days or its half fitted with longer boxes, which the drift rule keeps apart; its ratios 1/2, 1/5 and 3/2, with 1/7 by PSF and 2/5 through the aperture; and periods near 0.533 day fitted with 6-hour boxes, no more than 124 ppm deep.

In the held-out quarters the frozen ephemeris measures 22 events, 1815.8 ± 149.1 ppm deep by PSF photometry, an SNR of 12.2, and 1189.1 ± 202.9 ppm through the aperture. Over all 13 quarters neither extraction raises a flag, and the transit is deeper than any of its 20 phase controls, 24.7 times their scatter by PSF photometry. The aperture shows 0.663 ± 0.059 of the PSF depth. Quarter by quarter its ratio follows the on-target one, with a correlation of 0.96 across the 13 quarters, and falls below it by at most 1.3 times its error: scaling the on-target ratios to fit the table gives 0.884 ± 0.053, with χ² = 1.6 for 12 degrees of freedom, so the aperture dips about 12% less than a dip on the star predicts.

Every quarter gives a difference image, and every quarter but the first, with two events in 1450 exposures, a centroid test: 24 degrees of freedom. In all 13 the source nearest the deepest pixel is the star, 0.16 to 0.52 pixel from its center. The star accounts for the measured centroid shifts with χ² = 50.2, where no shift at all gives 527.0, and the target, 7.10″ away and four times brighter in V, gives 961.1 more. The star's PRF fits the 13 difference images with χ² = 197.3 and the target's with 782.1 more, and, freed, the PRF lands 0.03 to 0.42 pixel from the star in every quarter but the first, whose two events leave it 1.81 pixels away. The source 28.3″ away has no PRF χ², since not every quarter could fit it.

The archive lists no KOI for the star. The walk finds a periodic dip of about 2,000 ppm every 13.77 days on KIC 5689121, holding up in quarters the search never saw and located on the star rather than on the brighter target beside it. What makes it, a planet or something that mimics one, such as an eclipsing binary, is beyond what this walk measures.
