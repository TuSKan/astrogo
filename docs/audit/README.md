# Audit map

How deeply each package of astrogo has been audited, and what is still missing. This is the final map, generated from main at `88297392` (2026-11-13) when the audit closed (#1127). The scripts that generated it have since been removed; see [Regenerating](#regenerating). [PLAN.md](PLAN.md) is how the missing items close.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="img/summary-dark.svg">
  <img alt="410 findings fixed; 27 packages audited deeply; 1 packages with something missing; median coverage 92.7%" src="img/summary.svg">
</picture>

410 findings fixed, each a GitHub issue closed by a commit on main, touch 69 of the module's 70 packages. By depth: 27 deep, 27 moderate, 15 light, 1 untouched. Median statement coverage is 92.7% across the 67 packages with statements. Every closed bug that a package's code fixed is attributed to that package. 15 more were fixed outside any package's code, and are listed under [Closed bugs fixed outside the packages](#closed-bugs-fixed-outside-the-packages).

## Package map

Each block is a package, grouped by layer. Area grows with the square root of lines of code, which keeps the order of sizes while leaving small packages room for their name; the few still too small are named under the map. Color is audit depth, and a badge counts the items still missing. Deep is 10 or more findings across 4 or more kinds of defect; Moderate is 4 or more findings, or 3 or more kinds; Light is 1 to 3 findings; Untouched is none.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="img/map-dark.svg">
  <img alt="Treemap of the packages by layer, sized by lines of code, colored by audit depth" src="img/map.svg">
</picture>

## What is still missing

1 items in 1 packages, most items first. They come from rules over the numbers (a parser of outside data with no fuzz target, coverage under 75%, few findings for a package's size, no finding about non-finite inputs where they matter) and from things an audit run saw and did not file.

| Package | Depth | Findings | Coverage | Still missing |
| --- | --- | ---: | ---: | --- |
| `vector` | Light | 2 | 100.0% | A magnitude beyond about 1e154 overflows to infinity when squared (judged unreachable: no astronomical vector here is near it). |

## Findings by kind of defect

How many fixed findings of each kind touched each package. A blank is a kind the audit has not found there, which is either a clean bill or a check never run. Kinds are read from issue titles, so they are approximate.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="img/kinds-dark.svg">
  <img alt="Heat map of fixed findings by kind of defect for each package" src="img/kinds.svg">
</picture>

<details>
<summary>The same, as a table</summary>

| Package | Inputs | Cache | Parsing | Accuracy | Concurrency | Perf | API | Docs | Other | Total |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| **Primitives** | | | | | | | | | | |
| `angle` | 1 |  | 2 |  |  |  | 1 |  |  | 4 |
| `constants` |  |  |  | 1 |  |  | 3 |  |  | 4 |
| `logging` |  |  |  |  |  |  |  |  | 1 | 1 |
| `optics` | 2 |  |  |  |  |  |  |  |  | 2 |
| `remote` |  | 15 | 2 |  | 3 | 1 | 2 | 4 | 5 | 32 |
| `remote/api` |  |  |  |  | 3 | 1 |  |  |  | 4 |
| `remote/eop` |  | 4 |  |  |  |  |  |  |  | 4 |
| `remote/file` |  | 8 |  |  | 1 |  | 1 | 5 | 2 | 17 |
| `time` | 6 | 3 | 3 | 12 | 1 | 1 | 5 | 6 | 6 | 43 |
| `time/internal/iers` | 3 | 2 | 1 | 2 | 1 |  | 4 | 1 | 3 | 17 |
| `unit` | 1 |  |  |  |  |  | 2 |  | 1 | 4 |
| `unit/dim` |  |  |  |  |  |  | 1 |  | 1 | 2 |
| `vector` |  |  |  | 1 |  |  | 1 |  |  | 2 |
| **Dataset providers (I/O)** | | | | | | | | | | |
| `atmosphere/dataset/cams` | 1 | 2 |  |  |  |  | 3 | 1 |  | 7 |
| `skybrightness/dataset` | 1 | 1 |  |  |  |  | 1 | 3 | 1 | 7 |
| `skybrightness/dataset/airglow` | 1 | 2 | 1 |  | 2 |  | 2 | 2 |  | 10 |
| `skybrightness/dataset/crosssection` |  | 2 |  |  |  |  |  | 1 |  | 3 |
| `skybrightness/dataset/dust` | 1 | 2 |  |  |  |  | 1 |  |  | 4 |
| `skybrightness/dataset/luminosity` | 1 | 2 |  |  |  |  |  | 1 | 1 | 5 |
| `skybrightness/dataset/passband` | 2 | 1 |  |  |  |  |  | 1 |  | 4 |
| `skybrightness/dataset/raster` | 1 |  | 3 |  |  |  |  |  |  | 4 |
| `skybrightness/dataset/solar` | 1 | 3 |  |  |  |  |  | 1 |  | 5 |
| `skybrightness/dataset/starlight` | 5 | 4 | 1 |  | 1 |  | 2 | 3 | 1 | 17 |
| `skybrightness/dataset/viirs` | 1 | 2 |  | 1 |  |  |  |  |  | 4 |
| **Scientific engines** | | | | | | | | | | |
| `atmosphere` | 4 |  | 3 | 4 |  | 1 | 3 | 2 | 4 | 21 |
| `constellation` | 1 |  |  |  |  |  |  |  | 2 | 3 |
| `coord` | 6 | 3 | 3 | 18 | 2 | 4 | 3 | 4 | 9 | 52 |
| `ephemeris` | 1 | 1 | 1 | 15 |  | 2 | 1 | 4 | 3 | 28 |
| `ephemeris/core` |  | 1 |  | 4 |  | 1 | 2 | 1 | 1 | 10 |
| `ephemeris/jpl` |  | 3 | 1 | 8 | 1 | 1 | 2 | 2 | 2 | 20 |
| `ephemeris/jpl/lsk` |  | 2 |  | 6 |  |  |  | 2 |  | 10 |
| `ephemeris/jpl/spk` |  | 4 |  | 3 | 1 |  | 2 | 1 |  | 11 |
| `ephemeris/jpl/validation` |  | 1 | 1 | 7 |  | 1 | 4 | 2 | 3 | 19 |
| `ephemeris/kepler` | 1 | 1 | 1 | 7 |  | 1 | 3 | 5 | 6 | 25 |
| `ephemeris/satellite` | 1 | 1 | 1 | 6 |  | 1 | 3 | 1 | 2 | 16 |
| `ephemeris/satellite/sgp4` | 1 |  | 1 | 1 |  |  | 2 | 1 |  | 6 |
| `fits` | 4 |  | 12 |  |  |  | 1 |  |  | 17 |
| `magnitude` | 4 | 1 | 1 | 2 |  | 1 | 3 | 8 | 6 | 26 |
| `skybrightness` | 4 | 3 | 1 | 6 | 2 | 2 | 6 | 3 | 8 | 35 |
| **Orchestration** | | | | | | | | | | |
| `catalog` |  | 2 | 3 |  |  |  | 2 | 4 | 2 | 13 |
| `catalog/fink` | 1 |  | 1 |  |  | 1 | 3 | 1 |  | 7 |
| `catalog/fitscat` | 2 |  |  |  |  |  | 1 |  |  | 3 |
| `catalog/gaia` | 1 | 4 | 1 | 1 | 1 |  | 3 | 1 | 1 | 13 |
| `catalog/horizons` |  |  |  | 2 |  |  | 1 | 1 | 1 | 5 |
| `catalog/internal/finite` | 1 |  |  |  |  |  |  |  |  | 1 |
| `catalog/internal/posmatch` |  |  |  |  |  |  |  |  | 1 | 1 |
| `catalog/mast` | 1 |  |  |  |  |  | 1 | 1 | 2 | 5 |
| `catalog/mpcorb` | 1 | 3 | 1 | 1 | 1 |  | 3 |  |  | 10 |
| `catalog/norad` |  |  | 3 |  |  |  | 5 |  |  | 8 |
| `catalog/openngc` | 1 | 1 |  |  |  |  | 2 | 1 | 2 | 7 |
| `catalog/resolve` |  | 1 | 2 |  |  |  | 3 |  | 2 | 8 |
| `catalog/sbdb` |  | 2 | 2 |  | 1 |  | 4 | 1 | 1 | 11 |
| `catalog/simbad` | 1 | 2 | 1 | 1 | 1 |  | 3 | 3 | 1 | 13 |
| `catalog/vizier` | 1 | 2 | 3 | 1 | 1 |  | 4 | 3 |  | 15 |
| `catalog/xmatch` |  |  | 1 |  |  |  |  | 1 | 1 | 3 |
| `fits/fitsplan` |  |  | 3 |  |  |  |  |  |  | 3 |
| `plan` | 8 | 7 | 9 | 22 | 5 | 9 | 15 | 21 | 51 | 147 |
| `skybrightness/skyplan` | 1 |  |  |  |  |  | 2 |  | 1 | 4 |
| **Internal support** | | | | | | | | | | |
| `internal/changelog` |  |  |  |  |  |  | 2 | 1 | 1 | 4 |
| `internal/docsguard` |  | 6 | 1 | 2 | 3 |  | 6 | 15 | 5 | 38 |
| `internal/gofaext` | 1 | 1 | 1 | 8 |  | 4 | 1 |  | 5 | 21 |
| `internal/horizonsfault` |  |  |  | 1 |  |  |  |  |  | 1 |
| `internal/leakcheck` |  |  | 1 |  | 1 |  |  |  |  | 2 |
| `internal/metrology` |  |  |  |  |  |  | 1 |  | 3 | 4 |
| `internal/oracle` |  |  |  |  |  |  |  |  | 1 | 1 |
| `internal/parallel` |  |  | 1 |  |  |  |  |  |  | 1 |
| `internal/refraction` |  |  |  |  |  |  |  |  |  | 0 |
| `internal/testutil` |  | 2 | 1 | 2 | 2 |  |  | 5 |  | 12 |
| `internal/votable` | 1 | 1 | 1 |  |  |  |  |  |  | 3 |
| `internal/workload` |  | 2 |  | 1 |  | 1 |  | 1 | 1 | 6 |

</details>

## Depth by package

<details>
<summary>Every package with its depth, coverage, size and fuzz targets</summary>

### Primitives

| Package | Depth | Findings | Kinds | Coverage | Lines | Fuzz targets | Missing |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| `angle` | Moderate | 4 | 3 | 94.7% | 361 | 0 |  |
| `constants` | Moderate | 4 | 2 | 100.0% | 638 | 0 |  |
| `logging` | Light | 1 | 0 | 100.0% | 55 | 0 |  |
| `optics` | Light | 2 | 1 | 91.4% | 315 | 0 |  |
| `remote` | Deep | 32 | 6 | 90.5% | 1,375 | 0 |  |
| `remote/api` | Moderate | 4 | 2 | 89.0% | 268 | 0 |  |
| `remote/eop` | Moderate | 4 | 1 | 92.6% | 51 | 0 |  |
| `remote/file` | Deep | 17 | 4 | 84.2% | 1,812 | 0 |  |
| `time` | Deep | 43 | 8 | 96.0% | 1,490 | 0 |  |
| `time/internal/iers` | Deep | 17 | 7 | 95.9% | 424 | 1 |  |
| `unit` | Moderate | 4 | 2 | 90.8% | 551 | 0 |  |
| `unit/dim` | Light | 2 | 1 | 100.0% | 66 | 0 |  |
| `vector` | Light | 2 | 2 | 100.0% | 89 | 0 | 1 |

### Dataset providers (I/O)

| Package | Depth | Findings | Kinds | Coverage | Lines | Fuzz targets | Missing |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| `atmosphere/dataset/cams` | Moderate | 7 | 4 | 90.7% | 662 | 1 |  |
| `skybrightness/dataset` | Moderate | 7 | 4 | 78.2% | 316 | 0 |  |
| `skybrightness/dataset/airglow` | Deep | 10 | 6 | 84.1% | 528 | 1 |  |
| `skybrightness/dataset/crosssection` | Light | 3 | 2 | 88.1% | 179 | 1 |  |
| `skybrightness/dataset/dust` | Moderate | 4 | 3 | 94.8% | 391 | 1 |  |
| `skybrightness/dataset/luminosity` | Moderate | 5 | 3 | 94.9% | 125 | 1 |  |
| `skybrightness/dataset/passband` | Moderate | 4 | 3 | 91.5% | 176 | 1 |  |
| `skybrightness/dataset/raster` | Moderate | 4 | 2 | 89.5% | 778 | 1 |  |
| `skybrightness/dataset/solar` | Moderate | 5 | 3 | 84.5% | 176 | 1 |  |
| `skybrightness/dataset/starlight` | Deep | 17 | 6 | 77.2% | 1,865 | 3 |  |
| `skybrightness/dataset/viirs` | Moderate | 4 | 3 | 85.6% | 327 | 1 |  |

### Scientific engines

| Package | Depth | Findings | Kinds | Coverage | Lines | Fuzz targets | Missing |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| `atmosphere` | Deep | 21 | 6 | 96.2% | 999 | 0 |  |
| `constellation` | Light | 3 | 1 | 96.7% | 1,848 | 0 |  |
| `coord` | Deep | 52 | 8 | 95.9% | 1,957 | 0 |  |
| `ephemeris` | Deep | 28 | 7 | 92.1% | 549 | 0 |  |
| `ephemeris/core` | Deep | 10 | 5 | 92.7% | 183 | 0 |  |
| `ephemeris/jpl` | Deep | 20 | 7 | 80.0% | 433 | 0 |  |
| `ephemeris/jpl/lsk` | Moderate | 10 | 3 | 93.1% | 237 | 1 |  |
| `ephemeris/jpl/spk` | Deep | 11 | 5 | 88.3% | 911 | 3 |  |
| `ephemeris/jpl/validation` | Deep | 19 | 6 | — | 0 | 0 |  |
| `ephemeris/kepler` | Deep | 25 | 7 | 96.0% | 1,096 | 0 |  |
| `ephemeris/satellite` | Deep | 16 | 7 | 94.8% | 147 | 2 |  |
| `ephemeris/satellite/sgp4` | Moderate | 6 | 5 | 99.1% | 1,439 | 2 |  |
| `fits` | Moderate | 17 | 3 | 89.4% | 3,506 | 3 |  |
| `magnitude` | Deep | 26 | 7 | 89.0% | 1,238 | 0 |  |
| `skybrightness` | Deep | 35 | 8 | 86.2% | 4,032 | 0 |  |

### Orchestration

| Package | Depth | Findings | Kinds | Coverage | Lines | Fuzz targets | Missing |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| `catalog` | Deep | 13 | 4 | 92.1% | 621 | 0 |  |
| `catalog/fink` | Moderate | 7 | 5 | 88.2% | 519 | 1 |  |
| `catalog/fitscat` | Light | 3 | 2 | 93.0% | 96 | 0 |  |
| `catalog/gaia` | Deep | 13 | 7 | 89.2% | 245 | 1 |  |
| `catalog/horizons` | Moderate | 5 | 3 | 94.1% | 380 | 1 |  |
| `catalog/internal/finite` | Light | 1 | 1 | 100.0% | 18 | 0 |  |
| `catalog/internal/posmatch` | Light | 1 | 0 | 100.0% | 38 | 0 |  |
| `catalog/mast` | Moderate | 5 | 3 | 95.4% | 146 | 1 |  |
| `catalog/mpcorb` | Deep | 10 | 6 | 96.0% | 391 | 1 |  |
| `catalog/norad` | Moderate | 8 | 2 | 93.8% | 333 | 1 |  |
| `catalog/openngc` | Moderate | 7 | 4 | 93.6% | 384 | 1 |  |
| `catalog/resolve` | Moderate | 8 | 3 | 95.7% | 273 | 0 |  |
| `catalog/sbdb` | Deep | 11 | 5 | 95.0% | 580 | 1 |  |
| `catalog/simbad` | Deep | 13 | 7 | 91.3% | 705 | 1 |  |
| `catalog/vizier` | Deep | 15 | 7 | 88.0% | 210 | 1 |  |
| `catalog/xmatch` | Light | 3 | 2 | 98.1% | 196 | 0 |  |
| `fits/fitsplan` | Light | 3 | 1 | 89.1% | 258 | 0 |  |
| `plan` | Deep | 147 | 8 | 91.4% | 8,232 | 1 |  |
| `skybrightness/skyplan` | Moderate | 4 | 2 | 84.3% | 128 | 0 |  |

### Internal support

| Package | Depth | Findings | Kinds | Coverage | Lines | Fuzz targets | Missing |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| `internal/changelog` | Moderate | 4 | 2 | 93.9% | 382 | 0 |  |
| `internal/docsguard` | Deep | 38 | 6 | — | 1 | 0 |  |
| `internal/gofaext` | Deep | 21 | 6 | 78.0% | 432 | 0 |  |
| `internal/horizonsfault` | Light | 1 | 1 | 100.0% | 18 | 0 |  |
| `internal/leakcheck` | Light | 2 | 2 | 90.9% | 72 | 0 |  |
| `internal/metrology` | Moderate | 4 | 1 | 93.6% | 648 | 0 |  |
| `internal/oracle` | Light | 1 | 0 | 82.7% | 556 | 0 |  |
| `internal/parallel` | Light | 1 | 1 | 100.0% | 64 | 0 |  |
| `internal/refraction` | Untouched | 0 | 0 | 100.0% | 158 | 0 |  |
| `internal/testutil` | Deep | 12 | 5 | 88.3% | 478 | 0 |  |
| `internal/votable` | Moderate | 3 | 3 | 94.5% | 154 | 1 |  |
| `internal/workload` | Moderate | 6 | 4 | — | 1 | 0 |  |

</details>

## Sweeps

Systematic checks, each for one class of defect across the scope shown.

| Date | Sweep | Scope | Outcome | Issues |
| --- | --- | --- | --- | --- |
| 2026-11-10 | Non-finite values in third-party parsers | skybrightness/dataset/*, time/internal/iers, catalog parsers | 4 issues fixed; non-finite coordinates in catalog parsers seen and not filed | #1030 #1032 #1033 #1037 |
| 2026-11-10 | Range checks that let infinity through | whole module (grep, then a probe per site) | 8 functions fixed; 2 rejected as already refusing the result | #1038 |
| 2026-11-10 | Cached copies a provider's parser refuses | all 12 remote.GetFile callers | 2 providers fixed; MPCORB, OpenNGC and the rest already heal | #1015 #1043 |
| 2026-11-10 | Parsers that accept an error page as an empty file | IERS, MPC codes, LSK, OpenNGC, luminosity, cross sections, solar, airglow | 1 parser fixed (IERS); the others refuse it | #1042 |
| 2026-11-11 | Refused updates deleting the cached copy | remote.WithRead, every mutable endpoint | Fixed in remote for every provider | #1047 |
| 2026-11-10 | Fuzz targets whose queries come from parsed data | all 24 fuzz packages | 1 blind target fixed (IERS); the others query fixed inputs | #1037 |
| 2026-11-10 | Tests whose comments admit a defect | every _test.go | 2 tests rewritten to test the fix | #1042 #1044 |
| 2026-11-10 | Float to integer and Duration conversions | whole module | 1 site, judged unreachable; not filed |  |
| 2026-11-10 | Upstream service drift | Horizons, SIMBAD | SIMBAD outage now skips; Horizons CSV recovered; Horizons TDB−UT freeze reported to JPL, which fixed it on 11 November | #1023 #1026 #1045 |
| 2026-11-11 | SGP4 against an independent implementation | ephemeris/satellite/sgp4: python-sgp4's C++ over 5,000 synthetic element sets, and non-finite fields | Propagation agrees; an At hang on resonant orbits and doc drift fixed | #1052 #1054 |
| 2026-11-11 | Constellation boundaries against Roman's table | constellation: 250,000 points, boundaries, poles and the 0h/24h wrap; astropy compared | 2 points disagree, each within 0.2″ of a boundary; a NaN position fixed | #1055 |
| 2026-11-11 | Non-finite inputs, remaining numeric packages | vector, ephemeris/core, ephemeris/jpl, ephemeris/satellite, every catalog parser | 3 packages clean; satellite fixed; catalog parsers read a non-finite number as absent | #1052 #1080 |
| 2026-11-11 | Fuzz targets for the remaining parsers of outside data | catalog/fink, catalog/mast, catalog/sbdb, skybrightness/dataset/viirs | 3 defects fixed, 2 of them panics; xmatch reads no bytes and needs none | #1058 #1061 #1062 |
| 2026-11-11 | Coverage of six packages to 75% | skybrightness/dataset, starlight, airglow, logging, catalog/internal/posmatch, catalog/mast | All six at 77% or more; 10 defects found, 9 fixed, 1 awaiting a decision | #1066 #1067 #1068 #1069 #1077 #1078 #1079 #1088 #1089 #1090 |
| 2026-11-12 | Test infrastructure, each bound canaried with its fault | internal/leakcheck, internal/metrology, internal/refraction against gofa, internal/oracle against mpmath | 4 defects fixed, one of them (a resty buffer race) found along the way; 1 awaiting a decision; refraction and oracle clean | #1099 #1100 #1104 #1107 #1109 |
| 2026-11-13 | Error paths the package renames brought into a diff | fits/fitsplan and skybrightness/skyplan, probed for each uncovered return | 1 defect fixed: an unimplemented WCS projection read as linear, a malformed NAXISn skipped, NAXIS = 0 refused; 4 returns judged unreachable behind validated inputs | #1125 |

## Closed bugs fixed outside the packages

Bugs closed by a change to no package's Go code, so they count as no package's finding. Each is recorded in [judgments.py](https://github.com/TuSKan/astrogo/blob/657da1b8c0881c28938b43067029e05191b8fc96/docs/audit/tools/judgments.py) with where the fix was instead.

| Issue | Fixed in |
| --- | --- |
| #109 | the module's go directive, raised to 1.27 in go.mod by #231 |
| #140 | a behavior of go test -fuzz, documented in CLAUDE.md's fuzzing section |
| #660 | CI: the Validation workflow's IRSA dust cache (#662) |
| #680 | a dependency advisory, fixed in go.mod (#682) |
| #685 | validation fixture data, after Horizons changed its answers (#687) |
| #885 | the examples module (#887) |
| #923 | CI: CodeQL as advanced setup (#924) |
| #942 | CI: the changelog check (#949) |
| #943 | Dependabot's configuration |
| #1019 | CI: the changelog check (#1020) |
| #1021 | a dependency advisory, fixed in go.mod (#1022) |
| #1023 | upstream: JPL Horizons served the vectors again |
| #1045 | upstream: fixed at JPL Horizons |
| #1057 | a tracking issue; its four pull requests' findings are attributed |
| #1092 | CI: the race job's report (#1096) |

## How it is measured

- **Findings** are issues closed by a commit on main whose message says "Closes #N". One is counted for every package whose Go files that commit changed, so a finding that crossed two packages counts in both. A bug whose fixing commit never named it is attributed through the commit recorded for it in [judgments.py](https://github.com/TuSKan/astrogo/blob/657da1b8c0881c28938b43067029e05191b8fc96/docs/audit/tools/judgments.py), its packages still read from git.
- **Kinds of defect** are read from each issue's title by keyword, the first matching kind winning.
- **Coverage** is `go test -cover` on the untagged suite.
- **Gaps** are rules over these numbers plus the judgments in [judgments.py](https://github.com/TuSKan/astrogo/blob/657da1b8c0881c28938b43067029e05191b8fc96/docs/audit/tools/judgments.py): which packages decode outside bytes, which take floating-point inputs where non-finite values matter, which were swept and found clean, and what was seen and not filed.

## Regenerating

The audit closed with this map, and the scripts that generated it were removed from the repository when it dropped its Python (#1293). They are at [`657da1b8`](https://github.com/TuSKan/astrogo/tree/657da1b8c0881c28938b43067029e05191b8fc96/docs/audit/tools), with the judgments the gaps were computed from: `collect.py`, `build.py` and `render.py`, run in that order from the repository root with Python 3 and an authenticated `gh`.
