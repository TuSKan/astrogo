# Scientific Primitives for a Proactive Astronomy Companion (Issue #698)

* **Author:** TuSKan
* **Date:** 2026-12-09

> **Where the two differ, follow the [design specification](./proactive-companion-primitives-design.md), not this brief.** The specification came later: it replaces the `Optional[T]` fields below with `(T, bool)` getters, drops the top-level `Peak*` fields of `VisibleObject`, splits the work into eight PRs instead of six, and no longer names the releases that come before `v1.0.0`.

## Overview

`github.com/TuSKan/astrogo` (`v0.28.0`) already implements most of the geometric, ephemeris, coordinate, horizon-profile, and local solar-eclipse calculations requested in issue #698 for a proactive astronomy companion application (which calls `astrogo` through an MCP adapter). This brief defines the finalized scientific primitives to ship for `v0.29.0` burn-in against the companion app (with `v0.30.0` available for any integration adjustments) before tagging `v1.0.0` simultaneously with the companion release.

Every addition respects `astrogo`'s existing invariants: strict unidirectional package layering (`plan`/`catalog`/`fitsplan` -> `ephemeris`/`coord`/`atmosphere`/`fits`/`skybrightness`/`timeseries` -> `skybrightness/dataset` -> primitives), `remote` download-policy gating, zero I/O during `skybrightness` evaluation, zero telemetry SDK dependencies in `go.mod`, and no `go:embed`.

### Stale Claims Verified Against `main` (`7e390cdb`)

Several items described as missing in issue #698 (opened 2026-10-09), [`docs/ROADMAP.md`](../ROADMAP.md), and [`docs/skybrightness.md`](../skybrightness.md) already ship on `main`:

