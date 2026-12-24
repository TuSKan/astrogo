# Scientific Primitives for a Proactive Astronomy Companion

*   **Author:** TuSKan
*   **Status:** Approved
*   **Date:** 2026-12-09 (Revised 2026-12-16 and 2026-12-21)
*   **Revision of 2026-12-21:** Eight PRs instead of six, so that `plan.Result` can report missing data (PR 2) before discovery relies on it (PR 3), and planetary aspect (PR 6) ships apart from weather (PR 5). Staging no longer names the releases before `v1.0.0`: `v0.29.0`, the planned burn-in release, shipped before any of this work landed.

--------------------------------------------------------------------------------

## Overview

`github.com/TuSKan/astrogo` (`v0.29.0`) already supplies the astrometry, ephemeris, coordinate-transform, horizon-profile, spectral sky-brightness, and local solar-eclipse engines needed for precision observatory planning. This design specifies the remaining reusable scientific primitives requested in [issue #698](https://github.com/TuSKan/astrogo/issues/698) so a Model Context Protocol (MCP)-backed proactive astronomy companion — as well as any Go observatory scheduler — can discover observing windows outside astronomical darkness, predict dark-sky visual detectability for point sources, evaluate offline weather forecasts and planetary ring aspect, compute local lunar eclipse circumstances, and report missing data explicitly over JSON.

*   **Impact:** Separates verified astronomical physics and operational constraints inside `astrogo` from product judgment (user preferences, notification timing, cultural stick figures, conversation text) in the companion application. Every new capability fits `astrogo`'s existing unidirectional package layering (`plan`/`catalog`/`fits/fitsplan`/`skybrightness/dataset` -> `ephemeris`/`coord`/`atmosphere`/`fits`/`skybrightness`/`timeseries` -> primitives), `remote` download-policy gate, zero-I/O `skybrightness` evaluation rule, and no-`go:embed` policy.
*   **Resource and Dependency Cost:** Zero new external dependencies in `go.mod` and zero telemetry SDKs (all diagnostics flow through [`logging`](../../logging/logging.go) and structured return values). Compute and network costs stay bounded by decoupling external catalog queries from offline window evaluation via file-descriptor-free cached candidates, value-copying a pre-warmed seed `coord.Context` per worker alongside a frozen pre-warmed `runSky` table, short-circuiting geometric and weather constraints ahead of radiometric `SkyDepth` evaluation, caching `*skybrightness.Scene` per instant in per-instance LRU caches inside `skybrightness/skyplan`, and propagating `context.Context` cancellation into multi-day loops.
*   **Rollout Timeline:** Delivered as eight scoped, sequentially validated PRs, each shipping in the next weekly release after it merges ([`docs/RELEASING.md`](../RELEASING.md)). Burn-in against the MCP companion application starts with the first release that contains all eight. Any API or JSON serialization adjustments go into the minor releases after it, before tagging `v1.0.0` simultaneously with the companion's public release.

## The Problem

Five gaps in `astrogo` `v0.29.0` prevent a companion application or observatory planner from answering [issue #698](https://github.com/TuSKan/astrogo/issues/698)'s target scenarios without re-implementing physics or accepting silent errors:

1.  **Astronomical-night lock-in, single-window peaks, and one-sided bounds:** [`plan.VisibleTonight`](../../plan/visible_tonight.go#L292-L401) is fixed to astronomical dusk-to-dawn via `NightOf(..., AstronomicalTwilight)`: at mid-latitudes it excludes civil and nautical twilight windows even when astronomical darkness occurs later that night, and when astronomical darkness never occurs for the entire date (for example, high-latitude summers) it returns `ErrNoTwilight`. Its single-midpoint prefilter for solar-system bodies and comets works only for a single night and does not generalize to multi-day spans where moving targets change brightness over days. It reports peak circumstances only within `Windows[0]`, fuses external SIMBAD/SBDB/Horizons network fetches with local window evaluation, and provides no upper bounds on altitude/horizon or target-own-phase filtering ([`plan.MoonIllum`](../../plan/constraint.go#L279-L313) automatically passes for the Moon itself).
2.  **Missing visual-observer detection model and unguarded sky-brightness domain limits:** [`skybrightness/skyplan.Imaging`](../../skybrightness/skyplan/imaging.go#L92-L252) implements [`plan.SkyDepth`](../../plan/skybrightness.go#L36-L44) for cameras (Merline & Howell 1995), but no visual-observer `SkyDepth` exists over the spectral radiance engine even though [`magnitude.Luminance`](../../magnitude/luminance.go#L44-L80) and [`skybrightness/dataset/luminosity`](../../skybrightness/dataset/luminosity/luminosity.go#L116-L147) already ship CIE photopic and scotopic curves. That leaves naked-eye, binocular, and eyepiece point-source thresholds unmodeled and blocks realistic meteor hourly rates via [`plan.MeteorShower.ObservedRate`](../../plan/meteor.go#L388-L422). In addition, `skyplan.Imaging` rebuilds `*skybrightness.Scene` on every call — defeating `skybrightness`'s pointer-keyed component caches (internal per-component caches keyed by `*skybrightness.Scene` pointer identity) — and neither `skyplan` nor [`plan.LimitingMagnitudeConstraint`](../../plan/skybrightness.go#L65-L169) refuses unmodeled twilight (`Sun > -18°`) or cloudy skies ([`docs/ROADMAP.md`](../ROADMAP.md#L473-L482) Limitation B), while returning a raw error from `SkyDepth` aborts `IsObservable`, `ObservableWindows`, and `Scheduler` with a non-nil error.
3.  **Single-instant atmosphere, JSON-hostile non-finite values, unwired custom scoring, and private uncorrected Saturn ring tilt:** [`atmosphere.Atmosphere`](../../atmosphere/atmosphere.go#L179-L213) captures a single instant with no cadence-agnostic weather series or fail-closed operational safety gates (`Wind`, `Precipitation`, `DewMargin`). [`plan.Result`](../../plan/constraint.go#L17-L21) carries only a two-valued `Pass bool` and [`plan/skybrightness.go`](../../plan/skybrightness.go#L118-L238) currently stores non-finite floats in `Value` on three paths — `math.Inf(1)` for unmeasured targets (`#L123`) and `math.Inf(-1)` for below-horizon targets (`#L203-L205`) and eclipsed satellites (`#L236-L238`) — all of which fail Go's `encoding/json` marshaling (`json: unsupported value: ±Inf`). Meanwhile, [`LimitingMagnitudeConstraint.ScoreMultiplier`](../../plan/skybrightness.go#L159-L161) returns `1.0` when photometry is missing, [`Scorer.Score`](../../plan/plan.go#L555) defaults its internal `moonMerit` factor to `1.0` on Moon lookup error, neither `Planner`, `RankObservables`, nor `Scheduler` accepts a custom `Scorer` or merit callback, and Saturn's ring-plane latitudes live privately inside [`magnitude/planet.go`](../../magnitude/planet.go#L190-L212) using a static J2000 pole without light-time correction (~80-minute shift near edge-on ring-plane crossings).
4.  **Global-only lunar eclipse output:** [`plan.LocalSolarEclipses`](../../plan/local_eclipse.go#L106-L140) already computes local solar contacts, magnitude, obscuration, and Sun Alt/Az/PA/VA, but [`plan.LunarEclipses`](../../plan/phases.go#L654) reports only the single global instant of greatest eclipse and magnitudes — with no geocentric `P1`/`U1–U4`/`P4` contact instants and no site-local topocentric horizon visibility.
5.  **Missing reference compositions and stale documentation:** No runnable examples show twilight low-Moon scene reconstruction or WCS-calibrated pixel-to-candidate lookup (handling 1-based FITS indexing, `CTYPE` axis order, `RADESYS`/`DATE-OBS`, proper motion, and topocentric astrometric solar-system positions). `examples/21_tonight` now occupies slot `21` previously cited for the meteor forecast example in [`docs/ROADMAP.md`](../ROADMAP.md#L484-L490) Limitation C (and `examples/26_exoplanet` occupies slot `26`), while [`docs/ROADMAP.md`](../ROADMAP.md#L168), [`#L170`](../ROADMAP.md#L170), [`Limitation C`](../ROADMAP.md#L484-L490), plus [`docs/skybrightness.md`](../skybrightness.md#L1651) (§16) marked shipped horizon and CIE luminosity features as missing until PR 1.

## Goals

*   **PR 1 — Documentation and Roadmap Sync:** Reconcile stale checkboxes and prose in [`docs/ROADMAP.md`](../ROADMAP.md) (item 29 ASCII/CSV horizon parsing and `plan.Horizon` constraint, Limitation C CIE luminosity availability) and [`docs/skybrightness.md`](../skybrightness.md) (§16), passing `internal/docsguard` (the repository's documentation-consistency test suite) with zero unresolved symbol or file citations.
*   **PR 2 — JSON-Safe `Unknown` Results:** Ship JSON-safe `Unknown` reporting on `plan.Result` (`Value: 0`, fixing all three `±Inf` paths in `plan/skybrightness.go` so `encoding/json` never fails on non-finite floats, plus updated `Result.String()`), a typed `MissingDataPolicy` enum (`String()` + fail-closed defaults for safety gates, pass-unverified defaults for quality gates), and the `ErrSkyDomainLimit` sentinel (`plan`), which `LimitingMagnitudeConstraint` maps to `Unknown`.
*   **PR 3 — Arbitrary-Interval Discovery and Bounds:** Ship `VisibleDuring` (`plan`, keeping `plan.VisibleTonight` as its astronomical-night wrapper) with unified `VisibleOption`, normalized per-window `VisibleWindow` peak circumstances and `Unverified` status, file-descriptor-free `GatherVisibleCandidates` / `WithCandidates` with `ErrCandidateEnvelope` validation (covering catalog targets, small bodies, and planetary moons via [`plan/moons.go`](../../plan/moons.go#L152-L231)), goroutine-local value-copied seed `coord.Context` + frozen pre-warmed `runSky` (`plan/runsky.go`) and `moonPlaces` (`plan/plan.go`) concurrency, `observableWindowsCtx` returning per-window `([]Window, []bool, error)` with `ctx.Err()` cancellation and geometric-before-`SkyDepth` short-circuiting (`plan/plan.go`), daily multi-day `SearchBright` + moving-body pre-screening, explicit upper bounds on `Altitude` and `Horizon` (preserving `0°` as a valid bound), validated `TargetIllumination` across all `MovingBody` types, and a runnable offline São Paulo 2026-09-26 twilight low-Moon example (`27_low_moon_twilight`).
*   **PR 4 — Geocentric and Local Lunar Eclipses:** Factor site-free geocentric lunar eclipse contact solving (`P1`, `U1–U4`, `P4` under Danjon's `1.01` shadow rule, non-pointer `P1`/`P4` and optional `U1–U4`) validated within seconds against NASA's Five Millennium Canon of Lunar Eclipses, and ship `LocalLunarEclipses` (`plan`) projecting contacts and `[P1, P4]` overlap visibility onto `site` (including eclipses where topocentric airless `GeometricAltitude + lunarSemiDiameter >= site.RiseSetThreshold()` during `[P1, P4] ∩ w` matching `MoonEvents`, reporting both airless `GeometricAltitude` and refracted clearance against `Site.HorizonAt(az)`, validated against USNO topocentric Alt/Az while documenting USNO's Chauvenet `1.02` 1-minute contact difference).
*   **PR 5 — Offline Weather and Wired `Scorer` Hook:** Ship `Unverified` and `CauseUnknown` propagation across [`plan.Schedule`](../../plan/schedule.go#L105-L110) and [`plan/strategy.go`](../../plan/strategy.go), an immutable cadence-agnostic offline `Forecast` (`atmosphere`) using idiomatic `(T, bool)` getters on `Conditions` with explicit JSON schema, `Coverage()`, `(*Builder).Clone()`, `BuilderAt`, and `AtmosphereAt`, five weather constraints (`Wind`, `Precipitation`, `DewMargin`, `CloudCover`, `Seeing`), `LimitingMagnitudeConstraint`'s `Merit` method (preserving `ScoreMultiplier == 1` on unmeasured targets and error propagation on `ErrSkyDomainLimit`), and end-to-end custom `Merit` wiring through `plan.Scorer`, `plan.Planner`, `(*Scorer).Rank`, and `plan.Scheduler` (removing `Scorer.Score`'s silent `moonMerit = 1.0` fallback).
*   **PR 6 — Planetary Aspect and Saturn's Rings:** Ship unified light-time-corrected `(*Instant).Aspect(target, obs)` (`ephemeris`) dispatching on `target.Body()` for the seven non-Earth major planets (`Mercury`, `Venus`, `Mars`, `Jupiter`, `Saturn`, `Uranus`, `Neptune`) validated against JPL Horizons `ObsSub-LAT`/`SunSub-LAT`/`NP.ang` plus `SaturnRings` (`plan`).
*   **PR 7 — Point-Source Crumey (2014) Visual `SkyDepth` and Meteor Example:** Ship exact Crumey (2014, *MNRAS* 442, 2600, [arXiv:1405.4209](https://arxiv.org/abs/1405.4209)) point-source visual threshold calculations in `optics` (binocular `NakedEye`/`Binoculars` vs. monocular `VisualTelescope` with `F_T = √2`, Blackwell `2850 K` `ρ_2850 = 1.408` S/P calibration, smooth Blackwell Table 8 hyperbola with `10⁻⁵ cd m⁻²` cut-off, explicit `fieldFactor` with named Crumey reference constants, and four worked validation fixtures from pp. 12, 14–17, and Table 1), `(*skybrightness.Estimate).Luminance`, a zero-I/O `Visual` (`skybrightness/skyplan`) implementation accepting `Photopic, Scotopic magnitude.Passband` loaded via existing `luminosity.Open` (applying SI `683`/`1700 lm/W` internally, computing above-atmosphere sightline extinction, lazily caching grid-keyed CIE weights, and keeping `skyplan.Sky` unchanged), a per-instance 64-entry TT-keyed LRU `*skybrightness.Scene` cache with `AirAt` and uniform twilight (`Sun > -18°`) and cloudy (`Fraction > 0`) refusals across both `Visual` and `Imaging` (mapped to `Unknown: true` inside `LimitingMagnitudeConstraint`), defensive `air.Clone()` in `dataset.Sky.Scene`, and the `28_meteor_shower_forecast` network example.
*   **PR 8 — WCS Pixel-to-Candidates Example:** Ship runnable network example `29_wcs_pixel_candidates` demonstrating 1-based `CTYPE`-aware [`fits.WCS.PixelToWorld`](../../fits/wcs.go#L445), `RADESYS`/`DATE-OBS` validation, `catalog/gaia` (`remote.GaiaAIP`) `ConeSearch` with proper motion propagated to `DATE-OBS`, topocentric astrometric solar-system matching (`Instant.Astrometric(id, eph.Site(ctx))` using planetary barycenter IDs), and explicit `resolve.ErrIncomplete` handling, registered in `README.md` and `examples/network_examples_test.go` (reusing existing `controls[remote.GaiaAIP]`).
*   **Verification Gate:** Every PR passes root and `examples/` module verification (`go test -tags="integration,network,validation" ./...`, `go -C examples test ./...`, `go -C examples test -tags=network ./...`, `go mod tidy`, `go -C examples mod tidy`, `gofmt -l .`, and `golangci-lint run`) with zero violations across Linux, macOS (ARM64), and Windows, preserving existing allocation contracts (`coord`, `epoch`, `atmosphere`).

## Non-Goals

*   **Companion-owned product features:** Constellation stick-figure datasets, cultural sky-tradition licenses, and custom constellation-pattern star/segment visibility loops (see Alternative 14); live third-party weather HTTP providers registered in `remote`; subjective ranking weights and heuristic `[0, 1]` scoring curves (dinner-time preference, seeing/ring composite weights, beginner labels); user profiles, notifications, calendar writes, quests, conversation wording, and MCP transport; blind plate solving and phone-camera image processing; and any plotting/charting stack (per [#131](https://github.com/TuSKan/astrogo/issues/131)).
*   **Post-1.0 (`v1.x`) physics:** Crumey (2014) extended-object surface-brightness contrast for diffuse nebulae and galaxies; physical spherical multiple-scattering twilight sky radiance (`Twilight` in `skybrightness` and [`atmosphere.VerticalProfile`](../../atmosphere/atmosphere.go#L170)); cloudy total sky brightness across moonlight, starlight, zodiacal light, and airglow ([`docs/ROADMAP.md`](../ROADMAP.md#L473-L482) Limitation B); and lunar occultation prediction (per [#131](https://github.com/TuSKan/astrogo/issues/131)).

## Open Questions

None — all architectural boundary questions were resolved prior to drafting (see the upstream brainstorm RFC [proactive-companion-primitives.md](./proactive-companion-primitives.md) and [issue #698](https://github.com/TuSKan/astrogo/issues/698)).

## Critical User Journeys (CUJs)

### CUJ 1: Twilight Low-Moon Discovery Above a Surveyed Skyline

*   **Given:** A `plan.Site` in São Paulo configured with a surveyed per-azimuth `HorizonProfile` (buildings blocking specific azimuths), an explicit evening availability `Window` (`2026-09-26 17:45–19:30` local time, spanning civil and nautical twilight before astronomical darkness begins), and constraints requiring `Horizon` clearance between `0°` and `10°` above the local skyline and `TargetIllumination >= 0.95`.
*   **When:** The caller invokes `VisibleDuring` (`plan`) over that window with those constraints (or composes `plan.ObservableWindows` + `plan.AngularDiameter`).
*   **Then:** Discovery succeeds without returning `ErrNoTwilight`, rejects instants where the Moon sits behind a building in `HorizonProfile`, returns every qualifying interval with its own peak altitude/azimuth/apparent magnitude rather than overwriting it with maximum midnight altitude, and reconstructs the 2026-09-26 São Paulo Moon illumination, altitude, and angular diameter within documented ephemeris tolerances.

### CUJ 2: Dark-Sky Visual Detectability and Meteor-Rate Forecasting

*   **Given:** An assembled `skybrightness/dataset.Sky` (`Observatory` preset), CIE photopic `V(λ)` and scotopic `V′(λ)` passbands loaded via `luminosity.Open`, an explicit observer field factor `F` and optical setup (naked eye, binoculars, or telescope + eyepiece), and a dark-sky or twilight-spanning `Window`.
*   **When:** The caller evaluates point-source visual `SkyDepth` directly, uses it inside `plan.LimitingMagnitudeConstraint` during `ObservableWindows`/`VisibleDuring`, feeds the resulting dark-sky limiting magnitude into `plan.MeteorShower.ObservedRate`, and marshals `plan.Evaluation` to JSON for an MCP response.
*   **Then:** Under clear dark skies (`Sun <= -18°`), visual limiting magnitude matches Crumey (2014) worked reference values (adjusted for line-of-sight atmospheric extinction) and scales `ObservedRate` with moonlight and light pollution. When `Sun > -18°` or any cloud layer has `Fraction > 0`, direct `SkyDepth` calls return a typed domain-limit error, while `LimitingMagnitudeConstraint` maps that sentinel to `Unknown: true` with `Value: 0` (marking `VisibleWindow` `Unverified: true` when passing in soft or pass-unverified mode) without aborting the window sweep or failing `json.Marshal`, and `LimitingMagnitudeConstraint`'s `Merit` method returns `(0, false, nil)` for missing inputs.

### CUJ 3: Multi-Evening Saturn Ring-Recognition Ranking Under a 48-Hour Weather Forecast

*   **Given:** A 7-day search span, an offline immutable 48-hour weather `Forecast` containing wind speed, precipitation, cloud fraction, seeing FWHM, and `atmosphere.Atmosphere` optical inputs (with a 3-hour gap in seeing data during hour 20–23), and a telescope with a known `DawesLimit`.
*   **When:** The caller splits astronomical visibility windows against `Forecast.Coverage()` using `plan.Intersect` and `plan.Subtract`, applies fail-closed `Wind`/`Precipitation` safety gates inside covered intervals, evaluates light-time-corrected signed Saturn ring aspect (`SubEarthLat`, `SubSolarLat`, `SunlitSide`, `MajorAxis`, `MinorAxis`), and supplies a caller-composed `Merit` callback on `plan.Scorer` (via `Planner` or `(*Scorer).Rank`) reading `(val, ok)` getters from `Conditions` and `LimitingMagnitudeConstraint`'s `Merit`.
*   **Then:** Uncovered forecast hours (`48–168`) and interior `> maxGap` gaps remain separated via `Coverage()` + `Subtract` (with zero bisection at synthetic forecast cutoffs); any missing safety sensor inside covered hours fails closed (`CauseUnknown` in `UnscheduledBlock`); missing seeing during hours `20–23` yields `ok == false` so observable-but-unscored targets stay ranked after scored targets rather than being dropped or scored `1.0`; and evenings where Earth views the unlit ring face (`SunlitSide == false`) are distinguished from sunlit ring openings validated against JPL Horizons.

### CUJ 4: Local Lunar Eclipse Viewing Plan With Partial Horizon Visibility

*   **Given:** A `plan.Site` with a terrain `HorizonProfile`, a multi-year `Window`, and a JPL SPK or default ephemeris provider.
*   **When:** The caller computes geocentric lunar eclipse contacts (`P1`, `U1`, `U2`, Greatest, `U3`, `U4`, `P4`) and projects them with `LocalLunarEclipses(site, w, prov)` (`plan`).
*   **Then:** Geocentric contact instants match NASA's Five Millennium Canon (Danjon `1.01` rule) within documented tolerances; guaranteed contacts (`P1`, `Maximum`, `P4`) are non-pointer values while non-occurring contacts (`U1–U4` on penumbral eclipses, `U2–U3` on partial eclipses) are nil; every contact reports both airless `GeometricAltitude` (validated against USNO) and refracted terrain clearance against `Site.HorizonAt(az)`; and any eclipse whose `[P1, P4]` overlaps `w` while the Moon's topocentric airless upper limb clears `Site.RiseSetThreshold()` during `[P1, P4] ∩ w` is included (even when greatest eclipse occurs below the horizon), with `Visible` flags distinguishing clear vs. terrain-masked contacts.

### CUJ 5: Identifying Candidates at a Selected Pixel in a WCS-Calibrated FITS Image

*   **Given:** A FITS header carrying a valid WCS (`TAN`/SIP or `TPV`), `CTYPE`, `RADESYS`, and `DATE-OBS`, a 1-based pixel coordinate `(x, y)`, a caller-supplied angular tolerance, and catalog `ConeSearcher` (`catalog/gaia` via `remote.GaiaAIP`) plus ephemeris providers.
*   **When:** The caller runs the `29_wcs_pixel_candidates` example workflow.
*   **Then:** `fits.WCS.PixelToWorld` converts `(x, y)` respecting header `CTYPE` axis order, propagates catalog star proper motion to `DATE-OBS`, computes topocentric astrometric places for solar-system bodies at `DATE-OBS` via `Instant.Astrometric(id, eph.Site(ctx))` using planetary barycenter IDs, ranks all candidates within the angular tolerance, propagates `resolve.ErrIncomplete` when a catalog source fails, and refuses headers lacking valid WCS calibration instead of guessing coordinates.

--------------------------------------------------------------------------------

## Technical Plan (Architecture)

### 1. Package Layering and Data Flow

All new types and functions preserve `astrogo`'s unidirectional dependency graph: orchestration and I/O-tier packages (`plan`, `examples`, `skybrightness/dataset`) sit above scientific engines (`ephemeris`, `coord`, `atmosphere`, `skybrightness`, `magnitude`, `fits`), which sit above primitives (`optics`, `epoch`, `angle`, `unit`, `remote`, `logging`). `skybrightness/skyplan` stays strictly zero-I/O by importing `skybrightness`, `atmosphere`, `coord`, `ephemeris`, `magnitude`, `optics`, and `plan`, never `skybrightness/dataset` or `remote`.

```mermaid
flowchart TD
    APP["MCP Companion / Examples (27..29)"]
    PLAN["plan (VisibleDuring, Bounds, TargetIllumination, Weather Constraints, Scorer Hook, SaturnRings, LocalLunarEclipses)"]
    SKYPLAN["skybrightness/skyplan (Visual & Imaging SkyDepth, Per-Instance Scene Cache, Domain Guards)"]
    DATASET["skybrightness/dataset (I/O Tier: Sky, dataset/luminosity.Open)"]
    SKY["skybrightness (Model, Estimate.Luminance — Zero I/O)"]
    ATMOS["atmosphere (Atmosphere, Builder.Clone, Forecast, Conditions)"]
    EPH["ephemeris (Instant.Aspect(ID, Observer), IAU WGCCRE 2015 Poles)"]
    COORD["coord (Context, Geodetic, AltAz)"]
    MAG["magnitude (Luminance, Passband, Photometry)"]
    OPT["optics (VisualSetup, Point-Source Crumey 2014 Solver)"]
    REM["remote (Download Policy, Cache, Endpoints)"]

    APP --> PLAN
    APP --> SKYPLAN
    APP --> DATASET
    SKYPLAN --> PLAN
    SKYPLAN --> SKY
    SKYPLAN --> ATMOS
    SKYPLAN --> COORD
    SKYPLAN --> EPH
    SKYPLAN --> OPT
    SKYPLAN --> MAG
    DATASET --> SKY
    DATASET --> ATMOS
    DATASET --> MAG
    DATASET --> REM
    PLAN --> ATMOS
    PLAN --> COORD
    PLAN --> EPH
    PLAN --> MAG
    SKY --> ATMOS
    SKY --> COORD
    SKY --> MAG
    SKY --> OPT
    EPH --> COORD
    MAG --> EPH
```

### 2. Arbitrary-Interval Discovery and Bounded Constraints (`plan`)

#### Normalized Multi-Window Result Schema

Before `v1.0.0` freezes structs, [`plan.VisibleObject`](../../plan/visible_tonight.go#L26-L99) is normalized so per-window circumstances have a single source of truth (superseding the duplicated top-level `Peak*` fields sketched in the earlier [brainstorm RFC](./proactive-companion-primitives.md)):

```text
type VisibleWindow struct {
    Window
    PeakTime          epoch.Time
    PeakAltitude      angle.Angle
    PeakAzimuth       angle.Angle
    Direction         string
    ApparentMag       float64
    Constellation     string
    ConstellationAbbr string
    RiseTime          epoch.Time
    TransitTime       epoch.Time
    SetTime           epoch.Time
    SkyNote           string
    Unverified        bool
}

type VisibleObject struct {
    Target  resolve.Target
    Windows []VisibleWindow
    Members []VisibleObject
}
```

*   **Photometry & sorting:** Exactly like [`plan.VisibleTonight`](../../plan/visible_tonight.go#L852-L885), `VisibleDuring` is a `magLimit`-filtered bright-object discovery function: any window where the candidate publishes no magnitude (`rawMagnitude` returns `ok == false`) or where extinction-dimmed `ApparentMag >= magLimit` is dropped (and candidates with zero surviving windows are omitted). Consequently, every returned `VisibleWindow` carries a measured finite `ApparentMag < magLimit`. `BestWindow() (VisibleWindow, bool)` returns `(VisibleWindow{}, false)` only when `len(vo.Windows) == 0`; otherwise it selects the window with the lowest `ApparentMag`, breaking ties by highest `PeakAltitude`, then earliest `PeakTime`. `VisibleDuring` sorts its returned `[]VisibleObject` slice deterministically by `BestWindow()`'s `ApparentMag` ascending, `PeakAltitude` descending, `PeakTime` ascending, and `Target.Name` ascending.
*   **Geometric rise/transit/set scoping:** `VisibleDuring` calls `VisibilityEvents(obj, site, w)` once over the caller's window `w` (preserving `VisibleTonight`'s contract that events outside `w` remain zero `epoch.Time`) and partitions `w` at each `EventSet` boundary into contiguous geometric above-horizon transit arcs; each `VisibleWindow` receives the first `EventRise`, `EventTransit`, and `EventSet` inside its containing arc.
*   **Per-window `Unverified`:** `Unverified` is true when any constraint passed with `Unknown: true` at any sampled or boundary instant inside that specific `VisibleWindow` (such as twilight/cloudy `LimitingMagnitudeConstraint` or pass-unverified weather quality checks), populated via `observableWindowsCtx`'s per-window `([]Window, []bool, error)` return.

#### `VisibleDuring`, Unified Options, and File-Descriptor-Free Candidate Gathering

*   **Unified option type:** Rename `VisibleTonightOption` to `VisibleOption` and retain `type VisibleTonightOption = VisibleOption` as an **undeprecated** pre-1.0 alias (avoiding `staticcheck SA1019` noise across internal tests until `v1.0.0`), renaming internal `visibleTonightConfig` to `visibleConfig` and updating `WithResolution` in [`plan/observing_groups.go`](../../plan/observing_groups.go) to return `VisibleOption`.
*   **Entry points:**
    *   `VisibleDuring(ctx context.Context, site *Site, w Window, brightSources []resolve.BrightObjectSearcher, planetProvider eph.Provider, magLimit float64, opts ...VisibleOption) ([]VisibleObject, error)` evaluates any caller-supplied `Window` (twilight, daytime, midnight-crossing, and multi-day spans).
    *   `VisibleTonight` resolves `NightOf(site, night, planetProvider, AstronomicalTwilight)` and delegates directly to `VisibleDuring`, preserving its astronomical-night behavior and `ErrNoTwilight` contract.
    *   `GatherVisibleCandidates(ctx context.Context, w Window, brightSources []resolve.BrightObjectSearcher, planetProvider eph.Provider, magLimit float64, opts ...VisibleOption) (VisibleCandidates, error)` decouples external catalog and ephemeris fetching (`SIMBAD`, `OpenNGC`, `SBDB`, `Horizons`, NAIF moon kernels) from offline window evaluation. `GatherVisibleCandidates` honors candidate-selection options (`WithPlanetaryMoons`, `WithSmallBodyKernels`) and ignores site-evaluation options (`WithMinAltitude`, `WithStep`, `WithConstraints`, `WithAtmosphere`, `WithAtmosphereAt`, `WithResolution`). `VisibleCandidates` is an **immutable, file-descriptor-free value** storing `valid bool` (so a zero-value `VisibleCandidates{}` fails validation), the gathered `(Window, magLimit)` envelope, consolidated catalog `[]resolve.Target` records (flagging small bodies requiring Horizons SPKs), surviving solar-system body descriptors (holding **no** `eph.Provider` pointers), surviving planetary-moon `(name, kernel)` descriptors from [`plan/moons.go`](../../plan/moons.go#L152-L231), and gather-time `resolve.ErrIncomplete` skips (`resolve.ErrIncomplete` in [`catalog/resolve`](../../catalog/resolve) signals partial results when one or more sources failed non-fatally). All small-body and planetary-moon SPKs staged into `remote`'s disk cache under `[w.Start - 24h, w.End + 24h]` are closed before `GatherVisibleCandidates` returns. The envelope is `w` widened by one hour at each end, and everything is gathered for the wider window: `NightOf` finds a night's edges from the instant it is given, they differ by up to half a second between two instants of one night, and candidates gathered over one of those windows have to serve the others.
    *   `WithCandidates(candidates VisibleCandidates)` feeds a gathered value into `VisibleDuring`: `VisibleDuring` ignores its `brightSources` slice (skipping catalog queries), validates `candidates.valid && !w.Start.Before(gathered.Start) && !w.End.After(gathered.End) && magLimit <= gatheredMagLimit` (returning sentinel `ErrCandidateEnvelope` if violated, as it is by asking for `WithPlanetaryMoons` or `WithSmallBodyKernels` among candidates gathered without it), binds solar-system bodies to `VisibleDuring`'s `planetProvider` (defaulting to `eph.Default()`), transiently reopens only the required small-body (`eph.WithTimeInterval(gathered.Start - 24h, gathered.End + 24h)`) and planetary-moon SPKs via `eph.NewProvider` — hitting `remote`'s warm disk cache without network calls (re-fetching under `remote`'s download policy only if the local cache was purged externally, or recording an `ErrIncomplete` skip when `remote.SetOffline(true)` is set) — closes all transient SPK providers before returning, and merges gather-time and eval-time `resolve.ErrIncomplete` skips.
*   **Constraint and atmosphere options:**
    *   `WithConstraints(cs ...Constraint)`: appends caller constraints to window evaluation. Precedence: if `cs` includes an `Altitude` or `Horizon` constraint, those explicit constraints override both `WithMinAltitude` and the default `-HorizonDip` geometric horizon-dip floor (computed from observer elevation in [`plan/visible_tonight.go`](../../plan/visible_tonight.go)); otherwise `WithMinAltitude` (when set) overrides `-HorizonDip`.
    *   `WithAtmosphereAt(fn func(epoch.Time) (*atmosphere.Atmosphere, error))` (added in PR 5): supplies time-varying atmospheric extinction across long windows, overriding static `WithAtmosphere` (which itself overrides the clean-night default). Callers pass `func(t epoch.Time) (*atmosphere.Atmosphere, error) { return forecast.AtmosphereAt(t, base) }` directly rather than maintaining a separate `WithForecast` wrapper in `plan`.
*   **Multi-day scaling, concurrency-safe context reuse, short-circuiting, and cancellation:**
    *   Pre-screening adapts to `w.Duration()`: single midpoint `mid` for spans `<= 24h`, and daily `SearchBright`, solar-system, and planetary-moon magnitude sampling across `[w.Start, w.End]` with pre-screen limit `magLimit + 1.0` for spans `> 24h`, deduplicating records via `catalog.Consolidate` so waxing Moon, inner planets, moons, and comets faint at `mid` are not dropped.
    *   Because `siteContexts` / `movingContext` in [`plan/movingcontext.go`](../../plan/movingcontext.go#L31-L76) mutates a single `*coord.Context` in place and is not safe to share across goroutines, `VisibleDuring` builds one seed `*coord.Context` via `siteContext(w.Start, site)` and pre-warms its 2-node Earth-orientation bracket at `w.End` (`seedCtx.SetTime(w.End); seedCtx.SetTime(w.Start)`, matching [`plan/plan.go`](../../plan/plan.go#L632-L633)) before `parallel.Map` ([`internal/parallel`](../../internal/parallel)). Each `parallel.Map` worker makes its own goroutine-local value copy `c := *seedCtx` wrapped in `func(t epoch.Time) *coord.Context { c.SetTime(t); return &c }` (zero data races under `-race`, `O(workers)` memory, zero repeated ~91 µs `Apco13` builds). Paired with a frozen, pre-warmed [`runSky`](../../plan/runsky.go) coarse-grid table (chunked on long spans to cap memory) and read-only `moonPlaces` lookup in [`plan/plan.go`](../../plan/plan.go), worker goroutines read coarse-grid Sun/Moon hits lock-free and compute off-grid `refineBisect` misses without mutating shared maps.
    *   `observableWindowsCtx` in [`plan/plan.go`](../../plan/plan.go) checks `ctx.Err()` on every sample step, uses a short-circuiting boolean fast path (evaluating cheap geometric, time, and weather gates ahead of `LimitingMagnitudeConstraint`, and refining cheap geometric/weather windows before evaluating `LimitingMagnitudeConstraint` within surviving intervals) so expensive radiometric `SkyDepth` calls never run on rejected instants or thrash `skyplan`'s scene cache during sub-second bisection, and returns `([]Window, []bool, error)` with per-window `unverified` flags.
    *   `VisibleDuring` emits one bounded structured `logging.InfoContext` / `WarnContext` summary aggregating skips by stage and sentinel rather than per-candidate warning logs.

#### Upper-Bound Constraints and `TargetIllumination`

*   **Upper bounds without `Not`:** Extend [`plan.Altitude`](../../plan/constraint.go#L77) and [`plan.Horizon`](../../plan/constraint_more.go#L235) with optional upper-bound enforcement constructed via `AltitudeBand(min, max angle.Angle) (Altitude, error)` and `HorizonBand(minMargin, maxMargin angle.Angle) (Horizon, error)` (rejecting `min > max` or non-finite values with static sentinels). Presence of the upper bound is tracked explicitly so `0°` is a valid upper bound while existing `Altitude{Threshold: ...}` and `Horizon{Margin: ...}` struct literals stay source-compatible; `HorizonBand` enforces `minMargin <= alt - site.HorizonAt(az) <= maxMargin` while preserving `Horizon.CheckCtx`'s existing `Result.Value = (alt - (site.HorizonAt(az) + Margin)).Degrees()` contract.
*   **`TargetIllumination`:** Constructed via `NewTargetIllumination(min, max float64, opts ...IlluminationOption) (TargetIllumination, error)` validating `0 <= min <= max <= 1` and non-NaN (avoiding Go's zero-value `Max == 0` trap; a zero-value `TargetIllumination{}` represents the valid `[0, 0]` range). Implements `ConstraintCtx` (the pre-built `*coord.Context` fast-path interface in [`plan/constraint.go`](../../plan/constraint.go)) computing phase-angle illumination `k = (1 + cos i)/2` (Meeus ch. 48) in `[0, 1]` over light-time-corrected astrometric vectors (`Result.Value` in `[0, 1]`). For every `MovingBody` (`*Planet`, `*Asteroid`, `*Comet`, `*Satellite`, `*PlanetaryMoon`, `*GenericBody`), target state is read from `mb.Provider()` (falling back to the configured provider or `eph.Default()` if nil), while Sun and Earth reference states always come from the configured provider (defaulting to `eph.Default()`), avoiding single-body SGP4/Kepler/Horizons provider traps ([`plan/satellite.go`](../../plan/satellite.go#L132-L138)). Eclipsed satellites report `0` illumination; `Sun` and non-`MovingBody` fixed targets (`*Star`, `*DeepSkyObject`, `*Constellation`, custom fixed `Observable`s) return `Pass: false` with `Value: 0` and reason `"target has no reflected phase"`.

### 3. JSON-Safe `Unknown` Semantics, `Forecast` (`atmosphere`), Wired `Scorer` Hook, and Planetary Aspect (`atmosphere`, `ephemeris`, `plan`)

#### JSON-Safe `Unknown` Semantics, `MissingDataPolicy`, and Window Algebra

*   **Finite-only `plan.Result` contract:** Add `Unknown bool` to [`plan.Result`](../../plan/constraint.go#L17-L21). Enforce as a package invariant that `Result.Value` is **always finite** — never `math.NaN()` or `±math.Inf` (`Value: 0` whenever `Unknown == true` or no numeric margin applies). In [`plan/skybrightness.go`](../../plan/skybrightness.go#L118-L238), fix **all three** non-finite paths with deterministic check precedence:
    1.  Below horizon (`altaz.Alt() <= 0`): `Pass: !c.Boolean, Unknown: false, Value: 0`, reason `"target is below the horizon"` (checked first, before `requiredFor` or `Sky.LimitingMagnitudeAt`, preventing `(-Inf) - (-Inf) = NaN`).
    2.  Eclipsed satellite (`satelliteEclipsed`): `Pass: !c.Boolean, Unknown: false, Value: 0`, reason `"the target sends no light to detect"`.
    3.  Missing target photometry (`!hasMag`): orthogonal `(Boolean, MissingDataPolicy)` `Unknown: true, Value: 0` result.
    4.  `Sky.LimitingMagnitudeAt`: `errors.Is(err, ErrSkyDomainLimit)` yields orthogonal `(Boolean, MissingDataPolicy)` `Unknown: true, Value: 0`; other errors return non-nil `err`; otherwise finite `margin = limMag - required`.
    Update `Result.String()` to format `PASS (unverified): <reason>` and `FAIL (unknown): <reason>` without `(value=...)` when `Unknown == true`.
*   **`MissingDataPolicy` enum and `LimitingMagnitudeConstraint.Boolean`:**
    *   `MissingDataPolicy` implements `String() string` (`"default"`, `"fail-closed"`, `"pass-unverified"`).
    *   `MissingDefault` (zero value, and any unrecognized enum value): resolves to `MissingFailClosed` on operational safety constraints (`Wind`, `Precipitation`, `DewMargin`) and `MissingPassUnverified` on observing-quality constraints (`CloudCover`, `Seeing`, `LimitingMagnitudeConstraint`).
    *   `MissingFailClosed`: missing input fails with `Unknown: true, Value: 0`.
    *   `MissingPassUnverified`: missing input passes with `Unknown: true, Value: 0`.
    *   On `LimitingMagnitudeConstraint`, `Boolean` selects enforcement mode (`false` = soft advisory mode documented in [`plan/skybrightness.go`](../../plan/skybrightness.go#L52) that never rejects in `Check`/`CheckCtx`; `true` = hard cutoff). Enforcement mode and `MissingDataPolicy` stay orthogonal: in soft mode (`!Boolean`), both missing photometry and `ErrSkyDomainLimit` always pass with `Unknown: true, Value: 0`; in hard mode (`Boolean`), `Missing` governs pass/fail (`MissingDefault` -> `MissingPassUnverified` -> pass with `Unknown: true`; `MissingFailClosed` -> fail with `Unknown: true`).
*   **Schedule and evaluation propagation:** Add `Unverified bool` to [`plan.Evaluation`](../../plan/plan.go#L147-L152) (true when `Observable == true` and any constraint returned `Unknown == true`) and to [`plan.ScheduledBlock`](../../plan/schedule.go#L40-L45) (true if any constraint returned `Pass: true, Unknown: true` at any sampled step across `[startTime, endTime]` across `GreedyStrategy`, `PriorityStrategy`, and `SwapOptimizedStrategy` in [`plan/strategy.go`](../../plan/strategy.go)). Add `CauseUnknown` to [`plan.UnscheduledCause`](../../plan/schedule.go#L74-L88): `unscheduledTally` tracks confirmed vs. `Unknown` rejections per constraint and reports `CauseUnknown` when the winning constraint's `Unknown` rejections outnumber its confirmed rejections (else `CauseConstraint`).
*   **Forecast-horizon and interior-gap window algebra:** `Forecast` (`atmosphere`) exposes `Coverage() [][2]epoch.Time` returning every contiguous covered interval (`dt <= maxGap`). Callers evaluating multi-day intervals against a shorter or gapped forecast separate forecast-covered segments from uncovered segments via [`plan.Intersect`](../../plan/window.go#L123) and [`plan.Subtract`](../../plan/window.go#L156), preventing synthetic bisection at outer forecast horizons and interior `> maxGap` holes while keeping `ObservableWindows` returning `[]Window`.

#### Immutable Meteorological Time Series (`atmosphere`)

*   **`Conditions` (`atmosphere`):** Immutable timestamped meteorological and optical sample with unexported fields, `Time() epoch.Time` getter, single validating constructor `NewConditions(t epoch.Time, opts ...ConditionOption) (Conditions, error)` (rejecting non-finite `t` or out-of-range options with `ErrInvalidConditions`), idiomatic Go `(val T, ok bool)` getters (matching `optics`, `plan`, and `skybrightness` conventions — no generic `Optional[T]` monad), and custom `MarshalJSON`/`UnmarshalJSON` encoding absent fields as JSON `null` and validating ranges on unmarshal with `ErrInvalidConditions` so `0 m/s` wind, `0%` cloud, `0°C`, and `false` precipitation remain distinct from missing sensors.
    *   Exact 11 `ConditionOption` constructors, getter types, and JSON wire keys/units (`time` as RFC3339Nano UTC string): `WithWindSpeed(unit.Velocity)` (`wind_speed_mps`), `WithWindGust(unit.Velocity)` (`wind_gust_mps`), `WithPrecipitation(bool)` (`precipitation`), `WithDewPoint(unit.TemperatureK)` (`dew_point_k`), `WithSeeing(angle.Angle)` (`seeing_arcsec`), `WithPressure(unit.PressureHPa)` (`pressure_hpa`), `WithTemperature(unit.TemperatureK)` (`temperature_k`), `WithHumidity(float64)` (`humidity`, `[0, 1]`), `WithCloudFraction(unit.CloudFraction)` (`cloud_fraction`, `[0, 1]`), `WithCloudOpticalDepth(unit.CloudOpticalDepth)` (`cloud_optical_depth`), and `WithAOD550(unit.AerosolOpticalDepth)` (`aod550`).
*   **`Forecast` (`atmosphere`) and `(*Builder).Clone()`:**
    *   `(*Builder).Clone() *Builder` in [`atmosphere/atmosphere.go`](../../atmosphere/atmosphere.go) defensively copies an existing `atmosphere.Builder` (the mutable fluent builder for immutable `Atmosphere` states) and its cloud/error slices so dynamic overlays and concurrent `dataset.Sky.Scene` calls never mutate shared builders.
    *   `NewForecast(samples []Conditions, prov Provenance, maxGap time.Duration) (*Forecast, error)` (`Provenance` / `SourceRef` in [`atmosphere/atmosphere.go`](../../atmosphere/atmosphere.go) record data source, issue time, and lead time) defensively clones, sorts by `Time()`, and rejects empty slices (`ErrEmptyForecast`), negative `maxGap` (`ErrInvalidForecastMaxGap`), duplicate timestamps, non-finite values, negative wind/AOD/cloud optical depth, `Seeing <= 0`, non-positive pressure/temperature/dew point, or `Humidity`/`CloudFraction` outside `[0, 1]` (`ErrInvalidConditions`). A single-sample forecast has zero-width `Span()` and matches only at its exact timestamp.
    *   `Span() (start, end epoch.Time)`, `Coverage() [][2]epoch.Time`, and `Provenance() Provenance`.
    *   `At(t epoch.Time) (Conditions, ForecastLookup, bool)`: returns `ok == false` outside `Span()` or across any interior gap `> maxGap`; linearly interpolates continuous scalars within `maxGap` only when both bracketing samples have `ok == true`; resolves `Precipitation` conservatively (`true` if either bracket is `true`, `false` if both are `false`, otherwise absent); and returns `ForecastLookup{Source, IssueAt, LeadTime, SampleTime, Interpolated}` (`SampleTime` is the nearest bracketing sample timestamp; `LeadTime` is `t.ToGo().Sub(prov.IssueAt)` when `!prov.IssueAt.IsZero()`, else `prov.LeadTime`).
    *   `BuilderAt(t epoch.Time, base *Builder) (*Builder, error)` returns `ErrForecastNoCoverage` when `At(t)` has `ok == false`; otherwise clones `base` (or starts from `NewBuilder()` when `base == nil`), overlays only the present subset of `(Pressure, Temperature, Humidity)` while preserving unprovided fields on `b.s.surface`, overlays `AOD550` by requiring an existing aerosol regime on `base` (`b.s.aerosol.ReferenceWavelength > 0`, else `ErrInvalidConditions`) and setting `OpticalDepth = aod550` with `ReferenceWavelength = 550` while preserving `AngstromExp`, `SingleScatteringAlbedo`, `Asymmetry`, and `ScaleHeight`, and overlays cloud state (`CloudFraction == 0` calls `Clear()` so zero-fraction clouds never trip `ErrCloudyDomain`; `CloudFraction > 0` or present `CloudOpticalDepth` requires a single template `CloudLayer` on `base` — `len(b.s.clouds) == 1`, else `ErrInvalidConditions` — and updates its `Fraction` and optional `OpticalDepth` without inventing base altitude, phase, albedo, or asymmetry), stamps forecast `Provenance`, and returns the cloned `*Builder`. `AtmosphereAt(t epoch.Time, base *Builder) (*Atmosphere, error)` delegates directly to `BuilderAt(t, base)` followed by `Build()`.

#### Weather Constraints and End-to-End Custom `Scorer` Wiring (`plan`)

*   **Weather constraints (`plan`):** Five deterministic constraints implementing `ConstraintCtx` and validating non-nil `Forecast` (`ErrNilForecast`), embedding `Forecast.Provenance().Source`, `IssueAt`, and the violated/missing field in `Result.Reason`:
    *   `Wind{Forecast *atmosphere.Forecast, Max unit.Velocity, CheckGusts bool, Missing MissingDataPolicy}` (default `MissingFailClosed`; requires `WindSpeed`, applying `Missing` if absent even when `WindGust` is present; when `CheckGusts == false`, passes on `WindSpeed <= Max` with `Value = WindSpeed.MetersPerSec()`; when `CheckGusts == true`, requires `WindGust` as well, applying `Missing` if absent, passes on `WindSpeed <= Max && WindGust <= Max`, and reports `Value = max(WindSpeed.MetersPerSec(), WindGust.MetersPerSec())`).
    *   `Precipitation{Forecast *atmosphere.Forecast, Missing MissingDataPolicy}` (default `MissingFailClosed`; passes when `Precipitation == false`; `Value` `0` dry, `1` precipitating).
    *   `DewMargin{Forecast *atmosphere.Forecast, MinDeltaK float64, Missing MissingDataPolicy}` (default `MissingFailClosed`; passes when `float64(Temperature - DewPoint) >= MinDeltaK`, requiring both `Temperature` and `DewPoint` without fabricating dew point from humidity; `Value` in K).
    *   `CloudCover{Forecast *atmosphere.Forecast, Max unit.CloudFraction, Missing MissingDataPolicy}` (default `MissingPassUnverified`; passes when `CloudFraction <= Max`; `Value` in `[0, 1]`).
    *   `Seeing{Forecast *atmosphere.Forecast, Max angle.Angle, Missing MissingDataPolicy}` (default `MissingPassUnverified`; passes when `Seeing <= Max`; `Value` in arcseconds).
*   **End-to-end custom `Merit` wiring (no separate heuristic merit library in `plan`):**
    *   Keep `LimitingMagnitudeConstraint.ScoreMultiplier` backward-compatible: returning `(1, nil)` on unmeasured targets (`plan/skybrightness_test.go`), `(0, nil)` on below-horizon/eclipsed targets, and propagating `ErrSkyDomainLimit` (`return 0, err`, matching existing `c.evaluate` error propagation). Add `LimitingMagnitudeConstraint`'s three-state `Merit(obj Observable, ctx *coord.Context) (score float64, ok bool, err error)` returning `(0, false, nil)` when target photometry is absent or `SkyDepth` returns `ErrSkyDomainLimit`, and `(0, true, nil)` when eclipsed or below horizon.
    *   Add optional `Merit func(obj Observable, eval Evaluation, ctx *coord.Context) (score float64, ok bool, err error)` to [`plan.Scorer`](../../plan/plan.go#L452-L475), add optional `Scorer *Scorer` to [`plan.Planner`](../../plan/plan.go#L23-L26), and add `(*Scorer).Rank(objs []Observable, t epoch.Time) ([]ScoredTarget, error)` (with `RankObservables` delegating to a default `Scorer`).
    *   Add `Unscored bool` and `Unverified bool` to `ScoredTarget`: when `s.Merit == nil`, `(*Scorer).Rank` preserves existing `RankObservables` `s > 0` filtering; when `s.Merit != nil`, if `Merit` returns `NaN`/infinite `score`, `Scorer.Score` returns `ErrInvalidMeritScore` (`plan/errors.go`); if `eval.Observable == true` and `Merit` returns `(_, false, nil)`, `Scorer.Score` returns `(0, nil)` while `(*Scorer).Rank` retains the target with `Score: 0, Unscored: true` sorted *after* all `Unscored == false` targets (while `!eval.Observable` targets remain excluded); if `Merit` returns `(m, true, nil)`, `Scorer.Score` clamps `m` to `[0, 1]` and scales `m * 90.0 * priority` to match `ScoreConfig`'s `0–90 × priority` convention.
    *   Remove [`Scorer.Score`](../../plan/plan.go#L555)'s silent `moonMerit = 1.0` fallback on Moon lookup error (propagate the error), and update `scoreBlockPlacement` in [`plan/strategy.go`](../../plan/strategy.go#L438-L454) to shallow-copy `*planner.Scorer` into a local `sc` when non-nil (defaulting nil `Site` and `Constraints` from `planner` without mutating `planner.Scorer`) and return `(float64, error)` so Moon and custom `Merit` errors propagate out of `GreedyStrategy`, `PriorityStrategy`, and `SwapOptimizedStrategy` rather than falling back to `block.Priority`. Heuristic `[0, 1]` curves (such as seeing-to-ring ratios and weighted averages) stay in the companion application.

#### Planetary Pole Orientation and Saturn Ring Aspect (`ephemeris`, `plan`)

*   **`ephemeris`:** Add IAU WGCCRE 2015 (Archinal et al. 2018, CMDA 130:22, Table 1 / NAIF `pck00011.tpc`) north-pole orientation elements for the **seven non-Earth major planets** (`Mercury`, `Venus`, `Mars`, `Jupiter`, `Saturn`, `Uranus`, `Neptune`), including periodic nutation terms (`Neptune` `N = 357.85° + 52.316° T`, `α₀ = 299.36° + 0.70° sin N`, `δ₀ = 43.46° - 0.51° cos N`; `Jupiter` `Ja–Je` terms; and `Mars` Table 1 periodic terms). Expose one unified method `(*Instant).Aspect(target ID, obs Observer) (BodyAspect, error)` matching [`Instant.Astrometric`](../../ephemeris/instant.go#L192) and [`Instant.Apparent`](../../ephemeris/instant.go#L229) (`eph.Geocenter()` or `eph.Site(ctx)`), dispatching pole elements on `target.Body()` (matching [`magnitude/planet.go`](../../magnitude/planet.go#L61-L63)) so both planet-center IDs (`Mercury..Neptune`) and system-barycenter IDs (`MercuryBarycenter..NeptuneBarycenter`, used by `ephemeris.Default()` and `de440s`/`de442`) work identically, and returning `ErrUnsupportedAspectBody` for `Earth`, `EarthMoonBarycenter`, and non-planetary IDs. Evaluate pole orientation at the light-time-retarded emission epoch `t - τ` (`d = (jd1 - 2451545.0) + jd2 - τ`, `T = d / 36525.0` in TDB) to return `BodyAspect{SubObserverLat, SubSolarLat, PolePA angle.Angle, SameHemisphereLit bool, Distance unit.Length}`:
    *   `SubObserverLat`: planetocentric latitude of observer from `-astrometric.Pos`.
    *   `SubSolarLat`: planetocentric latitude of Sun from aberrated sunlight vector at `t - τ` (matching [`plan/libration.go`](../../plan/libration.go#L108)).
    *   `SameHemisphereLit`: `SubObserverLat * SubSolarLat > 0` (false at exact `0°` equatorial/ring-plane crossing).
    *   `PolePA`: north-pole sky position angle in `[0°, 360°)` projected against Earth's true pole of date (`Pnm06a` via `internal/gofaext`, matching [`plan/libration.go`](../../plan/libration.go#L114) and JPL Horizons `NP.ang`).
    *   [`magnitude/planet.go`](../../magnitude/planet.go#L190-L241) intentionally retains its static J2000 Mallama & Hilton (2018) / Skyfield poles so existing planetary-magnitude validation parity is unaffected.
*   **`SaturnRings(t epoch.Time, site *Site, prov eph.Provider) (RingAspect, error)` (`plan`):** Lives beside [`plan.MoonLibration`](../../plan/libration.go#L62); queries `ephemeris.At(prov, t).Aspect(ephemeris.SaturnBarycenter, obs)` (matching `plan.NewSaturn` so `ephemeris.Default()` and `de440s`/`de442` work without planet-center segment errors, using `eph.Geocenter()` when `site == nil`, else `eph.Site(ctx)`) and computes Saturn's outer A-ring (`R = 136,775 km`) apparent axes `MajorAxis = 2 * math.Asin(136775.0 / deltaKm)` and `MinorAxis = MajorAxis * math.Abs(math.Sin(SubEarthLat))`, returning `RingAspect{SubEarthLat, SubSolarLat, PositionAngle angle.Angle, SunlitSide bool, MajorAxis, MinorAxis angle.Angle}`. All seven non-Earth planets are validated against JPL Horizons `ObsSub-LAT`, `SunSub-LAT`, and `NP.ang` (including Saturn's 2025 edge-on ring-plane crossing and unlit dark-face viewing).

### 4. Point-Source Crumey (2014) Visual `SkyDepth` (`optics`, `skybrightness`, `skybrightness/dataset`, `skybrightness/skyplan`)

*   **Pure point-source visual threshold solver (`optics`):** Implements Crumey (2014, *MNRAS* 442, 2600, [doi:10.1093/mnras/stu992](https://doi.org/10.1093/mnras/stu992), [arXiv:1405.4209](https://arxiv.org/abs/1405.4209)):
    *   `VisualSetup` describes one of three configurations with constructors returning `(VisualSetup, error)` validating physical bounds (`0 < transmission <= 1`, `0 <= centralObstruction < 1` as linear secondary-to-primary diameter ratio, positive finite aperture, focal lengths, magnification, and dark-adapted observer pupil diameter `p`, returning `ErrInvalidVisualSetup` on violation):
        *   `NakedEye(pupilDiameter unit.Length)`: binocular (`F_T = 1`, `F_M = 1`, `D = d = p`, `F_t = 1`).
        *   `Binoculars(aperture unit.Length, magnification, transmission float64, pupilDiameter unit.Length)`: binocular (`F_T = 1`, `F_M = 1`, `d = D / M`, `F_t = 1 / transmission`).
        *   `VisualTelescope(t Telescope, e Eyepiece, transmission, centralObstruction float64, pupilDiameter unit.Length)`: monocular (`F_T = √2` per Section 1.6.4 pp. 7–8 and Section 3.2 p. 14; `F_M = 1` because Crumey p. 7 treats scotopic Stiles-Crawford as negligible and rejects Schaefer's formula; validates finite positive `t.Aperture`, `t.FocalLength`, `e.FocalLength`, `pupilDiameter`; `D = t.Aperture`, `M = t.Magnification(e)`, `d = D / M`, effective transmittance `T_eff = transmission * (1 - centralObstruction²)`, `F_t = 1 / T_eff`).
    *   `PointSourceLimitingMagnitude(setup VisualSetup, scotopic, photopic unit.LuminanceCdM2, fieldFactor float64) (VisualThreshold, error)`:
        *   Rejects zero-value/uninitialized `VisualSetup{}` (`ErrInvalidVisualSetup`), `fieldFactor <= 0` or non-finite (`ErrInvalidFieldFactor`), and negative or non-finite `scotopic` or `photopic` (`ErrInvalidLuminance`; `0 cd m⁻²` is valid and hits the dark-light floor). Accompanied by named Crumey (2014) reference constants: `FieldFactorLabThreshold = 1.0` (Blackwell 50% forced-choice baseline, p. 2), `FieldFactorExperienced = 1.4` (experienced dark-sky observer, p. 12), `FieldFactorTypical = 2.0` (Crumey's notional overall observer, p. 12), and `FieldFactorCommonSense = 2.4` (Blackwell & Blackwell 1971 "common-sense seeing", pp. 2 & 12).
        *   **Eyepiece attenuation, Blackwell `2850 K` S/P calibration, and vision regimes (Section 1.3 pp. 3–4, Eqs. 5–6, Eq. 66; CIE 2010):** Computes `δ_min = min(d, p)`, `δ_max = max(d, p)`, and apparent eyepiece luminances `B_phot,a = (δ_min / p)² * (photopic / F_t)` and `B_scot,a = (δ_min / p)² * (scotopic / F_t)` (for `NakedEye`, `B_phot,a == photopic` and `B_scot,a == scotopic`). Classifies `VisionRegime` (`String()` returning `"scotopic"`, `"mesopic"`, `"photopic"`) from `B_phot,a` against CIE 2010 thresholds and maps to Blackwell's `2850 K` equivalent apparent background luminance `B_a` (`ρ_2850 = 1.408`): `RegimeScotopic` (`B_phot,a < 0.005 cd m⁻²`) uses `B_a = B_scot,a / 1.408`; `RegimePhotopic` (`B_phot,a >= 5.0 cd m⁻²`) uses `B_a = B_phot,a`; `RegimeMesopic` (`0.005 <= B_phot,a < 5.0 cd m⁻²`) interpolates linearly in `log10(B_phot,a)` with `w = (log10(B_phot,a) - log10(0.005)) / (log10(5.0) - log10(0.005))` so `B_a = (1 - w)*(B_scot,a / 1.408) + w*B_phot,a`. Target spectrum defaults to sky-matched/achromatic (`Eq. 6`, `C_τ = C`, consistent with `skyplan.Imaging`).
        *   **Blackwell Table 8 smooth hyperbola and zero-background cut-off (Eqs. 28, 34, 66–72):** Clamps `B_c = max(B_a, 1e-5)` (`10⁻⁵ cd m⁻²` retinal "dark light" cut-off, Eqs. 70–71, where the scotopic branch yields `ζ = 1.150 × 10⁻⁹ lx`). Evaluates Crumey's smooth Blackwell Table 8 point-source hyperbola (Eqs. 28, 34): `ΔI_base(B_c) = (sqrt(a₁ B_c^{1/2} + a₂ B_c^{3/4} + a₃ B_c) + a₄ B_c^{1/4} + a₅ B_c^{1/2})²` with `a₁ = 5.949e-8`, `a₂ = -2.389e-7`, `a₃ = 2.459e-7`, `a₄ = 4.120e-4`, `a₅ = -4.225e-4` (continuous across all regimes and matching the scotopic branch Eqs. 26, 32, 53, 68 to `< 0.01 mag`). Computes entrance-pupil threshold illuminance `ΔI = (δ_max / D)² * F_t * F_M * F_T * fieldFactor * ΔI_base(B_c)` (Eq. 68) and `LimitingMag = -2.5 * log10(ΔI / 2.54e-6)` (`Z_V = 2.54e-6 lx`, Cox 1999, p. 3 & Eq. 72).
        *   Returns `VisualThreshold{LimitingMag float64, Regime VisionRegime, AdaptationLuminance unit.LuminanceCdM2, EffectivePupil unit.Length, FieldFactor float64}` (`AdaptationLuminance = B_a` unclamped so callers can detect dark-light cut-off entry `B_a < 1e-5`; `EffectivePupil = δ_min`). Cross-reference [`optics.Telescope.LimitingMagnitude`](../../optics/optics.go#L202-L213) doc comments as the existing empirical dark-sky aperture rule of thumb.
*   **Spectral luminance projection (`skybrightness`) and existing CIE curve loading (`skybrightness/dataset/luminosity`):**
    *   Add `(*skybrightness.Estimate).Luminance(v magnitude.Passband, efficacy float64) (unit.LuminanceCdM2, error)` wrapping [`magnitude.Luminance`](../../magnitude/luminance.go#L44-L80) with `MinPassbandCoverage` (the minimum passband-to-grid wavelength overlap threshold enforced by `magnitude.Luminance`, lines 59–62).
    *   Reuse existing `luminosity.Open(ctx, luminosity.Photopic)` and `luminosity.Open(ctx, luminosity.Scotopic)` directly — no wrapper type in `skybrightness/dataset` is added. `VisualSpec` (`skybrightness/skyplan`) takes `Photopic, Scotopic magnitude.Passband` directly, applies the definitional SI luminous efficacies (`683` and `1700 lm/W`) internally, and validates in `NewVisual` that `Photopic` peaks at a longer wavelength than `Scotopic` (~555 nm vs. ~507 nm) so swapped passbands fail fast with `ErrSpec`.
*   **`Visual` (`skybrightness/skyplan`), sightline extinction, per-instance scene cache, and uniform domain guards:**
    *   `Visual` satisfies [`plan.SkyDepth`](../../plan/skybrightness.go#L36-L44) (`LimitingMagnitudeAt(t, alt, az)`) and exposes `Evaluate(ctx context.Context, t epoch.Time, alt, az angle.Angle) (VisualEstimate, error)` carrying `VisualThreshold` (`optics`) plus the underlying `*skybrightness.Estimate` (`Quality`, `Uncertainty`, `Reproducibility`). Both `LimitingMagnitudeAt` and `Evaluate` (`VisualEstimate.Threshold.LimitingMag`) report the **above-atmosphere** point-source visual limiting magnitude.
    *   **Above-atmosphere sightline extinction:** To match `plan.SkyDepth`'s above-the-atmosphere contract ([`plan/skybrightness.go`](../../plan/skybrightness.go#L40-L42)) and `Imaging`'s `targetTransmission` ([`imaging.go`](../../skybrightness/skyplan/imaging.go#L277-L309)), `Visual` dims the sky-colored spectrum along apparent altitude `alt` via `scene.Atmosphere.ExtinctionToward`, integrates dimmed vs. undimmed radiance weighted by the regime-matched pre-sampled CIE response (`1700 * V′(λ)` in `RegimeScotopic`, `683 * V(λ)` in `RegimePhotopic`, and `(1 - w) * 1700 * V′(λ) + w * 683 * V(λ)` in `RegimeMesopic` using the same `log10(B_phot,a)` weight `w`), and adds `+2.5 * math.Log10(transmitted)` to Crumey's entrance-pupil threshold.
    *   **Non-breaking `skyplan.Sky`, lazy CIE weight cache, single `AirAt` hook, and per-instance 64-entry LRU scene cache:** Keep `skyplan.Sky` ([`imaging.go`](../../skybrightness/skyplan/imaging.go#L36-L49)) unchanged so existing tests ([`depth_test.go`](../../skybrightness/skyplan/depth_test.go#L45-L265)) remain unmodified. `Visual` lazily caches pre-sampled CIE `V(λ)` and `V′(λ)` weights keyed by `est.Grid()` on first evaluation. Both `VisualSpec` and `Spec` expose one optional dynamic hook `AirAt func(epoch.Time) (*atmosphere.Builder, error)` overriding static `Air` (assumed deterministic per TT instant; when `AirAt != nil`, a non-nil `err` such as `ErrForecastNoCoverage` propagates uncached, and `(nil, nil)` forwards `nil` to `Sky.Scene`; when `AirAt == nil`, `spec.Air` is forwarded unmodified, preserving `depth_test.go`'s pointer-identity assertion). `dataset.Sky.Scene` ([`skybrightness/dataset/sky.go`](../../skybrightness/dataset/sky.go#L185)) clones any non-nil `air` via `air.Clone()` before `preset.Transfer` to eliminate concurrent builder mutation. Each `*Visual` and `*Imaging` instance owns its own unexported 64-entry concurrency-safe **LRU** `sceneCache` (`sync.Mutex` + map + doubly linked list, matching [`plan/plan.go`](../../plan/plan.go#L321-L378) — never a package-global cache) keyed by canonical TT Julian Date `(jd1, jd2)` storing `*skybrightness.Scene` together with its cached airless geometric Sun altitude (`eph.Default()` fallback when `scene.Ephemeris == nil`) and never caching errors.
    *   **Uniform domain-limit errors:** Before calling `Sky.Direction`, both `Visual` and `Imaging` enforce two guards wrapping `ErrSkyDomainLimit` (`plan`):
        1.  If cached geometric Sun altitude exceeds `-18°`, return an error wrapping `ErrSkyDomainLimit` (`plan`) and `ErrTwilightDomain` (`skybrightness/skyplan`).
        2.  If any cloud layer in `scene.Atmosphere.Clouds()` has `Fraction > 0`, return an error wrapping `ErrSkyDomainLimit` (`plan`) and `ErrCloudyDomain` (`skybrightness/skyplan`) (per [`docs/ROADMAP.md`](../ROADMAP.md#L473-L482) Limitation B; standalone `CloudySkyglow` evaluation on `skybrightness.Model` remains unaffected).
    *   **Graceful planner degradation:** Inside [`plan.LimitingMagnitudeConstraint`](../../plan/skybrightness.go#L106-L144), errors matching `errors.Is(err, ErrSkyDomainLimit)` degrade to `Unknown: true, Value: 0` in `Check`/`CheckCtx` following the orthogonal `(Boolean, MissingDataPolicy)` rule in §3 and to `(0, false, nil)` in `Merit` (while `ScoreMultiplier` preserves error propagation `return 0, err`). Unexpected technical errors still abort normally.

### 5. Geocentric and Local Lunar Eclipses (`plan`)

*   **Geocentric contact solver:** Extract site-free `LunarEclipseCircumstances{Eclipse EclipseEvent, P1, P4 epoch.Time, U1, U2, U3, U4 *epoch.Time}` (`EclipseEvent` is the existing global eclipse record in [`plan/phases.go`](../../plan/phases.go); guaranteed penumbral contacts `P1`/`P4` are values while optional umbral contacts `U1–U4` are pointers, nil when absent), exposed via `LunarEclipseContacts(w Window, prov eph.Provider) ([]LunarEclipseCircumstances, error)` (matching `LunarEclipses` by greatest eclipse in `w`, solving `penumbral == 0`, `umbral == 0`, and `umbral == 1` over `±4h` brackets around greatest eclipse to `1 s` bisection tolerance using shared [`eclipseGeometry.lunarMagnitudes()`](../../plan/eclipse_geometry.go#L111-L126) under Danjon's `1.01` rule).
*   **Local projection (`LocalLunarEclipses` (`plan`)):**
    *   Signature: `LocalLunarEclipses(site *Site, w Window, prov eph.Provider) ([]LocalLunarEclipse, error)`.
    *   Pads the geocentric `LunarEclipseContacts` query by `±4h` so any eclipse whose `[P1, P4]` overlaps `w` is examined. Inclusion matches `MoonEvents` ([`plan/events.go`](../../plan/events.go#L962-L984)): include every eclipse where the Moon's **topocentric airless `GeometricAltitude + lunarSemiDiameter >= site.RiseSetThreshold()`** at any `1-minute` sample step or contact instant within `[P1, P4] ∩ w` (`site.RiseSetThreshold()` already encodes `-(34′ + horizonDip)`, and topocentric `GeometricAltitude` already includes lunar horizontal parallax — catching mid-eclipse moonrise/moonset and selenelion without double-counting 34′ of refraction).
    *   Defines distinct `LunarEclipseContact{Time epoch.Time, GeometricAltitude, Altitude, Azimuth, HorizonClearance angle.Angle, Visible bool}` (computed with airless and refracted `coord.Context`s; `HorizonClearance = Altitude - site.HorizonAt(Azimuth)` using refracted center `Altitude` matching `plan.Horizon`, `Visible = HorizonClearance >= 0`) and `LocalLunarEclipse{Eclipse EclipseEvent, Visible bool, P1, Maximum, P4 LunarEclipseContact, U1, U2, U3, U4 *LunarEclipseContact}` (keeping solar [`EclipseContact`](../../plan/local_eclipse.go#L48-L67) untouched; top-level `Visible` is true when `Altitude + lunarSemiDiameter >= site.HorizonAt(Azimuth)` at any `1-minute` sample step or contact instant within `[P1, P4] ∩ w`, retaining eclipses above the geometric horizon with `Visible: false` when masked throughout `[P1, P4] ∩ w` by steep terrain).
    *   Validation contract: Danjon `1.01` contact instants are validated against NASA's Five Millennium Canon of Lunar Eclipses; topocentric Alt/Az are validated against USNO, explicitly documenting USNO's Chauvenet `1.02` shadow enlargement rule (30–60 s offset on `U1–U4`, 1–2 min on `P1`/`P4`).

### 6. Reference Examples and Documentation Sync (`examples`, `docs`)

*   **`27_low_moon_twilight` (offline):** Calls `epoch.RegisterModel(epoch.ZeroModel{})` (matching `examples/21_tonight/main.go` so `TestOfflineExamplesRun` sees no `WARN` logs) and reconstructs the 2026-09-26 São Paulo evening low-Moon scene with a surveyed `HorizonProfile`, `HorizonBand(0°, 10°)`, `TargetIllumination`, and `VisibleDuring` over twilight.
*   **`28_meteor_shower_forecast` (network):** Opens `dataset.Spec{Preset: skybrightness.Observatory, Emitters: []skybrightness.GroundEmitter{...}}` (matching `examples/25_sky_brightness_compare/main.go`) plus `luminosity.Open` for photopic/scotopic curves, constructs `Visual` (`skybrightness/skyplan`) with `FieldFactorExperienced` (`optics`), and compares Perseids/Geminids `plan.MeteorShower.ObservedRate` under dark vs. moonlit sky conditions, registered in `README.md` and `examples/network_examples_test.go`.
*   **`29_wcs_pixel_candidates` (network):** Parses a FITS header with `TAN`/SIP WCS centered on Saturn in Cetus on `2026-09-26T03:00:00Z` (RA ~0h55m, Dec +3°), validates `CTYPE` axis order, `RADESYS`, and `DATE-OBS`, calls 1-based [`fits.WCS.PixelToWorld`](../../fits/wcs.go#L445), queries `catalog/gaia` (`remote.GaiaAIP`) `ConeSearch` with proper motion propagated to `DATE-OBS`, matches topocentric astrometric solar-system positions via `Instant.Astrometric(id, eph.Site(ctx))` ([`ephemeris/instant.go`](../../ephemeris/instant.go#L192)) using planetary barycenter IDs (`MercuryBarycenter..NeptuneBarycenter`, `Sun`, `Moon`), handles `resolve.ErrIncomplete`, and rejects uncalibrated headers.
*   **Docs sync:** Update [`docs/ROADMAP.md`](../ROADMAP.md) (item 29 ASCII/CSV horizon tables, item 30, Limitation C) and [`docs/skybrightness.md`](../skybrightness.md) (§16) to match shipped code and new `Forecast` (`atmosphere`) / `plan` weather constraint symbols under `internal/docsguard`.

--------------------------------------------------------------------------------

## Alternatives Considered

### Alternative 1: Freezing All New Companion Primitives Directly on the `v1.0.0` Tag

*   **Pros:** Avoids a burn-in period across minor releases and ships a single milestone release.
*   **Cons:** Locks 25–40 new symbols under Go's `v1.x` compatibility contract before MCP companion integration tests JSON serialization, error mapping, and multi-day performance; any post-1.0 deprecation must survive the entire `v1.x` major cycle ([`CLAUDE.md`](../../CLAUDE.md#L218)).
*   **Reason for Rejection:** Burning in on a pre-1.0 minor release (with later minor releases available for fixes) preserves the simultaneous companion + `v1.0.0` launch without locking un-field-tested structs permanently.

### Alternative 2: Additive `Occurrences []VisibleWindow` on `VisibleObject`, or a Separate `[]VisibleCandidate` Type for `VisibleDuring`

*   **Pros:** Avoids pre-1.0 compile-time field updates on existing `VisibleTonight` callers and examples.
*   **Cons:** Keeping legacy top-level `Peak*`/`ApparentMag`/`RiseTime`/`SetTime` alongside `Occurrences` (as sketched in the earlier [brainstorm RFC](./proactive-companion-primitives.md)) freezes denormalized duplicate fields across `v1.x` and enlarges MCP JSON responses; returning a separate `[]VisibleCandidate` type adds a duplicate discovery struct to `plan` ([#115](https://github.com/TuSKan/astrogo/issues/115)) and prevents shared handling of `VisibleTonight` and `VisibleDuring` results.
*   **Reason for Rejection:** Because `astrogo` is still pre-1.0, replacing `VisibleObject.Windows` with a normalized `[]VisibleWindow` (`BestWindow()`) eliminates duplicate fields permanently before `v1.0.0` (intentionally superseding the brainstorm brief's duplicated top-level `Peak*` fields).

### Alternative 3: Adding `WithWindow(w)` to `plan.VisibleTonight`, or Publishing a Composition Recipe Only

*   **Pros:** Minimal or zero new top-level function names in `plan`.
*   **Cons:** Calling `VisibleTonight` over daytime or multi-day intervals makes the function name contradict its behavior; a composition recipe alone forces every caller to re-implement ~600 lines of unexported candidate gathering, catalog consolidation, observing-group merging, Kepler/SPK fallback, and `ErrIncomplete` aggregation.
*   **Reason for Rejection:** `VisibleDuring` (`plan`) expresses arbitrary-interval discovery directly while keeping `VisibleTonight` as its astronomical-night wrapper.

### Alternative 4: General `plan.Not(Constraint)` Combinator for Upper Bounds

*   **Pros:** One combinator can invert any existing or custom `Constraint` without adding band constructors.
*   **Cons:** Inverting `Pass` turns fail-closed safety `Unknown` outcomes into unsafe passes and turns pass-unverified quality checks into hard rejections; passing built-in constraints leave `Result.Reason` empty, yielding silent failures; `Sun`/`MoonSep`/`MoonIllum` auto-pass exemptions and soft `LimitingMagnitudeConstraint` invert counterintuitively; wrapping sky constraints risks bypassing [`plan/runsky.go`](../../plan/runsky.go#L70-L79) caching.
*   **Reason for Rejection:** Explicit upper bounds (`AltitudeBand`, `HorizonBand` preserving `0°` via explicit presence tracking) express low-horizon and twilight bands with zero three-valued negation hazards.

### Alternative 5: Storing `math.NaN()` in `plan.Result.Value`, or Modeling `Unknown` as a Target Type

*   **Pros:** `math.NaN()` prevents accidental arithmetic on `0`; an `Unknown` target type avoids changing `Result`.
*   **Cons:** `math.NaN()` (and `±math.Inf`) causes Go's `encoding/json` marshaling to error (`json: unsupported value: NaN`) in MCP responses and prints `(value=NaN)` in `Result.String()`; missingness is a property of an evaluation input (missing seeing or photometry on a known planet or DSO), not an astronomical target type.
*   **Reason for Rejection:** Adding `Unknown bool` on `plan.Result` with a strict finite-only `Value` invariant (`Value: 0` when `Unknown == true`) keeps JSON wire payloads valid while making missing data explicit.

### Alternative 6: Propagating Unverified Forecast Hours Inside `plan.ObservableWindows` (`[]Window`)

*   **Pros:** Evaluates weather constraints across the entire multi-day search span in one `ObservableWindows` call.
*   **Cons:** `ObservableWindows` returns `[]Window` with no verification bit, silently merging verified (`0–48h`) and unverified (`48–168h` or interior `> maxGap`) hours and wasting bisection iterations converging to sub-second precision on synthetic forecast-expiry or gap timestamps.
*   **Reason for Rejection:** Splitting astronomical windows against `Forecast.Coverage()` with [`plan.Intersect`](../../plan/window.go#L123) and [`plan.Subtract`](../../plan/window.go#L156) keeps both outer forecast horizons and interior gap boundaries exact without three-valued window bisection.

### Alternative 7: Placing `Forecast`/`Conditions` in Flat `plan`, in a `plan/weather` Subpackage, or Exporting `atmosphere.Optional[T]`

*   **Pros:** Flat `plan` gives scheduling callers one package import; `plan/weather` adds zero symbols to root `plan` or `atmosphere`; `Optional[T]` allows struct-literal construction.
*   **Cons:** Putting meteorological time-series types in flat `plan` adds 15–20 symbols to `plan`'s ~300-symbol surface ([#115](https://github.com/TuSKan/astrogo/issues/115)) and prevents lower-layer `skybrightness/skyplan` from consuming `Forecast` directly; a `plan/weather` subpackage splits built-in constraints across two packages; and exporting a generic `Optional[T]` monad from a physics package contradicts `astrogo`'s `(T, bool)` idiom.
*   **Reason for Rejection:** Splitting by existing layer responsibility — immutable `Forecast`/`Conditions` with idiomatic `(T, bool)` getters in `atmosphere`, observing constraints in `plan` — preserves unidirectional layering, keeps `plan` compact, and matches codebase idioms.

### Alternative 8: Registering a Live Third-Party Weather HTTP Client in `remote`

*   **Pros:** Built-in live forecast fetching from Open-Meteo or similar services without companion glue code.
*   **Cons:** Third-party weather APIs require API keys or rate limits, change JSON schemas over time, and introduce external uptime and compatibility maintenance frozen under `v1.0.0`.
*   **Reason for Rejection:** `astrogo` owns only the offline, deterministic weather data model and constraints; forecast fetching stays in the companion application.

### Alternative 9: Expanding `plan.ScoreConfig` or Shipping Heuristic `[0, 1]` Curves in `plan`

*   **Pros:** Single built-in `Scorer` call or pre-baked `[0, 1]` merit helpers handle companion recommendations without caller scoring code.
*   **Cons:** Subjective preferences ("low scenic Moon", "dinner time", "beginner appeal") conflict directly with automated telescope scheduling ("high altitude, urgent set"), while shipping unreferenced `[0, 1]` curves (such as seeing-to-ring ratios) freezes product heuristics into a scientific library and duplicates `LimitingMagnitudeConstraint`'s logistic ramp.
*   **Reason for Rejection:** `plan` fixes missing-data fallbacks (`LimitingMagnitudeConstraint`'s `Merit` method and `Scorer.Score` error propagation) and wires one optional `Merit` callback through `Scorer`, `Planner`, `(*Scorer).Rank`, and `Scheduler`, leaving product utility curves and weights in the companion app.

### Alternative 10: Exporting Saturn Ring Aspect From `magnitude`, Split `Aspect`/`AspectFromSite` Signatures, or Saturn-Only Pole Tables

*   **Pros:** Reusing private `saturnMag` code in `magnitude` or shipping Saturn-only code requires smaller initial diffs.
*   **Cons:** `magnitude` is strictly photometry and `saturnMag` uses a static J2000 pole without ~80-minute light-time correction; splitting `Aspect` and `AspectFromSite` duplicates `ephemeris.Observer` (`Geocenter()` / `Site(ctx)`); and Saturn-only tables leave Mars, Jupiter, Uranus, and Neptune orientation unserved.
*   **Reason for Rejection:** A single `(*Instant).Aspect(target ID, obs Observer)` dispatching on `target.Body()` across all seven non-Earth major planets (validated against JPL Horizons) paired with `SaturnRings` (`plan`) gives reusable lower-layer orientation, matches `Instant.Astrometric`/`Apparent`, works with `ephemeris.Default()` and `de440s`/`de442`, and preserves [`magnitude/planet.go`](../../magnitude/planet.go#L190-L241) Skyfield parity.

### Alternative 11: Schaefer (1990) / Hecht (1947) SQM-to-NELM Formula for Visual Detectability

*   **Pros:** Compact closed-form formula requiring no CIE luminosity functions or spectral integration.
*   **Cons:** Consumes a single V-band scalar and discards the spectral radiance engine that `skybrightness` was rebuilt to preserve; cannot capture scotopic/photopic color shifts across artificial light spectra.
*   **Reason for Rejection:** Rejected in [`docs/skybrightness.md`](../skybrightness.md#L1651) (§16): contradicts `skybrightness`'s spectral-first architecture; replaced by Crumey (2014).

### Alternative 12: Including Crumey (2014) Extended-Object Surface-Brightness Contrast in `v1.0.0`

*   **Pros:** Covers visual detectability of diffuse galaxies and nebulae alongside point sources in `v1.0.0`.
*   **Cons:** Exceeds [`plan.SkyDepth`](../../plan/skybrightness.go#L36-L44)'s point-source signature and requires target angular profiles, surface-brightness distributions, and optimal-magnification search that `plan.Observable` does not carry uniformly.
*   **Reason for Rejection:** Scoping `v1.0.0` to point-source Crumey (2014) closes [`docs/ROADMAP.md`](../ROADMAP.md#L484-L490) Limitation C and unblocks meteor forecasting without delaying `v1.0.0`; extended-object contrast is deferred to `v1.x`.

### Alternative 13: Empirical Zenith-Only Twilight (Patat et al. 2006) or Blocking `v1.0.0` on Physical Multiple-Scattering Twilight

*   **Pros:** Empirical zenith twilight gives quick numbers between `0°` and `-18°` Sun altitude; full physical twilight solves twilight detectability in `v1.0.0`.
*   **Cons:** Zenith-only broadband fits violate `skybrightness`'s all-sky spectral design; physical spherical-shell multiple-scattering twilight requires vertical ozone/density profiles ([`atmosphere.VerticalProfile`](../../atmosphere/atmosphere.go#L170)) and extensive radiative-transfer implementation and validation, blocking `v1.0.0`.
*   **Reason for Rejection:** `v1.0.0` enforces explicit `-18°` twilight domain refusals across `skyplan` and defers physical spectral twilight to `v1.x`.

### Alternative 14: Bundling Cultural Constellation Stick-Figure Datasets or Pattern Evaluation in `astrogo`

*   **Pros:** Ready-made constellation stick-figure visibility for planetarium-style applications.
*   **Cons:** Stick figures have no IAU standard, carry mixed per-culture licenses, conflict with the no-`go:embed` policy, and anchor/segment visibility reduces to a ~15-line loop over `*plan.Star` + `coord.Context` + `IsObservable`/`SkyDepth` that adds UI DTOs to `plan` ([#115](https://github.com/TuSKan/astrogo/issues/115)).
*   **Reason for Rejection:** Stick-figure datasets, licenses, and anchor/segment visibility evaluation stay in the companion application.

### Alternative 15: Coupling Geocentric Lunar Eclipse Contacts Exclusively Inside `LocalLunarEclipses` (`plan`), or Including Lunar Occultations in `v1.0.0`

*   **Pros:** Fewer exported functions in `plan` for lunar eclipses; adds occultations alongside eclipses in `v1.0.0`.
*   **Cons:** Lunar shadow contacts (`P1`, `U1–U4`, `P4`) are geocentric, so coupling them inside `LocalLunarEclipses` forces global almanac callers to supply a dummy `*Site`; lunar occultations require kernel-ephemeris precision contracts and limb-profile scope already scheduled post-1.0 ([#131](https://github.com/TuSKan/astrogo/issues/131)).
*   **Reason for Rejection:** Factoring geocentric lunar contact solving into `LunarEclipseContacts` with `LocalLunarEclipses` as a thin topocentric projection serves both global almanacs and local observers, while lunar occultations stay post-1.0 per [#131](https://github.com/TuSKan/astrogo/issues/131).

--------------------------------------------------------------------------------

## Risks & Mitigations

*   **Numerical coefficient transcription risk (Crumey 2014 & WGCCRE 2015):** [`docs/skybrightness.md`](../skybrightness.md#L1651) §16 documents three prior transcription errors on piecewise fitted constants, and unvalidated planetary pole tables carry identical risk.
    *   *Mitigation:* Every Crumey (2014) coefficient, zero-point, and optical factor is pinned verbatim from [arXiv:1405.4209](https://arxiv.org/abs/1405.4209) in §4 and cross-checked in `github.com/TuSKan/astrogo/optics/visual_test.go` against four independent worked fixtures from pp. 12, 14–17, and Table 1; all seven non-Earth planetary pole tables in `github.com/TuSKan/astrogo/ephemeris/aspect.go` are validated against JPL Horizons `ObsSub-LAT`, `SunSub-LAT`, and `NP.ang` in `github.com/TuSKan/astrogo/ephemeris/aspect_test.go`.
*   **Multi-day discovery memory/CPU ceilings, data races, and `SkyDepth` cache thrashing:** Sweeping months of windows across hundreds of targets can blow memory on naive context-snapshot caches, race on shared mutable contexts, or burn CPU evaluating millisecond-scale `Sky.Direction` on rejected instants and off-grid bisection probes.
    *   *Mitigation:* `VisibleDuring` pre-warms one seed `*coord.Context` and value-copies it per `parallel.Map` worker (`O(workers)` memory, zero data races), shares chunked frozen `runSky` / `moonPlaces` tables lock-free (computing off-grid misses without map mutation), short-circuits cheap geometric/weather windows ahead of `LimitingMagnitudeConstraint`, checks `ctx.Err()` on every step, and bounds each `skyplan` instance's TT-keyed LRU scene cache at 64 entries.
*   **Forecast coverage gaps, interior holes, and sky-brightness domain limits:** Calling `At(t)` past a 48-hour forecast or inside an interior `> maxGap` hole, or calling `SkyDepth` during twilight (`Sun > -18°`) or cloudy skies (`Fraction > 0`), risks silently treating missing data as pass/fail or aborting entire sweeps.
    *   *Mitigation:* `Forecast.Coverage()` + `plan.Intersect`/`plan.Subtract` split uncovered and gapped spans analytically; safety constraints default fail-closed (`CauseUnknown`) while quality constraints default pass-unverified (`Unverified: true`); and `LimitingMagnitudeConstraint` translates `ErrSkyDomainLimit` into finite `Unknown: true, Value: 0` results.
*   **SPK file-handle leaks and Windows file locks across `VisibleCandidates` reuse:** Horizons small-body and planetary-moon SPKs open OS file descriptors that lock files on Windows if retained across MCP sessions.
    *   *Mitigation:* `GatherVisibleCandidates` stages SPKs into `remote`'s disk cache and closes all handles immediately; `VisibleDuring` validates `(w, magLimit)` against `ErrCandidateEnvelope`, reopens cached SPKs transiently under the gathered interval key, and closes them on return.
*   **Untrusted FITS file / header inputs (`29_wcs_pixel_candidates`):** Per [`CLAUDE.md`](../../CLAUDE.md), `fits` parses user-supplied FITS headers where missing or malformed `CTYPE`/`RADESYS`/`DATE-OBS` keywords can silently shift coordinates.
    *   *Mitigation:* The example validates `CTYPE` axis order, `RADESYS`, `DATE-OBS`, and finite `PixelToWorld` output upfront and explicitly refuses uncalibrated headers.

--------------------------------------------------------------------------------

## Non-Functional Requirements

*   **Performance, Memory, and MCP Token Budget:**
    *   `VisibleDuring` pre-warms one seed `*coord.Context` and value-copies it per `parallel.Map` worker alongside a frozen pre-warmed `runSky` / `moonPlaces` table, avoiding `O(candidates × steps)` ~91 µs `Apco13` recomputations and concurrent races under `parallel.Map`.
    *   Each `Visual` (`skybrightness/skyplan`) and `Imaging` instance owns a bounded 64-entry concurrency-safe per-instant LRU `*skybrightness.Scene` cache keyed by canonical TT Julian Date, and `Visual` caches pre-sampled CIE `V(λ)`/`V′(λ)` weights per `SpectralGrid`.
    *   `GatherVisibleCandidates` / `WithCandidates` decouples external catalog fetches from offline constraint evaluation so multi-turn MCP tweaks do not multiply SIMBAD/SBDB/Horizons traffic, and normalized `VisibleObject.Windows` keeps MCP JSON payloads free of duplicate fields.
    *   Existing allocation contracts in `coord/allocs_test.go`, `epoch/allocs_test.go`, and `atmosphere/allocs_test.go` remain unchanged, and multi-day discovery/evaluation loops check `ctx.Err()` on every step so canceled MCP requests abort on the next sample step.
*   **Security, Privacy, and Network Consent:**
    *   Zero new external dependencies in `go.mod` and zero live weather HTTP providers.
    *   All dataset and catalog network fetches (`remote.CIELuminosity`, `SIMBAD`, `OpenNGC`, `SBDB`, `JPLHorizonsSPK`, `GaiaAIP`) remain gated by `remote.SetPolicy` and `remote.SetOffline`.
    *   `Forecast` (`atmosphere`) defensively clones and validates all inputs at construction (rejecting `NaN`/infinite/out-of-range fields and duplicate timestamps), and immutable `Conditions` returned by value eliminate concurrent mutation races.
*   **Observability and Operational Debuggability:**
    *   Zero telemetry SDK dependencies in `go.mod`; diagnostics pass `ctx` to `logging.InfoContext` / `logging.WarnContext` summaries (`op`, `site`, `duration_ms`, `candidates`, `skipped`, `unverified`, `source`, `err`) so caller-installed `slog.Handler` implementations can attach trace IDs without per-candidate warning logs.
    *   `plan.Result`'s strict finite-only `Value` invariant (`0` when `Unknown == true` or non-numeric) prevents `encoding/json` non-finite float errors when marshaling `Result` and `Evaluation`.
    *   `ScheduledBlock`'s `Unverified` flag and `UnscheduledCause`'s `CauseUnknown` keep fail-closed missing weather sensors distinguishable from confirmed rain/wind closures during unattended operation.
*   **Rollout, Backward Compatibility, and Rollback:**
    *   Eight scoped PRs each ship in the next weekly release after they merge. Burn-in with the companion app starts with the first release that contains all eight, and later minor releases take any breaking adjustments prior to freezing `v1.0.0`. The PRs are sequentially revertible in reverse dependency order (`PR 8` -> `PR 1`) with each PR updating `docs/ROADMAP.md`, `README.md`, and `examples/*_test.go` so `internal/docsguard` passes on every commit.
    *   `type VisibleTonightOption = VisibleOption` preserves existing option signatures; `LimitingMagnitudeConstraint.ScoreMultiplier` keeps returning `(1, nil)` on unmeasured targets alongside the new `Merit` method; `skyplan.Sky` stays backward-compatible; and solar [`EclipseContact`](../../plan/local_eclipse.go#L48-L67) remains untouched beside `LunarEclipseContact`.

--------------------------------------------------------------------------------

## Additional Resources

*   **Primary scientific references:**
    *   Crumey, A. (2014), *Human contrast threshold and astronomical visibility*, MNRAS 442, 2600 ([doi:10.1093/mnras/stu992](https://doi.org/10.1093/mnras/stu992), [arXiv:1405.4209](https://arxiv.org/abs/1405.4209)).
    *   Archinal, B. A., et al. (2018), *Report of the IAU Working Group on Cartographic Coordinates and Rotational Elements: 2015*, CMDA 130:22 (NAIF `pck00011.tpc`).
    *   Espenak, F. & Meeus, J. (2009), *Five Millennium Canon of Lunar Eclipses: −1999 to +3000* (NASA/TP-2009-214172, Danjon 1.01 shadow enlargement).
    *   Merline, W. J. & Howell, S. B. (1995), *A Realistic Model for Point-Sources Imaged on Array Detectors*, Experimental Astronomy 6, 163.
    *   Mallama, A. & Hilton, J. L. (2018), *Computing apparent planetary magnitudes for The Astronomical Almanac*, Astronomy and Computing 25, 10.
    *   Meeus, J., *Astronomical Algorithms* (2nd ed.), ch. 48 (illuminated fraction).
    *   Patat, F., Ugolnikov, O. S., & Postylyakov, O. V. (2006), *UBVRI twilight sky brightness at ESO-Paranal*, A&A 455, 385.
    *   International Meteor Organization (IMO) Meteor Shower Calendar and Rendtel activity profiles.
*   **Repository documents and issues:**
    *   [`CLAUDE.md`](../../CLAUDE.md), [`docs/ROADMAP.md`](../ROADMAP.md), [`docs/skybrightness.md`](../skybrightness.md), and the upstream brainstorm RFC [`docs/designs/proactive-companion-primitives.md`](./proactive-companion-primitives.md).
    *   GitHub issues [#698](https://github.com/TuSKan/astrogo/issues/698) (proactive companion feature request), [#709](https://github.com/TuSKan/astrogo/issues/709) (`astro-recommender` usage and WASM binary-size context), [#131](https://github.com/TuSKan/astrogo/issues/131) (post-1.0 roadmap), and [#115](https://github.com/TuSKan/astrogo/issues/115) (`plan` symbol-surface discipline).

## Future Improvements

*   **Extended-object visual detectability (`v1.x`):** Implement Crumey (2014) extended-source contrast thresholds and optimal-magnification search for diffuse galaxies and nebulae once angular-extent profiles are modeled uniformly on targets.
*   **Physical spectral twilight sky radiance (`v1.x`):** Populate [`atmosphere.VerticalProfile`](../../atmosphere/atmosphere.go#L170) (Rayleigh density, stratospheric ozone, aerosol scale heights) and implement a spherical-shell multiple-scattering `Twilight` component (`skybrightness`) validated against twilight spectrophotometry, lifting the `-18°` Sun-altitude domain guard.
*   **Full cloudy sky-brightness propagation (`v1.x`):** Close [`docs/ROADMAP.md`](../ROADMAP.md#L473-L482) Limitation B across moonlight, starlight, zodiacal light, diffuse galactic light, and airglow so cloudy multi-component totals are physically consistent.
*   **Lunar and planetary occultation prediction (`v1.x`):** Implement topocentric disc-overlap occultation prediction over JPL SPK kernels per [#131](https://github.com/TuSKan/astrogo/issues/131).
*   **Binary PCK orientation kernels (`v1.x`):** Close [`docs/ROADMAP.md`](../ROADMAP.md#L506-L512) Limitation F behind the same `ephemeris` orientation interface introduced for IAU WGCCRE 2015 / NAIF `pck00011` poles.

--------------------------------------------------------------------------------

## Detailed Implementation Plan

All changes are split across eight incremental, buildable PRs, all merged before burn-in starts.

*   **PR 1** and **PR 2** need no other PR.
*   **PR 3** needs PR 2: `VisibleWindow` reports `Unverified` from the `Unknown` field of `Result`.
*   **PR 5** needs PR 1 (it ticks the item 30 boxes PR 1 adds to `docs/ROADMAP.md`, and `internal/docsguard` fails if PR 1 lands after it), PR 2 (`Unknown`, `MissingDataPolicy`, `ErrSkyDomainLimit`), and PR 3 (`VisibleOption`, for `WithAtmosphereAt`).
*   **PR 7** needs PR 2 (`ErrSkyDomainLimit`) and PR 5 (`(*Builder).Clone`).
*   **PR 4**, **PR 6**, and **PR 8** need no other PR's code and can land in any order.

Each PR also adds its own fragment to [`docs/changelog.d`](../changelog.d/README.md), which CI requires and the weekly release is cut from. The file counts below leave the fragments out.

> **Path convention note (`internal/docsguard`):** Existing `(Modify)` files below use repository-relative paths (`plan/visible_tonight.go`), whereas not-yet-created `(Create)` files carry the `github.com/TuSKan/astrogo/` prefix (`github.com/TuSKan/astrogo/atmosphere/forecast.go`) because [`internal/docsguard/repopath_test.go`](../../internal/docsguard/repopath_test.go) (`TestNamedRepositoryFilesExist`) calls `os.Stat` on every bare repo-relative path under `docs/` and skips module-prefixed paths; strip the `github.com/TuSKan/astrogo/` prefix to obtain the target repository path.

### PR Phase Manifest (PR 1 – PR 8)

*   **PR 1 — Docs & Roadmap Sync (2 files):**
    *   *Files:* `docs/ROADMAP.md`, `docs/skybrightness.md`.
    *   *Checkpoint:* `go test ./internal/docsguard/...` and `golangci-lint run`.
*   **PR 2 — JSON-Safe `Unknown` Results (6 files):**
    *   *Files:* `plan/errors.go`, `plan/constraint.go`, `plan/skybrightness.go`, `plan/skybrightness_test.go`, `plan/satellite_shadow_test.go`, `plan/doc.go`.
    *   *Sentinels & key symbols added in PR 2:* `ErrSkyDomainLimit` (`plan/errors.go`); `MissingDataPolicy`, `MissingDefault`, `MissingFailClosed`, `MissingPassUnverified`, and the `Unknown` field of `Result` (`plan/constraint.go`); the `Missing` field of `LimitingMagnitudeConstraint` (`plan/skybrightness.go`).
    *   *Checkpoint:* `go test -race ./plan/...`, full verification gate.
*   **PR 3 — Arbitrary-Interval Discovery, Bounds, `TargetIllumination`, and Example 27 (22 files):**
    *   *Files:* `plan/errors.go`, `plan/constraint.go`, `plan/constraint_more.go`, `plan/visible_tonight.go`, `plan/moons.go`, `plan/runsky.go`, `plan/plan.go`, `plan/observing_groups.go`, `plan/observing_groups_test.go`, `plan/visible_tonight_test.go`, `plan/visible_tonight_extinction_test.go`, `plan/visible_tonight_groups_test.go`, `plan/visible_tonight_internal_test.go`, `plan/visible_tonight_solar_system_test.go`, `plan/predicate_errors_test.go`, `plan/unwired_exports_test.go`, `plan/visible_tonight_network_test.go`, `github.com/TuSKan/astrogo/plan/visible_during_test.go`, `examples/20_whats_visible_tonight/main.go`, `github.com/TuSKan/astrogo/examples/27_low_moon_twilight/main.go`, `plan/doc.go`, `README.md`.
    *   *Sentinels & key symbols added in PR 3:* `ErrInvalidAltitudeBand`, `ErrInvalidHorizonBand`, `ErrInvalidIlluminationRange`, `ErrCandidateEnvelope` (`plan/errors.go`); `AltitudeBand`, `HorizonBand`, `TargetIllumination`, `NewTargetIllumination`, `IlluminationOption`, `WithIlluminationProvider`, `VisibleWindow`, `VisibleOption`, `VisibleTonightOption` alias, `VisibleCandidates`, `GatherVisibleCandidates`, `WithCandidates`, `WithConstraints`, `VisibleDuring`, `BestWindow`.
    *   *Checkpoint:* `go test -race ./plan/...`, `go -C examples test ./...`, full verification gate.
*   **PR 4 — Geocentric & Local Lunar Eclipses (4 files):**
    *   *Files:* `github.com/TuSKan/astrogo/plan/local_lunar_eclipse.go`, `plan/phases.go`, `github.com/TuSKan/astrogo/plan/local_lunar_eclipse_test.go`, `plan/doc.go`.
    *   *Key symbols added in PR 4:* `LunarEclipseCircumstances`, `LunarEclipseContacts`, `LunarEclipseContact`, `LocalLunarEclipse`, `LocalLunarEclipses`.
    *   *Checkpoint:* `go test -tags="integration" ./plan/...`, full verification gate.
*   **PR 5 — Offline `Forecast`, Weather Constraints, and Wired `Scorer` Hook (20 files):**
    *   *Files:* `docs/ROADMAP.md`, `plan/errors.go`, `plan/visible_tonight.go`, `plan/plan.go`, `plan/skybrightness.go`, `plan/skybrightness_test.go`, `plan/satellite_shadow_test.go`, `plan/schedule.go`, `plan/strategy.go`, `plan/strategy_test.go`, `plan/predicate_errors_test.go`, `plan/unscheduled_reason_test.go`, `plan/doc.go`, `github.com/TuSKan/astrogo/plan/weather.go`, `github.com/TuSKan/astrogo/plan/weather_test.go`, `atmosphere/atmosphere.go`, `atmosphere/doc.go`, `github.com/TuSKan/astrogo/atmosphere/forecast.go`, `github.com/TuSKan/astrogo/atmosphere/forecast_test.go`, `github.com/TuSKan/astrogo/atmosphere/main_test.go`.
    *   *Sentinels & key symbols added in PR 5:* `ErrNilForecast`, `ErrInvalidMeritScore` (`plan/errors.go`); `ErrEmptyForecast`, `ErrInvalidForecastMaxGap`, `ErrInvalidConditions`, `ErrForecastNoCoverage` (`atmosphere/atmosphere.go`); `(*Builder).Clone`, `Conditions`, `ConditionOption`, `NewConditions`, `Forecast`, `ForecastLookup`, `NewForecast`, `Wind`, `Precipitation`, `DewMargin`, `CloudCover`, `Seeing`, `WithAtmosphereAt`, `(*Scorer).Rank`.
    *   *Checkpoint:* `go test -race -tags="validation" ./atmosphere/... ./plan/...`, full verification gate.
*   **PR 6 — Planetary Aspect and Saturn's Rings (6 files):**
    *   *Files:* `github.com/TuSKan/astrogo/ephemeris/aspect.go`, `ephemeris/doc.go`, `github.com/TuSKan/astrogo/ephemeris/aspect_test.go`, `github.com/TuSKan/astrogo/plan/saturn_rings.go`, `github.com/TuSKan/astrogo/plan/saturn_rings_test.go`, `plan/doc.go`.
    *   *Sentinels & key symbols added in PR 6:* `ErrUnsupportedAspectBody` (`github.com/TuSKan/astrogo/ephemeris/aspect.go`); `BodyAspect`, `(*Instant).Aspect`, `RingAspect`, `SaturnRings`.
    *   *Checkpoint:* `go test -race -tags="validation" ./ephemeris/... ./plan/...`, full verification gate.
*   **PR 7 — Point-Source Crumey (2014) Visual `SkyDepth`, Scene Cache, Domain Guards, and Example 28 (21 files):**
    *   *Files:* `docs/ROADMAP.md`, `docs/skybrightness.md`, `github.com/TuSKan/astrogo/optics/visual.go`, `optics/optics.go`, `optics/errors.go`, `optics/doc.go`, `github.com/TuSKan/astrogo/optics/visual_test.go`, `skybrightness/estimate.go`, `github.com/TuSKan/astrogo/skybrightness/estimate_test.go`, `skybrightness/dataset/sky.go`, `github.com/TuSKan/astrogo/skybrightness/skyplan/scene_cache.go`, `skybrightness/skyplan/imaging.go`, `skybrightness/skyplan/imaging_test.go`, `github.com/TuSKan/astrogo/skybrightness/skyplan/visual.go`, `skybrightness/skyplan/doc.go`, `github.com/TuSKan/astrogo/skybrightness/skyplan/visual_test.go`, `github.com/TuSKan/astrogo/skybrightness/skyplan/visual_network_test.go`, `github.com/TuSKan/astrogo/examples/28_meteor_shower_forecast/main.go`, `plan/doc.go`, `README.md`, `examples/network_examples_test.go`.
    *   *Sentinels & key symbols added in PR 7:* `ErrInvalidVisualSetup`, `ErrInvalidFieldFactor`, `ErrInvalidLuminance` (`optics/errors.go`); `ErrTwilightDomain`, `ErrCloudyDomain` (`github.com/TuSKan/astrogo/skybrightness/skyplan/scene_cache.go`); `VisionRegime`, `FieldFactorLabThreshold`, `FieldFactorExperienced`, `FieldFactorTypical`, `FieldFactorCommonSense`, `VisualSetup`, `NakedEye`, `Binoculars`, `VisualTelescope`, `VisualThreshold`, `PointSourceLimitingMagnitude`, `(*Estimate).Luminance`, `VisualSpec`, `VisualEstimate`, `Visual`, `NewVisual`.
    *   *Checkpoint:* `go test -race ./optics/... ./skybrightness/...`, `go -C examples test ./...`, full verification gate.
*   **PR 8 — WCS Pixel-to-Candidates Example 29 (3 files):**
    *   *Files:* `github.com/TuSKan/astrogo/examples/29_wcs_pixel_candidates/main.go`, `README.md`, `examples/network_examples_test.go`.
    *   *Checkpoint:* `go -C examples test -tags=network -run TestNetworkExamplesRun ./...`, full verification gate.

### Target Files to Create/Modify

#### 1. `docs/ROADMAP.md` (Modify — PR 1, PR 5 & PR 7)
*   **Type / Scope:** Repository Documentation (checked by `internal/docsguard`)
*   **Rationale:** Align roadmap checkboxes with already-shipped horizon and CIE luminosity code in PR 1, then keep package-qualified symbol checkboxes synchronized with `internal/docsguard` as PR 5 and PR 7 land.
*   **Proposed Changes:** In PR 1, tick `plan.ParseHorizonProfile` (reworded to ASCII/CSV tables, removing JSON) and `plan.Horizon` under item 29, update item 30 unticked checkboxes to list each PR 5 symbol (`Forecast` and `Conditions` in `atmosphere`; `Wind`, `Precipitation`, `DewMargin`, `CloudCover`, and `Seeing` in `plan`) using its package-qualified symbol name matching PR 5's exported declarations for `internal/docsguard/roadmap_test.go`, and update Limitation C to note that `magnitude.Luminance` and `skybrightness/dataset/luminosity` already ship. Tick item 30 symbols in PR 5 and close Limitation C (for point-source visual limiting magnitude, noting extended-object contrast in `v1.x`) in PR 7.

#### 2. `docs/skybrightness.md` (Modify — PR 1 & PR 7)
*   **Type / Scope:** Architecture Documentation
*   **Rationale:** Remove stale statements claiming CIE `V(λ)`/`V′(λ)` and `unit.LuminanceCdM2` producers do not exist, and record Crumey (2014) point-source completion when PR 7 lands.
*   **Proposed Changes:** In PR 1, update §16's "Visual limiting magnitude" row to reflect shipped `remote.CIELuminosity`, `skybrightness/dataset/luminosity`, and `magnitude.Luminance`. In PR 7, mark point-source Crumey (2014) resolved via `PointSourceLimitingMagnitude` (`optics`) and `Visual` (`skybrightness/skyplan`), keeping extended-object contrast listed as `v1.x` work.

#### 3. `plan/errors.go` (Modify — PR 2, PR 3 & PR 5)
*   **Type / Scope:** Go Library (`plan`)
*   **Rationale:** Provide static sentinel errors wrapped with `%w` for invalid constraint bands/ranges, candidate reuse envelope mismatches, nil forecasts, sky-brightness domain refusals, and non-finite custom merit scores.
*   **Proposed Changes:**
    *   In PR 2: Add exported sentinel `ErrSkyDomainLimit`.
    *   In PR 3: Add exported sentinels `ErrInvalidAltitudeBand`, `ErrInvalidHorizonBand`, `ErrInvalidIlluminationRange`, and `ErrCandidateEnvelope`.
    *   In PR 5: Add exported sentinels `ErrNilForecast` and `ErrInvalidMeritScore`.

#### 4. `plan/constraint.go` (Modify — PR 2 & PR 3)
*   **Type / Scope:** Go Library (`plan`)
*   **Rationale:** Add JSON-safe `Unknown` reporting on `Result`, define one uniform `MissingDataPolicy` enum across data-backed constraints, and add upper-bound altitude bands without `Not`.
*   **Proposed Changes:**
    *   In PR 2: Add `Unknown bool` to `Result` and enforce finite-only `Result.Value` (`Value == 0` when `Unknown == true`); update `Result.String()` to render `PASS (unverified): <reason>` and `FAIL (unknown): <reason>` without `(value=...)` when `Unknown == true`; add `MissingDataPolicy` (`MissingDefault = 0`, `MissingFailClosed`, `MissingPassUnverified`) with `String() string` (`"default"`, `"fail-closed"`, `"pass-unverified"`, treating unknown values like `MissingDefault`).
    *   In PR 3: Add unexported `max angle.Angle` and `hasMax bool` fields to `Altitude`; add `AltitudeBand(min, max angle.Angle) (Altitude, error)` rejecting non-finite angles or `min > max` with `ErrInvalidAltitudeBand` while preserving `0°` as a valid upper bound and preserving existing `Altitude{Threshold}` struct literals; enforce `alt <= max` in `Altitude.CheckCtx` when `hasMax` is true.

#### 5. `plan/constraint_more.go` (Modify — PR 3)
*   **Type / Scope:** Go Library (`plan`)
*   **Rationale:** Support bounded horizon bands (`0°–10°` above local skyline) and target-own-phase filtering without misusing `MoonIllum`.
*   **Proposed Changes:**
    *   Add unexported `maxMargin angle.Angle` and `hasMax bool` fields to `Horizon` and `HorizonBand(minMargin, maxMargin angle.Angle) (Horizon, error)` rejecting `minMargin > maxMargin` or non-finite values with `ErrInvalidHorizonBand`; enforce `minMargin <= alt - site.HorizonAt(az) <= maxMargin` in `Horizon.CheckCtx` while preserving `Result.Value = (alt - (site.HorizonAt(az) + Margin)).Degrees()` so `TestHorizonMarginRaisesTheBar` passes unmodified.
    *   Add `TargetIllumination`, `IlluminationOption`, `WithIlluminationProvider(eph.Provider)`, and `NewTargetIllumination(min, max float64, opts ...IlluminationOption) (TargetIllumination, error)` validating `0 <= min <= max <= 1` and non-NaN (`ErrInvalidIlluminationRange`, zero-value `TargetIllumination{}` representing `[0, 0]`); implement `Check` and `CheckCtx` (with `var _ ConstraintCtx = TargetIllumination{}`) computing `k = (1 + cos i)/2` (Meeus ch. 48, `Result.Value` in `[0, 1]`), reading every `MovingBody`'s target state from `mb.Provider()` (fallback `c.provider`/`eph.Default()`) and Sun/Earth states from `c.provider` (`eph.Default()`), returning `0` illumination when `satelliteEclipsed`, and returning `Result{Pass: false, Value: 0, Reason: "target has no reflected phase"}` for `Sun` and non-`MovingBody` fixed targets (`*Star`, `*DeepSkyObject`, `*Constellation`, custom fixed `Observable`s).

#### 6. `plan/visible_tonight.go` (Modify — PR 3 & PR 5)
*   **Type / Scope:** Go Library (`plan`)
*   **Rationale:** Generalize single-night discovery to arbitrary caller windows with normalized per-window peaks, FD-free candidate gathering, concurrency-safe value-copied seed `coord.Context` + frozen `runSky` caching, `ctx` cancellation, and dynamic atmospheres.
*   **Proposed Changes:**
    *   In PR 3: Define `VisibleWindow` (embedding `Window` plus `PeakTime`, `PeakAltitude`, `PeakAzimuth`, `Direction`, `ApparentMag`, `Constellation`, `ConstellationAbbr`, `RiseTime`, `TransitTime`, `SetTime`, `SkyNote`, `Unverified bool`) and normalize `VisibleObject{Target resolve.Target, Windows []VisibleWindow, Members []VisibleObject}` with `BestWindow() (VisibleWindow, bool)` returning `(VisibleWindow{}, false)` on empty `Windows` and otherwise selecting lowest `ApparentMag`, highest `PeakAltitude`, then earliest `PeakTime`.
    *   In PR 3: Rename `VisibleTonightOption` to `VisibleOption` (retaining undeprecated `type VisibleTonightOption = VisibleOption`) and rename internal `visibleTonightConfig` to `visibleConfig`; add FD-free `VisibleCandidates` (`valid bool`, gathered `(Window, magLimit)`, consolidated `[]resolve.Target`, handle-free solar-system and planetary-moon descriptors, gather-time `ErrIncomplete` skips), `GatherVisibleCandidates(ctx, w, brightSources, planetProvider, magLimit, opts...) (VisibleCandidates, error)` (honoring `WithPlanetaryMoons` and `WithSmallBodyKernels`, staging SPKs into `remote` cache under `[w.Start - 24h, w.End + 24h]`, closing all handles immediately), `WithCandidates(VisibleCandidates)` (ignoring `brightSources`, enforcing `ErrCandidateEnvelope` including on zero-value `VisibleCandidates{}`, binding `planetProvider`, transiently reopening cached SPKs via `eph.NewProvider`, closing on return, and merging skips), and `WithConstraints(cs ...Constraint)` (overriding `WithMinAltitude` and `-HorizonDip` when `cs` contains `Altitude` or `Horizon`).
    *   In PR 3: Implement `VisibleDuring(ctx, site, w, brightSources, planetProvider, magLimit, opts...) ([]VisibleObject, error)`: sample `SearchBright`, solar-system bodies, and planetary moons daily across `[w.Start, w.End]` with pre-screen limit `magLimit + 1.0` for `w.Duration() > 24h` (deduplicating via `catalog.Consolidate`); build and pre-warm one seed `*coord.Context` (`siteContext(w.Start, site)`, `SetTime(w.End)`, `SetTime(w.Start)`) before `parallel.Map` and give each worker its own value copy `c := *seedCtx` alongside a frozen pre-warmed `runSky` (chunked over long spans); call `observableWindowsCtx` returning `([]Window, []bool, error)` to populate per-window `Unverified`, `VisibilityEvents(obj, site, w)` partitioned at `EventSet` for per-window `RiseTime`/`TransitTime`/`SetTime`, and per-window peaks/magnitudes (dropping windows with missing photometry or `ApparentMag >= magLimit`); sort `[]VisibleObject` by `BestWindow()`'s `ApparentMag` ascending, `PeakAltitude` descending, `PeakTime` ascending, `Target.Name` ascending; emit one bounded `logging.InfoContext`/`WarnContext` summary; and rewrite `VisibleTonight` to call `NightOf(..., AstronomicalTwilight)` and delegate to `VisibleDuring`.
    *   In PR 5: Add `WithAtmosphereAt(func(epoch.Time) (*atmosphere.Atmosphere, error))` overriding static `WithAtmosphere`.

#### 7. `plan/moons.go` (Modify — PR 3)
*   **Type / Scope:** Go Library (`plan`)
*   **Rationale:** Support multi-day pre-screening and FD-free SPK staging/transient reopening for planetary-moon candidates inside `GatherVisibleCandidates` and `VisibleDuring`.
*   **Proposed Changes:** Refactor `gatherPlanetaryMoons` and `moonCandidates` ([`plan/moons.go`](../../plan/moons.go#L152-L231)) to evaluate moon magnitudes across the multi-day pre-screen instants (single midpoint for `<= 24h`, daily samples with `magLimit + 1.0` for `> 24h`), return handle-free moon candidate descriptors carrying `(name, kernel)` with no live `eph.Provider` pointers retained once staged kernels are closed, and add a helper reopening only the distinct `kernels` needed by surviving moon candidates during `VisibleDuring` (closed on return).

#### 8. `plan/runsky.go` (Modify — PR 3)
*   **Type / Scope:** Go Library (`plan`)
*   **Rationale:** Eliminate concurrent map-write races when `VisibleDuring` shares pre-warmed Sun/Moon sky state across `parallel.Map` workers and off-grid `refineBisect` probes.
*   **Proposed Changes:** Add an unexported `frozen bool` flag and `freeze()` helper on `runSky`: once pre-warmed over the coarse sample grid and frozen before `parallel.Map`, `sunAltitude`, `moonTopocentric`, and `moonIllumination` read hits lock-free and compute off-grid misses without mutating the underlying maps (delegating frozen Moon position lookups to `moonPlaces` in `plan/plan.go`).

#### 9. `plan/plan.go` (Modify — PR 3 & PR 5)
*   **Type / Scope:** Go Library (`plan`)
*   **Rationale:** Support `ctx.Err()` cancellation, lock-free frozen `moonPlaces`, per-window unverified flags, and short-circuiting geometric-before-`SkyDepth` evaluation in PR 3, then add `Evaluation` `Unverified`, `Planner` `Scorer`, `(*Scorer).Rank`, `ScoredTarget` `Unscored`/`Unverified`, and Moon-error propagation in PR 5.
*   **Proposed Changes:**
    *   In PR 3: Add read-only frozen lookup on `moonPlaces` (`plan/plan.go:486-502`) so frozen `runSky` skips map writes on off-grid misses; add internal `observableWindowsCtx(ctx context.Context, obj Observable, start, end epoch.Time, step unit.Duration, site *Site, ctxAt func(epoch.Time) *coord.Context, sky *runSky, constraints ...Constraint) ([]Window, []bool, error)` checking `ctx.Err()` on every step, using a short-circuiting boolean fast path (evaluating cheap geometric/time/weather gates before `LimitingMagnitudeConstraint`, and refining geometric/weather windows before evaluating `LimitingMagnitudeConstraint` within surviving intervals), and returning per-window `unverified` booleans, with public `ObservableWindows` keeping its signature and delegating with `context.Background()`.
    *   In PR 5: Add `Unverified bool` to `Evaluation` (`eval.Observable && anyUnknown`); add optional `Scorer *Scorer` to `Planner`; add optional `Merit func(obj Observable, eval Evaluation, ctx *coord.Context) (score float64, ok bool, err error)` to `Scorer` (returning `ErrInvalidMeritScore` on `NaN`/infinite `score`, `(0, nil)` on `ok == false`, and clamping finite `m` to `[0, 1]` scaled by `90.0 * priority`); add `Unscored bool` and `Unverified bool` to `ScoredTarget` and `(*Scorer).Rank(objs []Observable, t epoch.Time) ([]ScoredTarget, error)` (preserving `s > 0` filtering when `s.Merit == nil`, retaining observable `ok == false` targets with `Score: 0, Unscored: true` ordered after scored targets when `s.Merit != nil`, with `RankObservables` delegating to a default `Scorer`); remove `Scorer.Score`'s silent `moonMerit = 1.0` fallback on Moon lookup error (propagate error).

#### 10. `plan/observing_groups.go` (Modify — PR 3)
*   **Type / Scope:** Go Library (`plan`)
*   **Rationale:** Align unresolved-star grouping and `WithResolution` with the normalized `VisibleObject.Windows` schema and unified `VisibleOption`.
*   **Proposed Changes:** Update `WithResolution` to return `VisibleOption`; update `placedObject` to place each star at `BestWindow().PeakTime`; update `groupRow` to sort members by `BestWindow().ApparentMag`, deep-clone the brightest counted member's `Windows` slice (never mutating `Members[0].Windows` in place), and for each window `rw` in `row.Windows` sum flux `sum(10^(-0.4 * mw.ApparentMag))` across every counted member having an overlapping `VisibleWindow` (`rw.Overlaps(mw)`), writing `-2.5 * math.Log10(flux)` onto `rw.ApparentMag` when more than one counted member overlaps `rw`.

#### 11. `plan/observing_groups_test.go` (Modify — PR 3)
*   **Type / Scope:** Unit Test (`plan`)
*   **Rationale:** Keep observing-group unit tests compiling and verifying combined flux and non-aliasing on the normalized `VisibleObject` struct.
*   **Proposed Changes:** Update `placed` helper literals and assertions from top-level `ApparentMag` to `Windows[0].ApparentMag` / `BestWindow()`, verify multi-window overlapping flux summation, and verify member `Windows` slices are not mutated by grouping.

#### 12. `plan/visible_tonight_test.go` (Modify — PR 3)
*   **Type / Scope:** Unit Test (`plan`)
*   **Rationale:** Update existing `VisibleTonight` unit tests to read per-window circumstances from `VisibleObject.Windows` / `BestWindow()`.
*   **Proposed Changes:** Migrate assertions from removed top-level `VisibleObject` fields (`PeakTime`, `PeakAltitude`, `PeakAzimuth`, `Direction`, `ApparentMag`, `Constellation`, `RiseTime`, `TransitTime`, `SetTime`, `SkyNote`) onto `vo.Windows[0]` / `vo.BestWindow()`.

#### 13. `plan/visible_tonight_extinction_test.go` (Modify — PR 3)
*   **Type / Scope:** Unit Test (`plan`)
*   **Rationale:** Migrate V-band extinction test helper `dimming` to read `ApparentMag` and `PeakAltitude` from `BestWindow()`.
*   **Proposed Changes:** Update `dimming` and `siriusTonight` assertions to use `VisibleObject.BestWindow()`.

#### 14. `plan/visible_tonight_groups_test.go` (Modify — PR 3)
*   **Type / Scope:** Unit Test (`plan`)
*   **Rationale:** Migrate observing-group integration assertions to read combined magnitude from `BestWindow()`.
*   **Proposed Changes:** Update group row assertions on `VisibleObject.Windows` / `BestWindow()`.

#### 15. `plan/visible_tonight_internal_test.go` (Modify — PR 3)
*   **Type / Scope:** Internal Unit Test (`plan`)
*   **Rationale:** Keep internal candidate-gathering tests aligned with the renamed `visibleConfig` struct.
*   **Proposed Changes:** Update the three `visibleTonightConfig` references at lines 135, 157, and 212 to `visibleConfig` and keep `candidateFromTarget` / `gatherCandidates` call sites compiling.

#### 16. `plan/visible_tonight_network_test.go` (Modify — PR 3)
*   **Type / Scope:** Network Test (`plan`)
*   **Rationale:** Keep live-network `VisibleTonight` checks aligned with normalized `VisibleObject`.
*   **Proposed Changes:** Update field reads on `VisibleObject` rows to `BestWindow()`.

#### 17. `github.com/TuSKan/astrogo/plan/visible_during_test.go` (Create — PR 3)
*   **Type / Scope:** Unit Test (`plan`)
*   **Rationale:** Cover all new discovery, multi-window, constraint-band, FD-free candidate reuse, cancellation, concurrency, and target-illumination behaviors offline.
*   **Proposed Changes:**
    *   **Multi-window & twilight discovery:** Twilight/daytime `VisibleDuring` without `ErrNoTwilight`; midnight-crossing and multi-day spans returning distinct `VisibleWindow` peaks, per-window `Unverified` isolation (Night 1 clear, Night 2 unverified, using a stub `SkyDepth` that returns `ErrSkyDomainLimit` on Night 2), `BestWindow()` tie-breaking, deterministic top-level `[]VisibleObject` sorting, and daily `SearchBright` + moving-body pre-screening finding a waxing Moon or comet faint at `mid`.
    *   **Options & FD-free candidate reuse:** `WithConstraints` overriding `WithMinAltitude` and `-HorizonDip`; `GatherVisibleCandidates` / `WithCandidates` running repeated turns offline with zero provider calls, ignoring `brightSources`, and rejecting zero-value `VisibleCandidates{}` or wider `(w, magLimit)` with `ErrCandidateEnvelope`.
    *   **Concurrency, cancellation & fast paths:** Goroutine-local seed `coord.Context` + frozen `runSky` / `moonPlaces` under `-race`; canceled `ctx` aborting `observableWindowsCtx` on the next sample step; short-circuiting avoiding `SkyDepth` calls on rejected instants.
    *   **Bounds & target illumination:** `AltitudeBand` (including `max == 0°` and `min > max`), `HorizonBand` (including `Result.Value` backward compatibility), and `TargetIllumination` (`Moon`, `Venus`, `*Asteroid`/`*Comet` single-body provider, sunlit vs. eclipsed `*Satellite`, `*Star`, `Sun`, invalid bounds).

#### 18. `examples/20_whats_visible_tonight/main.go` (Modify — PR 3)
*   **Type / Scope:** Runnable Example (`examples`)
*   **Rationale:** Keep existing example compiling and displaying peak circumstances under the normalized `VisibleObject` schema.
*   **Proposed Changes:** Update `printVisibleTonightTable` to read `w, ok := obj.BestWindow()` for peak time, altitude, azimuth, direction, magnitude, constellation, rise/set, and sky note.

#### 19. `github.com/TuSKan/astrogo/examples/27_low_moon_twilight/main.go` (Create — PR 3)
*   **Type / Scope:** Offline Runnable Example (`examples`)
*   **Rationale:** Fulfill issue #698's twilight low-Moon acceptance scenario offline in unoccupied slot `27` (`examples/26_exoplanet` occupies slot `26`).
*   **Proposed Changes:** Call `epoch.RegisterModel(epoch.ZeroModel{})` (matching `examples/21_tonight/main.go` so `TestOfflineExamplesRun` sees zero `WARN` logs), and reconstruct the 2026-09-26 São Paulo evening scene (`17:45–19:30` local time) with a surveyed `HorizonProfile`, `HorizonBand(0°, 10°)`, `NewTargetIllumination(0.95, 1.0)`, `Sun` twilight ceiling, and `VisibleDuring`, printing every qualifying window, peak altitude/azimuth, illumination, and angular diameter.

#### 20. `github.com/TuSKan/astrogo/plan/local_lunar_eclipse.go` (Create — PR 4)
*   **Type / Scope:** Go Library (`plan`)
*   **Rationale:** Expose site-free geocentric lunar eclipse contact instants (`P1`, `U1–U4`, `P4`) and observer-specific horizon visibility without altering solar `EclipseContact`.
*   **Proposed Changes:**
    *   **Geocentric types & solver:** Define `LunarEclipseCircumstances{Eclipse EclipseEvent, P1, P4 epoch.Time, U1, U2, U3, U4 *epoch.Time}` and `LunarEclipseContacts(w Window, prov eph.Provider) ([]LunarEclipseCircumstances, error)` (greatest eclipse in `w`, solving `penumbral == 0`, `umbral == 0`, `umbral == 1` over `±4h` brackets to `1 s` bisection tolerance via `eclipseGeometry.lunarMagnitudes()` under Danjon's `1.01` rule).
    *   **Local types:** Define `LunarEclipseContact{Time epoch.Time, GeometricAltitude, Altitude, Azimuth, HorizonClearance angle.Angle, Visible bool}` (computed with airless and refracted `coord.Context`s; `HorizonClearance = Altitude - site.HorizonAt(Azimuth)`, `Visible = HorizonClearance >= 0`) and `LocalLunarEclipse{Eclipse EclipseEvent, Visible bool, P1, Maximum, P4 LunarEclipseContact, U1, U2, U3, U4 *LunarEclipseContact}`.
    *   **Local inclusion & visibility (`LocalLunarEclipses(site *Site, w Window, prov eph.Provider) ([]LocalLunarEclipse, error)`):** Pad geocentric `LunarEclipseContacts` by `±4h`; include eclipses where `[P1, P4] ∩ w` is non-empty and topocentric airless `GeometricAltitude + lunarSemiDiameter >= site.RiseSetThreshold()` at any `1-minute` step or contact instant in `[P1, P4] ∩ w` (matching `MoonEvents`); set top-level `Visible` true when refracted `Altitude + lunarSemiDiameter >= site.HorizonAt(Azimuth)` at any `1-minute` step or contact instant in `[P1, P4] ∩ w`.

#### 21. `plan/phases.go` (Modify — PR 4)
*   **Type / Scope:** Go Library (`plan`)
*   **Rationale:** Share geocentric lunar eclipse discovery between `LunarEclipses` and `LunarEclipseContacts` with zero duplicated Danjon shadow code.
*   **Proposed Changes:** Extract an internal helper reused by both `LunarEclipses` and `LunarEclipseContacts`, and cross-reference `LunarEclipseContacts` and `LocalLunarEclipses` in `LunarEclipses` doc comments.

#### 22. `github.com/TuSKan/astrogo/plan/local_lunar_eclipse_test.go` (Create — PR 4)
*   **Type / Scope:** Unit & Integration Test (`plan`)
*   **Rationale:** Verify contact presence, `[P1, P4]` overlap, partial-horizon visibility, terrain clearance, and external accuracy against NASA Canon and USNO.
*   **Proposed Changes:** Add untagged offline tests covering total, partial, and penumbral eclipses (`nil` non-occurring `U1–U4`), `[P1, P4]` window-boundary overlap, mid-eclipse moonrise/moonset (maximum below horizon, partial contacts visible), selenelion airless `GeometricAltitude + lunarSemiDiameter >= RiseSetThreshold()` without double-counted refraction, `Site.HorizonProfile` masking (`Visible: false` when masked throughout `[P1, P4] ∩ w`), and `encoding/json` marshaling; add `integration`-tagged validation tests checking Danjon `1.01` contact times against NASA's Five Millennium Canon and topocentric Alt/Az against USNO (documenting Chauvenet `1.02` 30–60 s umbral / 1–2 min penumbral contact offset).

#### 23. `github.com/TuSKan/astrogo/atmosphere/forecast.go` (Create — PR 5)
*   **Type / Scope:** Go Library (`atmosphere`)
*   **Rationale:** Provide an immutable, cadence-agnostic offline meteorological time series with idiomatic `(T, bool)` presence getters, analytic coverage intervals, explicit JSON schema, and direct `*Builder`/`*Atmosphere` projection.
*   **Proposed Changes:**
    *   **Immutable `Conditions`:** Unexported fields + presence flags, `Time() epoch.Time`, single constructor `NewConditions(t epoch.Time, opts ...ConditionOption) (Conditions, error)` validating finite `t` and option bounds (`ErrInvalidConditions`), exact 11 options (`WithWindSpeed`, `WithWindGust`, `WithPrecipitation`, `WithDewPoint`, `WithSeeing`, `WithPressure`, `WithTemperature`, `WithHumidity`, `WithCloudFraction`, `WithCloudOpticalDepth`, `WithAOD550`), matching `(val T, ok bool)` getters, and `MarshalJSON`/`UnmarshalJSON` encoding absent fields as `null` under snake-case keys (`time`, `wind_speed_mps`, `wind_gust_mps`, `precipitation`, `dew_point_k`, `seeing_arcsec`, `pressure_hpa`, `temperature_k`, `humidity`, `cloud_fraction`, `cloud_optical_depth`, `aod550`) with full range validation on unmarshal.
    *   **`Forecast` & lookup:** Define `ForecastLookup{Source SourceRef, IssueAt time.Time, LeadTime time.Duration, SampleTime epoch.Time, Interpolated bool}` (`LeadTime = t.ToGo().Sub(prov.IssueAt)` when `!prov.IssueAt.IsZero()`, else `prov.LeadTime`) and `NewForecast(samples []Conditions, prov Provenance, maxGap time.Duration) (*Forecast, error)` rejecting empty slices, `maxGap < 0`, duplicate timestamps, and invalid values; expose `Span()`, `Coverage() [][2]epoch.Time`, `Provenance()`, and `At(t)` with linear scalar interpolation within `maxGap` and conservative mixed-bracket `Precipitation`.
    *   **`BuilderAt` & `AtmosphereAt`:** Return `ErrForecastNoCoverage` on `At(t)` miss; clone `base` (or `NewBuilder()` if nil); overlay only present `(Pressure, Temperature, Humidity)` preserving unprovided `b.s.surface` fields; overlay `AOD550` requiring `b.s.aerosol.ReferenceWavelength > 0` (setting `OpticalDepth = aod550`, `ReferenceWavelength = 550`, preserving `AngstromExp`/`SingleScatteringAlbedo`/`Asymmetry`/`ScaleHeight`); call `Clear()` on `CloudFraction == 0`; require `len(b.s.clouds) == 1` template layer when `CloudFraction > 0` or `CloudOpticalDepth` is present (else `ErrInvalidConditions`) and update its `Fraction` / `OpticalDepth`; stamp `Provenance`; and delegate `AtmosphereAt(t, base)` to `BuilderAt(t, base).Build()`.

#### 24. `atmosphere/atmosphere.go` (Modify — PR 5)
*   **Type / Scope:** Go Library (`atmosphere`)
*   **Rationale:** Add defensive `(*Builder).Clone()` and export static validation sentinels for `Forecast` beside `ErrAtmosphereBuilder`.
*   **Proposed Changes:** Add `(*Builder).Clone() *Builder` copying `b.s`, `b.s.clouds`, and `b.errs`; add `ErrEmptyForecast`, `ErrInvalidForecastMaxGap`, `ErrInvalidConditions`, and `ErrForecastNoCoverage`.

#### 25. `atmosphere/doc.go` (Modify — PR 5)
*   **Type / Scope:** Package Documentation (`atmosphere`)
*   **Rationale:** Document the new meteorological time-series types and `Builder.Clone` / `BuilderAt` / `AtmosphereAt`.
*   **Proposed Changes:** Add concise documentation for `Forecast`, `Conditions`, `Coverage`, `BuilderAt`, and `AtmosphereAt`.

#### 26. `github.com/TuSKan/astrogo/atmosphere/forecast_test.go` (Create — PR 5)
*   **Type / Scope:** Unit Test (`atmosphere`)
*   **Rationale:** Verify immutability, zero-value vs. missing fidelity, gap cutoffs, `Coverage()`, JSON round-trips, and `*Builder`/`*Atmosphere` bridging.
*   **Proposed Changes:** Test `NewConditions` and `(T, bool)` getters (`0.0`/`false` vs. absent, snake-case JSON value vs. `null` and invalid-range `UnmarshalJSON` rejection), `NewForecast` validation (`NaN`, duplicate timestamps, negative `maxGap`/wind/AOD, `Seeing <= 0`, `Humidity`/`CloudFraction` outside `[0, 1]`, single-sample span), `Coverage()` splitting interior `> maxGap` gaps, `ForecastLookup.LeadTime`, linear interpolation, mixed-bracket `Precipitation`, `BuilderAt`/`AtmosphereAt` (`base == nil`, partial surface preservation, `ErrForecastNoCoverage`, `CloudFraction == 0` -> `Clear()`, single-layer vs. 0/multi-layer cloud rejection, `AOD550` overlay, `Builder.Clone()` non-aliasing), and concurrent reads under `-race`.

#### 27. `github.com/TuSKan/astrogo/ephemeris/aspect.go` (Create — PR 6)
*   **Type / Scope:** Go Library (`ephemeris`)
*   **Rationale:** Provide reusable, light-time-corrected IAU WGCCRE 2015 / NAIF `pck00011` planetary pole-aspect geometry at the ephemeris layer matching `Instant.Astrometric`/`Apparent` and working with both planet centers and system barycenters.
*   **Proposed Changes:** Add exported sentinel `ErrUnsupportedAspectBody`; add IAU WGCCRE 2015 (Archinal et al. 2018, CMDA 130:22, Table 1 / NAIF `pck00011.tpc`) pole elements for the seven non-Earth major planets (`Mercury`, `Venus`, `Mars`, `Jupiter`, `Saturn`, `Uranus`, `Neptune`, including Neptune's `N` term, Jupiter's `Ja–Je` terms, and Mars's Table 1 series); define `BodyAspect{SubObserverLat, SubSolarLat, PolePA angle.Angle, SameHemisphereLit bool, Distance unit.Length}` and unified `(*Instant).Aspect(target ID, obs Observer) (BodyAspect, error)` dispatching on `target.Body()` (accepting both planet centers and system barycenters, returning `ErrUnsupportedAspectBody` for `Earth`, `EarthMoonBarycenter`, and non-planetary IDs), solving light-time-retarded states at `t - τ` (TDB), planetocentric `SubObserverLat`, aberrated planetocentric `SubSolarLat`, `SameHemisphereLit = SubObserverLat * SubSolarLat > 0`, and `PolePA` in `[0°, 360°)` relative to Earth's `Pnm06a` true pole of date.

#### 28. `ephemeris/doc.go` (Modify — PR 6)
*   **Type / Scope:** Package Documentation (`ephemeris`)
*   **Rationale:** Document planetary aspect geometry and its IAU WGCCRE 2015 / NAIF `pck00011` reference.
*   **Proposed Changes:** Document `BodyAspect`, `(*Instant).Aspect`, and `ErrUnsupportedAspectBody`.

#### 29. `github.com/TuSKan/astrogo/ephemeris/aspect_test.go` (Create — PR 6)
*   **Type / Scope:** Unit & Validation Test (`ephemeris`)
*   **Rationale:** Validate all seven non-Earth planets' light-time-corrected sub-observer/sub-solar latitudes and pole PA against JPL Horizons across both barycenter and center IDs.
*   **Proposed Changes:** Add untagged unit tests on IAU pole vectors, `target.Body()` barycenter vs. center dispatch, `SameHemisphereLit` sign changes and `0°` boundary, and `ErrUnsupportedAspectBody` (including `Earth` and `EarthMoonBarycenter`), plus `validation`-tagged comparison tests against JPL Horizons `ObsSub-LAT`, `SunSub-LAT`, and `NP.ang` covering all seven non-Earth planets (`Mercury`, `Venus`, `Mars`, `Jupiter`, `Saturn`, `Uranus`, `Neptune`), including Saturn's 2025 ring-plane crossing and unlit dark-face viewing.

#### 30. `github.com/TuSKan/astrogo/plan/saturn_rings.go` (Create — PR 6)
*   **Type / Scope:** Go Library (`plan`)
*   **Rationale:** Provide a direct apparent-ring-size sibling to `plan.MoonLibration` and `plan.AngularDiameter`.
*   **Proposed Changes:** Define `RingAspect{SubEarthLat, SubSolarLat, PositionAngle angle.Angle, SunlitSide bool, MajorAxis, MinorAxis angle.Angle}` and `SaturnRings(t epoch.Time, site *Site, prov eph.Provider) (RingAspect, error)` calling `ephemeris.At(prov, t).Aspect(ephemeris.SaturnBarycenter, obs)` (matching `plan.NewSaturn` so `ephemeris.Default()` and `de440s`/`de442` work without planet-center segment errors) and computing `MajorAxis = 2 * math.Asin(136775.0 / deltaKm)` and `MinorAxis = MajorAxis * math.Abs(math.Sin(SubEarthLat))`.

#### 31. `github.com/TuSKan/astrogo/plan/saturn_rings_test.go` (Create — PR 6)
*   **Type / Scope:** Unit Test (`plan`)
*   **Rationale:** Verify apparent ring axes, sunlit vs. unlit face flag, and geocentric/topocentric handling.
*   **Proposed Changes:** Test open-ring vs. 2025 edge-on epochs (`MinorAxis` shrinking near zero), dark-side viewing (`SunlitSide == false`), nil-site geocentric vs. site-topocentric parity, and nil-provider (`ephemeris.Default()`) fallback.

#### 32. `github.com/TuSKan/astrogo/plan/weather.go` (Create — PR 5)
*   **Type / Scope:** Go Library (`plan`)
*   **Rationale:** Provide deterministic offline operational safety and observing-quality constraints over `*atmosphere.Forecast`.
*   **Proposed Changes:** Implement `Wind{Forecast, Max unit.Velocity, CheckGusts bool, Missing}` (requiring `WindSpeed`, plus `WindGust` when `CheckGusts == true`, setting `Value = max(WindSpeed.MetersPerSec(), WindGust.MetersPerSec())` when checking gusts), `Precipitation{Forecast, Missing}`, `DewMargin{Forecast, MinDeltaK float64, Missing}`, `CloudCover{Forecast, Max unit.CloudFraction, Missing}`, and `Seeing{Forecast, Max angle.Angle, Missing}` with compile-time `ConstraintCtx` assertions, `ErrNilForecast` checks, fail-closed safety defaults (`Wind`, `Precipitation`, `DewMargin`), pass-unverified quality defaults (`CloudCover`, `Seeing`), exact comparison operators (`<=` / `>=`) and `Result.Value` units, and `ForecastLookup` provenance embedded in `Result.Reason`.

#### 33. `plan/skybrightness.go` (Modify — PR 2 & PR 5)
*   **Type / Scope:** Go Library (`plan`)
*   **Rationale:** Eliminate all three `±Inf` JSON marshaling failures in `LimitingMagnitudeConstraint`, translate `ErrSkyDomainLimit` orthogonally with `(Boolean, MissingDataPolicy)`, and expose `(score, ok, err)` via `Merit` without breaking `ScoreMultiplier`.
*   **Proposed Changes:**
    *   **Field & check order (PR 2):** Add `Missing MissingDataPolicy` to `LimitingMagnitudeConstraint` and enforce deterministic evaluation precedence: (1) `altaz.Alt() <= 0` -> `Result{Pass: !c.Boolean, Unknown: false, Value: 0, Reason: "target is below the horizon"}`; (2) `satelliteEclipsed` -> `Result{Pass: !c.Boolean, Unknown: false, Value: 0, Reason: "the target sends no light to detect"}`; (3) missing target photometry -> orthogonal `(Boolean, MissingDataPolicy)` `Unknown: true, Value: 0`; (4) `Sky.LimitingMagnitudeAt` -> `errors.Is(err, ErrSkyDomainLimit)` yields orthogonal `(Boolean, MissingDataPolicy)` `Unknown: true, Value: 0`, other errors propagate, else finite `margin = limMag - required`.
    *   **`ScoreMultiplier` compatibility (PR 2):** Keep `ScoreMultiplier` returning `(1, nil)` on unmeasured targets, `(0, nil)` on below-horizon/eclipsed targets, and propagating `ErrSkyDomainLimit` (`return 0, err`).
    *   **`Merit` method (PR 5):** Add `Merit(obj Observable, ctx *coord.Context) (score float64, ok bool, err error)` returning `(0, false, nil)` on missing photometry or `ErrSkyDomainLimit` and `(0, true, nil)` on below-horizon/eclipsed targets.

#### 34. `plan/skybrightness_test.go` (Modify — PR 2 & PR 5)
*   **Type / Scope:** Unit Test (`plan`)
*   **Rationale:** Verify JSON-safe finite `Result.Value` across all paths, check precedence, orthogonal `(Boolean, MissingDataPolicy)` behavior, `ErrSkyDomainLimit` degradation, and `Merit` vs. backward-compatible `ScoreMultiplier`.
*   **Proposed Changes:**
    *   In PR 2: Update assertions for below-horizon + unmeasured precedence (`Unknown: false, Value: 0`), missing photometry (`Unknown: true, Value: 0`), `ErrSkyDomainLimit` across all `(Boolean, Missing)` combinations, `ScoreMultiplier` staying `(1, nil)` on unmeasured targets and propagating `ErrSkyDomainLimit`, and `encoding/json.Marshal` round-trips confirming zero `NaN`/`±Inf` errors.
    *   In PR 5: Assert `Merit` returns `(0, false, nil)` on unmeasured targets and on `ErrSkyDomainLimit`, where `ScoreMultiplier` returns `(1, nil)` and the error.

#### 35. `plan/satellite_shadow_test.go` (Modify — PR 2 & PR 5)
*   **Type / Scope:** Unit Test (`plan`)
*   **Rationale:** Verify eclipsed-satellite `LimitingMagnitudeConstraint` results remain `Unknown: false` with finite `Value: 0`.
*   **Proposed Changes:**
    *   In PR 2: Assert an eclipsed satellite returns `Pass: false, Unknown: false, Value: 0` under `Boolean: true`, marshals to JSON without error, and yields `(0, nil)` from `ScoreMultiplier`.
    *   In PR 5: Assert it yields `(0, true, nil)` from `Merit`.

#### 36. `plan/schedule.go` (Modify — PR 5)
*   **Type / Scope:** Go Library (`plan`)
*   **Rationale:** Propagate unverified passes onto scheduled blocks, distinguish fail-closed missing data from confirmed bad weather on unscheduled blocks, and wire `Planner` `Scorer` into `GreedyStrategy` and `PriorityStrategy`.
*   **Proposed Changes:** Add `Unverified bool` to `ScheduledBlock`; add `CauseUnknown` to `UnscheduledCause` (`String()` returning `"unknown data"`); update `firstFailure` to return `(idx int, res Result, unverified bool, err error)` and `unscheduledTally` to track confirmed vs. `Unknown` rejections per constraint (reporting `CauseUnknown` when `Unknown` rejections exceed confirmed rejections on the winning constraint); propagate `(float64, error)` from `scoreBlockPlacement` in `GreedyStrategy` and `PriorityStrategy`.

#### 37. `plan/strategy.go` (Modify — PR 5)
*   **Type / Scope:** Go Library (`plan`)
*   **Rationale:** Wire `Planner` `Scorer` safely without mutating it, propagate scoring errors out of `scoreBlockPlacement`, and preserve `ScheduledBlock.Unverified` across `SwapOptimizedStrategy` swaps and gap insertions.
*   **Proposed Changes:** Update `scoreBlockPlacement` to shallow-copy `sc := *planner.Scorer` when non-nil (defaulting nil `sc.Site` to `planner.Site` and nil `sc.Constraints` to `planner.Constraints`, never mutating `planner.Scorer`), return `(float64, error)` instead of silently falling back to `block.Priority`, and update `checkConstraintsInterval` to return `(ok, unverified bool, err error)` propagated into `ScheduledBlock.Unverified` in `swapPass` and `insertPass`.

#### 38. `plan/unscheduled_reason_test.go` (Modify — PR 5)
*   **Type / Scope:** Unit Test (`plan`)
*   **Rationale:** Cover `CauseUnknown` and `ScheduledBlock.Unverified` across `GreedyStrategy`, `PriorityStrategy`, and `SwapOptimizedStrategy`.
*   **Proposed Changes:** Add test cases verifying missing fail-closed safety weather yields `CauseUnknown` (distinct from confirmed high wind -> `CauseConstraint`), tie-breaking between confirmed and `Unknown` rejections, and pass-unverified quality weather setting `ScheduledBlock.Unverified = true` including after `SwapOptimizedStrategy` swaps/insertions.

#### 39. `github.com/TuSKan/astrogo/plan/weather_test.go` (Create — PR 5)
*   **Type / Scope:** Unit Test (`plan`)
*   **Rationale:** Exercise weather constraints, `Forecast.Coverage()` + `Intersect`/`Subtract` splitting, `Planner` `Scorer` / `(*Scorer).Rank` custom `Merit` callbacks, `Unscored` ordering, and JSON marshaling.
*   **Proposed Changes:** Test all five weather constraints (including `Wind` gust `Result.Value` and missing-speed behavior) under all three `MissingDataPolicy` modes and `ErrNilForecast`; 48h-forecast with interior 3-hour gap inside 7-day search via `Coverage()` + `Intersect`/`Subtract`; caller-composed `Scorer` `Merit` inside `(*Scorer).Rank` (verifying `Unscored: true` targets stay ordered after scored targets, `ErrInvalidMeritScore` on `NaN`, and unchanged `s > 0` behavior when `Merit == nil`) and `SwapOptimizedStrategy` (verifying non-mutation of `planner.Scorer` and error propagation); and `encoding/json.Marshal` round-trips across every `Result` and `Evaluation` state.

#### 40. `github.com/TuSKan/astrogo/optics/visual.go` (Create — PR 7)
*   **Type / Scope:** Go Library (`optics`)
*   **Rationale:** Implement pure, zero-I/O point-source Crumey (2014, *MNRAS* 442, 2600, `arXiv:1405.4209`) visual limiting magnitude calculations and visual optical setups.
*   **Proposed Changes:**
    *   **Regime & constants:** Define `VisionRegime` (`RegimeScotopic`, `RegimeMesopic`, `RegimePhotopic`, implementing `String() string`) and named Crumey (2014) field-factor constants (`FieldFactorLabThreshold = 1.0`, `FieldFactorExperienced = 1.4`, `FieldFactorTypical = 2.0`, `FieldFactorCommonSense = 2.4`).
    *   **`VisualSetup` constructors:** Implement `NakedEye`, `Binoculars` (`F_T = 1`), and `VisualTelescope` (`F_T = √2`, `F_M = 1`, linear diameter `centralObstruction` giving `T_eff = transmission * (1 - o²)`, validating finite positive `t.Aperture`, `t.FocalLength`, `e.FocalLength`, `pupilDiameter`, `0 < transmission <= 1`, `0 <= centralObstruction < 1` with `ErrInvalidVisualSetup`).
    *   **Solver (`PointSourceLimitingMagnitude`):** Validate initialized `VisualSetup` (`ErrInvalidVisualSetup`), finite positive `fieldFactor` (`ErrInvalidFieldFactor`), and non-negative finite `scotopic`/`photopic` (`ErrInvalidLuminance`); compute apparent eyepiece luminances `B_phot,a` and `B_scot,a` (Eq. 66), classify `VisionRegime` from `B_phot,a` (`0.005`/`5.0 cd m⁻²`), map via `ρ_2850 = 1.408` (Eqs. 5–6) to unclamped `B_a` (stored in `VisualThreshold.AdaptationLuminance`), clamp `B_c = max(B_a, 1e-5)` (Eqs. 70–71), evaluate Blackwell Table 8 hyperbola Eqs. 28 & 34 (`a₁ = 5.949e-8`, `a₂ = -2.389e-7`, `a₃ = 2.459e-7`, `a₄ = 4.120e-4`, `a₅ = -4.225e-4`), apply Eq. 68 and `Z_V = 2.54e-6 lx` (Eq. 72), and return `VisualThreshold{LimitingMag, Regime, AdaptationLuminance, EffectivePupil, FieldFactor}`.

#### 41. `optics/optics.go` (Modify — PR 7)
*   **Type / Scope:** Go Library (`optics`)
*   **Rationale:** Prevent confusion between the existing empirical aperture formula and the new Crumey visual model.
*   **Proposed Changes:** Cross-reference `PointSourceLimitingMagnitude` and `Visual` (`skybrightness/skyplan`) in `Telescope.LimitingMagnitude()`'s doc comment, identifying it as an empirical dark-sky aperture rule of thumb.

#### 42. `optics/errors.go` (Modify — PR 7)
*   **Type / Scope:** Go Library (`optics`)
*   **Rationale:** Export static validation sentinels for visual setup, observer field factor, and luminance inputs.
*   **Proposed Changes:** Add `ErrInvalidVisualSetup`, `ErrInvalidFieldFactor`, and `ErrInvalidLuminance`.

#### 43. `optics/doc.go` (Modify — PR 7)
*   **Type / Scope:** Package Documentation (`optics`)
*   **Rationale:** Document `VisualSetup` and `PointSourceLimitingMagnitude` in package docs.
*   **Proposed Changes:** Add a brief overview of Crumey (2014) point-source visual threshold calculations beside existing optical arithmetic.

#### 44. `github.com/TuSKan/astrogo/optics/visual_test.go` (Create — PR 7)
*   **Type / Scope:** Unit Test (`optics`)
*   **Rationale:** Independently validate Crumey (2014) equations against the paper's published worked examples and Table 1 to prevent transcription errors.
*   **Proposed Changes:** Add four primary-source validation tests:
    1.  Naked eye at `B = 2.0e-4 cd m⁻²` (`B_scot = 1.408 * 2.0e-4`, `µ_sky = 21.83 mag arcsec⁻²`, p. 12): `F = 1.0 -> 6.93`, `F = 1.4 -> 6.57`, `F = 2.0 -> 6.18`, `F = 2.4 -> 5.98 mag` (`±0.02 mag`).
    2.  Table 1 (p. 19) naked-eye magnitude penalty `m_0(22.00) - m_0(µ_sky)`: `21.50 -> 0.20`, `21.00 -> 0.40`, `20.50 -> 0.59`, `20.00 -> 0.77`, `19.50 -> 0.93`, `19.25 -> 1.01 mag` (`±0.02 mag`).
    3.  `100 mm` telescope cut-off (`D = 0.10 m`, `p = 7 mm`, `T_eff = 0.75`, `F_T = √2`, `F = 2.0`, `M = 200`, `B = 2.0e-4 cd m⁻²`, `B_scot = 1.408 * 2.0e-4`, Eq. 73 & Fig. 13 pp. 14–15): `m_cut = 12.70 mag` (`±0.03 mag`).
    4.  William Herschel `18.7-inch` front-view reflector (`D = 0.475 m`, `p = 5.08 mm`, `T_eff = 0.638`, `B = 2.0e-4 cd m⁻²`, `F = 2.36`, pp. 16–17): `M = 157 -> 15.66`, `M = 240 -> 16.08`, `M >= 328 -> 16.39 mag` (`±0.05 mag`).
    Plus tests for monocular `√2` vs. binocular parity, exit-pupil clipping (`d > p`), `centralObstruction` `1 - o²` scaling, S/P shift, mesopic continuity across `0.005` and `5.0 cd m⁻²`, zero-luminance floor (`0 cd m⁻²`), monotonicity, and invalid-input sentinels (`ErrInvalidVisualSetup`, `ErrInvalidFieldFactor`, `ErrInvalidLuminance`).

#### 45. `skybrightness/estimate.go` (Modify — PR 7)
*   **Type / Scope:** Go Library (`skybrightness`)
*   **Rationale:** Expose luminance projection directly on `Estimate` beside `SurfaceBrightness`, `PhotonRate`, and `ElectronRate` while keeping `skybrightness` zero-I/O.
*   **Proposed Changes:** Add `(*Estimate).Luminance(v magnitude.Passband, efficacy float64) (unit.LuminanceCdM2, error)` calling `magnitude.Luminance` with `MinPassbandCoverage`.

#### 46. `github.com/TuSKan/astrogo/skybrightness/estimate_test.go` (Create — PR 7)
*   **Type / Scope:** Unit Test (`skybrightness`)
*   **Rationale:** Test `Estimate.Luminance` photopic vs. scotopic scaling and coverage validation without network I/O.
*   **Proposed Changes:** Verify photopic (`683 lm/W`) vs. scotopic (`1700 lm/W`) luminance projections over synthetic flat and monochromatic spectra, reject insufficient passband coverage, and confirm `skybrightness/importgraph_test.go` passes.

#### 47. `skybrightness/dataset/sky.go` (Modify — PR 7)
*   **Type / Scope:** Go Library (`skybrightness/dataset`)
*   **Rationale:** Eliminate concurrent in-place mutation of a caller's shared `*atmosphere.Builder` inside `(*Sky).Scene` while preserving `depth_test.go`'s pointer-identity contract in `skyplan`.
*   **Proposed Changes:** Clone any non-nil `air` via `air.Clone()` before calling `s.preset.Transfer(air)` in `(*Sky).Scene`.

#### 48. `github.com/TuSKan/astrogo/skybrightness/skyplan/scene_cache.go` (Create — PR 7)
*   **Type / Scope:** Go Library (`skybrightness/skyplan`)
*   **Rationale:** Eliminate per-call `*skybrightness.Scene` rebuilding (preserving pointer-keyed component caches) and centralize twilight/cloudy domain guards across both `Visual` and `Imaging`.
*   **Proposed Changes:** Implement an unexported **per-instance** 64-entry concurrency-safe **LRU** `sceneCache` struct (`sync.Mutex` + map + doubly linked list, owned separately by each `*Visual` and `*Imaging`) keyed by canonical TT Julian Date `(jd1, jd2)` storing `*skybrightness.Scene` and cached airless geometric Sun altitude (`eph.Default()` fallback when `scene.Ephemeris == nil`), optional `AirAt func(epoch.Time) (*atmosphere.Builder, error)` resolution (deterministic per TT instant; non-nil errors propagate uncached; `(nil, nil)` forwards `nil`; when `AirAt == nil`, static `Air` is forwarded unmodified), and upfront domain validation before `Sky.Direction` returning `ErrTwilightDomain` (when geometric Sun altitude `> -18°`) and `ErrCloudyDomain` (when any layer in `scene.Atmosphere.Clouds()` has `Fraction > 0`), both wrapping `ErrSkyDomainLimit` (`plan`).

#### 49. `skybrightness/skyplan/imaging.go` (Modify — PR 7)
*   **Type / Scope:** Go Library (`skybrightness/skyplan`)
*   **Rationale:** Align `Imaging` with `Visual` on per-instant scene caching, dynamic `AirAt` support, and uniform twilight/cloudy domain refusals without changing `skyplan.Sky`.
*   **Proposed Changes:** Add optional `AirAt func(epoch.Time) (*atmosphere.Builder, error)` to `Spec` (overriding `Air`), wire `Imaging.LimitingMagnitudeAt` through its per-instance 64-entry LRU `sceneCache` and upfront domain-limit checks, and preserve `var _ plan.SkyDepth = (*Imaging)(nil)`.

#### 50. `skybrightness/skyplan/imaging_test.go` (Modify — PR 7)
*   **Type / Scope:** Unit Test (`skybrightness/skyplan`)
*   **Rationale:** Verify scene-cache hits, per-instance isolation, `AirAt` precedence, and twilight/cloudy domain refusals on `Imaging`.
*   **Proposed Changes:** Add tests asserting `Sky.Scene` is called once per unique TT instant across multiple directions (and across differing `epoch.Time` locations), separate `Imaging` instances do not share cache entries, `AirAt` overrides static `Air` and never caches errors, and `ErrTwilightDomain` (`Sun > -18°`) and `ErrCloudyDomain` (`Fraction > 0`, while `Clear()` passes) both match `errors.Is` against `ErrSkyDomainLimit` (`plan`).

#### 51. `github.com/TuSKan/astrogo/skybrightness/skyplan/visual.go` (Create — PR 7)
*   **Type / Scope:** Go Library (`skybrightness/skyplan`)
*   **Rationale:** Implement point-source Crumey (2014) visual `plan.SkyDepth` with zero I/O, lazy grid-keyed CIE weights, above-atmosphere sightline extinction, and diagnostic metadata carrying `Quality`, `Uncertainty`, and `Reproducibility` from `*skybrightness.Estimate`.
*   **Proposed Changes:**
    *   **Types & constructor:** Define `VisualSpec` (`Sky`, `Site`, `Air`, optional `AirAt`, `Photopic` & `Scotopic magnitude.Passband`, `Setup optics.VisualSetup`, explicit `FieldFactor float64`), `VisualEstimate{Threshold optics.VisualThreshold, Estimate *skybrightness.Estimate}`, `Visual` (`var _ plan.SkyDepth = (*Visual)(nil)`), and `NewVisual(VisualSpec) (*Visual, error)` validating spec fields and verifying `Photopic` peak wavelength exceeds `Scotopic` peak wavelength.
    *   **Evaluation & above-atmosphere extinction:** Implement `Evaluate(ctx, t, alt, az) (VisualEstimate, error)` and `LimitingMagnitudeAt(t, alt, az)` returning matching above-atmosphere magnitudes (adding `+2.5 * math.Log10(transmitted)` from `ExtinctionToward` weighted by sky spectrum and regime-matched pre-sampled CIE weights: `1700 * V′(λ)` in `RegimeScotopic`, `683 * V(λ)` in `RegimePhotopic`, `(1 - w) * 1700 * V′(λ) + w * 683 * V(λ)` in `RegimeMesopic`).
    *   **Caching & domain guards:** Use `Visual`'s per-instance 64-entry LRU `sceneCache`, upfront `ErrTwilightDomain` / `ErrCloudyDomain` checks, and lazy grid-keyed CIE weight caching per `est.Grid()`.

#### 52. `skybrightness/skyplan/doc.go` (Modify — PR 7)
*   **Type / Scope:** Package Documentation (`skybrightness/skyplan`)
*   **Rationale:** Document `Visual`, `VisualSpec`, `VisualEstimate`, `AirAt`, and uniform twilight/cloudy domain guards alongside `Imaging`.
*   **Proposed Changes:** Update package overview to describe both imaging and point-source visual `plan.SkyDepth` models.

#### 53. `github.com/TuSKan/astrogo/skybrightness/skyplan/visual_test.go` (Create — PR 7)
*   **Type / Scope:** Unit Test (`skybrightness/skyplan`)
*   **Rationale:** Test `Visual` offline against `newLocalSky` from [`skybrightness/skyplan/depth_test.go`](../../skybrightness/skyplan/depth_test.go) without downloading 145 MB of datasets.
*   **Proposed Changes:** Verify validation errors (`NewVisual`, including swapped photopic/scotopic passbands), naked-eye vs. binocular vs. monocular telescopic limiting magnitudes, above-atmosphere sightline atmospheric extinction (confirming `LimitingMagnitudeAt == Evaluate(...).Threshold.LimitingMag` across scotopic/mesopic/photopic regimes), per-instance LRU scene caching and lazy grid-keyed CIE weights, `ErrTwilightDomain` and `ErrCloudyDomain` propagation into `plan.LimitingMagnitudeConstraint` (`Unknown: true, Value: 0`), and `Evaluate` provenance preservation.

#### 54. `github.com/TuSKan/astrogo/skybrightness/skyplan/visual_network_test.go` (Create — PR 7)
*   **Type / Scope:** Network Integration Test (`skybrightness/skyplan`, `//go:build network`)
*   **Rationale:** Confirm `dataset.Open` + `luminosity.Open` + `Visual` (`skybrightness/skyplan`) + `plan.LimitingMagnitudeConstraint` run end to end against real sky models (dark Paranal zenith vs. moonlit sky).
*   **Proposed Changes:** Add a `network`-tagged test with connectivity pre-checks verifying Paranal moonless naked-eye visual limiting magnitude lands in expected dark-sky bounds (6.2–7.1 mag for `FieldFactorExperienced`) and is at least `0.5 mag` lower under full Moon.

#### 55. `github.com/TuSKan/astrogo/examples/28_meteor_shower_forecast/main.go` (Create — PR 7)
*   **Type / Scope:** Network Runnable Example (`examples`)
*   **Rationale:** Restore the meteor-shower forecast example in unoccupied slot `28` (since `examples/21_tonight` owns `21`, `examples/26_exoplanet` owns `26`, and PR 3 adds `27_low_moon_twilight`) composing Crumey visual `SkyDepth` with `plan.MeteorShower.ObservedRate`.
*   **Proposed Changes:** Open `dataset.Spec{Preset: skybrightness.Observatory, Emitters: []skybrightness.GroundEmitter{...}}` (matching `examples/25_sky_brightness_compare/main.go`) and load photopic/scotopic passbands via `luminosity.Open`, construct `Visual` (`skybrightness/skyplan`) for a naked-eye observer with `FieldFactorExperienced` (`optics`), and compare Perseids/Geminids `ObservedRate` under dark vs. moonlit sky conditions.

#### 56. `github.com/TuSKan/astrogo/examples/29_wcs_pixel_candidates/main.go` (Create — PR 8)
*   **Type / Scope:** Network Runnable Example (`examples`)
*   **Rationale:** Demonstrate calibrated pixel-to-candidate identification in unoccupied slot `29` without introducing blind plate solving or extra library APIs.
*   **Proposed Changes:** Parse a synthetic FITS header with `TAN`/SIP WCS centered on Saturn in Cetus on `2026-09-26T03:00:00Z` (RA ~0h55m, Dec +3°), validate `CTYPE` axis order, `RADESYS`, and `DATE-OBS`, transform a 1-based pixel `(x, y)` via `fits.WCS.PixelToWorld`, query `catalog/gaia` (`remote.GaiaAIP`) `ConeSearch` propagating proper motion to `DATE-OBS`, evaluate topocentric astrometric solar-system positions via `Instant.Astrometric(id, eph.Site(ctx))` using planetary barycenter IDs (`MercuryBarycenter..NeptuneBarycenter`, `Sun`, `Moon`), rank candidates within caller-supplied angular tolerance, handle `resolve.ErrIncomplete`, and demonstrate explicit error rejection on an uncalibrated header.

#### 57. `plan/doc.go` (Modify — PR 2 through PR 7)
*   **Type / Scope:** Package Documentation (`plan`)
*   **Rationale:** Keep `plan`'s pkg.go.dev table-of-contents map complete as new capabilities land.
*   **Proposed Changes:**
    *   In PR 2–PR 6, each with the PR that adds it: Document `VisibleDuring`, `VisibleWindow`, `GatherVisibleCandidates`, `AltitudeBand`, `HorizonBand`, `TargetIllumination`, `LunarEclipseContacts`, `LocalLunarEclipses`, `SaturnRings`, weather constraints (`Wind`, `Precipitation`, `DewMargin`, `CloudCover`, `Seeing`), `MissingDataPolicy`, `Result`'s `Unknown` field, and `Scorer`'s `Merit` / `Rank` workflow under their respective `#` headings.
    *   In PR 7: Cross-reference `Visual` (`skybrightness/skyplan`) alongside `Imaging` under the `# Sky brightness` (`SkyDepth`) heading.
    *   Do **not** include `#NN` issue citations in any exported Go doc comment (`TestExportedDocsCiteNoIssues`, [`CLAUDE.md`](../../CLAUDE.md#L217)).

#### 58. `README.md` (Modify — PR 3, PR 7 & PR 8)
*   **Type / Scope:** Repository Documentation (checked by `examples/network_examples_test.go` and `examples/offline_examples_test.go`)
*   **Rationale:** Register the three new examples so CI's bidirectional README-to-examples guards pass.
*   **Proposed Changes:** Add rows to the examples table for `27_low_moon_twilight` (`Network: none`), `28_meteor_shower_forecast`, and `29_wcs_pixel_candidates`.

#### 59. `examples/network_examples_test.go` (Modify — PR 7 & PR 8)
*   **Type / Scope:** CI Guard Test (`examples`)
*   **Rationale:** Satisfy `TestNetworkExamplesAreListed` and `TestEveryAPIServiceHasAControl` for the two new network examples.
*   **Proposed Changes:** Add `28_meteor_shower_forecast` (`GaiaStarMap`, `SFDDustMap`, `CALSPEC`, `CIELuminosity`, `IERSFinals2000A`, matching `25_sky_brightness_compare` plus `CIELuminosity`) and `29_wcs_pixel_candidates` (`GaiaAIP`, `IERSFinals2000A`) to `networkExamples`; `29_wcs_pixel_candidates` reuses the existing `controls[remote.GaiaAIP]` entry ([`examples/network_examples_test.go`](../../examples/network_examples_test.go#L52-L54)) unchanged.

#### 60. `plan/visible_tonight_solar_system_test.go` (Modify — PR 3)
*   **Type / Scope:** Internal Unit Test (`plan`)
*   **Rationale:** Keep the planetary-moon tests compiling once `moonCandidates` takes several pre-screen instants and returns descriptors.
*   **Proposed Changes:** Update the three `moonCandidates` calls to the new signature, keeping their assertions.

#### 61. `plan/predicate_errors_test.go` (Modify — PR 3 & PR 5)
*   **Type / Scope:** Internal Unit Test (`plan`)
*   **Rationale:** Keep the predicate-error tests compiling after the config rename and the `checkConstraintsInterval` signature change.
*   **Proposed Changes:**
    *   In PR 3: Rename `visibleTonightConfig` to `visibleConfig`.
    *   In PR 5: Read `(ok, unverified, err)` from `checkConstraintsInterval`.

#### 62. `plan/unwired_exports_test.go` (Modify — PR 3)
*   **Type / Scope:** Internal Unit Test (`plan`)
*   **Rationale:** Keep the option tests compiling after the config rename.
*   **Proposed Changes:** Rename both `visibleTonightConfig` references to `visibleConfig`.

#### 63. `plan/strategy_test.go` (Modify — PR 5)
*   **Type / Scope:** Internal Unit Test (`plan`)
*   **Rationale:** Keep the scoring test compiling once `scoreBlockPlacement` returns an error.
*   **Proposed Changes:** Read `(score, err)` from `scoreBlockPlacement` and fail the test on a non-nil `err`.

#### 64. `github.com/TuSKan/astrogo/atmosphere/main_test.go` (Create — PR 5)
*   **Type / Scope:** Test Setup (`atmosphere`)
*   **Rationale:** `Forecast` makes `atmosphere` import `epoch`, which links `remote`, so `TestUntaggedTestsRunOffline` (`internal/docsguard`) requires the package's tests to run offline.
*   **Proposed Changes:** Add a `TestMain` that calls `os.Exit(remotetest.Run(m.Run))`, as [`coord/main_test.go`](../../coord/main_test.go) does.

### Verification Plan

Every PR must pass both the root module and separate `examples/` module verification gates prior to merge (on Linux CI, macOS ARM64, and Windows):

*   **Compilation, Module Hygiene & Formatting:**
    *   `go mod tidy` and `go -C examples mod tidy` (must produce zero diffs in `go.mod` / `go.sum` and zero new external dependencies).
    *   `gofmt -l .` (must return empty output).
*   **Offline Unit, Race, Layering, JSON & Allocation Gate:**
    *   `go test ./...` — untagged root packages pass offline (packages linking `remote` run under `internal/remotetest.Run` per [`CLAUDE.md`](../../CLAUDE.md#L31), excluding `ephemeris/jpl`, `jpl/lsk`, and `jpl/spk`), covering `skybrightness/importgraph_test.go`, `coord/allocs_test.go`, `epoch/allocs_test.go`, `atmosphere/allocs_test.go`, `internal/docsguard`, Crumey (2014) worked-example validation tests in `optics`, and untagged `encoding/json` marshaling safety across tested `plan.Result` and `plan.Evaluation` paths (zero `NaN`/`±Inf` errors).
    *   `go -C examples test ./...` — verifies `examples/offline_examples_test.go` (`27_low_moon_twilight` AST check and zero non-IERS `WARN` logs), `TestNetworkExamplesAreListed`, and `TestEveryAPIServiceHasAControl`.
    *   `go test -race -short -count=1 ./...` — zero data races across goroutine-local seed `coord.Context` copies + frozen `runSky`/`moonPlaces` in `VisibleDuring`, `Forecast` (`atmosphere`) concurrent reads, `dataset.Sky.Scene` builder cloning, and `skyplan`'s per-instance 64-entry LRU scene cache.
*   **Full Scientific & Live-Network Gate (Mandatory per `CLAUDE.md`):**
    *   `go test -tags="integration,network,validation" ./...` — validates:
        *   NASA Five Millennium Canon lunar eclipse contacts (`P1`, `U1–U4`, `P4`, Danjon `1.01`) and USNO topocentric lunar Alt/Az;
        *   JPL Horizons `ObsSub-LAT`, `SunSub-LAT`, and `NP.ang` for all seven non-Earth major planets (`Mercury`, `Venus`, `Mars`, `Jupiter`, `Saturn`, `Uranus`, `Neptune`, including Saturn's 2025 ring-plane crossing);
        *   live Paranal dark vs. moonlit `Visual` (`skybrightness/skyplan`).
    *   `go -C examples test -tags=network ./...` — executes `TestNetworkExamplesRun` for `28_meteor_shower_forecast` and `29_wcs_pixel_candidates`.
*   **Static Analysis & Linting:**
    *   `golangci-lint run` (golangci-lint v2 `default: all`, must pass with `0 issues.`).