* **Local solar eclipses exist:** [`plan.LocalSolarEclipses`](../../plan/local_eclipse.go#L106-L144) computes C1–C4, local maximum, magnitude, obscuration, and Sun Alt/Az/PA/VA, validated against USNO including DE440s.
* **CIE photopic/scotopic luminosity functions exist:** [`magnitude.Luminance`](../../magnitude/luminance.go#L44-L55) and [`skybrightness/dataset/luminosity`](../../skybrightness/dataset/luminosity/luminosity.go#L116-L147) (`remote.CIELuminosity`) already ship. `docs/ROADMAP.md` Limitation C and `docs/skybrightness.md` §16 still say `unit.LuminanceCdM2` has no producer.
* **Horizon tables and terrain constraints exist:** [`plan.ParseHorizonProfile`](../../plan/horizon_profile.go#L45) and [`plan.Horizon`](../../plan/constraint_more.go#L235-L284) already ship (`docs/ROADMAP.md` item 29 still leaves both unticked).
* **Lunar orientation & private Saturn ring latitudes exist:** [`plan.MoonLibration`](../../plan/libration.go#L62) ships; [`magnitude/planet.go`](../../magnitude/planet.go#L190-L212) already computes Saturn sub-Earth and sub-solar ring latitudes privately inside `saturnMag`.
* **Issue cross-references:** Issue #1 is about `go-openngc`, not weather/horizons/plotting; #115, #178, #630, #693, and #696 are all closed.
* **Example slot collision:** `examples/21_tonight` already occupies slot `21`, so the restored meteor forecast example takes an unoccupied slot (`26+`).

### Finalized Primitive Map (Issue #698 vs. `astrogo` `v0.29.0` -> `v1.0.0`)

| # | Requested Primitive | Current Status | Existing `astrogo` Symbols | Locked `v0.29.0` -> `v1.0.0` Addition & Primary Reference | Effort |
| :--- | :--- | :--- | :--- | :--- | :--- |
| 1a | Visibility windows over any interval, custom constraints | **exists** | [`plan.ObservableWindows`](../../plan/plan.go#L686-L701), `Sun`, `Altitude`, `Horizon`, `TimeWindow`, `MoonIllum`, [`plan.Intersect`](../../plan/window.go#L123), [`plan.Subtract`](../../plan/window.go#L156) | Propagate `ctx` cancellation; use `Intersect`/`Subtract` to split forecast-verified vs. unverified window spans | S |
| 1b | Bright-object discovery over any interval | **partial** | [`plan.VisibleTonight`](../../plan/visible_tonight.go#L292-L401) (fixed to astronomical night; peak on `Windows[0]` only; single-midpoint prefilter) | `VisibleDuring` + unified `VisibleOption` (`VisibleTonightOption` alias), normalized `VisibleWindow` per-window peaks, decoupled candidate gathering, shared read-only time-grid cache, multi-day moving-body brightness sampling; `VisibleTonight` stays as astronomical-night wrapper | M |
| 1c | Upper bounds ("low Moon", twilight ceiling) & target own phase | **missing** | One-sided constraints; `MoonIllum` auto-passes for Moon | Explicit upper-bound constructors/fields on `Altitude` and `Horizon` (preserving `0°` validity; no negation combinator); validated target illumination range constraint (Meeus ch. 48; handling `*Satellite` Sun lookup + shadow, fixed targets, `Sun`) | S |
| 2a | Imaging detection model | **exists** | [`plan.SkyDepth`](../../plan/skybrightness.go#L36-L44), [`skyplan.Imaging`](../../skybrightness/skyplan/imaging.go#L92-L252) (Merline & Howell 1995) | Cache `*skybrightness.Scene` per instant; align twilight (`Sun > -18°`) and multi-component cloudy refusals uniformly with visual depth | S |
| 2b | Dark-sky visual detectability (point source) | **missing** | `magnitude.Luminance`, `dataset/luminosity` (CIE `V`/`V′`), `optics` | Point-source Crumey (2014, *MNRAS* 442, 2600, doi:10.1093/mnras/stu992) implementing `plan.SkyDepth` (naked eye, binoculars, telescope+eyepiece) with explicit observer field factor + named Crumey constants, zero-I/O `skyplan` injection helper in `dataset`, and independent worked-example coefficient validation; extended-object contrast deferred to `v1.x` | M–L |
| 2c | Physical twilight sky brightness | **missing** | `skybrightness.Twilight` ID declared; `atmosphere.VerticalProfile` is empty | Deferred to `v1.x`; `SkyDepth` returns typed domain-limit sentinel above `-18°`, mapped to `Result{Unknown: true}` in `LimitingMagnitudeConstraint` | L (deferred) |
| 2d | Meteor rate forecast | **exists** | [`plan.MeteorShower.ObservedRate`](../../plan/meteor.go#L388-L422) (IMO formula) | Compose point-source visual `SkyDepth` with `ObservedRate` in a new numbered example (`26+`) | S |
| 3a | Offline time-indexed weather & safety gates | **missing** | [`atmosphere.Atmosphere`](../../atmosphere/atmosphere.go#L179-L213), `CloudLayer`, `atmosphere/dataset/cams` | Immutable, cadence-agnostic sorted time series with immutable `Optional[T]` typed `unit.*`/`angle.Angle` fields, max-gap cutoff, site meteorology (`Wind`, `Precipitation`, `DewPoint`, `Seeing`) bridged to `atmosphere.Atmosphere` + dynamic `func(epoch.Time) (*atmosphere.Atmosphere, error)` | M |
| 3b | Composable physical merits & Saturn ring aspect | **partial** | [`plan.Scorer`](../../plan/plan.go#L452-L591), `ScoreMultiplier`, private `saturnMag` latitudes | Pure scalar `(score float64, ok bool)` physical merits, optional custom merit callback on `Scorer`, fix `1.0`-on-missing fallbacks; light-time-aware signed `SubEarthLat`/`SubSolarLat` + `SunlitSide` in `ephemeris` (surfaced in `plan`, not `magnitude`) | M |
| 4a | Recognizable sky pattern visibility | **companion-owned** | [`constellation.Lookup`](../../constellation/constellation.go#L130), `Centroid`, `plan.Constellation` | Moved out of `astrogo`: companion runs the ~15-line loop over `*plan.Star` + `coord.Context` + `IsObservable`/`SkyDepth` alongside its cultural stick-figure files | — |
| 4b | Pixel -> sky -> catalog & solar-system candidates | **exists as pieces** | [`fits.WCS.PixelToWorld`](../../fits/wcs.go#L445), `resolve.ConeSearcher`, `ephemeris` | Runnable example using 1-based `CTYPE`-aware WCS, `RADESYS`/`DATE-OBS`, catalog proper motion, and topocentric astrometric solar-system places | S–M |
| 5a | Local solar eclipse | **exists** | [`plan.LocalSolarEclipses`](../../plan/local_eclipse.go#L106-L144) | Unchanged (`EclipseContact` preserved) | — |
| 5b | Local lunar eclipse | **partial** | [`plan.LunarEclipses`](../../plan/phases.go#L654) (greatest eclipse only) | Site-free geocentric `P1`, `U1–U4`, `P4` contact solving (Danjon `1.01`, NASA Canon validation) + thin `LocalLunarEclipses` topocentric projection across `[P1, P4]` reporting geometric altitude and refracted `Site.HorizonAt(az)` clearance (USNO Alt/Az validation, documenting Chauvenet `1.02` ~1-min contact offset) | M |
| 5c | Lunar occultations | **missing** | `plan.Appulses` | Post-1.0 per [#131](https://github.com/TuSKan/astrogo/issues/131) | M–L (deferred) |
| 6 | Explainable results & unknown-data handling | **partial** | `Result`, `Evaluation`, `ErrIncomplete`, `skybrightness.Quality`/`Provenance`/`UncertaintyBudget` | JSON-safe `Result` `Unknown bool` (`Value: 0`, no `NaN`/`±Inf`, updated `Result.String()`), `MissingDataPolicy` enum, `Unverified`/`CauseUnknown` on schedule blocks | M |

---

## Analysis

### Reviewer Status

| Reviewer Lens | Agent | Status |
| :--- | :--- | :--- |
| Contrarian / YAGNI & Code Minimization | `egm-zoom-out` | completed |
| Cost, Quota & Architecture Economics | `egm-design` | completed |
| UX & Developer Ergonomics | `egm-comprehension` | completed |
| Migration & Backward Compatibility | `egm-implementation-readiness` | completed |
| Observability & Operational Debuggability | `egm-codebase-details` | completed |
| Long-Term Tech Debt & Maintainability | `egm-structural` | completed |
| Inventive Catalyst (TRIZ Contradictions) | `egm-inventive-catalyst` | completed |

### Synthesized Findings & How Each Was Resolved

1. **Three-Valued `Unknown` Semantics, JSON Safety, and Constraint Negation (Blocker across all 7 lenses — Resolved):**
   * *Findings:* Putting `math.NaN()` in `plan.Result.Value` crashes `encoding/json` (`json: unsupported value: NaN`) in the MCP companion app (and [`plan/skybrightness.go`](../../plan/skybrightness.go#L123) already has a latent `math.Inf(1)` crash). Passing `Unknown` through `ObservableWindows` (`[]Window`) erased verification status and caused `refineBisect` to chase synthetic `+48h` forecast-expiry timestamps. A general `Not` combinator risked flipping fail-closed safety unknowns into unsafe passes, produced empty `Result.Reason` on passing built-ins, inverted `Sun`/`MoonSep`/`MoonIllum` self-exemptions, and risked bypassing `runSky` caching ([`plan/runsky.go`](../../plan/runsky.go#L70-L79)).
   * *Resolution:* Drop the `Not` combinator and add explicit upper bounds on `Altitude`/`Horizon` (preserving `0°`). Use [`plan.Intersect`](../../plan/window.go#L123) and [`plan.Subtract`](../../plan/window.go#L156) against `forecast.Span()` so forecast-horizon boundaries stay exact with zero bisection artifacts. Add `Unknown bool` to `plan.Result` with `Value: 0` (banning `NaN`/`±Inf` in `Result.Value`, fixing `LimitingMagnitudeConstraint`'s `+Inf`, updating `Result.String()`), use a typed `MissingDataPolicy` enum (defaulting fail-closed on safety constraints and pass-unverified on quality constraints), and propagate `Unverified` / `CauseUnknown` to [`plan/schedule.go`](../../plan/schedule.go#L40-L88) blocks.

2. **Visual `SkyDepth` Domain-Limit Aborts, Extended-Object Scope, and Zero-I/O Caching (Blocker across all 7 lenses — Resolved):**
   * *Findings:* [`isObservableCtx`](../../plan/plan.go#L217-L227), `ObservableWindows`, and `Scheduler` abort on any non-nil constraint error, so twilight (`Sun > -18°`) or cloud refusals from visual `SkyDepth` would crash multi-hour sweeps even with `Sun{-18°}` present. `plan.SkyDepth` takes only `(t, alt, az)` and cannot express Crumey extended-object contrast. Importing `dataset/luminosity` inside `skybrightness/skyplan` would violate zero-I/O evaluation; rebuilding `*skybrightness.Scene` per call defeats pointer-keyed component caches; refusing clouds globally in `Model.Estimate` would break standalone `CloudySkyglow` tests while refusing only in `Visual` leaves `Imaging` inconsistent.
   * *Resolution:* Scope `v0.29.0`/`v1.0.0` strictly to **point-source** Crumey (2014) (naked eye, binoculars, telescope+eyepiece; deferring extended-object contrast to `v1.x`). Keep `skybrightness/skyplan` zero-I/O (inject CIE `V`/`V′` passbands via a `skybrightness/dataset` pairing helper), cache `*skybrightness.Scene` per instant and pre-sample `V`/`V′` weights onto `SpectralGrid` once, enforce twilight and multi-component cloudy refusals across both visual and imaging `skyplan` depth estimators, map those typed domain sentinels into `Result{Unknown: true}` inside `LimitingMagnitudeConstraint`, propagate `context.Context` / provenance on detailed visual depth methods, and cross-reference/delineate legacy [`optics.Telescope.LimitingMagnitude()`](../../optics/optics.go#L209-L213).

3. **Arbitrary-Interval Discovery Scaling, Midpoint Drift & Schema (Blocker across 7 lenses — Resolved):**
   * *Findings:* [`VisibleTonight`](../../plan/visible_tonight.go#L337-L348) prefilters moving bodies at a single midpoint `mid` (dropping fast-changing Moon/planets/comets over multi-day intervals), rebuilds `siteContexts` per candidate without `ctx.Err()` checks, couples external catalog gathering with constraint evaluation (amplifying SIMBAD/SBDB/Horizons load across MCP turns), and pins flat `VisibleObject` `Peak*` fields to `Windows[0]`.
   * *Resolution:* Unify options as `VisibleOption` (`type VisibleTonightOption = VisibleOption`), represent per-window peaks with a normalized `VisibleWindow` slice (populating top-level `VisibleObject` `Peak*` fields from the best qualifying window), sample moving-body brightness across multi-day spans, share a read-only time-grid cache (`coord.Context` + Sun/Moon) with `ctx.Err()` checks, decouple candidate gathering from offline evaluation, and standardize bounded `logging.InfoContext`/`WarnContext` summaries.

4. **Offline Weather Duplication Against `atmosphere.Atmosphere` (Blocker across 7 lenses — Resolved):**
   * *Findings:* A parallel hourly weather struct in `plan` duplicates [`atmosphere.Atmosphere`](../../atmosphere/atmosphere.go#L172-L213) (`Provenance`, `Surface`, `Refraction`, `Aerosol`, `Clouds`), creates split-brain extinction/sky-brightness physics, hardcodes hourly cadence, and risks Go zero-value hazards (`0%` cloud / `false` rain) or pointer mutation races.
   * *Resolution:* Build an immutable, cadence-agnostic sorted time series with immutable `Optional[T]` typed `unit.*`/`angle.Angle` fields, max-gap cutoff, and conservative step/OR handling for precipitation. Store site meteorology (`Wind`, `Precipitation`, `DewPoint`, `Seeing`) alongside a deterministic bridge to `atmosphere.Atmosphere`, and allow `VisibleDuring` and `skyplan` to consume `func(epoch.Time) (*atmosphere.Atmosphere, error)`.

5. **Pre-1.0 Burn-In vs. Direct `v1.0.0` Freeze (Blocker in `egm-zoom-out`, `egm-implementation-readiness`, `egm-structural` — Resolved):**
   * *Findings:* Freezing ~25–40 brand-new symbols straight onto `v1.0.0` leaves zero burn-in window against the MCP companion app before Go's `v1.x` compatibility contract locks them in permanently.
   * *Resolution:* Ship all primitives in `v0.29.0`, burn in with the companion app, apply any adjustments in `v0.30.0`, and tag `v1.0.0` together with the companion launch.

6. **Scoring Coherence, Package Ownership, and Numerical Contracts (Major across 7 lenses — Resolved):**
   * *Scoring:* Keep composable physical merits as pure scalar `(score float64, ok bool)` functions over already-computed quantities, fix the silent `1.0`-on-missing fallbacks in [`Scorer.Score`](../../plan/plan.go#L555) and [`LimitingMagnitudeConstraint.ScoreMultiplier`](../../plan/skybrightness.go#L159-L161), and add one optional custom merit callback on `Scorer`.
   * *Saturn ring aspect:* Place light-time-corrected, signed `SubEarthLat`/`SubSolarLat` (`angle.Angle`) and `SunlitSide bool` in `ephemeris` (surfaced in `plan` beside `MoonLibration`/`AngularDiameter`, never in `magnitude`), validated against JPL Horizons `ObsSub-LAT`/`SunSub-LAT`.
   * *`TargetIllumination`:* Avoid the `{Min, Max float64}` zero-value trap via a validating constructor, route `*Satellite` Sun queries through `eph.Default()` with shadow checks ([`plan/satellite.go`](../../plan/satellite.go#L132-L138)), and define explicit handling for fixed targets and `Sun`.
   * *Local lunar eclipses:* Factor geocentric `P1`, `U1–U4`, `P4` contact solving (Danjon `1.01`, NASA Canon validation) out of `LocalLunarEclipses` (topocentric projection across `[P1, P4]` reporting both geometric altitude and refracted `Site.HorizonAt(az)` clearance, validated against USNO Alt/Az with Chauvenet `1.02` ~1-minute contact difference documented).
   * *Patterns & WCS example:* Cut `Pattern` from `plan` to keep the flat symbol surface lean (#115); keep the WCS candidate matcher strictly as a runnable example demonstrating 1-based `CTYPE`-aware `PixelToWorld`, `RADESYS`/`DATE-OBS`, proper motion, topocentric astrometric solar-system states, and `resolve.ErrIncomplete`.

### Inventive Contradictions & Ideal Final Result (TRIZ Synthesis)

| Core Contradiction | Applied Inventive Transform | Ideal Final Result |
| :--- | :--- | :--- |
| Missing-data policy baked into `Result.Pass` vs. `Not` negation and binary `ObservableWindows` | **Extraction** + **Trimming** + **Segmentation**: drop `Not`, add explicit upper bounds on `Altitude`/`Horizon`, split forecast spans with `Intersect`/`Subtract`, separate `Result` `Unknown` (JSON-safe `Value: 0`) from `MissingDataPolicy` | Every constraint reports factual physical status without JSON crashes, unsafe inversions, or artificial bisection boundaries |
| Scientific domain refusals in visual `SkyDepth` (`Sun > -18°`, cloud) vs. arbitrary-interval sweeps | **Blessing in Disguise** + **Preliminary Action**: keep typed domain sentinels on direct `skyplan` calls, map them to `Unknown` in `LimitingMagnitudeConstraint`, cache `*skybrightness.Scene` per instant, separate pure Crumey math from spectral integration | Radiance evaluates once per sky state; point-source Crumey runs in microseconds; twilight/cloud domain limits degrade cleanly without aborting sweeps |
| Offline weather convenience vs. single atmospheric physics state | **Intermediary** + **Dynamics**: immutable cadence-agnostic meteorology bridged to `atmosphere.Atmosphere` + dynamic `func(epoch.Time) (*atmosphere.Atmosphere, error)` | One environmental timeline drives safety constraints, merits, extinction, and sky brightness consistently |
| Scientific neutrality (`ScoreConfig`) vs. weather/seeing/contrast-aware scheduling | **Inversion**: pure scalar `(score, ok)` merits + one optional custom merit callback on `Scorer` | Zero subjective product weights in `plan` while `Scheduler` optimizes over any caller-composed physical merits |

---

## Goals vs. Non-Goals

* **In-Scope Goals (`v0.29.0` Burn-In -> `v1.0.0`):**
  * `VisibleDuring` (unified `VisibleOption`, normalized `VisibleWindow` per-window peaks, decoupled candidate gathering, shared time-grid cache, multi-day brightness sampling, `ctx` cancellation) with `VisibleTonight` preserved as its astronomical-night wrapper.
  * Explicit upper bounds on `Altitude` and `Horizon` (preserving `0°`), plus validated target illumination range constraint.
  * Point-source Crumey (2014, *MNRAS* 442, 2600) visual `plan.SkyDepth` (naked eye, binoculars, telescope+eyepiece; explicit observer field factor + named reference constants; independent worked-example coefficient checks), zero-I/O `skyplan` with CIE pairing helper in `dataset`, per-instant `*skybrightness.Scene` cache, uniform twilight (`Sun > -18°`) and multi-component cloudy refusals across visual and imaging depth estimators, and a new numbered meteor-forecast example (`26+`).
  * Immutable, cadence-agnostic offline weather `Forecast`/`Conditions` bridged to `atmosphere.Atmosphere`, fail-closed safety constraints (`Wind`, `Precipitation`, `DewMargin`), pure scalar `(score float64, ok bool)` physical merits, one optional custom merit callback on `Scorer`, reconciled missing-data fallbacks in `Scorer` and `LimitingMagnitudeConstraint`, and light-time-aware signed Saturn ring aspect in `ephemeris` (surfaced in `plan`).
  * Site-free geocentric lunar eclipse contacts (`P1`, `U1–U4`, `P4`, Danjon `1.01`, NASA Canon validation) + `LocalLunarEclipses` topocentric projection across `[P1, P4]` (USNO Alt/Az validation).
  * JSON-safe `Result` `Unknown bool` (`Value: 0`, updated `Result.String()`), `MissingDataPolicy` enum, `Unverified`/`CauseUnknown` on schedule blocks, and `Intersect`/`Subtract` forecast-span guidance.
  * Runnable examples: São Paulo 2026-09-26 twilight low-Moon reconstruction and `CTYPE`/`DATE-OBS`/topocentric-astrometric WCS pixel-to-candidates matcher (registered in CI example tables).
  * Sync stale checkboxes/notes in `docs/ROADMAP.md` (item 29, Limitation C) and `docs/skybrightness.md` (§16).

* **Out-of-Scope Non-Goals (Companion App or Post-1.0):**
  * **Companion-app owned:** constellation stick-figure datasets, cultural licenses, and the ~15-line `Pattern` anchor/segment visibility loop; live third-party weather HTTP clients (no weather provider in `remote`); subjective user-utility weights ("beauty", dinner-time preference, beginner labels); user profiles, notifications, calendar writes, quests, conversation wording, and MCP transport; blind plate solving and phone-camera image processing; plotting/rendering stack (per [#131](https://github.com/TuSKan/astrogo/issues/131)).
  * **Post-1.0 (`v1.x`):** extended-object visual surface-brightness contrast (Crumey extended sources for nebulae/galaxies); physical spectral spherical multiple-scattering twilight radiance (`skybrightness.Twilight` + `atmosphere.VerticalProfile`); cloudy total sky brightness across moonlight/natural/airglow components (`docs/ROADMAP.md` Limitation B); lunar occultations (per [#131](https://github.com/TuSKan/astrogo/issues/131)).

---

## Alternatives Weighed

1. **Freezing all five new API surfaces directly on the `v1.0.0` tag (skipping `v0.29.0` burn-in):** Rejected by author in ideation; locks ~25–40 un-field-tested symbols under `v1.x` compatibility rules with no rollback path after companion integration.
2. **A `Not(Constraint)` combinator for upper bounds:** Rejected by author in ideation; introduces 3VL safety-inversion hazards, empty failure reasons on passing built-ins, `Sun`/`MoonSep`/`MoonIllum` self-exemption inversions, and `runSky` cache bypass risk. Replaced by explicit upper bounds on `Altitude` and `Horizon`.
3. **`Result.Value = math.NaN()` for unknown constraint results:** Rejected by author in ideation; crashes Go's `encoding/json` (`json: unsupported value: NaN`) in the MCP companion app and breaks `Result.String()`. Replaced by `Unknown: true` with `Value: 0` (also fixing existing `math.Inf(1)` in `LimitingMagnitudeConstraint`).
4. **Propagating unverified forecast hours inside `ObservableWindows` (`[]Window`):** Rejected by author in ideation; erases verification state and forces `refineBisect` onto synthetic `+48h` forecast cutoffs. Replaced by `plan.Intersect` / `plan.Subtract` against `forecast.Span()`.
5. **Including extended-object visual contrast (galaxies/nebulae) in `v1.0.0`:** Rejected by author in ideation; exceeds `plan.SkyDepth`'s point-source interface and requires target angular profiles and magnification search not carried by `Observable`. Deferred to `v1.x`.
6. **Keeping `Pattern` anchor/segment evaluation in `astrogo`:** Rejected by author in ideation; contains no new astronomical physics beyond a ~15-line loop over `*plan.Star` + `coord.Context` + `IsObservable`/`SkyDepth` and inflates `plan`'s flat symbol surface (#115). Kept in the companion app alongside stick-figure files.
7. **Exporting Saturn ring-tilt geometry from `magnitude`:** Rejected by author in ideation; `magnitude` is strictly photometry, and private `saturnMag` uses a static J2000 pole without light-time correction (~80 min crossing error). Placed in `ephemeris` (surfaced in `plan`) with light-time-aware signed latitudes.
8. **Coupling geocentric lunar eclipse contacts exclusively inside `LocalLunarEclipses`:** Rejected by author in ideation; P1/U1–U4/P4 instants are geocentric and should not require a dummy `*Site`. Factored into site-free geocentric contact solving plus thin site projection.
9. **Adding `WithWindow(w)` to `plan.VisibleTonight` instead of `VisibleDuring`:** Rejected by author in ideation; calling `VisibleTonight` over daytime or multi-day spans makes the name contradict its behavior.
10. **Documented composition recipe only for interval discovery:** Rejected because `VisibleTonight`'s candidate gathering, consolidation, observing-group merging, Kepler/SPK fallback, and `ErrIncomplete` aggregation (~600 lines) are unexported.
11. **Schaefer (1990) / Hecht (1947) SQM-to-NELM formula:** Rejected in [`docs/skybrightness.md`](../skybrightness.md#L1651) §16 because it consumes a single V-band scalar and discards the spectral radiance engine.
12. **Empirical zenith-only twilight (Patat et al. 2006) in `v1.0.0`:** Rejected by author in ideation; band-by-band zenith-only fits conflict with `skybrightness`'s all-sky spectral design. Full physical spherical multiple-scattering twilight is deferred to `v1.x`.
13. **Live HTTP weather provider registered in `remote`:** Rejected by author in ideation; external weather APIs introduce API-key, schema-churn, and outage maintenance under `v1.0.0` stability guarantees.
14. **Expanding `plan.ScoreConfig` with companion ranking weights:** Rejected by author in ideation; subjective product heuristics belong outside `astrogo`.
15. **`Unknown` as a target type (sibling to `Star`/`Planet`):** Rejected in ideation because missingness belongs to an evaluation input, not to the astronomical object itself.
16. **Bundling cultural constellation stick-figure datasets in `astrogo`:** Rejected by author in ideation due to absence of an IAU stick-figure standard, mixed per-culture licenses, and the repository's no-`go:embed` rule.
17. **Lunar occultations in `v1.0.0`:** Deferred to post-1.0 per [#131](https://github.com/TuSKan/astrogo/issues/131).

---

## Key Decisions & Staging for Next Steps

### Locked Design Decisions (Carrying Into `/egm-draft`)

1. **Release staging:** Burn in all primitives in `v0.29.0` (and `v0.30.0` if companion integration finds friction), then tag `v1.0.0` alongside the companion release.
2. **Missing-data & bounds contract:** No `Not` combinator; explicit upper bounds on `Altitude`/`Horizon` preserving `0°`; `plan.Intersect`/`Subtract` for forecast horizons; JSON-safe `Result` `Unknown bool` (`Value: 0`, never `NaN`/`±Inf`, updated `Result.String()`); typed `MissingDataPolicy` enum (fail-closed safety defaults, pass-unverified quality defaults); `Unverified` / `CauseUnknown` on schedule blocks.
3. **Visual detectability contract:** Point-source Crumey (2014) `plan.SkyDepth` only in `v1.0.0` (extended-object contrast in `v1.x`), zero-I/O `skyplan` with CIE pairing helper in `dataset`, per-instant `*skybrightness.Scene` cache, uniform twilight (`Sun > -18°`) and multi-component cloudy refusals across visual and imaging depth estimators mapped to `Unknown` in `LimitingMagnitudeConstraint`, meteor example in slot `26+`.
4. **Weather & atmosphere coupling:** Immutable, cadence-agnostic `Forecast`/`Conditions` with immutable `Optional[T]` typed units and max-gap cutoff; site meteorology bridged to `atmosphere.Atmosphere` + dynamic `func(epoch.Time) (*atmosphere.Atmosphere, error)`.
5. **Package boundaries:** No `Pattern` type in `astrogo`; light-time-aware signed planetary ring/aspect geometry in `ephemeris` (surfaced in `plan`, not `magnitude`); site-free geocentric lunar eclipse contacts (Danjon `1.01`, NASA Canon validation) feeding thin `LocalLunarEclipses` projection (USNO Alt/Az validation, Chauvenet `1.02` offset documented).
6. **Discovery & scoring:** Unified `VisibleOption`, normalized `VisibleWindow` slice, multi-day brightness sampling, shared read-only time-grid cache with `ctx.Err()` checks, decoupled candidate gathering; pure scalar `(score float64, ok bool)` physical merits, fixed `1.0`-on-missing fallbacks in `Scorer`/`ScoreMultiplier`, and one optional custom merit callback on `Scorer`.

### Proposed Staging Sequence (`v0.29.0` -> `v0.30.0` -> `v1.0.0`)

1. **PR 1 — Docs & Roadmap sync:** Update stale checkboxes/notes in `docs/ROADMAP.md` (item 29, Limitation C) and `docs/skybrightness.md` (§16).
2. **PR 2 — Discovery & Bounds (`plan`):** Unify `VisibleOption`, ship `VisibleDuring` (decoupled candidate gathering, shared read-only time-grid cache, `ctx` cancellation, multi-day brightness sampling, normalized `VisibleWindow`, `VisibleTonight` wrapper), explicit upper-bound `Altitude`/`Horizon`, validated `TargetIllumination`, plus the São Paulo 2026-09-26 twilight low-Moon example.
3. **PR 3 — Geocentric & Local Lunar Eclipses (`plan`):** Extract site-free geocentric `P1`/`U1–U4`/`P4` contact solving (Danjon `1.01`, NASA Canon validation) and ship `LocalLunarEclipses` (topocentric `[P1, P4]` projection, geometric + refracted `HorizonAt` clearance, USNO Alt/Az validation).
4. **PR 4 — Offline Weather, JSON-Safe `Unknown`, Composable Merits & Ring Aspect (`ephemeris`/`atmosphere`/`plan`):** Ship JSON-safe `Result` `Unknown` + `MissingDataPolicy` + schedule block flags, immutable cadence-agnostic weather bridged to `atmosphere.Atmosphere`, fail-closed safety constraints, pure `(score, ok)` merits + optional `Scorer` hook (fixing `1.0`-on-missing fallbacks), and light-time-aware signed Saturn ring aspect in `ephemeris`/`plan`.
5. **PR 5 — Point-Source Crumey (2014) Visual `SkyDepth` & Meteor Example (`optics`/`skybrightness`/`skybrightness/skyplan`/`examples`):** Ship pure point-source Crumey math with independent worked-example coefficient validation, zero-I/O visual `skyplan` depth estimator with CIE pairing helper and cached scenes, uniform twilight/cloudy domain refusals mapped to `Unknown` in `LimitingMagnitudeConstraint`, and a new numbered meteor-forecast example (`26+`, registered in CI).
6. **PR 6 — WCS Candidates Example (`examples`):** Add the 1-based `CTYPE`-aware, `DATE-OBS` proper-motion + topocentric-astrometric WCS pixel-to-candidates example registered in `README.md` and `examples/network_examples_run_test.go`.
7. **Companion Burn-In & Release (`v0.29.0` -> `v0.30.0` -> `v1.0.0`):** Integrate the MCP companion app against `v0.29.0`, apply any API/JSON fixes in `v0.30.0`, and tag `v1.0.0` alongside the companion release.
