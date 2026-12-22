# Sky Brightness — Design

**Status:** Phase 0 (spectral foundation) and Phase 1 (atmospheric scattering) implemented. Phases 2–8 planned.

This document is the single source of truth for *why* the package is shaped the way it is,
and for the scientific provenance of everything it computes. Package doc comments explain
how to use a type; this explains the decisions behind it, so a maintainer does not have to
re-derive them from source.

The authoritative requirement is the implementation specification supplied by the project
owner. Where this document and that specification disagree, the specification wins.

---

## 1. Scope and the question this answers

The module predicts the spectral radiance of the night sky an instrument will actually see:

```
L_λ(λ, direction, observer, time, atmosphere)      W·m⁻²·sr⁻¹·nm⁻¹
```

for arbitrary terrestrial sites, arbitrary viewing directions, point or all-sky queries,
under clear and cloudy skies, with uncertainty and provenance attached to every result.

It exists to answer one operational question:

> Given this place, time, direction, atmosphere, cloud field, surrounding artificial-light
> environment and observing instrument, what spectral sky background will this instrument
> see, and how uncertain is that prediction?

Applications: observation scheduling, exposure-time estimation, instrument background
prediction, site characterization, and light-pollution impact studies.

### What this is not

This is explicitly *not* the conventional architecture of

```
KS91 moonlight + constant dark-sky value + Bortle/VIIRS-derived zenith brightness
```

Every element of that is prohibited in production: a constant dark sky, KS91 as the
production Moon, Bortle class as physics, VIIRS radiance read as sky brightness,
geographic averaging in place of propagation, a universal cloud multiplier, and a single
extinction coefficient. Those approximations may exist only as separately named, documented
legacy or fast modes, and must never silently back the production model.

---

## 2. Scientific baseline

| Contribution | Model adopted | Primary reference | Status |
| :--- | :--- | :--- | :--- |
| Artificial, clear sky | Semi-analytic two-parameter all-sky | Kocifaj, Bará & Falchi (2022), MNRAS Lett. 513, L25; arXiv 2203.09322 | **In hand** |
| Artificial, cloudy sky | All-sky model spanning full cloud range | Kocifaj, Falchi & Kundracik (2025), PNAS 122(44) e2508001122 | **In hand** |
| Spectral/directional architecture | Per-pixel wavelength-dependent NSB | Roellinghoff, Spencer & Funk (2025), A&A; arXiv 2505.12895 | **In hand** |
| Lunar spectral reflectance | ROLO disk-equivalent albedo, model 311g | Kieffer & Stone (2005), AJ 129, 2887 | **In hand** |
| Lunar atmospheric scattering | Revised simplified scattering (RSS) | Winkler (2022), MNRAS 514, 208; doi:10.1093/mnras/stac1387 | **In hand** |
| Moonlight framework | Spectral moonlight model | Jones et al. (2013), A&A 560, A91 | **In hand** |
| Natural sky | GAMBONS | Masana et al. (2021), MNRAS 501, 5443; arXiv 2101.01500 and arXiv 2408.17371 | Open access |
| Sky model / airglow | ESO SkyCalc | Noll et al. (2012), A&A 543, A92 | Open access |

Reference PDFs are **not** committed to the repository (copyright). Equations and
coefficients are transcribed here and into source comments with full citation, which is
normal scientific practice; the papers themselves are obtained by the reader.

### The rule that governs every component

A component whose primary source cannot be obtained confidently is **not implemented**. It
becomes an entry in §16 stating what is blocked and what would unblock it. No coefficient
is ever invented, tuned, or inferred from a secondary summary to make a phase look
finished. This is what separates this module from a plausible-looking one.

---

## 3. Package placement — nothing is segmented

Capability that belongs to an existing astrogo package is added *to that package*. The
module does not grow a private copy of atmospheric physics or photometry.

| Capability | Home | Rationale |
| :--- | :--- | :--- |
| Rayleigh and aerosol scattering, molecular absorption, transmission, vertical profiles, spherical airmass, cloud optical properties | `atmosphere` | Already owns `Atmosphere`, `Aerosol`, `CloudLayer`, `CloudPhase`, `VerticalProfile`, `Airmass`. A weather or seeing constraint needs the same physics. |
| Passbands, response curves, AB/Vega/ST systems, surface brightness | `magnitude` | Already owns photometric conversion (`GaiaGToJohnsonV`, `StarApparent`). |
| Throughput, detector QE/PDE, collecting area, pixel solid angle, photon and electron rates | `optics` | Already owns `Telescope`, `Eyepiece`, `Sensor`. One `Sensor` definition then serves both optical arithmetic and background rates. |
| Spectral quantity types, the shared wavelength axis | `unit` | `SpectralRadiance`, `WavelengthNM`, `SpectralGrid` and friends. Must sit below both `magnitude` and `skybrightness`. |
| Physical constants | `constants` | `PhotonEnergyJ`, `ToPhoton`/`ToEnergy`, `ArcsecondSquaredToSteradian`, `SI2019`. |
| Geometry, Sun/Moon, time scales | `coord`, `ephemeris`, `epoch` | No astronomy is re-implemented here. |
| Dataset acquisition | `remote` | Bucket/key layer, every download logged and asked of the download policy. |

**`skybrightness` therefore owns only radiance transport**: `Scene`, `Component`, `Model`,
`Query`, `Estimate`, uncertainty, quality, provenance, and all-sky operations. Files, not
subpackages. The single exception will be `skybrightness/dataset/...`, the only tier
permitted I/O.

A concrete payoff: Winkler (2022) and Kocifaj et al. (2022) independently adopt the **same**
Henyey–Greenstein aerosol phase function over a theoretical Rayleigh base. Under this rule
that becomes one implementation in `atmosphere` shared by the Moon and artificial
components, rather than two that can silently diverge.

---

## 4. Physical quantity model

The internal quantity is spectral radiance, W·m⁻²·sr⁻¹·nm⁻¹, and it stays spectral until
the moment a caller asks for something else.

`mag/arcsec²`, an SQM reading, luminance, a photon rate and a detector electron rate are
all *projections* of that one state. They are never the internal representation, because a
model can reproduce a correct V magnitude with an entirely wrong spectrum — and every
instrument projection downstream would then be wrong.

Radiance is linear and additive; magnitude is logarithmic and is not. Components sum in
radiance space and the conversion happens once, at the end. Summing magnitudes is a
correctness bug, and `TestComponentsSumLinearly` asserts the linear behavior directly.

### The spectral grid

`unit.SpectralGrid` is a uniform axis: `StartNM`, `StepNM`, `N`. Uniform spacing makes
integration a fixed-weight sum, grid equality a three-field comparison, and resampling a
pure index computation. Datasets arriving on a non-uniform axis are resampled at their
provider boundary, where the interpolation choice is documented, rather than silently
inside a numeric kernel.

`DefaultOpticalGrid` is 330–1000 nm at 1 nm. The lower bound is where ozone Huggins-band
absorption makes ground-level night-sky radiance negligible and most detectors lose
response; the upper bound covers the near-infrared OH airglow bands that dominate a dark
site beyond 700 nm. 1 nm resolves airglow line structure well enough for broadband
projection while keeping a full-sky evaluation tractable.

Integration is trapezoidal. The integrands are products of measured response curves and
modeled spectra, both carrying sampling error far larger than the quadrature difference,
and Simpson would additionally require an odd sample count callers have no reason to
guarantee.

---

## 5. Public API

Two layers, as the specification requires: a high-level call for ordinary use and full
specification for expert use. Scientific choices are explicit rather than hidden behind
defaults.

```go
model, err := skybrightness.NewModel("v1", components...)

est, err := model.Estimate(ctx, skybrightness.Query{
    Scene:     scene,               // observer, time, atmosphere
    Direction: coord.NewAltAz(alt, az),
    Grid:      skybrightness.DefaultOpticalGrid(),
    Fidelity:  skybrightness.Standard,
})

v,    err := est.SurfaceBrightness(johnsonV, magnitude.Vega)
g,    err := est.SurfaceBrightness(sdssG, magnitude.AB)
rate, err := est.ElectronRate(camera)

spectrum   := est.SpectralRadiance()
components := est.ComponentIDs()
quality    := est.Quality
```

All of these originate from the same stored spectrum, which is what keeps them mutually
consistent.

---

## 6. Scene

`Scene` is the physical state an evaluation runs against: observer, time, atmosphere,
and (from Phase 3) an ephemeris provider.

It is explicit and caller-owned rather than hidden inside components, so two evaluations
differing in aerosol loading differ in a value the caller can see and record, not in a
component's private default. Every component reads the same `Scene`, which is what keeps
the Moon, the artificial sky and the natural sky consistent with one another.

A `Scene` carries no I/O. Atmospheric and cloud state are resolved by a provider layer and
handed in already populated. There is no default atmosphere: an unstated atmosphere is the
single largest source of silent error in a sky prediction, so it must be chosen explicitly
even when the choice is a climatology.

---

## 7. Three grids, kept separate

Confusing these is a category error the specification calls out explicitly.

| Grid | What it discretizes |
| :--- | :--- |
| **Source grid** | Geographic distribution of artificial emitters. |
| **Atmospheric grid** | Vertical and horizontal structure the atmosphere and cloud models need. |
| **Sky grid** | Directions at the observer. |

A geographic grid is a numerical discretization of emitters. It is **not** the
light-propagation algorithm. Averaging neighboring cells is not atmospheric scattering.
The propagation kernel determines how light emitted by each source element reaches each
observer direction.

---

## 8. Fidelity levels

All levels share one API and one physics. They differ in approximation, not in model.

| Level | Permitted |
| :--- | :--- |
| `Fast` | Lookup tables, cached natural sky, spectral basis compression, surrogate kernels, reduced angular or spectral resolution. **Not** different undocumented physics. |
| `Standard` | The native semi-analytic model. Default. |
| `Reference` | Finest spectral grids, detailed atmospheric calculation, precomputed radiative transfer, minimal approximation. |

Every surrogate must be generated from, and its error measured against, the model it
stands in for. A regression fitted to observations and called radiative transfer is not a
surrogate; it is a different model wearing the name.

The fidelity used is recorded in `Reproducibility`.

---

## 9. Component contract

```go
type Component interface {
    ID() ComponentID
    AddRadiance(ctx, dst SpectralRadiance, grid unit.SpectralGrid, dir coord.AltAz, scene *Scene) (Contribution, error)
    Provenance() Provenance
}
```

Components accumulate into a caller-owned buffer rather than returning a new spectrum: a
full-sky evaluation runs this across ~10⁴ directions, and allocating per component per
direction would dominate cost.

A component must add **observer-level** radiance — light arriving after atmospheric
propagation — not a top-of-atmosphere emission. Summing unpropagated source terms is
physically wrong. The interface cannot enforce this, so it is stated in the contract and
each component's provenance records how it propagates.

The physically distinct contributions are separated because each has its own literature,
data, validity domain and uncertainty: starlight, diffuse Galactic light, extragalactic
background, zodiacal light, airglow continuum, airglow lines, moonlight, twilight,
artificial.

Radiance is validated **per component**, not only on the total: a negative term canceled
by a positive one would otherwise pass unnoticed, and the point of the check is to name
which component is wrong.

---

## 10. Uncertainty, quality, provenance, reproducibility

**Uncertainty** is a first-class output, kept per component rather than collapsed into one
scalar. Which term dominates is itself the useful answer: a caller can act on "airglow
dominates" by taking a measurement, but cannot act on a single opaque percentage.
Uncertainties are relative because the dominant terms — airglow variability, aerosol
loading, assumed source spectra — are multiplicative. Independence is not assumed;
`UncertaintyBudget.Correlated` combines linearly when terms share a systematic.

A component that gives light with no entry in the budget makes the total unknown, not
zero: `Estimate.TotalUncertainty` returns `ErrUncertaintyUnknown` naming it. Until #911 it
reported 0, a perfectly certain prediction from a budget nothing filled.

Each `AddRadiance` call reports its own entry in its `Contribution`, because what the
figure depends on - a dust column, a zodiacal brightness, an optical depth - exists only
while the radiance is computed. Every per-wavelength figure is weighted by the radiance it
applies to, with `SpectralGrid.Integrate`'s trapezoid weights, and combined linearly, as
the correlated errors these are behave. The figures come from the components' sources and
nowhere else:

| component | relative uncertainty | source |
|---|---|---|
| extragalactic | 4.0–6.9 % by band | Koushan et al. (2021) Table 3 total error |
| zodiacal | max(10 %, 15 S10 / brightness), 20 % floor below 300 nm; about 27 % at the ecliptic poles | Leinert et al. (1998) |
| diffuse galactic | Eq. 7 propagated: slope and quadratic from Table 2, offset 0.8 ± 0.21 MJy sr⁻¹ (Eq. 9); none outside the fitted range or where the starlight cap binds | Kawara et al. (2017), Lagache et al. (2000) |
| moonlight | ROLO's 10 % absolute scale ⊕ the Noll–Winkler spread of the multiple-scattering coefficient: 16 % in V at Paranal, 18 % at sea level | Stone & Kieffer (2004), Noll et al. (2012), Winkler (2022) |
| artificial | 25 %, the top of the model's published discrepancy from an exact multiple-scattering solution, ⊕ each emitter's stated uncertainty weighted by its share of the radiance; unknown while a lit emitter states none | Kocifaj, Barà & Falchi (2022) §3; the caller's inventory, through `GroundEmitter.SourceUncertainty` |
| airglow, starlight | the caller's, through `WithUncertainty` | the caller's data |

Moonlight's figure is below the 0.2 mag (about 20 %) Jones et al. (2013) found for a full
radiative-transfer model against 141 spectra, and measurement bears it out. Against the ten
moonlit-sky measurements of Krisciunas & Schaefer (1991) Table 1 in ROLO's range, the
component reads 0.19 mag faint in V on average, inside the bound `TestScatteredMoonlightAgainstKS91WithCALSPEC`
derives from this budget and the data's scatter. Velikodsky et al. (2011) find ROLO 13 %
faint at 603 nm, and the albedo is divided by 0.87 at every wavelength, as Jones et al. do;
without that correction (#938) the component would read 0.34 mag faint. The components
built from a caller's own data report no figure, because their uncertainty is that data's: a
natural sky with no `WithUncertainty` around them reports `ErrUncertaintyUnknown` naming
exactly those.

**Quality** flags record how the prediction was constrained: measured versus
climatological atmosphere, aerosol, cloud, airglow; measured versus assumed source spectrum
and emission function; precomputed RT; extrapolation beyond a validity domain. A caller
must be able to distinguish a prediction constrained by current observatory measurements
from one resting on climatology. Phase 0 sets `NoComponents`.

**Provenance** per component: model, version, primary and secondary references, the
equations implemented, datasets with versions, validity domain, known approximations,
expected accuracy. Naming a paper is not enough — a reader needs to know which equations
this code actually reproduces.

**Reproducibility** carries model version, fidelity, grid, atmospheric provider and
timestamp, dataset versions and per-component provenance, so a scientific user can explain
why two calculations differ.

---

## 11. Component design notes

Each section below is written before its component is implemented, and carries the
**equation → Go function → validation test** map the specification requires.

### 11.1 Artificial clear sky — Kocifaj, Bará & Falchi (2022)

**Goal.** All-sky spectral radiance from one ground source, summed over surrounding
sources.

**Scientific model.** A semi-analytic two-parameter model whose parameters `t` and `g`
encode the atmospheric state, the source–observer distance, and the source's angular and
spectral emission pattern. It generalizes Kocifaj & Bará (2019) to include scattering
orders up to the fifth, provided *ab initio* rather than fitted a posteriori to site
imagery.

**Equations.**

| Paper | Content | Go function | Validation test |
| :--- | :--- | :--- | :--- |
| Eq. 1 | Total scattering phase function `P(g,Θ) = [P_a(g_a,Θ)·ϖ_a·k_a + P_R(Θ)·k_R] / (k_a + k_R)` | `atmosphere.CombinedPhaseFunction` | `TestCombinedPhaseFunction`, `TestRayleighPhaseFunctionNormalization` |
| Eq. 2 | All-sky radiance `L(z,A)` from `L_S`, `P(g,Θ)`, `(1−g)²/(1+g)`, `M(z)`, `M_S`, `t` | `AllSkyRadiance` | `TestKocifaj2022Eq2HorizonLimit`, `…FallsWithDistance`, `…BrightensTowardTheHorizon`, `…SingularityIsSmooth`, `…NearHorizonTurnover` |
| Eq. 3 | `t = (τ_a/H_a + τ_R/H_R)·D / M_S` for an exponential atmosphere | `OpticalParameterT` | `TestKocifaj2022Eq3Structure` |
| Eq. 4 | `g = c₀ + c₁·g_a + c₂·g_a²` | `AsymmetryParameter` | `TestKocifaj2022Eq4CleanAtmosphereAsymptote`, `…Monotonic` |
| Eq. 5 | `c₀ = 0.33 + 0.15τ_a`, `c₁ = 0.9τ_a^0.51`, `c₂ = 1.3τ_a^1.85` | `AsymmetryParameter` | `TestKocifaj2022Eq5Coefficients`, `…LeavesPhysicalRange` |

**Symbols.** `z` observational zenith angle; `A` azimuth; `Θ` scattering angle; `L_S` the
radiance leaving the source in the observer's azimuth (azimuthal symmetry assumed), as it
**reaches** the observer — see the Eq. 2 discussion below, since this is the single easiest
thing to get wrong about the model;
`M(z)`, `M_S` optical air mass toward the sky element and toward the source; `τ_a`, `τ_R`
vertical aerosol and molecular optical thickness; `H_a`, `H_R` the corresponding scale
heights; `D` source–observer separation; `ϖ_a` aerosol single-scattering albedo; `g_a`
aerosol asymmetry parameter.

**Behavior worth checking.** At the horizon Eq. 2 reduces to `L_S·P(g,Θ)·(1−g)²/(1+g)`,
which is a cheap analytic check — and, as the next section explains, a badly insufficient
one on its own. As `τ_a → 0`, `g → 0.33`, excluding isotropic scattering even in a clean
atmosphere, consistent with `c₀`'s constant term.

**Validation.** Figure 1 gives `g` versus `g_a` for three aerosol optical depths; that is
the Level-2 reproduction target. The paper's corroboration used the MSOS multiple-scattering
code at 450 and 550 nm, scale heights 1.5 and 2.2 km, `g_a` from 0 to 0.9, to fifth
scattering order, with `ϖ_a ≈ 0.95`.

**Known limitation, to be recorded in the implementation.** The `g` fit is derived at
550 nm (and 450 nm), stated as representative over roughly a ±20–30 nm band. The artificial
component is therefore *not* spectrally resolved to the same degree as the rest of the
model, and its error budget must say so rather than implying full spectral fidelity.

**Implementation status.** Eq. 1 (`atmosphere.CombinedPhaseFunction`, shared with the
lunar model), Eq. 2 (`AllSkyRadiance`), Eq. 3 (`OpticalParameterT`) and Eq. 4/5
(`AsymmetryParameter`) are all implemented and tested.

**Eq. 2, and why it was withdrawn once.**

	L(z,A) = L_S · P(g,θ) · (1−g)²/(1+g) · M(z)/(M_S·t) · (e^{[M_S−M(z)]t} − 1)/(M_S − M(z))

A first implementation was withdrawn after tests found radiance *growing* with distance —
a city at 80 km coming out brighter than the same city at 10 km. The typeset equation
later confirmed the transcription had been correct all along, including the paper's stated
horizon limit. **The test was wrong, not the equation**, and the mistake is worth recording
because it is easy to repeat.

Eq. 2 contains no distance term. Distance enters twice, and both are the caller's
responsibility:

- through `t`, which Eq. 3 makes proportional to the source–observer separation `D`;
- through `L_S`, which is the source radiance **as it reaches the observer**, and must
  therefore already carry the transmission `e^{−M_S·t}` over that separation — `M_S·t` is
  exactly that optical depth, which is the physical meaning Eq. 3 attaches to the product.

The withdrawn test varied `t` with distance while holding `L_S` fixed, which is not a more
distant city; it is the same city with more air in front of it and no dimming applied. The
kernel alone does grow with `M_S·t`, so that produced a two-order-of-magnitude inversion.
Apply the transmission that belongs with it and the fall-off is monotonic, which
`TestKocifaj2022Eq2FallsWithDistance` now asserts — while a companion assertion pins the
bare kernel's growth, so a future change cannot quietly make the doc comment's warning
false.

The horizon limit could not have caught this: at `M_S = M(z)` the exponential is 1 under
either sign convention. Analytic limits check transcription; only physical trends check
understanding, and the trend has to be the one the model actually claims.

**Directional structure, and where it inverts.** The brightest direction is set by one
number, `M_S·t`. Below about 2 — the ordinary case — radiance rises monotonically from the
zenith to the source's horizon, several times over. Above it the maximum moves inward: at
`M_S·t = 6` it sits at airmass 3 and the zenith is *brighter* than the horizon. That is a
very distant or very hazy source, under a quarter of a per cent transmission, and the model
inverting its directional structure there is documented by
`TestKocifaj2022Eq2NearHorizonTurnover` rather than asserted to be correct.

**Numerics.** The removable singularity at `M_S = M(z)` is evaluated as
`t·expm1(u·t)/(u·t)` with `u = M_S − M(z)`, exact at `u = 0` and accurate approaching it,
where a bare `(e^{u·t}−1)/u` loses all precision. Without that the sky map would carry a
notch or a spike at the source azimuth.

**The component, and the two choices the paper leaves open.** `ArtificialSkyglow` joins
emitters, geometry and the kernel. Eq. 2 needs `L_S` and `M_S`, and arXiv:2203.09322 says
how to get neither from a real installation, so both are decided here and stated rather
than buried:

1. **`M_S` is the horizon airmass.** The paper's own limit — Eq. 2 reducing to
   `L_S·P·(1−g)²/(1+g)` at the horizon — holds exactly when `M(z)` reaches `M_S`. A ground
   source beyond a few kilometers sits at the observer's horizon, so taking `M_S` at zero
   elevation is what makes the model consistent with its own stated limit.
2. **Light leaves the source horizontally**, so the emission function is evaluated at zero
   elevation above the source's horizon — the same geometry, and the part of a luminaire's
   output that reaches a distant sky at all, which is why `UpwardEmission` carries
   `HorizontalFraction` separately from its cosine lobe. `WithEscapeElevation` overrides it.

The component applies the transmission `e^{−M_S·t}` to each emitter's output before calling
`AllSkyRadiance`, which is that function's documented contract and the step whose absence
withdrew the kernel once.

| Claim | Validation test |
| :--- | :--- |
| A city twice as far contributes *less* | `TestArtificialSkyglowFallsWithDistance` |
| Sources add in linear radiance space | `TestArtificialSkyglowSumsLinearly` |
| Shielding reduces skyglow | `TestArtificialSkyglowRespondsToShielding` |
| The hoisted phase weighting equals Eq. 12 | `TestArtificialSkyglowPhaseWeighting` |
| Emitter quality flags reach the caller | `TestArtificialSkyglowPropagatesEmitterFlags` |

**The azimuthal profile is not monotonic, and that is the physics.** Skyglow is brightest
toward the city, darkest about **90° away in azimuth**, and rises again toward the
anti-city direction. The rise is the back-scattering lobe of the Rayleigh phase function,
which goes as `1.06 + cos²Θ` and is therefore equally strong at 20° and 160°; the
Henyey–Greenstein aerosol term is what tilts the profile forward on top of it. A scalar
"sky quality" number cannot represent any of this, which is the argument for a directional
model in one sentence.

**Cost.** 54 µs per direction per source on the 671-point default grid, zero allocations —
about 12× the moonlight component, because that one evaluates 32 ROLO bands and resamples
while this one evaluates every grid point. The band-independent molecular phase function is
hoisted out of the per-band loop (13%); the rest is Phase 8 work.

**Where it is weakest.** The asymmetry parameter is evaluated per band from Eq. 4/5, which
was fitted at 450 and 550 nm for a band 20–30 nm wide — so this component is *less*
spectrally resolved than the grid it writes onto, and the validity domain says so. Values
of `g` that leave (−1, 1) are clamped to ±0.95 and flagged `ExtrapolatedModel` rather than
failing the whole sky for a hazy atmosphere.

### 11.2 Artificial cloudy sky — Kocifaj, Falchi & Kundracik (2025)

**Goal.** Artificial sky radiance over the hemisphere for cloud fractions from clear to
overcast, with cloud type and geometry.

**Scientific model.** Radiance decomposes as `L = L₁ + L₂ + L∞`, with the scattering angle
evaluated at height and the observational zenith angle carried through. Clouds participate
in propagation rather than multiplying a clear-sky answer.

From the paper's own text, the three terms are scattering in the turbid atmosphere **below**
the cloud level, scattering **above** it, and **reflection by the 3D cloud field**:

```
L₁ ∝ ∫₀ᴴ I₀(z₀ₕ) T₀→ₕ(z₀ₕ) T₀→ₕ(z) Ψ(h,θₕ) dh
L₂ ∝ (1−CF)[1−ο(z,A)] T₀→ₕ(z) ∫ₕ^∞ I₀(z₀ₕ) T₀→ₕ(z₀ₕ) Tₕ→ₕ(z) Ψ(h,θₕ) dh
L∞ ∝ α I₀(z₀ₕ) T₀→ₕ(z₀ₕ) T₀→ₕ(z)
```

where `I₀(z₀ₕ)` is the upward intensity emitted by the ground source at zenith angle `z₀`,
`T` a transmission between layers, `Ψ(h,θₕ)` the angular dependence of scattered radiation at
height `h`, `H` the cloud base altitude, `CF` the cloud fraction, `α` the cloud albedo and
`ο(z,A)` the cloud opacity along the line of sight.

**Those are proportionalities, and the PNAS paper does not close them.** It is a results
paper: it states the decomposition and reports what the model produces, and refers the
governing equations to its refs. 14, 20, 36 and 37. Of those four only Kocifaj (2007),
*Appl. Opt.* **46**, 3013–3022 is required, and it is in hand.

**Where each symbol is actually defined**, in that paper's Section 2:

| PNAS symbol | Kocifaj (2007) | What it is |
| :--- | :--- | :--- |
| `θₕ` | Eq. 16 | Scattering angle at altitude `h`, from the source–observer geometry of its Fig. 1 |
| `Ψ(h,θₕ)` | Eq. 18 | Angular distribution of light scattered at `h`: molecular and aerosol phase functions weighted by their scattering coefficients, over the extinction-weighted sum, with the aerosol single-scattering albedo. Eq. 36 gives the exponential-profile form used in the runs |
| `L₁` | Eq. 24, second term | `(A₀/cos z) ∫₀ᴴ I(z₀ₕ) cos³(z₀ₕ) [T(h,z,λ)/h²] Ψ(h,z,λ) dh` |
| `L∞` | Eq. 24, first term | `2π A₀ ρ(z₀ᴴ,z,H) I(z₀ᴴ) cos⁵(z₀ᴴ) T(H,z,λ) / H²`, built up through Eqs. 19–22 |
| `α` / `ρ` | §3 | Cloud spectral reflectance, an **input**: the paper adopts ρ = 0.4 and 0.7 against a published average of 0.46, and notes `ρ(z₀ᴴ,z,H) ≈ ρ` is usually satisfactory. This is `atmosphere.CloudLayer.Albedo` |
| `L₂`, `CF`, `ο(z,A)` | *not in 2007* | The 2025 paper's own extension: one reflecting layer becomes a fractional 3D cloud field. This is the part that has to be built from the PNAS structure rather than transcribed |

**Validation setup from Kocifaj (2007) §3**, which is the first thing to reproduce because
it is a closed numerical example rather than a field comparison. Kocifaj (2008), Appl. Opt.
47, 792, §3 restates its conditions "in accordance with" it, and that is the text these were
checked against: `h₀` = 8 km, `γ` = 0.65 km⁻¹ (the aerosol decay rate, a 1538 m scale
height), `g` = 0.90, aerosol single-scattering albedo 0.85, molecular 1.0, `Q` = `q` = 0.15,
the band 0.45–0.75 µm weighted by photopic efficiency, optical depths falling as
`τ_M ∝ λ^-4.09` and `τ_A ∝ λ^-1` with a 500 nm reference AOD of **0.5**, and a cloud
reflectance of 0.46 at `H` = 1 km. Until #934 this paragraph read the two exponents as optical
depths, "`τ_M` ≈ 4.09 and `τ_A` ≈ 1", and gave the AOD as 0.4. The 2008 runs place one source
2 km away at azimuth 250°, or three at 2, 4 and 8 km. The 2007 geometry recorded here before,
one source at 5 km and azimuth 20° with optionally a second at 120° and 1–5 km, `ρ` ∈
{0.4, 0.7} and `H` ∈ {1, 3} km, has not been checked against the 2007 text, which is not in
hand. `TestCloudlessSkyHasKocifaj2008sShape` runs the 2008 Fig. 1 case.

**This is not a small addition to §11.1 either.** `ArtificialSkyglow` implements Kocifaj,
Bará & Falchi (2022), which is the *analytic* formulation — an all-sky radiance (Eq. 2)
carrying an atmospheric parameter `t` (Eq. 3) and a combined phase function (Eq. 1). It has
no height integral and no layer-to-layer transmission, so `L₁` is not something the existing
component already computes with a cloud term bolted on: the 2025 model is a different
solution of the same problem.

**Parameters the paper does state**, and which any implementation should reproduce: AOD 0.1
and 0.3, aerosol asymmetry 0.65, single-scattering albedo 0.90, Ångström exponent 1.3, cloud
base 2 km (0.3, 1.0 and 4.0 km in sensitivity), cloud fractions 0 to 0.9, bands 400–500 and
500–600 nm, urban radius 2.5–3.5 km, observer at 0 to 18.5 km.

**Validation targets (from the paper's own results, Žilina, Slovakia, ~80,000 population).**

| Quantity | Reported effect |
| :--- | :--- |
| Zenith artificial radiance over the city | amplified more than ×15 |
| Ground-level irradiance over the city | amplified more than ×4 |
| Zenith luminance, photopic, low cloud | up to ×27 |
| Horizontal illuminance, photopic | up to ×17 |
| Outside the city | screening — radiance *reduced* |

The sign reversal between "over the city" and "outside the city" is the qualitative
behavior a universal cloud multiplier cannot reproduce, and is the acceptance criterion
for this component: amplification and screening must both emerge from geometry alone.

**Measured, both emerge.** `TestZilinaAmplificationAcrossDistance` runs the paper's own
configuration — AOD 0.1, Ångström 1.3, single-scattering albedo 0.90, asymmetry 0.65, cloud
base 2 km, CF 0.9, the 500-600 nm band, a town of 3 km radius as eight emitters on a ring —
and sweeps the observer out from the center:

| town center | 0 | 6 | 10.5 | 18.5 | 30 | 45 | 60 | 120 km |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| cloudy / clear at the zenith | 122.5 | 73.1 | 20.3 | 5.44 | 1.92 | 0.98 | 0.74 | 0.64 |

Amplification over the town against the paper's "more than fifteenfold", screening far from
it, and a monotonic transition between them. Horizontal illuminance over the town rises
57.8× against their "more than fourfold" irradiance and "up to seventeenfold" photopic
illuminance.

**The crossover distance does not match and cannot be made to.** It lands near 45 km here
while their observers reach 18.5 km and already see screening. Two inputs that would move it
are not in the paper: the cloud albedo, which scales the reflection term directly, and the
town's upward emission split. Garstang's `q` — the share radiated straight up rather than
reflected off the ground — governs emission near the horizontal, which is exactly the light
that reaches a distant cloud, so a better-shielded town screens sooner. The test therefore
asserts the signs and the ordering and *records* the crossover rather than requiring one;
tightening it needs their source inventory, not more code.

**The figures are not digitized.** The 2007 paper is not in hand, and the 2008 figures for a
point source are contour plots in relative units. Reading numbers off them would be inventing
precision. What the 2008 paper states in prose about the cloudless sky is checked instead, in
`TestCloudlessSkyHasKocifaj2008sShape`, in that paper's configuration:

- luminance falls with angular distance from the source, along every almucantar;
- its minimum lies opposite the source, at a zenith angle of 35°, and does not move as the
  source goes from 2 to 10 km;
- past the minimum it rises 1.7× toward the opposite horizon.

The same paragraph's range, "one to two orders of magnitude", is not something the sky has
without a zenith limit. Brightest over darkest is 19× out to 60°, 148× to 75°, 2500× to 85°
and 34 000× to 89°, because a line of sight that low toward the source passes a few hundred
meters over it. The paper's figure is the range out to 60–75°, so the test requires only the
one order and states the rest. This file used to say the component reproduces two orders of
magnitude, on a test that asked for 3× and measured 21× in a different configuration (#934).
Regimes to test: pristine clear, urban clear, thin cloud, broken cloud, cloud over the
observer, cloud over the source city, cloud between city and observer, overcast.

### 11.2b Zodiacal light and diffuse galactic light

**Zodiacal light** — Leinert et al. (1998) Table 17 for the 500 nm spatial distribution,
Eq. 22 for the color correction, with the heliocentric `R^-2.3` and the high-latitude
seasonal factor applied as Masana et al. (2021) Eq. 18 does.

| Piece | Go function | Validation test |
| :--- | :--- | :--- |
| Table 17 map | `ZodiacalBrightnessAt` | `TestZodiacalPoleMatchesKnownBrightness`, `…TableCorners` |
| Eq. 22 color | `ZodiacalColorCorrection` | `TestZodiacalColorCorrectionSign` |
| Full component | `ZodiacalLight` | `…HeliocentricScaling`, `…SeasonalTerm` |

**The external anchor:** the ecliptic pole comes out at **23.26 mag/arcsec² in V**. A dark
site's total V sky brightness is around 22.0 and zodiacal light is roughly a quarter of it
at high ecliptic latitude, which puts the component near 23.5 — so landing at 23.3
exercises the table's `10⁻⁸` prefix, the per-micron to per-nanometer conversion and the
separately quoted pole value at once. A factor of ten anywhere shows up as 2.5 magnitudes.

**The solar vicinity is refused, not extrapolated.** Table 17 is blank within roughly 15° of
the Sun, where the brightness climbs by another order of magnitude. `ErrZodiacalGeometry`
is returned there; a night-sky model has no business reporting a number a few degrees from
the Sun.

**A numerical trap worth recording.** `angle.Angle` holds radians, so a direction given in
degrees round-trips imprecisely — `angle.Deg(15).Degrees()` is 14.999999999999998. Without
snapping, a direction sitting exactly on a grid line gives the neighboring cell a weight of
4×10⁻¹⁶. Harmless in an ordinary interpolation; fatal at the edge of the blank region, where
that neighbor is missing and a vanishing weight still vetoes the lookup. It cost the
brightest cell in the table. `bracketAxis` now snaps within `gridSnapTolerance`, and the
corner weights are computed *before* the missing-data check so a zero-weight blank never
vetoes anything. This is the third time this session that a degree-to-radian round trip has
bitten on an exact grid line — see also the HEALPix 45° face boundary.

**Diffuse galactic light** — see §17 for the Kawara et al. (2017) coefficient reading;
`DiffuseGalacticLight` implements Eq. 7 over the SFD 100 µm map.

### 11.3 Moon — Kieffer & Stone (2005) reflectance, Winkler (2022) scattering

**Goal.** Spectral moonlight scattered into the line of sight.

**Chain.** Solar spectral irradiance → Sun–Moon geometry → ROLO reflectance → lunar
spectral irradiance at Earth → ozone absorption along the Moon's beam → Moon–target
geometry → Rayleigh and aerosol scattering → atmospheric attenuation → multiple-scattering
correction → observer radiance.

**ROLO disk-equivalent albedo, model 311g.** Kieffer & Stone (2005) Eq. 10:

```
ln A_k = Σ(i=0..3) a_ik·g^i + Σ(j=1..3) b_jk·Φ^(2j−1)
         + c₁·θ + c₂·φ + c₃·Φθ + c₄·Φφ
         + d₁k·e^(−g/p₁) + d₂k·e^(−g/p₂) + d₃k·cos((g−p₃)/p₄)
```

`g` absolute phase angle; `θ`, `φ` selenographic latitude and longitude of the observer;
`Φ` selenographic longitude of the Sun. `a` multiplies powers of `g`; `b` the odd powers of
`Φ`; `c` the four libration terms; `d` two exponentials and a cosine scaled by `p₁–p₄`.

- 32 bands, 350–2383.6 nm, 10 wavelength-dependent coefficients each (Table 4). These are
  **triple-sourced and verified**: an HTML transcription, the rendered table, and the
  journal's ASCII export agree row for row, including `549.1 nm d₃ = −0.00000`, the
  `2126.3 nm` outlier band (`a₁ = −2.55069`, `a₂ = 2.10026`) and the `2383.6 nm` sign flips
  on `b₂`/`b₃`. The published precision is 5 decimals.
- 8 wavelength-independent coefficients (Table 5, asterisked): `c₁ = 0.0003`,
  `c₂ = −0.0013`, `c₃ = 0.0010`, `c₄ = 0.0006` (deg⁻¹ and deg⁻¹·rad⁻¹); `p₁ = 4.06`,
  `p₂ = 12.88`, `p₃ = −30.59`, `p₄ = 16.75` (deg).
- Lunar solid angle `Ω_M = 6.4177×10⁻⁵ sr`. Phase-angle validity 1.55°–97°. Fit residual
  0.0096 in ln(reflectance), residual σ 0.015.
- Uncertainty budget (Table 6), for §10: atmospheric correction 0.743 % statistics-based /
  0.7 % practical; radiance calibration 0.216 % / 3.1 %; lunar disk centering 0.075 % /
  0.4 %; sum-to-irradiance 0.00432 % / 0.2 %; bias 0.0368 %; dark current 0.0846 %;
  flat-fielding 2.23×10⁻⁴ %.

**Implementation status.** Eq. 10 is implemented as `magnitude.ROLOReflectance`, with the
full Table 4 and Table 5 coefficients. It lives in `magnitude`, not here: the package
already owns solar-system photometry (`AsteroidHG`, the Mallama planet models,
`SatelliteMagnitude`), and lunar disk-equivalent reflectance is that same kind of thing.
`magnitude.ROLOIrradiance` converts reflectance to irradiance at the observer.

| Equation | Go function | Validation test |
| :--- | :--- | :--- |
| Eq. 10 | `magnitude.ROLOReflectance` | `TestROLOReflectanceEquation10` (term-by-term hand evaluation) |
| — | — | `TestROLOReflectanceMatchesKnownGeometricAlbedo` (external reference) |
| — | — | `TestROLOReflectanceUsesBothAngleUnits`, `…OppositionSurge`, `…WaxingWaningAsymmetry` |
| E = A·E_sun·Ω_M/π | `magnitude.ROLOIrradiance` | `TestROLOIrradiance` |

**The unit trap in Eq. 10.** `g` appears in two units in the same equation: radians in the
`a` polynomial, because those coefficients are published as rad⁻ⁱ, and degrees in the `d`
exponentials and cosine, because `p₁–p₄` are published in degrees. `Φ` is in radians and
`θ`, `φ` in degrees. An implementation that picks one unit throughout produces smooth,
plausible, wrong numbers, so the API takes `angle.Angle` rather than `float64` and a test
asserts the all-radians reading is far from the correct one.

**Independent validation.** The reflectance the model returns near full Moon at 553.8 nm is
0.134, against an independently known lunar V-band geometric albedo of about 0.12 — and at
zero phase those two quantities are the same thing by definition. The 2383.6 nm / 553.8 nm
ratio comes out at 2.4, reproducing the Moon's red slope. Neither number comes from
Kieffer & Stone, so this is a genuine external check on the coefficient table, the unit
conventions and the term structure at once.

**The sign of `Φ`.** `Φ` is the Sun's selenographic longitude, east positive, so it is
positive before full Moon. The paper writes the *phase angle* negative there, and the
component once gave `Φ` that sign, which made the waxing Moon fainter than the waning one at
the same phase. The measurements settle it: the 555 nm points plotted in the paper's Figure 6
are brighter before full Moon, by 5 % at 30° of phase and 15 % at 90°, and Eq. 10 follows
them on both sides to 1.5 % with `Φ` positive before full Moon, against misses of 4–14 % with
the other sign (`TestROLOReflectanceWaxingWaningAsymmetry`). Figure 7 of the paper is drawn
with the other sign, so its curves are labeled the wrong way round.

**Precision caveat, a real error-budget line.** Table 5 prints `c₁–c₄` at 1–2 significant
figures against listed Effects on `ln A` of 0.005–0.028. The rounding is a material
fraction of the libration terms' own contribution. Full precision exists in the paper's
display equation and in the journal's ASCII export of that table; until captured, the
implementation records this limitation rather than implying ROLO's full accuracy.

A second caveat on the same eight constants: Table 5 is headed "Example Lunar Irradiance
Model Coefficients" and its *wavelength-dependent* values match no Table 4 row, so it shows
a different fit. Only its asterisked entries are used, on the strength of its NOTE that
those are constant for all wavelengths — which is also why Table 4, tabulating only
per-band terms, omits them. The reading is sound but it is a reading.

**The selenographic angles are inputs.** `Φ`, `θ` and `φ` need the Moon's orientation.
`plan.MoonLibration` computes it from the IAU rotation elements, but `plan` is a higher
layer than `magnitude`, so `ROLOGeometry` takes the angles from its caller. `θ` and `φ`
are the four smallest terms in the model (≤ 0.03 in `ln A` by Table 5's own accounting;
`TestROLOLibrationIsASmallCorrection` holds them under 0.05), and `ScatteredMoonlight` leaves
them at zero. `Φ` is not small — its `b` terms carry effects of 0.137–0.157 — and it is what makes
the model asymmetric between waxing and waning Moon. The Moon's prime meridian points at
Earth to within libration, so `ScatteredMoonlight` takes the size of `Φ` from the geocentric
phase angle. The two sizes differ by up to about 8°, nearly all of it the libration in
longitude, which is worth up to about 0.03 in `ln A` as well. See §16.

**The component.** `skybrightness.ScatteredMoonlight` joins the two halves:
`magnitude.ROLOReflectance` for what the Moon sends, `atmosphere.SingleScatteredRadiance`
for what the air does with it, and `atmosphere.CombinedPhaseFunction` for the angular
redistribution. It caches the direction-independent geometry per scene behind a read-write
lock and pools its scratch buffers, so a full-sky evaluation resolves the Moon's position
once and allocates nothing per direction (4.6 µs, 0 allocs).

| Step | Go function | Validation test |
| :--- | :--- | :--- |
| Reflectance → irradiance → scattering → radiance | `ScatteredMoonlight.AddRadiance` | `TestScatteredMoonlightAgainstKS91`, `TestScatteredMoonlightAgainstKS91WithCALSPEC` |
| The Sun's longitude on the Moon, against JPL Horizons | `solarSelenographicLongitude` | `TestMoonlightKnowsWhichHalfOfTheMoonIsLit` |
| Directional falloff away from the Moon | — | `TestScatteredMoonlightDarkensAwayFromTheMoon` |
| Per-scene geometry cache | — | `TestScatteredMoonlightCacheRespectsScene`, `…Concurrent` |

**What it does not do, stated plainly.** Multiple scattering is applied, but as an
empirical factor rather than a transfer solution: `atmosphere.MultipleScatteringFactor`
gives `f = L/L1 = 1 + 4.5·τ_R` from Winkler (2022) §5.2, which revises the
`1 + 2.2·τ_R` of Noll et al. (2012) after Staude (1975). Winkler states the coefficient
as approximately 4.5, on the grounds that it better matches both his measured values and
the most likely single-scattering albedos — it is a suggested revision, not a formally
fitted parameter with a quoted uncertainty, and it comes from one site under low aerosol
loading. It is a function of the molecular depth alone, because Winkler notes a larger
share of the Mie optical depth may be absorption than usually assumed. Every call
therefore returns `ApproximateMultipleScattering`. The selenographic libration angles are
not supplied (bounded at 0.03 in ln A) and the solar spectrum is a required caller
input because this package ships none and the choice moves the absolute scale.

**Why `Component.AddRadiance` returns a `Flag`.** The interface was changed for this
component, while there were still zero implementations and the change was free. Flags
cannot be fixed per component: the same model is an interpolation in one geometry and an
extrapolation in another, and a caller deciding whether to trust a number needs to know
which case it got. `Model.Estimate` ORs them into the `Estimate`'s `Quality`. The flags
now travel in a `Contribution` with the call's uncertainty (#911), for the same reason.

**Atmospheric scattering — Winkler (2022).** The revised simplified scattering model,
derived from SAAO Sutherland multifilter photometry across a wide range of sky directions,
lunar phases and lunar positions. Rayleigh phase function per Bucholtz (1995); Mie via
**Henyey–Greenstein**, explicitly replacing the exponential angular relationship used by
earlier work including KS91. Its Eq. 13 gives the Rayleigh optical depth as a power law,
`τ_R = (P/P₀)·1.229×10¹⁰·λ^−4.05`; astrogo uses Bodhaine et al. (1999) instead (§11.5). Deviations attributable to multiple scattering and airglow
are quantified in the paper and become error-budget entries here.

**KS91.** Retained only as `LegacyKS91` for regression and comparison — the comparison
Winkler's own paper motivates. It is never the production path and never a silent fallback.

### 11.5 Atmosphere — Rayleigh, aerosol and molecular absorption

**Implemented (Phase 1), in `atmosphere`.**

**Rayleigh choice.** The phase function and depolarization are Winkler's (2022) Bucholtz
lineage, shared with the artificial model (Kocifaj et al. 2022), so the two components
propagate through one atmosphere. The optical depth is Bodhaine et al. (1999) Eq. 30, for
both at once (#592). Winkler's Eq. 13, a single λ^−4.05 power law after Dutton et al.
(1994), read 4.2% low at 330 nm, where the exponent steepens, and its coefficient sits
0.8% below the Dutton value Bodhaine quotes. Bodhaine's fit reproduces their exactly
computed Table 3 within 0.05% from 250 to 1000 nm, and agrees with Hansen & Travis (1974),
an independent formulation, within 0.4% at 320 nm (Buton et al. 2013, Table 6).

| Paper | Content | Go function | Validation test |
| :--- | :--- | :--- | :--- |
| Bodhaine Eq. 30 | `τ_R = (P/1013.25)·0.0021520·(1.0455996 − 341.29061λ⁻² − 0.90230850λ²)/(1 + 0.0027059889λ⁻² − 85.968563λ²)`, λ in µm | `atmosphere.RayleighOpticalDepth` | `TestRayleighOpticalDepthIsBodhainesTable3` (Table 3 within 0.05%), `…PressureScalingAtMaunaLoa`, `…BeyondTheFit`, `…SeaLevel550`, `…ScalesWithPressure` |
| Winkler Eq. 9 | `p_R(Θ) = 3(1−ρ)/(16π(1+2ρ))·[(1+3ρ)/(1−ρ) + cos²Θ]` (after Bucholtz 1995) | `atmosphere.RayleighPhaseFunction` | `TestRayleighPhaseFunctionNormalization` (integrates to 1 over the sphere), `…Symmetry` |
| — | `ρ = 0.0148`, giving `(1+3ρ)/(1−ρ) = 1.06` | `atmosphere.RayleighDepolarization` | `TestRayleighDepolarizationMatchesKS91Coefficient` |
| Winkler Eq. 10 | `p_M(Θ) = (1−g²)/(4π(1+g²−2g·cosΘ)^{3/2})` (Henyey & Greenstein 1941) | `atmosphere.HenyeyGreensteinPhaseFunction` | `TestHenyeyGreensteinNormalization`, `…Limits` |
| Winkler Eq. 12 | `p(Θ) = (τ_R/τ_s)·p_R + (τ_M/τ_s)·p_M` | `atmosphere.CombinedPhaseFunction` | `TestCombinedPhaseFunction` (normalization plus both pure limits) |
| Ångström | `τ_a(λ) = τ_a(λ₀)·(λ/λ₀)^−α` | `atmosphere.Aerosol.TauAt` | `TestAerosolTauAtFollowsTheAngstromLaw` |

The `ρ = 0.0148` value is worth noting: it is the depolarization for which Bucholtz's
theoretical phase function reproduces the `1.06 + cos²Θ` coefficient Krisciunas & Schaefer
(1991) had fitted empirically, and it lies inside Bucholtz's tabulated 0.01384–0.01557. The
resulting peak-to-side ratio is 1.9434, not the ideal-dipole 2 — a detail the test asserts
exactly rather than approximately.

**Airmass.** `atmosphere.Airmass` already implements Pickering (2002), which stays
well-behaved to the horizon where a plane-parallel `sec z` diverges. It is reused rather
than replaced. Minimum altitude per fidelity is set when the components that need it land.

**Molecular absorption.** `atmosphere.CrossSection` applies a tabulated cross section over
a column via Beer–Lambert, with the Dobson Unit derived from the SI-exact Boltzmann
constant and the STP definition rather than hardcoded (`TestDobsonUnitDerivation`
reproduces 2.687×10¹⁶ molecules·cm⁻²).

O₃ (Chappuis), O₂ (A and B bands) and H₂O are the species that matter over 330–1000 nm,
and their cross sections are datasets with their own provenance — Serdyuchenko et al.
(2014) for ozone, HITRAN for O₂ and H₂O — so inventing numbers for them is exactly what
the design forbids. See §16.

Ozone's is the one shipped, and only as `atmosphere`'s 10 nm average of the Serdyuchenko
file at 223 K, from 320 to 1000 nm. `TestExtinctionOzoneIsTheDatasetBinned` recomputes every
value from that file. The Chappuis band is a continuum some 200 nm wide, so 10 nm resolves
it. Every component that crosses the ozone layer applies it, as
`exp(−τ_O3 · X_O3)` with `τ_O3` from `Atmosphere.OzoneOpticalDepth` (the scene's own column)
and `X_O3` from `atmosphere.OzoneAirmass`, a thin shell 20 km up (#632). Where that path
runs depends on where the light meets the layer:

- Light from beyond the atmosphere crosses it along the line of sight: starlight, the
  zodiacal and diffuse galactic light, the extragalactic background, and airglow, emitted
  near 90 km.
- Moonlight crosses it along the Moon's beam, before scattering below it.
- Artificial skyglow never meets it.

At Paranal with 258 DU this dims a dark sky's V by 0.022 mag at the zenith and 0.083 mag at
10° altitude.

One caveat recorded in the code: Beer–Lambert with a band-averaged cross section is valid
for the ozone Chappuis continuum and **wrong** for the narrow O₂ A band, where a 1 nm grid
cannot resolve individual lines and a band-averaged transmittance is not the average of the
monochromatic transmittances. A provider supplying O₂ must supply an already
band-averaged effective cross section for the target grid and say so.

### 11.4 Natural sky — integrated starlight

**Goal.** The summed light of resolved and unresolved stars, as seen from the ground.

**Scientific model.** Masana et al. (2021) Eq. 8 splits the observed radiance into a
directly attenuated term and a scattered term. `IntegratedStarlight` implements the
first:

    L_obs(lambda) = L_0(lambda) * T(lambda, z)

`L_0` is an extra-atmospheric map, `T` the line-of-sight transmission at that wavelength
and airmass, built from `atmosphere.RayleighOpticalDepth`, the scene's aerosol, and its
ozone column through `atmosphere.OzoneAirmass` (see §11.5's molecular absorption).

**Primary references.** Masana, E., Carrasco, J.M., Bará, S. & Ribas, S.J. (2021), MNRAS
501, 5443 (GAMBONS); Riello, M. et al. (2021), A&A 649, A3 and the Gaia DR3 photometric
documentation Section 5.5.1 Table 5.9 for the G to V transformation; Górski, K.M. et al. (2005), ApJ
622, 759 for the HEALPix indexing the map is built on.

**Inputs.** A `StarMap` — passband-averaged extra-atmospheric spectral radiance by
direction, in its own frame — a spectral shape, the spectral grid, and the passband the
map's values are averaged over.

**Why the passband is required.** The map holds one number per direction. Spreading it
across wavelengths needs an assumed spectrum, and scaling that spectrum needs a
definition of what "reproduces the map value" means. Dividing the shape by the sum of its
samples is the obvious choice and is wrong: it makes the answer depend on the grid
spacing, so refining the grid halves the starlight while every value stays positive and
plausible. Dividing by the shape's average over the passband is exact and
resolution-independent, and it is what `TestIntegratedStarlightIsIndependentOfGridResolution`
holds in place.

**Why the spectral shape is the caller's.** Integrated starlight is the summed light of
stars of every spectral type, and no single blackbody is right. This is one of the two
inputs the module refuses to guess; the other is the airglow zenith spectrum.

**Why the frame travels with the map.** A galactic map read as equatorial rotates the
Milky Way across the sky and still returns plausible numbers everywhere. `StarMap.Galactic`
carries the answer so the component converts rather than assumes, and
`TestIntegratedStarlightHonorsTheMapFrame` asserts the two frames are sampled at
different coordinates.

**The map: server-side Gaia aggregation.** A Gaia `source_id` carries its HEALPix index in
the high bits, so `source_id / 2^(59-2k)` is the level-k nested pixel and the whole
aggregation becomes a `GROUP BY` the archive performs. At order 8 — GAMBONS' grid,
786,432 pixels — that is 787 chunked TAP queries. **This is heavy use of a shared
service and is not the recommended path.** `starlight.Fetch` asks about the directions a
caller intends to observe, which is a single query for a night's target list, and caches
what it gets; `BuildFromGaia` exists for the case where a whole sky is genuinely wanted.

**What a whole-sky build actually costs, measured.** The first successful run took 38
minutes. Timing per query is not stable: the same forty-pixel query took 3 seconds when
the archive was quiet, 18 seconds later the same afternoon, then 182 seconds, and then
the query endpoint stopped answering altogether — returning no bytes at all, including
for a deliberately malformed query that should have failed at its parser in milliseconds,
while ordinary GETs to the same host kept returning 200 throughout. TCP and TLS completed
normally. That is a service defending itself, not a service that is broken, and three
whole-sky builds plus some probing in one afternoon is a plausible cause.

Queries are therefore spaced and serialized (`api.WithMinInterval`, two seconds here),
which roughly doubles a whole-sky build. The cost of getting this wrong is paid by every
other user of a shared research instrument rather than by us.

The bulk release deserves more credit than an earlier draft of this section gave it. ESA
publishes `gaia_source` as at least 2,911 files totalling at least 649 GB compressed —
measured from the CDN listing, which was still truncated where the count stopped. The
files are named for the HEALPix level-8 range they hold
(`GaiaSource_000000-003111.csv.gz`), which is exactly this aggregation's grid, so a bulk
route parallelizes and resumes cleanly. Against it: `gaia_source` carries about 150
columns where this needs three, and CSV.gz cannot be pruned server-side, so it moves
roughly 700 GB to use two per cent of it. That trade is about *our* bandwidth. The bulk
files exist precisely so that heavy users do not ask the query service 787 times, and for
a whole-sky map that argument now looks stronger than the bandwidth one. TAP remains
clearly right for `Fetch`-scale use: tens of pixels, once per observing session.

**One published map, and no magnitude cut.** GAMBONS applies none — it integrates *"the
contributions of all the stars"* and reaches the bright end with Hipparcos rather than
trimming it. This package briefly carried a `FainterThan` cut, reasoned from "a resolved
star is not background". That is defensible for an instrument and is not what the reference
does, and a map built with it could not be compared to any published figure — which is how
the map became unvalidatable. The cut is removed entirely rather than left as an option
nobody should reach for.

The published asset is `starmap-o8-BVRI-total.txt.gz`, matching GAMBONS' definition and
its grid, and `Open` takes no specification because there is one map to fetch. `total`
rather than `all`: Gaia sees nothing brighter than G = 5, so `all` would promise what the
data does not hold, and the composition sits in the filename for the same reason the order
and bands do — each changes the numbers, and two files differing by twenty per cent must
never share a name.

**Four bands in one file rather than four files.** The aggregation is one query whichever
way this goes, because the expensive part is the index scan over 1.8 billion rows and not
the arithmetic on each one; splitting the output would mean scanning four times to produce
what one scan already holds. On the reading side a band is a column, so a caller wanting V
alone pays seventeen megabytes instead of six — a one-off cost, cached afterwards, against
a component that needs more than one band the moment a color matters. `Map.Band` selects
one.

There is no U. Gaia's bluest band starts near 330 nm and the photometric documentation
publishes no G-to-U relation, so a U column could only be a fit dressed as a measurement.

**The V column moved by 0.08 per cent when the bands went in, and the reason is worth
recording.** `PivotWavelength` computed the photon-weighted pivot for every passband
regardless of its detector convention, and the Bessell curves SVO publishes are
energy-integrating. The two conventions differ by a factor of λ inside both integrals,
which came to between 0.33 and 0.89 per cent across the five bands — small enough to look
like calibration scatter and systematic enough not to be. It surfaced because the new map's
V disagreed with the published V map by 0.9 per cent when the two should have agreed to
the difference in their zero points alone; the residual after the fix is that difference,
0.08 per cent, and it is the passband service's Vega calibration against the rounded
3.63e-11 the earlier file transcribed.

**Why the band is a constructor.** Converting Gaia G flux to Johnson V spectral flux
density needs three published numbers from three sources: G's VEGAMAG zero point
(25.6874), the G to V color transformation, and Johnson V's own Vega zero point
(3.63e-11 W m⁻² nm⁻¹). Using G's zero point with V's flux density and no color term is
the obvious mistake and produces a map that is neither a G map nor a V map, wrong by the
color of whatever mix of spectral types each pixel holds — plausible everywhere, worst
along the Galactic plane where the ensemble is reddest. One constructor removes the
opportunity.

**The direction of that color transformation was wrong, and it made the map 1.6 times too
bright.** The Gaia DR3 photometric documentation, Section 5.5.1, Table 5.9, is tabulated as
*G minus the target band*. This
package read it as V − G and negated it, so the query applied 10^(0.4(V−G)) where
10^(0.4(G−V)) was needed — the reciprocal. Both `magnitude.GaiaGToJohnsonV` and
`catalog/gaia` carried the same inversion, returning `G + (G−V)` instead of `G − (G−V)`.

The error is invisible to every internal check. It leaves the map positive, smooth and
monotonic plane-to-cap; it survived a ±1 mag absolute comparison because it is only 0.53
mag at solar color; and the one test that covered the sign asserted the inversion as its premise
(`TestGaiaJohnsonVBrightensRedStars`, since deleted — `TestGaiaGToJohnsonV` now
covers the same ground with the sign the right way round) — *"a red star is fainter in G than in V"*, which is
backwards. Gaia's G spans 330–1050 nm against Johnson V's ~500–600 nm, so a star is always
brighter in G, G − V is negative, and a red star must **lose** flux in V. Because the error
scales with color it is worst exactly where the map is brightest: 1.6× at BP−RP = 1.1,
17× at BP−RP = 3.

Three independent checks fix the direction, none of them internal:

| check | result |
| :--- | :--- |
| the Sun: G = −26.895, V = −26.76, so G − V = −0.14 | polynomial at BP−RP = 0.82 gives **−0.15** |
| 4,000 stars with both Gaia and Tycho-2 photometry, V = G − P(c) | median residual **−0.002 mag** |
| the same 4,000 stars, V = G + P(c) — what the code did | median residual **−0.479 mag** |
| binned by color across −0.5 < BP−RP < 5.0 | correct form holds to **±0.03 mag** in every bin |

Measured on the sky: over 3,000 order-9 pixels at galactic latitude 71°, the inverted map
reads 23.59 mag arcsec⁻², the corrected one 24.11, and the raw untransformed G sum 23.88.
That middle row is the tell that needed no external reference at all — **a Johnson V map
came out brighter than the Gaia G map it was built from**, which no band this narrow can be.

The replacement test anchors on the Sun and on that inequality rather than on a coefficient
list, because a coefficient list cannot tell a sign error from a correct one.

**The corrected map, rebuilt at order 8 and measured.** 786,432 pixels, 1,811,709,771
sources, one whole-sky query of thirteen minutes:

| \|b\| | Gaia only | with bright stars |
| :--- | ---: | ---: |
| 0–10° | **21.99** | **21.91** |
| 10–30° | 22.73 | 22.66 |
| 30–50° | 23.41 | 23.39 |
| 50–70° | 23.70 | 23.60 |
| 70–90° | **23.91** | **23.87** |
| whole sky | 22.84 | 22.77 |

Against the inverted build the whole-sky mean moves 21.88 → 22.84, so the previous map
carried **2.4 times too much flux**. Measured at order 9 before the move, the per-pixel
ratio had a median of 0.595 and a first percentile of 0.079: no pixel got brighter, and the
plane moved about twice as far as the cap, which is the color-dependent signature the error
had to have.

**The bright stars Gaia cannot see: 74 of them, worth 6.4 per cent.** Hipparcos positions
propagated to J2016.0 and matched against every Gaia source brighter than G = 9 leave
exactly 74 stars with no counterpart, out of 15,404 brighter than V = 7. They are the ones
anybody could name — Sirius, Canopus, Arcturus, Alpha Centauri, Vega, Capella, Rigel,
Procyon, Betelgeuse, Achernar — and **70 of the 74 are brighter than V = 3**, which locates
Gaia's saturation limit without having to look it up. They carry 22.9 per cent of the flux
of the V < 7 Hipparcos sample and **6.4 per cent of the whole-sky map**.

The match is insensitive to the tolerance: 81 stars at 2 arcsec, 74 at 5, 66 at 10, 64 at
20. And 6.4 per cent independently reproduces the 2.6 per cent this document recorded
against the inverted map, which was 2.4 times too bright — 2.6 × 2.4 = 6.2.

**Not 18,693.** The count of Hipparcos stars lacking an entry in
`gaiadr3.hipparcos2_best_neighbour` is 18,693, and taking that as the missing set would have
added 250 times too many stars, double-counting almost all of them. A missing crossmatch row
means the crossmatch failed — close pairs, high proper motion — not that Gaia never saw the
star. Only a positional check answers the question that matters, which is whether the light
is already in the map.

**Why the old map appeared to validate, and why comparing to a single number never could.**
The inverted map read 23.44 at high latitude against a quoted ~23.5 and looked like a match.
It was a coincidence: the excess brightness at the bluest part of the sky canceled what the
map was missing. But the deeper problem is that the comparison sets two different
quantities against each other. This map is **integrated starlight alone**; quoted all-sky background figures
include diffuse galactic light — 20 to 30 per cent of the Milky Way's integrated light, per
Leinert et al. — and the extragalactic background on top. Both are separate components here
by construction.

So the accounting at high latitude runs: 23.91 for Gaia alone, 23.87 once the 74 bright
stars are in, and under 3 per cent more for everything past G = 21, which Masana et al.
bound directly. What remains between that and ~23.5 is the size of DGL plus EBL, which is
what those components are for.

**Order 9 was built, measured and abandoned.** The obvious refinement is a finer grid, so
it was tried: 3,145,728 pixels of 6.9 arcmin against order 8's 786,432 of 13.7. Three
measurements sent it back.

It does not resolve diffuse structure, it isolates stars. Splitting each order-8 pixel into
its four order-9 children, a perfectly diffuse sky gives each a 0.25 share. The measured
median share of the largest child is **0.472**, one child exceeds 70 per cent in 16.9 per
cent of pixels, and **36.5 per cent of the sky's flux** lives in those. The median
coefficient of variation among four children is 0.601.

So the apparent extra detail is that lumpiness. For a single direction the median
\|order 9 − order 8\| is **0.575 mag**, rising to 1.73 at the 90th percentile, and only 10.3
per cent of directions agree within 0.1 mag. A caller asking how bright the sky is would get
an answer swinging by half a magnitude depending on which side of a 6.9 arcmin boundary a
star fell.

And the one principled argument for building fine — that a more local mean color improves
the colorless-source correction — does not survive measurement. Correcting at order 9 and
degrading to order 8 differs from correcting at order 8 directly by a median of **0.0000
mag**, a 99th percentile of 0.0023, and 0.06 per cent of pixels past 0.01 mag.

Order 8 is therefore what ships: it is GAMBONS' own grid, so the comparison is direct, it is
a quarter the size, and nothing measurable is lost.

**What is actually validated, and what is not.** The absolute scale of this map has no free
parameter — it is a sum of catalog fluxes through two zero points and one polynomial — so
validating it means validating those three things:

| link | check | result |
| :--- | :--- | ---: |
| Gaia G VEGAMAG zero point | `G + 2.5·log₁₀(flux)` over 177,426 DR3 sources | **25.687367**, scatter 3×10⁻⁷ |
| G → V transformation | 4,000 stars with Gaia and Tycho-2 photometry | **−0.002 mag**, ±0.03 per color bin |
| HEALPix tiling by `source_id` | map summed back up against the catalog | **exact** on counts |
| flux conservation | same | 2.4×10⁻¹¹ relative |
| Johnson V Vega zero point | not independently checked here | 3.63×10⁻¹¹ W m⁻² nm⁻¹, adopted |

**The tiling is exact, and that is worth checking rather than assuming.** The aggregation
assigns a source to a pixel by integer division of its `source_id`, which is only correct if
the high bits really are the nested HEALPix index at every order. Summing the published map
back up and comparing against the catalog queried without a `GROUP BY`:

| | map summed | catalog direct |
| :--- | ---: | ---: |
| sources | 1,811,709,771 | 1,811,709,771 |
| with BP−RP | 1,540,770,489 | 1,540,770,489 |
| total G flux | 1.00213307311044e13 | 1.00213307311068e13 |
| colored G flux | 9.94290378118816e12 | 9.94290378119190e12 |

The counts agree exactly, and the source total is Gaia DR3's own published size, so every
source in the catalog landed in exactly one pixel — none dropped at a boundary, none
counted twice. No pixel is empty and no pixel lacks a colored source. The flux differs at
2.4×10⁻¹¹, which is what summing 1.8 billion doubles in two different orders costs: √N·ε is
about 10⁻¹¹. That is arithmetic noise, not a missing source.

The zero point this package uses, 25.6874, rounds the catalog's own 25.687367 — an error
of 3×10⁻⁵ mag, or three parts in a hundred thousand.

That is a validation of the chain, not of the sky. An end-to-end comparison against an
independent measurement of integrated starlight is still absent, and it stays absent until
a reference is obtained whose composition is stated precisely enough to compare against —
which a single quoted number is not.

**Sources without a color — a systematic error, not a rounding one.** The color
transformation is applied per star inside the aggregate, because transforming a sum is not
the same as summing transformations when the transformation depends on color. A source
with no BP−RP makes the polynomial null and SQL drops it, and the archive rejects both
`CASE` and `COALESCE`, so no default can be substituted in the query.

An earlier revision of this section called that *"about one per cent of a pixel's sources
and less of its flux"*. **That was measured on sparse high-latitude sky and generalized
without checking.** Counted across the whole order-8 build:

| region | sources dropped |
| :--- | :--- |
| all sky | **14.95 per cent** |
| densest 0.1 per cent of pixels | **53.7 per cent** |
| densest 1 per cent | 41.0 per cent |
| densest 10 per cent | 21.6 per cent |
| sparsest 50 per cent | 1.3 per cent |

So the map systematically underestimates the Galactic plane, where more than half the
sources are discarded, and the plane is where it is brightest. Sources lacking BP−RP are
predominantly faint, so the flux shortfall is smaller than the count shortfall — but it is
not one per cent and it is not uniform, which is the part that matters: a direction-
dependent deficit cannot be absorbed into an overall calibration.

**Fixed by assigning the local mean color**, which is what Masana et al. do. The query
returns two further sums and a mean: the unconditional G flux, the G flux of colored
sources alone, and the pixel's mean BP−RP. Their difference is the flux the polynomial
dropped, and it is scaled by the same polynomial evaluated at that mean color.

The mechanism is NULL propagation, not `CASE` or `FILTER`. Adding `0*bp_rp` to a flux makes
the term null exactly when the color is missing, so the sum covers colored sources alone.
That is plain arithmetic and parses everywhere; `CASE` is rejected by ESA and `FILTER` by
Gaia@AIP, so either would have tied the build to one archive.

Measured on the densest pixel in the sky (hpx 467974, 74,126 sources): **57.2 per cent of
its sources carry no color, and they account for 7.2 per cent of its flux.** The count
deficit is far larger than the flux deficit because colorless sources are predominantly
faint — which is why the earlier one-per-cent claim survived as long as it did. Seven per
cent is 0.075 mag on the brightest part of the map: real, worth correcting, and not the
catastrophe the source count alone suggests.

**Where the mean-color assumption is weakest, measured.** Degrading the corrected order-9
build to order 8 and comparing against the uncorrected chunked map gives a median
difference of +0.12 per cent, +5.2 per cent at the 99th percentile, and 1,571 pixels (0.2
per cent) differing by more than 10 per cent. The distribution is the correction's own
signature: negligible across the empty sky, several per cent where sources crowd.

The tail is more interesting than the median. Pixel 138978 has 229 sources of which 225
carry a color — 1.7 per cent dropped by count — yet those four colorless sources hold
four times the flux of the other 225 combined, and the correction raises the pixel by 596
per cent.

That contradicts something stated earlier in this section. Colorless sources are
predominantly faint **by count**, which is why the deficit went unnoticed for so long, but
**BP/RP photometry also fails at the bright end through saturation**. So a pixel can lose
most of its flux to a handful of bright sources while losing almost none of its count, and
the correction then assigns the mean color of many faint stars to a few bright ones whose
color it does not know.

Correcting is still clearly better than dropping — those four sources are 80 per cent of
that pixel's light, and the alternative is discarding them — but the assumption is least
reliable exactly where the flux concentrates. Pixels whose recovered flux dominates their
measured flux should be treated as uncertain, and the per-pixel counts that ship with the
map are what make that visible.

**The fix: weight the mean color by flux, not by count.** `AVG(bp_rp)` answers "what
color is a typical star here", but the quantity being scaled is flux, and flux is not
distributed like stars. The numerous faint red sources dominate the average while the
bright, bluer ones dominate the light. Replacing it with

	SUM(phot_g_mean_flux*bp_rp)/SUM(phot_g_mean_flux+0*bp_rp)

asks the question the correction actually needs. On pixel 138978 the count-weighted mean is
BP−RP = 1.452 while the flux-weighted mean is 0.924 — the light really is much bluer than
the population — and the correction factor falls from 1.469 to 1.188, so the count-weighted
form was over-correcting that pixel by 19 per cent. The NULL-propagation trick carries over
unchanged: with no colored source in the pixel the denominator is a `SUM` over an all-NULL
set, which is NULL rather than zero, so the expression degrades to no correction instead of
failing the query.

**Where the residual error lives, measured by magnitude.** Binning colorless sources by G
and summing their flux, over a block of 45,474 order-9 pixels and a second block elsewhere:

| | first block | second block |
| :--- | ---: | ---: |
| sources | 2,816,168 | 292,300 |
| colorless, by count | 1.38 % | 1.17 % |
| colorless, by flux | 0.19 % | 0.15 % |
| **dropped flux from G < 13** | **54.9 %** | **46.1 %** |
| carried by | 161 sources (0.41 % of colorless) | 15 (0.44 %) |

About four in a thousand colorless sources carry roughly half the dropped flux, and one
G = 7 star carries 18 per cent of it in the first block. Neither block samples the crowded
plane — both come out near 1.3 per cent colorless against 14.95 per cent all-sky — so these
fractions describe the quiet sky, where the deficit is a few bright stars rather than many
faint ones. That is what bounds the mean-color assumption: no weighting scheme recovers the
color of one specific saturated star from its neighbors.

**Those stars can be resolved exactly rather than assumed.** `gaiadr3.tycho2tdsc_merge`
carries `bt_mag`/`vt_mag` and is reachable from `gaia_source` through
`tycho2tdsc_merge_best_neighbour`; both are present on Gaia@AIP. Tycho-2 photometry converts
to Johnson V by the published ESA (1997, Vol. 1, §1.3, Eq. 1.3.20) transformation
V = V_T − 0.090 (B_T − V_T) — a catalog measurement, not an inferred color. Of the 161
bright colorless sources in the first block, 22 have such a counterpart and those 22 hold
58.8 per cent of the bright colorless flux, so about 32 per cent of all the dropped flux in
that block can be replaced by a measured magnitude.

A pixel with no colored source at all cannot be corrected by any local mean, and no global
mean is substituted — that would be the fabrication this package refuses elsewhere. The
per-pixel `ncolour` count still ships so a caller can see how much of a pixel rests on the
assumption.

**The bright-star gap, measured against the DR3 crossmatch.** Masana et al. report 35,000
Hipparcos stars absent from Gaia DR2, carrying about 20 per cent of the integrated
starlight. Against DR3, counted through `gaiadr3.hipparcos2_best_neighbour` on Gaia@AIP:

| | |
| :--- | :--- |
| Hipparcos stars with a DR3 counterpart | 99,524 |
| **without one** | **18,693 (15.8 per cent)** |
| flux they carry, of Hipparcos' total | **33.6 per cent** |
| brighter than V = 2 / 4 / 6 / 8 | 47 / 232 / 1,077 / 6,959 |
| as a fraction of the map's all-sky mean radiance | **5.6 per cent** |
| **with no ICRS position in `I/239/hip_main`** | **262** |

So DR3 halves the gap DR2 left, and the residual is 5.6 per cent of the sky rather than
20 — a real correction, still worth making, and much smaller than the reference implies
because the catalog improved between their work and ours.

Two earlier figures in this work were wrong and are superseded. A positional match against
Gaia sources brighter than G = 7 found 73 missing stars carrying 2.6 per cent; it counted
only the V < 6 subset and mistook reddened stars for absent ones. The crossmatch is the
correct instrument and gives more than double.

The 262 stars with no ICRS position are a requirement, not an edge case: `I/239/hip_main`
leaves `RAICRS`/`DEICRS` empty where Hipparcos' astrometric fit failed on a multiple, and
only the sexagesimal `RAhms`/`DEdms` remain. An exploratory script silently dropped three
of them and it took a row count to notice. Any implementation must read the fallback
columns.

**Known limitations.**

- The scattered term of Eq. 8 is approximated unless asked for. It returns to the line of
  sight some of what extinction removed, so attenuation alone **overstates** the dimming
  toward the horizon. Under the default transfer the effective depth κτ stands in for it
  (κ = 0.5 by default, the GAMBONS web service's value); `GAMBONSFull` computes it with
  `ScatteredIn`, Eq. 11. Masana et al. put the difference between their full and
  simplified scattering at under 0.1 mag arcsec⁻², and every result below 30° altitude
  carries `ExtrapolatedModel`.
- The color transformation is fitted for −0.5 < BP−RP < 5.0 and extrapolates outside it.
- A direction the map does not cover returns nothing and flags it, rather than reading as
  a dark sightline.

**Equation → function → test.**

| Equation | Go | Test |
| :--- | :--- | :--- |
| Masana Eq. 8, direct term | `IntegratedStarlight.AddRadiance` | `TestIntegratedStarlightDimsTowardTheHorizon`, `TestIntegratedStarlightReddens` |
| Shape normalization | `NewIntegratedStarlight` | `TestIntegratedStarlightReproducesTheMapValue`, `TestIntegratedStarlightIsIndependentOfGridResolution` |
| `source_id / 2^(59−2k)` | `GaiaBuild.ADQL` | `TestGaiaADQLDivisor`, `TestGaiaQueryIsAcceptedByTheArchive` |
| Gaia DR3 doc Table 5.9, as printed | `GaiaJohnsonV` | `TestGaiaJohnsonV`, `TestGaiaJohnsonVColorFactorDirection` |

**Still outstanding for this section.** The extragalactic background light is not
implemented and is not folded into anything else; it is a separate component with its own
spectrum and uncertainty when its reference is settled. Airglow currently takes a
caller-supplied zenith spectrum without separating continuum from lines, and without the
climatology / solar-adjusted / calibrated modes the architecture calls for.

---

## 12. Dataset and provider architecture

**`skybrightness/dataset/raster`** decodes georeferenced single-band GeoTIFFs — classic
TIFF, LZW and deflate, strips and tiles, 32/64-bit float samples, the floating-point
predictor — either wholly into a `Grid` or through a window for a composite too large to
hold. It is source-agnostic and **carries no units**, precisely because the products it
serves are satellite radiances and reading one as a sky brightness is the error this module
exists to prevent.

**`skybrightness/dataset/viirs`** turns NASA VIIRS annual nighttime-lights composites into
`GroundEmitter`s. Its contract is the §14 one: VIIRS is a *source input*, never a sky
brightness. A pixel radiance cannot determine a spectrum — high-pressure sodium, 3000 K LED
and metal halide give the same DNB reading and scatter completely differently under a
λ⁻⁴ law — nor an upward emission function, so both are required inputs and every emitter is
flagged `AssumedSourceSpectrum | AssumedEmissionFunction`. Bins outside coverage or
resolving to no-data are **dropped, not zeroed**: missing data is not measured darkness.



Large scientific datasets never become generated Go source. They are fetched by an explicit
provider layer through `remote`, which logs every download, and handed to the numeric layer
already resolved.

Anticipated products: Gaia-derived sky tiles, DGL maps, zodiacal lookup data, atmospheric
cross-sections, molecular spectra, lunar coefficients, VIIRS rasters, DEM data, cloud
fields, RT lookup tables.

The numeric API is decoupled from storage and assumes nothing about a local POSIX
filesystem — `remote` addresses everything as a bucket plus key.

**No hidden network dependency.** `Model.Estimate` is deterministic for a given scene and
dataset version and performs no acquisition. This is enforced behaviorally:
`TestEstimateWorksOffline` runs the six real components of `fullsky_test.go` under
`remote.SetOffline(true)`, then online, and requires byte-identical output. A structural
check complements it: `TestCoreDoesNotImportIOPackages` bans `remote`, `net`, `net/http`,
`fits`, `plan` and HDF5 from the core's whole import closure, and `os` as a direct import,
since `fmt` brings it in (#973). The specification requires reusing `coord`, `ephemeris`
and `epoch`, and they reach `remote` two ways, the two edges the check does not follow:
`epoch` loading Earth orientation (#1264), and `ephemeris` reading JPL kernels through
`ephemeris/jpl`. At runtime the core reaches outside only
through what its caller hands it, the scene's ephemeris provider, and through `epoch`'s
Earth-orientation load, both going through `remote`.

---

## 13. Validation strategy

| Level | Content |
| :--- | :--- |
| 1 — equation | Each equation checked against values computed independently from the paper. |
| 2 — published figures and tables | Reproduce reference plots or tables, e.g. Kocifaj 2022 Fig. 1, the Kocifaj 2025 amplification factors. |
| 3 — cross-model | Compare against ESO SkyCalc, GAMBONS output, published Kocifaj calculations, Illumina-v2. |

**Illumina v2 at Observatorio del Teide is a Level-3 target with numbers already in
hand.** Aubé et al. (2020), *Restoring the night sky darkness at Observatorio del Teide*
(arXiv:2005.14160), Table 5 gives the zenith decomposition at OT in Johnson-Cousins B, V and
R, in W m⁻² sr⁻¹:

| Band | natural `S_bg` (mag arcsec⁻²) | `R_bg` | `R_a` artificial | `R` total |
| :--- | ---: | ---: | ---: | ---: |
| B | 22.73 | 2.06e-07 | 3.89e-08 | 2.45e-07 |
| V | 21.93 | 2.22e-07 | 2.20e-07 | 4.42e-07 |
| R | 21.18 | 5.10e-07 | 2.24e-07 | 7.34e-07 |

The rows add up — `R_bg + R_a = R` exactly in all three — and the color is its own check
that they have been read correctly: artificial light in B is six times weaker than in V,
which is what a sodium-dominated inventory produces, and the Canaries legislate for it.
Tables 1 and 2 of the same paper carry ASTMON camera measurements at OT and ORM, and its
Fig. 6 apportions the V-band artificial zenith radiance: 97 per cent from Tenerife, La
Orotava 17 per cent, Güímar 11 per cent, Santa Cruz only 7.

**What stops this being a validation today** is not the numbers but the inventory behind
them. Reproducing `R_a` needs Tenerife's lighting as Illumina models it — per-municipality
flux, spectra and angular emission functions from that paper's Table A1 — and `dataset/viirs`
can supply spatial distribution and relative magnitude but not those. So this is a target
that becomes reachable when an inventory does, and it is recorded here so that the numbers
do not have to be found again.

**The GAMBONS web tool is a Level-3 target, not a data source.** Its "Calculate Radiance"
export returns azimuth, altitude and mag arcsec⁻² per pixel — the sky *after* GAMBONS' own
atmospheric propagation — so it cannot feed this module, which applies its own. It is
directly usable the other way round: run it for a site, date and atmosphere, run astrogo's
natural-sky components with matching parameters, and compare all-sky. Its MultiQuery mode
returns a time series in one file, which makes a night-long comparison a single export.

**A reference export, taken 2026-08-20, so the target is a number rather than an
intention.** Barcelona (41.38 N, 2.11 E, sea level), 21 August 2026 01:16 GMT+2, Sun at
−35.7° and Moon at −8.6° so both are down, band V (Johnson), RH 70 per cent, Continental
Clean aerosol, AOD 0.056 from the model, airglow `ESO_SkyCalc_100_10.dat` at 100 per cent,
high resolution. The export is 129,600 points on a 0.5° grid carrying azimuth, altitude,
radiance and magnitude:

| quantity | value |
| :--- | ---: |
| zenith, 0–5° | **21.13** mag arcsec⁻² |
| whole sky, 0–90° | **21.21** |
| horizontal irradiance | 1.457 µW m⁻² |
| mean upper-hemisphere radiance | 0.470 µW m⁻² |

| altitude band | median | p05 | p95 |
| :--- | ---: | ---: | ---: |
| 0–15° | 21.128 | 20.879 | 22.056 |
| 15–30° | 21.107 | 20.832 | 21.280 |
| 30–45° | 21.272 | 20.982 | 21.496 |
| 45–60° | 21.399 | 21.011 | 21.603 |
| 60–75° | 21.378 | 20.915 | 21.566 |
| 75–90° | 21.238 | 20.858 | 21.469 |

Medians rather than means: single bright stars spike individual pixels, and the brightest in
this export is 17.75 against a horizon of 22.15. The same effect puts Sirius at 13.1 in our
own map, so it is a property of star-catalog sky maps rather than of either model.

The profile is not monotonic in altitude — brightest around 15–30°, faintest around 45–60° —
because airglow's van Rhijn enhancement toward the horizon and atmospheric extinction pull
in opposite directions. Any comparison that assumes a monotonic limb-brightening will
disagree with GAMBONS for the wrong reason.

**The whole-sky comparison, run.** Both blockers are cleared — the airglow spectrum comes
from ESO SkyCalc and the extragalactic background is implemented — so all five natural
components plus atmospheric transport have now been run against this export.
`TestAgainstGAMBONSAllSky` builds the `GAMBONSWeb` preset and samples 24 directions in each
of GAMBONS' six altitude bands, equal-area within the band, fetching the 100 micron
intensity separately for every sightline; each band's median is compared against theirs,
and the bands are recombined by solid angle. Measured on the weekly validation run of
8 October 2026 (37833006517); the whole-sky figures of every weekly run since 31 August
agree with these to 0.01 mag.

| altitude band | astrogo | GAMBONS | difference |
| :--- | ---: | ---: | ---: |
| 0–15° | 21.233 | 21.128 | +0.105 |
| 15–30° | 21.267 | 21.107 | +0.160 |
| 30–45° | 21.502 | 21.272 | +0.230 |
| 45–60° | 21.583 | 21.399 | +0.184 |
| 60–75° | 21.622 | 21.378 | +0.244 |
| 75–90° | 21.520 | 21.238 | **+0.282** |
| whole sky, airglow on | 21.354 | 21.210 | +0.144 |
| **whole sky, airglow off** | **22.209** | **22.170** | **+0.039** |
| airglow's share of the irradiance | ×1.893 | ×2.149 | −12 % |

Both profile shapes are reproduced. With airglow off the sky brightens monotonically from
horizon to zenith, extinction being the only thing shaping it; with airglow on the profile
turns over at an interior band — ours faintest at 60–75°, theirs at 45–60° — because van
Rhijn's limb brightening and extinction pull opposite ways.

**Without airglow the two models agree, so the residual is the airglow.** The airglow-free
sky is +0.039 mag from GAMBONS' over the whole sky, and +0.118 and +0.170 in the two bands
they recorded an airglow-free run for, 0–15° and 75–90°. With airglow every band is fainter
than theirs, by 0.10 to 0.28 mag.

*Airglow, compared as flux rather than as a difference of magnitudes.* How much airglow
"adds" in magnitudes depends on the airglow-free sky underneath it, so differencing the two
runs' magnitudes does not compare the airglow itself — an earlier version of this section did
exactly that and made the agreement look far better than it is. Ours is taken from the
component directly; GAMBONS' is the flux difference of their two exports, available only for
the two bands they recorded both runs for.

**The normalization is low.** Our airglow is fainter than GAMBONS'. At the 0–5° zenith cap
`TestAgainstGAMBONS` measures airglow brightening the sky by 0.37 mag against their 0.61,
which in flux is a factor of about 1.7. Both models drive airglow from an ESO SkyCalc
spectrum, so this is a parameter difference rather than physics: their reference is
`ESO_SkyCalc_100_10.dat` and this test asks SkyCalc for 100 sfu, which need not be the same
normalization. `TestGAMBONSAllSkyWithAirglowMatched` puts the two on a common footing by
scaling ours to match theirs in the 75–90° band, a factor of 1.311, after which every band
is within −0.133 to +0.170 mag of GAMBONS and the whole sky is at −0.025. Airglow is a free
parameter in both models, so this is the first thing to reconcile.

**The slope is a third of a magnitude steep.** The airglow is extinguished along its slant
path, through the same Rayleigh and aerosol depths as the other extra-atmospheric
components, and at the scene's κ. Our airglow relative to theirs still swings **−0.348 mag**
from the 75–90° band to the 0–15° one, so ours rises toward the horizon a third of a
magnitude more than theirs: the van Rhijn layer height, or their own angular treatment.

**What changed since this comparison was first run.** It was first run on 21 August 2026,
and its account then rested on two mechanisms, both since removed. The airglow reached the
observer without crossing the atmosphere, and ran 1.55 times theirs in the 0–15° band; it
has been extinguished along its slant path since that evening. And nothing was scattered
back into the beam; the `GAMBONSWeb` preset, the next morning, carries the web service's
κ = 0.5 for that term. That run's figures were a whole sky +0.054 with airglow and +0.256
without, and the first was partly cancellation between the two. With both mechanisms
gone the airglow-free sky agrees, and what is left is the airglow normalization above.

**A third, smaller item.** Diffuse galactic light comes out at 2.3 per cent of the whole-sky
V radiance against integrated starlight's 18.4. Leinert et al. put DGL at 20–30 per cent of
integrated starlight, which would be 3.7–5.5 per cent here, so ours is low by something
between two fifths and three fifths. It is too small a term to account for the residual
above, and it is recorded rather than adjusted.

**What the comparison cannot resolve.** The band medians carry a standard error near 0.08 mag
at 24 samples, the Johnson V response is a tophat standing in for the real curve, and the
aerosol type is matched by name rather than by GAMBONS' own single-scattering albedo and
asymmetry. Differences below about a tenth of a magnitude are not attributable.

The location fields on that form are read-only and set through its "Change location" dialog.

**The airglow=0 run, and the first external check this map has had.** Repeating the export
with the airglow factor at 0 and everything else unchanged leaves ISL, DGL, EBL and zodiacal
light, propagated:

| zenith angle | airglow 100 % | airglow 0 % | difference |
| :--- | ---: | ---: | ---: |
| 0–5°, overhead | 21.13 | **21.74** | 0.61 |
| 0–90°, whole sky | 21.21 | **22.17** | 0.96 |
| 60–90°, near horizon | 21.15 | **22.35** | 1.20 |
| horizontal irradiance | 1.457 | 0.678 µW m⁻² | ×2.15 |

Two things confirm both runs are behaving. Airglow matters more near the horizon than
overhead, 1.20 mag against 0.61, which is the van Rhijn enhancement. And with airglow off
the altitude profile becomes monotonic — 22.65 median at 0–15° altitude rising to 21.82 at
75–90° — because extinction is then the only thing shaping it, where the airglow run was
non-monotonic from the two effects opposing each other.

Now the check. Write the ground-level astronomical total as

	GAMBONS = ISL_extra-atmospheric × (1 + f) × T

with f the ratio of DGL + EBL + zodiacal to integrated starlight and T the all-sky mean
transmission. Our published map gives ISL alone, extra-atmospheric, at 22.77 whole-sky, and
GAMBONS gives 22.17, so (1+f)·T = 1.738 and f follows once T is chosen:

| map | (1+f)·T | implied f at T = 0.70 / 0.75 / 0.85 |
| :--- | ---: | :--- |
| **corrected, published** | 1.738 | **+1.48 / +1.32 / +1.04** |
| the inverted map | 0.766 | +0.09 / +0.02 / −0.10 |

Against the literature — DGL 0.2–0.3 of ISL (Leinert et al. via Toller 1981), zodiacal
roughly 0.5–1.5 depending on ecliptic latitude and elongation, EBL a few per cent, so f of
about 0.75–1.85 — the corrected map lands inside the expected range across every plausible
transmission. **The inverted map requires DGL, zodiacal light and the extragalactic
background together to contribute nothing at all, and at the higher transmissions to
contribute negative flux.** Leinert's figure for DGL alone rules that out.

That is an external falsification of the inverted map and an external corroboration of the
corrected one, from a model that shares neither our code nor our transformation. It is not
yet the full Level-3 comparison — that still needs our own five components run for this
scene — but it is the first number from outside this repository that the map has had to
survive, and the sign error would not have survived it.

Two conditions must match for that comparison to mean anything. GAMBONS excludes the Moon
and the Sun, so astrogo must be queried with only its natural-sky components registered —
`ScatteredMoonlight` off. And GAMBONS' airglow is an ESO SkyCalc spectrum computed for
Paranal (2640 m, 350–1050 nm, 100 sfu by default) scaled by a percentage; the same spectrum
has to be handed to astrogo, because airglow is a free parameter in both models rather than
a prediction. Comparing two different airglow assumptions would measure nothing.

GAMBONS' band set fixes what can be compared without a passband of our own: **UBVRI** and
**Gaia G** in the Vega system; **SQM**, **TESS-W**, **RGB** and **Sloan ugriz** in AB.
UBVRI and RGB use filters normalized to unit peak transmission; Gaia G and Sloan do not —
which changes the zero point, not just the shape.
| 4 — observational | Infrastructure for calibrated all-sky cameras, SQM networks, photometry, spectrometers, extinction measurements, AERONET. |

Validation is **spectral and directional**, not V-band-at-zenith. A model can obtain the
right V magnitude with the wrong spectrum, and the instrument layer depends on the
spectrum. Directional cases: zenith, 30°, 15°, near horizon, toward and away from a light
dome, toward the zodiacal light, Galactic plane, high Galactic latitude, several Moon
separations.

Reference sites spanning real conditions: Paranal, Armazones, Mauna Kea, La Palma, an urban
European site, a remote dark site, a high-aerosol site, a humid site, a high-altitude dry
site, both hemispheres. The model is not tuned to one observatory and then claimed global.

**Phase 0 proves none of this.** It proves unit correctness, integration correctness,
linear additivity, determinism, projection consistency and allocation behavior. It ships
no physics, so it makes no accuracy claim whatsoever.

---

## 14. Legacy classification

The previous package (3,911 LOC) had approximately the right architecture and almost none
of the physics.

| Disposition | Items |
| :--- | :--- |
| Superseded, re-derived | Spectral grid and integration, provenance, quality, uncertainty shapes. |
| Moved to their proper packages | Instrument → `optics`; passband and derived outputs → `magnitude`; transmission → `atmosphere`. |
| ~~Legacy-only, explicitly named~~ | **Not carried out, and the record should say so.** The plan was `KS91 → LegacyKS91` with the constant airglow kept as a named climatology fallback. Neither exists. KS91 was deleted outright rather than preserved under a legacy name, because a closed-form V-band fit has no spectrum to project and keeping it would have meant shipping a component that cannot answer the question this module asks; and the constant airglow became a fetched SkyCalc spectrum rather than a fallback, so there is nothing left to fall back *to*. |
| Deleted | `bortle.go`, `natural.TophatJohnson`, `natural.NewFastEngine`, `mode.go` (replaced by `Fidelity`), `scratch.go`, `atmos.RayleighOnly`, `limitingmag.go`. |

`plan.LimitingMagnitudeConstraint`, `plan.ScoreObservable` (no longer exists — scoring is
now `plan.Scorer`), example 18 and the meteor-shower forecast, then example 21, were
removed with it. **Example 18 has returned, and so has `plan.LimitingMagnitudeConstraint`,
differently shaped** — it takes a `SkyDepth` rather than a light-pollution floor, and by
default scores on a soft ramp rather than rejecting (see `docs/ROADMAP.md` §28). The
meteor-shower forecast has not returned, and the condition
originally written here — "once Phases 2–3 make a defensible limiting magnitude possible" —
has since been half-met in a way worth stating precisely rather than leaving as a promise
nobody is tracking.

The *sky* half is done: Phase 3 shipped and validated, and what remains of Phase 2 is
reference data rather than code. The *detection* half was never the sky's problem: it ships
for a camera and has not been started for the eye (§16). A limiting magnitude is a contrast
threshold against a background, not a property of the background — it depends on the eye or
the detector, the exposure, the aperture and the observer's own acuity, none of which is in
this module's scope. The obvious candidate is precisely the wrong one: V1 converted through
Schaefer (1990) from an SQM reading, which consumes a V-band scalar and would discard the
spectrum this module exists to preserve.

So **`plan` imports nothing from `skybrightness` today**, and that is the honest state
rather than an oversight. The gap and what would close it are recorded in §16.
`plan.MeteorShower.ObservedRate` takes a limiting magnitude directly, which decoupled
meteor-rate arithmetic from sky brightness entirely and is why nothing in `plan` is
currently blocked on any of this.

---

## 15. Phase roadmap

**What the module can and cannot do today.** All seven components are implemented and the
engine runs them together. Assembled over Paranal on a moonless night — a reference airglow
spectrum, a stand-in uniform dust map and one modest city 30 km away — it produces:

| Component | Radiance at 554 nm | Share | mag/arcsec² |
| :--- | ---: | ---: | ---: |
| Airglow | 1.52×10⁻⁹ | 40.5% | 22.52 |
| Zodiacal | 1.34×10⁻⁹ | 35.6% | 22.66 |
| Artificial | 8.18×10⁻¹⁰ | 21.8% | 23.19 |
| Diffuse galactic | 7.79×10⁻¹¹ | 2.1% | 25.74 |
| Moonlight | — | — | absent, new Moon |
| **Total** | | | **21.48** |

Paranal's real moonless V sky is 21.5 to 22.0 mag arcsec⁻², and Leinert et al. and Masana et
al. both put airglow first among the natural terms with zodiacal light second. Both the
total and the ordering come out right, which is a stronger check than any single component's
because a term entering with the wrong scale would leave the total plausible while the
composition was wrong. `TestFullSkyComponentShares` asserts it.

One term is still absent: **integrated starlight**, which needs a map. `dataset/starlight`
holds the map type, its loader and a Gaia TAP builder; what it does not yet hold is data.
Until it does, the Milky Way is missing from the sky this engine draws, and a sightline
along the galactic plane is underestimated accordingly.

Performance: 287 µs per direction with all five components and per-scene caches warm, 40
allocations.

| Phase | Content | State |
| :--- | :--- | :--- |
| 0 | Architecture and spectral foundation | **Done** |
| 1 | Atmospheric foundation, into `atmosphere` | **Done.** Scattering, transfer, scale heights and van Rhijn; absorption reads through `dataset/crosssection`. Ozone's cross section ships only as `atmosphere`'s 10 nm average of the 223 K file that `dataset/crosssection` fetches (§11.5, §16), and every component that crosses the ozone layer applies it (#632) |
| 2 | Natural moonless sky (GAMBONS, Gaia DR3) | **Largely built.** DGL, zodiacal light and airglow are implemented and validated; `dataset/starlight` holds the map type, its loader and a Gaia TAP builder. What remains is reference data, not code: an ISL map (requested, or buildable), Kawara's `c` decade (resolved), and band transformations |
| 3 | Modern Moon (Jones 2013, ROLO, Winkler 2022) | **`ScatteredMoonlight` shipped** — ROLO reflectance + single-scattering transfer with Winkler's multiple-scattering factor. Against Krisciunas & Schaefer (1991)'s measured moonlit sky it reads 0.19 mag faint in V on average, within its uncertainty budget, once ROLO's absolute scale carries Velikodsky et al. (2011)'s correction as Jones et al. (2013) apply it (#938). The solar spectrum is now supplied by `dataset/solar` from CALSPEC. Remaining: Winkler's own model is empirical at one site, so the multiple-scattering factor is a correction rather than a transfer solution |
| 4 | Artificial clear sky (Kocifaj 2022, VIIRS as source) | **`ArtificialSkyglow` + `dataset/viirs` shipped.** Absolute scale is uncalibrated, but not for the reason an earlier revision of this row gave: Eq. 2 is not missing an area term, and §17 records why that reading was wrong. The real blocker is narrower and is a literature gap rather than a transcription one — Kocifaj & Bará say `L_i` can be inferred from satellite radiance data and cite Elvidge et al. (2017), which is an instrument and product description carrying no DNB-pixel-to-line-of-sight-radiance conversion. A recipe for **part** of it does exist and was missed when this row was written: Aubé et al. (2020) §2.4, Eqs. 4 and 8–11, correct the DNB signal for atmospheric extinction and for the subgrid obstacles that block the low-angle light the satellite would otherwise see, giving `Ra_corrected = Ra·F_T·F_o` with `F_o = (1 − cos70°)/[1 − f_o·cos θ_lim + (f_o−1)·cos70°]` and `θ_lim = arctan(d_o/h_o)`. It transplants mechanically — this component is homogeneous in source strength to 2e-16, so such a factor applies per emitter rather than to a result, which is better than that paper's own single-obstacle-set correction to model output and avoids the 10 per cent residual they attribute to it. **It does not lift the blocker**, for two reasons: `F_o` integrates over the 0–70° cone VIIRS samples, so it anchors magnitude and says nothing about the upward emission function, and near-horizontal emission is what carries skyglow far; and Illumina takes spectral power distribution and angular emission from its own inventory regardless. It also needs per-region obstacle height, spacing and filling factor, which is a further dataset. So `dataset/viirs` still uses a stated substitute; directional structure is meaningful, absolute scale is not. Fig. 1 is checked against the properties the paper states about it (`TestKocifaj2022Fig1Curves`); a digitized comparison remains |
| 5 | Clouds (Kocifaj 2007 + 2025) | **Done and validated as far as the papers allow.** `skybrightness.CloudySkyglow` implements Kocifaj (2007) Eq. 27 and the 2025 extension to a fractional deck. Against the paper's own Žilina configuration it amplifies the zenith **123×** over the town against their "more than fifteenfold", raises horizontal illuminance **58.0×** against their "more than fourfold", and **screens beyond about 45 km** — both signs, monotonic between them. The crossover sits further out than their 18.5 km and cannot be reconciled without the cloud albedo and shielding split they do not state; §11.2 records the sweep. The contour figures are not digitized, so the 2008 paper's description of the cloudless sky is checked instead, in its own configuration. Two departures are in the component's provenance: Beer-Lambert opacity in place of their stochastic 3D cloud field, and a CF weight on `L_infinity` that their printed Eq. 3 lacks |
| 6 | External high-fidelity RT (Illumina-v2, precomputed) | Planned |
| 7 | Operational observatory calibration | Planned |
| 8 | Performance: LUTs, surrogates, caching, loop optimization | **Partly done, and now with the number it was waiting for.** Caching was built in rather than deferred: `coord.Context` is reused per epoch, every natural component holds a `frameCache`, and `ScatteredMoonlight` caches its per-scene geometry — correctness-shaped decisions that were never Phase 8 work. The row previously said no optimization should start before a measurement justified it. `CloudySkyglow` produced one: **9.35 ms per direction** against the analytic solution's 9.9 µs, a factor of 942, because its cost is a height integral per wavelength. Loop optimization alone took it to **0.72 ms, 13× faster**, by hoisting out of the spectral loop everything that does not vary across it — the airmass of each leg, both phase functions, and the exponential profile shapes, which factor into a wavelength-independent decay times a per-wavelength column. Verified exact: 32 sampled radiances moved by at most 1.9 ulps, which is reassociation rather than a change in the model. What remains is LUTs and surrogates, and the measurement to justify *those* has not been taken |

Delivery order departs from the numbering: Phase 1, then 4, then 3, because their literature
was in hand. Phase 2 is last because it is not one model but five — integrated starlight,
diffuse galactic light, extragalactic background, zodiacal light and airglow — each with its
own literature and its own dataset:

| Phase 2 ingredient | What it needs |
| :--- | :--- |
| Integrated starlight | GAMBONS' equations, plus precomputed all-sky Gaia DR3 tiles. `catalog/gaia` does cone searches; an all-sky integral needs a different, prepared product. |
| Diffuse galactic light | Its own scattering model over a dust map. |
| ~~Extragalactic background~~ | **Resolved.** `skybrightness.ExtragalacticBackground` implements it, isotropic with direct attenuation. The nine values were confirmed against the paper’s own LaTeX source and every one matched the summary that had been recorded here; `TestKoushanTableIsTranscribedCorrectly` now guards them row by row, because a wrong digit in a component worth one per cent of the sky changes no total while making the component wrong. Table 3 is nu*I_nu in nW/m2/sr, so it is divided by the pivot wavelength to become a spectral radiance — checked against a hand-worked 27.70 mag arcsec⁻² at r. The original note is kept below because the reasoning it records is why the check happened. | **Was: decided, values not yet verified.** Koushan et al. (2021), MNRAS 503, 2033 (GAMA/DEVILS): integrated galaxy light over 0.3-2.2 um, which spans the optical grid, superseding Driver et al. (2016b) in that range by a stated 5-15 per cent. Table 3 gives per-band EBL in nW m^-2 sr^-1 for u, g, r, i, Z, Y, J, H, Ks with pivot wavelengths from 0.3577 to 2.1549 um — six of the nine fall inside 330-1000 nm, so the component interpolates between roughly six published points rather than a dense spectrum, and that coarseness belongs in its error budget. **The numbers themselves reached this document through a fetched summary of the publisher's page, not through the paper's own text, and must be confirmed against the preprint before any of them enters the code.** A summarizer's table is not a primary source, and the rule about never fabricating a coefficient does not weaken just because a plausible table was easy to obtain. |
| Extragalactic background, uncertainty model | **Decided.** Integrated galaxy counts are a floor by construction — galaxies that were not detected were not counted — so the value is reported as a lower limit rather than a central estimate, with the very-high-energy gamma-ray absorption constraint carried as one-sided headroom for anything undetected. Koushan et al. state the VHE data are consistent with their IGL across u to Ks "without the need to include any significant additional source of diffuse light", which is the bound this uses. This differs deliberately from the other components' symmetric uncertainties, because the measurement is asymmetric and pretending otherwise would misreport it. |
| Zodiacal light | A solar-elongation-dependent model, e.g. Leinert et al. (1998). |
| Airglow | **Decided, not yet wired.** ESO SkyCalc, Noll et al. (2012), A&A 543, A92 — the Cerro Paranal sky model, already cited here — which carries the pseudo-continuum, the emission lines and the solar-activity scaling in one place rather than requiring a line atlas and a continuum to be reconciled onto one grid. Its interface and terms of use need checking before anything is wired. |
| Airglow, solar activity | **Decided.** F10.7 enters as a scene input. Airglow tracks the solar radio flux and it is the single largest source of its variability, so a caller with a real date gets real variability and the module never invents a solar cycle it cannot know. |
| Airglow, why its lines are representable | Worth recording because it looks like the case this module rejected for O₂ and H₂O and is not. Those were refused because absorption band-averaged onto a nanometer grid is systematically wrong: `exp(−τ)` is convex, so averaging the cross section overestimates absorption. Airglow is **emission**, and emission adds linearly, so band-averaging the OH Meinel bands and the O I lines onto the optical grid is exact. The narrow-line objection does not transfer between the two. |
| Airglow, where the fetch lives | SkyCalc is a *service*, and evaluation performs no I/O. The spectrum is therefore resolved under `skybrightness/dataset/` and handed in through the `Scene`, the same way `dataset/solar` supplies the CALSPEC spectrum the Moon needs. A per-scene SkyCalc call during `Estimate` would break the property `TestEstimateWorksOffline` exists to hold. |
| Airglow, the SkyCalc interface | **Checked against ESO's CLI documentation.** Parameters: `msolflux` is the monthly averaged 10.7 cm solar radio flux in sfu, default 130.0 — which is the F10.7 the scene will carry, under the service's own name. `incl_airglow` toggles the upper-atmosphere term. `wmin`/`wmax` accept 300 to 30000 nm and `wdelta` defaults to 0.1 nm, so the 330-1000 nm grid sits inside the range at finer sampling than it needs. The response is a **binary FITS table returning `FLUX_AEL` (upper-atmosphere emission lines) and `FLUX_ARC` (airglow residual continuum) as separate columns** — the continuum-and-line separation this design called for arrives from the service rather than having to be constructed. Worth noting that a binary FITS response is only readable here because `fits.Read` was taught to decode BINTABLE extensions earlier in this work; before that it returned headers and skipped every payload, so a SkyCalc response would have parsed to nothing at all. |
| Airglow, what is still unknown | Two things the CLI documentation does not state and which must be settled before wiring: **the HTTP endpoint the CLI posts to**, which is not on that page and has to come from the client's source rather than be guessed, and **the terms of use** — no rate limit, acknowledgment or citation requirement is stated there. Given that this project has already been throttled once today by a shared research service for asking too often without identifying itself, the second is not a formality. |
| Hipparcos bright stars, why not Gaia Sky | The ZAH/ARI Gaia Sky repository mirrors van Leeuwen (2007) — the right reduction, 8 MB, versioned and checksummed — and needs no TAP service, so this will be asked again. Its binary format **is** fully specified (LOD-catalogs documentation): a `-1` token, version, star count, then per star three doubles of cartesian position, velocity and proper motion, four floats named `appmag, absmag, color, size`, HIP number, Gaia source id and a UTF-16 name, big-endian. Reading that specification is what rules it out. **`color` is not a color index** — it is *"8 bits per channel in RGBA … encoded into a single float using the libgdx Color class"*, so B−V is gone and no band transformation is possible. **`size` is *"a derived quantity, for rendering"*.** The photometric **band of the magnitudes is never stated**, and a zero point is band-specific, so the conversion to radiance cannot be performed at all. Worst of all, `gaiasky-catgen` applies astrophysical corrections when generating: extinction `Ag = min(3.2, 150/|sin b| × 5.9e-4)` and reddening `E_BP−RP`, negative parallaxes replaced by a default 0.04 mas, and filtering by parallax relative error. Integrated starlight needs the light that actually arrives above the atmosphere — **observed** magnitudes, extinction included — so a de-reddened magnitude overestimates it, worst along the Galactic plane where extinction is largest and the map is brightest. The generator is open (`codeberg.org/gaiasky/gaiasky-catgen`), so the band could be established from its source, but the corrections disqualify the product regardless. VizieR I/311/hip2 is used instead: van Leeuwen (2007), documented columns, stated units, no corrections applied. |
| Airglow, the SkyCalc protocol | **Read from the client's source, version 1.4.** Host `https://etimecalret-002.eso.org`; `POST /observing/etc/api/skycalc` with the parameters as a JSON body, which returns `{status, tmpdir}` rather than data. The spectrum is then fetched from `/observing/etc/tmp/{tmpdir}/skytable.fits`, and finally `GET /observing/etc/api/rmtmp?d={tmpdir}` releases it. The almanac is a second endpoint, `/observing/etc/api/skycalc_almanac`. |
| Airglow, the obligation nobody documents | **The third call is not optional.** Each request makes ESO allocate a temporary directory on their server, and it is the client that deletes it. A client which fetches its FITS and stops leaves that directory behind on every call. Nothing on the help page says so — it is visible only in the client's source — and it matters more here than for a person running the tool by hand, because a library calls it once per user rather than once per afternoon. Whatever wraps this must delete the directory even when the fetch fails. |
| Airglow, a unit trap | The client notes its own break: output wavelengths are nanometers in version 1.4 and were **micrometers** in 1.3. A reader that assumes either silently is out by a thousand, which is the class of error this module treats as unacceptable elsewhere. The unit has to be asserted, not inherited. |

Nothing here is blocked on a decision — it is blocked on obtaining five sources and their
data, and §2 forbids standing in for any of them with a fitted constant. The arXiv listing
for GAMBONS (2101.01500) is reachable but its PDF does not yield equations to automated
extraction; a supplied copy would unblock the starlight term, as it did for Kocifaj and
Kieffer & Stone.

### Phase 0 baseline

Framework cost with five trivial components on the 671-sample default grid, before any
physics. Recorded so later phases can distinguish a machinery regression from the expected
cost of real models.

| Workload | ns/op | allocs/op |
| :--- | ---: | ---: |
| Single direction | 21,570 | 20 |
| 100 directions | 1,302,310 | 2,008 |
| Full sky, 18 rings | 9,945,475 | 16,570 |
| Single band | 1,675 | 17 |
| Full spectrum | 10,405 | 18 |
| Surface-brightness projection | 3,870 | 2 |
| Electron-rate projection | 5,030 | 3 |

Nothing is optimized yet; that is Phase 8. The point is numbers before opinions.

---

## 16. Unresolved dependencies

| Item | Blocks | What would unblock it |
| :--- | :--- | :--- |
| ROLO `c₁–c₄` at full precision | Nothing outright; caps Phase 3 accuracy | The display equation following "the eight constant 311g coefficients are", or the ASCII export of Table 5. |
| Lunar orientation in `ScatteredMoonlight` | The libration terms of `magnitude.ROLOReflectance`, which the component leaves at zero, and the size of `Φ`, which it takes from the phase angle: each worth up to about 0.03 in `ln A` | **A layering gap, not a data gap.** `plan.MoonLibration` computes the libration and the Sun's selenographic colongitude from the IAU rotation elements, but `plan` is a higher layer than this module. The rotation elements in a package both can import, or PCK support in `ephemeris/jpl`, would close it. |
| ~~Solar spectral irradiance at the 32 ROLO bands~~ | **Resolved.** `skybrightness/dataset/solar` fetches the CALSPEC reference (`sun_reference_stis_002.fits`) and `solar.NewScatteredMoonlight` samples it onto the ROLO bands. `magnitude.ROLOIrradiance` still takes the spectrum as a parameter, since ROLO's absolute scale depends on the choice and the engine performs no I/O. |
| ~~O₃ absorption cross section~~ | **Resolved.** `skybrightness/dataset/crosssection.Ozone` fetches it and `crosssection.OzoneTemperatureK` pins the choice at 223 K. The reasoning below is kept because the temperature is a judgment, not a lookup. | Serdyuchenko et al. (2014), AMT 7, 609 and 625: 213–1100 nm at 0.02–0.06 nm in the UV–visible, eleven temperatures from 193 to 293 K in 10 K steps, better than 3 per cent absolute over most of the range. It spans the 330–1000 nm grid with no extrapolation at either end, and it is on MPI-Mainz, whose format `dataset/crosssection` already parses. **223 K** is the temperature to ship: ozone peaks near 22 km where the stratosphere is roughly 220–230 K, and 223 K is the nearest *measured* point to the ~226 K effective temperature used in total-column retrieval — interpolating a table to 226 K would be inventing data to gain nothing. The choice rests on the Chappuis band being far less temperature-sensitive than the UV Huggins band, which should be confirmed against Part 2 once the data is in hand; if it does not hold, the cross section has to be weighted per scene against `atmosphere`'s vertical profile instead. |
| O₂ and H₂O absorption | Nothing in the visible continuum; narrow bands only | **Not a data gap — a capability gap.** These are line absorbers: O₂ at 688 and 762 nm, water vapor at 720, 820 and 940 nm. Beer–Lambert with a cross section band-averaged onto a 1 nm grid is systematically wrong and always in the same direction, because `exp(−τ)` is convex — averaging the cross section first overestimates absorption. Representing them needs a band model or a correlated-k treatment, which is a different capability from `atmosphere.CrossSection` rather than a dataset for it. HITRAN supplies the line lists whenever that capability exists. |
| ~~A HEAD-less fetch in `httpblob`~~ | **Resolved.** Harvard Dataverse answers 403 to HEAD while serving ranged GET normally, and `httpblob.headObject` reached its ranged fallback only on 405. Fixed upstream in `blob/httpblob` v0.1.1. The local SFD map now matches IRSA over the 1,979 directions already cached: median ratio **1.00001**, 5th to 95th percentile 0.956 to 1.056 — the spread is interpolation across a 2.37 arcminute pixel, since IRSA returns the containing pixel's value and this interpolates between them. The worst case, 1.25, is at b = 6.2 degrees in the Galactic plane where the gradient is steepest. |
| **Cell-averaged incoming field** | The accuracy of the Eq. 11 integral, not its speed | A `StarMap`/`DustMap` that can return the mean over a solid-angle cell rather than the value at a point. Measured, the hemispheric quadrature converges better than quadratically against a smooth field — 0.55 per cent at the default twelve rings, 0.026 at forty-eight — and **does not converge at all** against a field with an edge in it, wandering around a per cent however fine the grid gets. The real field is nothing but edges: a HEALPix star map and a dust map are both piecewise constant. Refining the quadrature cannot fix that, because the error is where the samples land relative to an edge rather than the step size; averaging the field over each cell can. In practice the pixel edges are far smaller than a quadrature cell and average out — twelve rings and twenty-four differ by 0.04 per cent against the published star map — so this is a known ceiling rather than a live defect. |
| ~~VizieR V/50 position columns~~ | **Resolved.** `RAJ2000`/`DEJ2000` exist and the multi-band bright-star path runs end to end: B, V and I for all 74 stars Gaia cannot see, R for 66. Every R gap is accounted for — four have a null `R-I` in the catalog, one is fainter than its completeness limit, and three are multiples where Hipparcos reports combined light while the catalog reports components. Two bugs were found doing it, both in the match: positions were not propagated from the Hipparcos epoch, which lost α Cen A at 32″ of proper motion; and matching on position alone then picked α Cen **B**, 0.02″ nearer than A. The match now propagates and discriminates on V. |
| ~~SkyGlow Simulator governing equations~~ | **Resolved.** Kocifaj (2007), *Appl. Opt.* **46**, 3013–3022 is in hand — the author's own preprint, which carries the full Section 2 derivation the PNAS 2025 paper points back to. It is the only one of the four that was needed, and the other three are now positively ruled out rather than merely deprioritized: this paper already handles "real finite-dimensional surface sources … in contrary to frequently used point-source approximation", which is what Kocifaj (2008) was wanted for; it works in the first scattering order, which the 2018 JQSRT abstract calls sufficient below 30 km; and it treats the cloud reflectance `ρ` as an input rather than deriving it, adopting scalar values directly, which is exactly the shape of `atmosphere.CloudLayer.Albedo`. See §11.2 for the equation map. |
| A published AOD climatology asset | Nothing — deferred, not blocked | **Decided against for now (2026-08-26).** `atmosphere.CleanMountainAOD550` and its siblings are judged sufficient as the offline path, and `cams.AOD550` already serves anyone who wants the real hour. The design, if it is ever wanted: a **monthly median** of CAMS `aod550` on its own 0.4-degree grid, published as a release asset the way `starmap-v2` is, so the zero-setup path stops being a stated guess. Monthly because the seasonal cycle is the dominant signal — the Indo-Gangetic 1.07 measured here is a *January* number and the Saharan maximum moves thousands of kilometers by July, which is what broke this module's first grid-orientation test. Median rather than mean because AOD is skewed and a few dust events drag a mean above any typical night; 10th and 90th percentiles alongside it would let a caller carry a spread instead of a number pretending to certainty. Roughly 58 MB raw for twelve months and three percentiles, and smooth enough to compress toward `starmap-v2`'s order. Two things to settle first: the exact wording of the Copernicus license on redistributing a derived product, which is the whole basis for publishing one instead of sharing credentials, and whether a three-day sampling across the four available years (~700 MB fetched) is enough for the median or whether it wants every day (~2.1 GB). |
| **Cloud reaches only the artificial term** | A physically consistent cloudy sky, and any preset for one | **Not a data gap — a capability gap.** `scene.Atmosphere.Clouds()` is read in exactly one place in this module, `CloudySkyglow.deck`, so a deck in the atmosphere changes artificial skyglow and nothing else: moonlight, integrated starlight, diffuse galactic light, zodiacal light and airglow are all evaluated as though the sky were clear. Three different problems sit behind that one sentence. **Extraterrestrial light under cloud** — starlight, zodiacal, extragalactic, and the Moon's direct beam — needs the deck as an attenuator, and the line-of-sight opacity already exists as `cloudDeck.opacity`; what makes it more than plumbing is that a broken deck is binary per realization while that function is the ensemble mean, so a fractional cover would return a sky nobody standing under it ever sees. **Moonlight under cloud** is a different model rather than a factor: the Moon sits *above* the deck and lights it from above, making the cloud base a bright extended source, which is the mirror image of the ground-source geometry Kocifaj (2007) solves and is not reachable from it by changing the limits of integration. **Airglow** is a third case again, since its emitting layer at 87 km is above any deck, so what a cloud does to it is block it rather than scatter it. Until those exist, note what is and is not constructible today: no preset registers `CloudySkyglow`, and it shares the `Artificial` `ComponentID` with `ArtificialSkyglow` so `NewModel` refuses to hold both — a cloudy model must be assembled by hand, swapping the artificial term rather than adding to a preset. Such a model runs, and its artificial term is right, but a total from it is internally inconsistent and should not be quoted. |
| ~~A detection model for limiting magnitude~~ | **Resolved for imaging.** `optics.Instrument.SNR` and `LimitingSignal` are the CCD equation of Merline & Howell (1995) and its closed-form inverse; `plan.SkyDepth` is the one-method interface `plan` declares for itself, `plan.LimitingMagnitudeConstraint` scores against it, and `skybrightness/skyplan.Imaging` bridges the two. `plan` imports no sky-brightness package at all. The conversion needs no zero point of its own: one estimate yields both a surface brightness and a detector background through the same instrument and the same spectrum, which is a calibration. That calibration is made at the ground, while the magnitudes it is compared against are a catalog's, above the air, so the source is dimmed by the scene's own air toward it before the comparison; until #893 it was not, and the depth was 0.11 mag too deep at the zenith and 0.57 at ten degrees through a V filter at Paranal. |
| **Visual limiting magnitude** | A naked-eye or eyepiece depth, and with it a meteor-shower forecast example | **The reference is in hand and this is still not a small job.** Crumey (2014), *MNRAS* **442**, 2600 (doi:10.1093/mnras/stu992, arXiv:1405.4209) is open access, and it is the right model: it replaces Hecht (1947) — the formula Schaefer (1990) uses — extends beyond point sources to targets of any size, and computes the scotopic correction for a source whose color differs from the background. An earlier revision of this row said the paper had not been obtained; that was wrong, and the distinction matters because it moves this from blocked to merely unstarted. The luminance it takes is available: `skybrightness/dataset/luminosity` fetches the CIE V(λ) and V′(λ) through `remote.CIELuminosity`, and `magnitude.Luminance` projects a spectral radiance through either into a `unit.LuminanceCdM2`. What stands in the way is **coefficient verification**: the model is piecewise with a scotopic/photopic split and several fitted constants, and this project has already had three transcription errors of exactly that kind — Kawara's decade, the Gaia table number, and a quadratic read as a cubic — each caught only by an independent physical cross-check rather than by re-reading. Transcribing it needs the same treatment, which is its own piece of work rather than a rider on someone else's. The candidate to avoid remains the one V1 used: Schaefer's SQM→NELM conversion consumes a single V-band scalar, so routing a spectrum through it discards the spectrum in the first step. |
| **Aerosol optical properties at a humidity other than 80%** | Reproducing a GAMBONS run exactly, and any site whose humidity is known | **The data exists and the distribution channel does not.** OPAC's optical properties are hygroscopic: the water-soluble component swells with humidity, so single-scattering albedo, asymmetry and the Ångström exponent all move with it. The eight `atmosphere` presets are pinned at 80% RH because that is the only humidity Hess, Koepke & Schult (1998) tabulate — their Table 3 is titled "at a relative humidity of 80%". The package's own site says the software carries "up to 8 relative humidities", but distributes it through an anonymous FTP server described in 1998 and an invitation to email the authors. GAMBONS exposes RH as a dropdown and its reference export uses **70%**, so that comparison is not like for like in the aerosol term even when the type matches. What would unblock it: the OPAC data files themselves. What must not happen instead: interpolating between the one humidity that is published and a guess, which would put invented coefficients behind eight named presets. |
| ~~Jones et al. (2013) confirmation~~ | Phase 3 framing | **Resolved.** The paper is in hand. `ScatteredMoonlight` divides ROLO's albedo by 0.87 at every wavelength, as it does, and the 0.2 mag it finds against 141 spectra checks the component's uncertainty. |
| Illumina-v2 product format | Phase 6 | A sample precomputed product and its dimension conventions. |

No component is blocked outright. Every model named in the specification has its primary
source in hand.

---

**Airglow is wired, and the spectrum is fetched rather than shipped.**
`skybrightness/dataset/airglow` calls ESO's SkyCalc — the same source GAMBONS uses — and
returns a zenith spectrum the component applies van Rhijn to. Fetching rather than shipping a
table follows the rule that no package embeds data, and it lets a caller ask for the solar
flux of the night being modeled instead of a climatological average.

Three things about that service had to be found by using it rather than by reading about it.
Its protocol is three calls, not one: a POST that runs the model and returns a temporary
directory name, a GET for the FITS inside it, and a GET that releases it — and the third is
not optional, because skipping it leaves a directory on ESO's server for every request ever
made. It rejects a partial request body with a 500 rather than filling the gaps from its own
defaults, so all thirty-five parameters are sent every time. And its columns are named `lam`,
`flux_ael` and `flux_arc` where the documentation says `LAM`, `FLUX_AEL` and `FLUX_ARC`, which
is why the reader tries both cases.

A fourth was found by a stopwatch rather than by use. The result was not cached, so every
call went to Garching: three requests and about 3.7 seconds per `dataset.Open`, however
many times a caller assembled the same inputs — twelve requests for four identical answers
when building four models over one night. It was the only dataset in the tier without a
cache, the others resolving through `remote.GetFile` or their own, and `dataset.Open`'s
documentation meanwhile claimed a warm cache needed no services at all. The returned FITS
is now kept under a SHA-256 of the whole outgoing request — not of the `Spec`, since the
answer depends on all thirty-five parameters and several have no `Spec` field, so hashing
what is actually sent is the only key that cannot silently collide. Reuse is sound because
SkyCalc is a model rather than an observation: the same parameters give the same spectrum,
and the only thing a cached copy can go stale against is ESO revising the model. Repeat
`dataset.Open` went from 3.73 s to 0.72 s. It is a courtesy as much as a speed-up, SkyCalc
being a shared research service.

Only the two airglow columns are read, not the `flux` total, so what comes back is a
component to add rather than a sky to subtract from. SkyCalc reports
photons/s/m²/µm/arcsec²; a radiance is per nanometer, per steradian and in watts, and
missing any of those three conversions leaves a spectrum that is positive, smooth and wrong
by a factor of 1000, 4.25×10¹⁰ or 3.6×10⁻¹⁹. Measured live at Paranal with msolflux 100,
the band mean over 500-600 nm is 22.37 mag arcsec⁻², which is what dark-site zenith airglow
is; a hand-worked example in the offline tests lands at 22.00 independently.

### The end-to-end comparison, run

`TestAgainstGAMBONS` builds all five natural components for the scene above and compares
against GAMBONS' own numbers in V:

| | GAMBONS | astrogo | difference |
| :--- | ---: | ---: | ---: |
| with airglow | 21.13 | 21.33 | +0.20 |
| **astronomical sky, airglow removed** | **21.74** | **21.71** | **−0.03** |

**The astronomical sky agrees to 0.03 magnitudes** — three per cent in flux, between two
implementations sharing no code, no catalog aggregation and no transport. Integrated
starlight, diffuse galactic light, zodiacal light and the extragalactic background, summed
and propagated, land on the same number.

These were +0.28 and +0.05 until the golden-table fix above pinned Earth orientation to
zero. Both moved because zodiacal light is a function of solar elongation, so an ambient
IERS cache changed the comparison as well as the tables — the agreement did not improve
because anything got better, it improved because it stopped depending on the machine.

| component | mag arcsec⁻² | share |
| :--- | ---: | ---: |
| integrated starlight | 22.48 | 38.6 % |
| airglow | 22.73 | 30.7 % |
| zodiacal | 23.22 | 19.5 % |
| diffuse galactic | 23.85 | 10.9 % |
| extragalactic | 27.90 | 0.3 % |

Getting there took three corrections, and none of them was visible from inside this module.

**A poisoned cache had been serving a fake sky.** `starlight.Open` was returning a
placeholder written into the real cache directory by `TestOpenFetchesAndParses`: the right
filename, exactly 786,432 rows so the order check passed, a header claiming order 1, and
`1.000000e-09` in every single pixel. Integrated starlight was a constant, plausible,
entirely fictional 22.97 mag arcsec⁻² in every direction. It was caught by printing the
neighborhood of one pixel and finding 81 consecutive pixels identical to three decimals.

The mechanism is worth stating because it will recur. `remote.SetURL` redirects where bytes
come from, not where they land, so a test that redirects an endpoint still writes into the
user's real cache — and `GetFile` reuses a cached object for an immutable endpoint on
existence alone, so nothing ever re-fetched it. Three things now stand in the way: the test
takes its own cache directory, its fixture carries structure instead of one repeated value,
and `Open` checks the content and not only the shape, rejecting any map whose brightest and
faintest pixel differ by less than a factor of ten. The real map spans six million.

**Two components were not being attenuated.** Diffuse galactic light and zodiacal light both
arrive from outside the atmosphere and both were added to the total as though emitted below
it. DGL showed itself as a DGL-to-starlight ratio of 0.409 against a cap of 0.35, and
0.35/0.409 is 0.855 — the zenith transmission exactly, because the cap is applied above the
atmosphere and only starlight was then dimmed. Zodiacal mattered more, being three times the
size. Airglow was the third, and this sentence used to
say it was deliberately left unattenuated because the van Rhijn enhancement and extinction
work against each other. That reasoning does not survive contact with the zenith, where van
Rhijn is exactly 1 and extinction is T, so the two cannot offset; the component was
corrected and this line was not. It is emitted at about 87 km, above essentially the whole
atmosphere, so it crosses nearly the column starlight crosses and `Airglow.AddRadiance`
attenuates it over the observer's own slant depth. `dataset/airglow` divides SkyCalc's
transmission out to recover the radiance at the emitting layer, and the component puts the
observer's own back: measured over 500-600 nm on a Paranal skytable, the division is a
factor 1.1328 against a flux-weighted mean transmission of 0.8828, and the two cancel to the
ground value for an observer at that site.

**The comparison itself was not like for like.** GAMBONS' first row is "0°–5°" of zenith
angle, which is an average over that cap, and it was being compared against a single 13.7
arcmin HEALPix pixel. Around this particular zenith the pixels span 20.5 to 23.3 mag
arcsec⁻², so a point sample and a cap mean differ by several tenths for reasons belonging to
neither model. The comparison now averages 64 equal-solid-angle samples across the same cap,
and averages *radiances* — a mean of magnitudes is a geometric mean of radiances, which is
systematically too faint wherever the sky has structure.

**What remains is airglow, and only airglow.** Ours contributes +0.37 mag against their
+0.61, so theirs is about 1.8 times brighter. Both draw on ESO SkyCalc at msolflux 100 and
both apply it at a sea-level site, so the difference is in the spectrum each starts from —
a specific, named, checkable difference rather than a residual.

**The column choice is not it, which was the obvious suspect and is now ruled out.** This
package sums `flux_ael` and `flux_arc`, the emission lines and the residual continuum, and
deliberately not the `flux` total. Measured on a cached skytable over 500-600 nm, `flux`
comes to 141.101 and `flux_ael + flux_arc` to 141.101 — identical, because the request
switches every other component off, so `flux_sml`, `flux_zl`, `flux_ssl`, `flux_tie` and
`flux_tme` are all exactly zero. There is no column we are leaving out and none we could add:
what this package sums already is SkyCalc's whole airglow output for that request. No
combination of what the table contains reaches 1.8 times it.

**Season and time of night are the next suspect, and they are worth more than they look.**
SkyCalc averages airglow over a bimonthly period and a third of the night, and this package
requested the annual all-night average because that is the parameter nobody thinks about.
Measured live over 500-600 nm at msolflux 100, four sampled combinations span **0.85 to 1.27
times** that average — about a factor of one and a half between the extremes, from two
integers. Four of eighteen combinations were sampled, so the real range is at least that
wide. It does not reach 1.8 on its own, but it is the same order, and any comparison quoting
"SkyCalc at msolflux 100" without naming them is under-specified. [Spec.Season] and
[Spec.TimeOfNight] now exist so a caller can name them.

**Molecular emission and the total-flux reading are both ruled out too.** SkyCalc separates
the molecular emission of the lower and upper atmosphere from airglow proper, and this
package switches both off, which raises the obvious question of whether GAMBONS leaves them
on. Measured at msolflux 100 over 500-600 nm with every component enabled: `flux_tme` is
**exactly zero**, as the thermal molecular bands sitting in the infrared rather than the
visible predicts. And the whole-sky `flux` column comes to 526.51 against airglow's 115.20 —
a factor of **4.57**, far past the 1.8 in question, so a caller reading `flux` as airglow
would be wrong by much more than the disagreement being explained. The components sum to the
total exactly (355.50 scattered moonlight, 48.27 zodiacal, 7.53 scattered starlight, 115.20
airglow), which is itself worth having: it confirms what each column means rather than
assuming it.

**Airmass is the one parameter big enough on its own, and the arithmetic is suggestive.**
Measured over the same band, SkyCalc's airglow runs 1.500 times the airmass-1 value at
airmass 1.5 and 1.971 at airmass 2 — very nearly linear, because the van Rhijn enhancement
dominates the extra extinction at these depths. A ratio of 1.8 corresponds to airmass 1.83.
Precipitable water, by contrast, is nothing: 10 mm against the 3.5 mm default moves the band
mean by a factor of 1.0007, which is what the water bands sitting at 720, 820 and 940 nm
rather than in V predicts.

That makes a specific mechanism worth naming. This package requests airmass 1 deliberately,
because [skybrightness.Airglow] applies van Rhijn itself and asking SkyCalc to tilt the
spectrum as well would count the path length twice. GAMBONS applies van Rhijn separately too
(their Eq. 19), so a stored reference file generated at any airmass above 1 would be
double-counted by their own geometry — and would be too bright by roughly that factor.

**Inverting it argues against that hypothesis rather than for it.** Fetching SkyCalc's
airglow across a range of airmasses, putting each through this package's own Eq. 20 division
and comparing against the airmass-1 value, the ratio reaches 1.7863 at airmass 1.80 and
1.8329 at 1.85. Their published totals imply 1.799, so the airmass that would reproduce the
disagreement is **1.81**, and propagating the 0.01 mag their numbers are quoted to widens
that only to 1.77–1.85.

Nobody generates a reference airglow spectrum at airmass 1.81. The choices a person actually
makes are the zenith, a round 1.5, or a round 2.0 — which give 1.000, 1.500 and 1.971, none
of them inside the window. The arithmetic fits only at a value with no reason behind it,
which is the signature of a factor that is not a parameter at all. Running it was worth doing
precisely because a fit at 1.5 or 2.0 would have been near-conclusive; landing between them
is what rules the clean-parameter explanation out.

The parsimonious reading of the filename agrees:
`ESO_SkyCalc_<msolflux>_<airmass×10>` makes the `_10` an airmass of 1.0 and puts GAMBONS
exactly where this package is. Only their file settles it.

What remains after that is the file itself: GAMBONS' stored `ESO_SkyCalc_100_10.dat` may
come from a SkyCalc revision that differs from the one answering today — the model has been
revised more than once — or the `_10` may encode a parameter this comparison is not
matching. Masana et al. §6 pin the solar flux at 100 sfu, Cerro Paranal at 2640 m and
350-1050 nm, all of which this package requests, and name none that would be a `10`.
Separating those needs their file, not more measurement here.

**The aerosol type does not reach this comparison, which was worth checking rather than
assuming.** GAMBONS' reference export used Continental clean at 70% relative humidity; this
scene sets the optical properties by hand and this module's presets are pinned at 80%, so
the two are not like for like on paper. Measured, it makes no difference at all: swapping
the scene's aerosol to OPAC Continental clean and then to Urban — single-scattering albedo
0.972 against 0.817, the widest gap in the table — leaves the zenith at 21.33 and 21.71 to
the digit in both cases.

The reason is in the code rather than in the numbers. The natural components attenuate
through `atmosphere.ExtendedSourceOpticalDepth`, which consumes only `Aerosol.TauAt` —
optical depth and the Ångström exponent. Single-scattering albedo and asymmetry are never
read on that path; they enter the Eq. 11 scattering integral, the artificial components and
the cloud terms, none of which this comparison runs. And α moves τ by well under a per cent
across V at an optical depth of 0.056. So the humidity gap recorded in §16 is real for the
scattering-integral presets and irrelevant here.

**On the precision that is available here.** A 10⁻¹² agreement is what §13's tiling check
reaches, because that compares the same sum in two orders. It is not available against
GAMBONS at any effort: Koushan's extragalactic values carry 4–7 per cent, Kawara's DGL slope
3–8 per cent (47 at 225 nm) before the dust map's own uncertainty, the two models aggregate
different Gaia releases, and one solves the
transport where the other attenuates directly. Inputs known to five per cent cannot produce
agreement at twelve digits, and an implementation tuned until they did would only be
agreeing with itself.

### Two defects that every test in this module passed

**The preset golden tables were a property of the machine rather than of the code.**
Zodiacal light is a function of solar elongation and moonlight of the Moon's position, so
both read the Sun and Moon through `ephemeris`, and that path resolves UT1 through IERS
Earth orientation parameters — which load lazily from a cache a machine either has or has
not. A developer's machine and a fresh one therefore computed different skies. The
difference is small, a fraction of a second of UT1 moving the Sun by milliarcseconds, but
the lock is 1e-12 relative and the measured divergence was **2.5×10⁻⁶ on zodiacal
radiance**: six orders past it, and nowhere near the FMA rounding that tolerance was sized
for. All four tables passed locally and all four failed on every CI platform, which means
they had never once passed there. A `TestMain` now registers `epoch.ZeroModel` for the whole
package — which also marks the choice authoritative, so the lazy load cannot silently
replace it — and the tables are regenerated under it.

**`GarstangEmission` returned zero at exactly the horizon, which silently emptied
`ArtificialSkyglow`.** Its guard rejected `sin <= 0` where `UpwardEmission` rejects
`sin < 0`, and `ArtificialSkyglow` evaluates the emission function at *exactly* zero
elevation by design: a ground source beyond a few kilometers sits at the observer's horizon,
which is that component's own documented reasoning. Every Garstang-shaped emitter therefore
contributed exactly nothing, at every distance and in every direction — not an error, just
an artificial term that was not there. The physics agrees with the arithmetic. At the
horizon the reflected term vanishes with `cos z₀` and the direct term does not, leaving
`0.554·q·(π/2)⁴`, about twice the zenith value at Q = q = 0.15; that near-horizontal lobe is
the entire reason the function carries a `z₀⁴` term, so the guard deleted the largest part
of the shape it existed to describe. Nothing caught it because every artificial test builds
its city with `UpwardEmission`, and the one place `GarstangEmission` was exercised —
`CloudySkyglow` — derives its elevation from geometry and so lands on exactly zero with
probability zero. It was found by writing an example.

Both share a shape worth naming, because it is not the shape a tolerance fixes: a suite that
is green because it never asks the question. The first was never asked on a machine without
a warm cache. The second was never asked of two shipped types in combination — the grid of
two emission shapes against two skyglow components had three cells filled and one empty, and
the defect lived in the empty one.

## 17. Open scientific questions

**Integrated starlight can be built from Gaia without the bulk download — tested.**

The ESA Gaia archive's TAP service aggregates server-side, and `source_id` encodes the
HEALPix index directly: `source_id / 2^43` is the level-8 (nside 256) nested pixel, which is
exactly GAMBONS' grid. A single ADQL query returns summed flux per pixel:

	SELECT source_id/8796093022208 AS hpx8, COUNT(*), SUM(phot_g_mean_flux)
	FROM gaiadr3.gaia_source WHERE source_id BETWEEN ... GROUP BY hpx8

Verified against the live service: 1,000 pixels in one synchronous query, no truncation,
sub-second. Each chunk is a `source_id` range, so it uses the primary-key index rather than
scanning the table. **786,432 pixels is 787 such queries — roughly half an hour, against
at least 649 GB and 2,911 files for the bulk route.** astrogo already has the TAP client.

A spot check confirms the query returns real numbers: pixel 100000 holds 567 sources
summing to 4.94×10⁶ e⁻/s, which is G = 8.95 integrated over the pixel's 1.5979×10⁻⁵ sr.

**That is all it confirms, and an earlier revision of this paragraph claimed more.** It
converted that sum straight through Johnson V's zero point to 23.5 mag/arcsec² and called
the result "a textbook integrated-starlight surface brightness" — but the sum carries no
color transformation, so treating it as a V surface brightness is exactly the G-zero-point-
with-V-flux-density mistake §11.4 warns against, and the agreement was coincidence. The
published map, built with the transformation applied per star, puts pixel 100000 at **23.76
mag/arcsec²**. A number that happens to land near a remembered one is not a check.

The color-dependent per-star transformation also evaluates inline, so the band conversion
happens inside the aggregate rather than after it — which matters, because transforming a
summed flux is not the same as summing transformed fluxes when the transformation depends
on color:

	SUM(phot_g_mean_flux * POWER(10, -0.4*(a + b*bp_rp + c*bp_rp*bp_rp)))

**Gaia DR3 is the right source.** DR3 shares EDR3's source list, astrometry and G/BP/RP
photometry — DR3 only *added* astrophysical parameters, variability and spectra. So the
`gdr3` tables carry exactly the photometry GAMBONS' current version uses.

**What this does not yet solve**, and none of it is a data-availability problem:

| Gap | Note |
| :--- | :--- |
| Photometric transformations | The coefficients above were a placeholder for the capability test and the sign convention in it was wrong. Real ones must come from GAMBONS' recomputed EDR3 transformations or the Gaia documentation, verified. |
| Bright stars | Gaia omits the brightest; Hipparcos supplies them, and they carry disproportionate weight. |
| Missing colors | Over 300 million faint sources have no BP−RP. GAMBONS assigns the local mean color. |
| Faint-star completion | Below G = 20, via the Besançon model. Under 3% except on the galactic plane. |
| Independent validation | GAMBONS shipped a DR2 bug that underestimated ISL for months. A from-scratch pipeline needs checking against their web export (§13). |

This is still a data-preparation job producing a map, not a runtime operation — the
architecture is unchanged, since `dataset/starlight` already consumes such a map. What it
changes is that the map can now be produced without waiting on anyone.

**The airglow disagreement is a color error, not a normalization — measured across five
bands.**

The V-band comparison put airglow 8.8 percentage points below Table 2 and could say nothing
about why, because one band cannot distinguish a component that is uniformly too faint from
one whose spectrum has the wrong shape. Five bands can, and the passband provider
(`skybrightness/dataset/passband`) makes five available: real Bessell (1990) curves from SVO
with the published detector convention and zero point.

The zodiacal-to-airglow ratio is the one Table 2 quantity reachable without a star map —
integrated starlight exists only in V, and diffuse galactic light is correlated against that
same map, so both are V-only until four more Gaia aggregations are run. The ratio is
dimensionless, immune to the zero point and to the absolute airglow level, and published in
all five bands.

| band | astrogo | Table 2 | ours/theirs | grid coverage |
| :--- | ---: | ---: | ---: | ---: |
| U | 0.4028 | 0.1920 | 2.098 | 90% |
| B | 0.8101 | 0.7367 | **1.100** | 100% |
| V | 0.8066 | 0.5750 | 1.403 | 100% |
| R | 0.5816 | 0.3506 | 1.659 | 100% |
| I | 0.2108 | 0.1169 | 1.804 | 100% |

Geometric mean 1.575, **spread 1.91×**. A flat offset would have meant one component is
scaled wrong and the spectrum's shape is right; a spread this size means the shape itself
differs. The two call for entirely different work, which is exactly what the single-band
comparison could not say.

The shape of it is the lead: B agrees to 10 per cent while U, V, R and I do not, and the
disagreement is not monotonic in wavelength, so it is not a smooth color term. That points
at line systems rather than at a continuum slope — the [OI] 557.7 nm line sits inside V, the
Herzberg O₂ bands dominate U and the OH Meinel bands dominate I, while B is comparatively
line-poor. The next thing to establish is which SkyCalc request GAMBONS actually made:
their reference file is `ESO_SkyCalc_100_10.dat` and this comparison asks for 100 sfu, which
need not be the same parameters. `TestAgainstGAMBONSTable2AcrossBands` holds the
measurement.

**U is over a truncated band.** `DefaultOpticalGrid` starts at 330 nm and Bessell U runs
blueward of that, so its 90 per cent coverage is reported rather than hidden. The U figure
is the least trustworthy of the five and should not carry the argument on its own.

**The Table 2 starlight-to-zodiacal ratio — PARTLY EXPLAINED, and not by the star map.**

Our zenith starlight/zodiacal ratio is 1.236 against Table 2's 1.075, a 15 per cent
difference that survives every transfer change tried against it. It was carried for a while
as a suspected 15 per cent excess in the integrated-starlight map. It is not that, or at
least it is not established as that, for two reasons.

**The transfer cannot produce it, as arithmetic rather than as a claim about the code.**
Under the effective-optical-depth transfer, every extended component in a given direction is
multiplied by the same `exp(-κτm)` — same airmass, same depth, same factor. A ratio of two
extended components at one direction is invariant under any change to κ, to the airmass law
or to the aerosol load. That is why the number never moved: nothing in the transfer *can*
move it. `TestPresetsDifferOnlyInTransfer` holds the other half of that statement.

**The missing scattered-in term is a real contributor, and Eq. 11 now measures it at a third
of the gap.** Table 2 comes from the paper's full model, Eq. 11, which adds light scattered
*into* the beam from the rest of the sky. That term scales with a component's radiance over
the whole hemisphere rather than in the direction observed, so it is not a common factor: it
favors components with light where the scattering kernel is strongest.

`ScatteredIn` implements Eq. 11 directly — the Kocifaj & Kránicz (2011) first-order kernel
under the aerosol-and-molecular phase function the paper specifies, both already in
`atmosphere`. Run at the Table 2 geometry over the same 96 epochs and the same 10-degree
zenith cap, comparing the web simplification against Eq. 8's `L_obs = L_d + L_s`:

| | starlight/zodiacal |
| :--- | ---: |
| `GAMBONSWeb`, κ = 0.5 | 1.2361 |
| `GAMBONSFull`, Eq. 8 `L_d + L_s` | 1.1758 |
| Table 2 | 1.0751 |

**The full model closes 37.6 per cent of the gap.** The mechanism is visible per component:
against the simplified model, starlight changes by +0.03 per cent and zodiacal by
**+5.2 per cent**. The scattered term is not moving starlight at all at these epochs — κ = 0.5
already stands in for what starlight scatters — and it is the zodiacal gain alone that moves
the ratio. Just under two thirds of the gap remains.

The κ column reproduces the composition test's 34.1/27.6 = 1.2355 to within 0.05 per cent,
which is what makes the comparison trustworthy — the two tests measure the same model over
the same sky by two different routes.

**The two are separate presets and are locked separately.** `GAMBONSWeb` and `GAMBONSFull`
are different models, not two settings of one, and neither table predicts the other. They
are also validated against different things: the published all-sky export is a
web-version run and can only validate `GAMBONSWeb`, while Table 2 is a full-model zenith
composition and was never a target the web preset could be held to. `GAMBONSFull` reports
`Reference` fidelity through `Preset.Fidelity`, because asking it at `Standard` gives a sky
with no scattering treatment at all — a plausible number rather than an error, and the one
way to hold it wrong silently.

**An independent check neither model was fitted to.** Masana et al. state that the
simplified model "overestimates the brightness of the natural sky near the horizon ...
while it underestimates the brightness at zenith", by under a tenth of a magnitude. The
two presets reproduce exactly that crossover: full minus web is −0.041 mag at the zenith,
−0.040 at 60°, −0.049 at 30° and **+0.002 at 10°**. The sign flips between 30 and 10
degrees and every difference is inside a tenth of a magnitude. Nothing here was tuned to
produce it — κ comes from the web service, the kernel from Kocifaj and Kránicz, and the
crossover is a consequence.

**An earlier estimate here said "about a quarter", and its method was wrong even though its
answer was close.** It used each component's hemisphere-mean-to-zenith radiance ratio as a
proxy for how much scattered light it supplies, which weights every direction equally. The
kernel does not: measured, the overhead third of the sky delivers 4.4 times what the horizon
third does to a zenith sightline for the same flux, because light from near the horizon is
spent crossing its own slant path before it can scatter and arrives where the Rayleigh phase
function is weakest. The proxy landed near the right number by luck, and is superseded by
the integral.

Two consequences. Table 2 **cannot** be used to attribute a discrepancy to any one
component, because a component-by-component comparison against a full-model composition is
confounded by a term this module does not implement, in an amount that is small but not
negligible. And an earlier reading of that table which put starlight 41 per cent high was an
artifact: it used the 3.1 vs 3.5 per cent background column as the reference, whose two
significant figures cannot support a ratio. Read against the all-sky export instead — the
web-service model, which is the one we implement, and where the airglow-off sky agrees to
4 per cent — the same ratio difference splits to roughly starlight +7 per cent and zodiacal
−7 per cent, which is the honest size of the thing still to be explained.

**Kawara et al. (2017) DGL coefficients — RESOLVED, including a misreading of my own.**

I claimed the published units were dimensionally impossible. They are not, and the reason
is in the adjacent row: the slope is tabulated as **`νb_i`**, not `b_i`, with
`νb_i = [3000/λ(µm)]·b_i`. So Eq. 7 is written in `I_ν` (MJy sr⁻¹) throughout, which makes
`b` dimensionless and `c` in `(MJy sr⁻¹)⁻¹` — exactly as printed. I had read the tabulated
slope as `b` itself.

That leaves only the power of ten, and the physics settles it. The quadratic turns over at
`I₁₀₀ = b/(2c)`; Kawara fit samples bounded at 5, 10, 15, 20, 30 and 50 MJy sr⁻¹, and
Masana et al. restrict the relation to `I₁₀₀ < 50`. Reading the tabulated `c` as ×10⁻⁵:

| λ (µm) | 0.319 | 0.369 | 0.418 | 0.472 | 0.550 | 0.648 |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: |
| turnover (MJy sr⁻¹) | 46.3 | 47.5 | 39.5 | 41.7 | 41.9 | 50.4 |

Every well-measured band turns over at the top of the fit's own range — where a quadratic
fitted to saturating data should. The printed `10⁵` would put the turnover at 10⁻⁹ MJy sr⁻¹
and make DGL negative over the whole sky, so the printed exponent sign is a typo.

Implemented as `DiffuseGalacticLight` and `DGLCoefficientsAt`, with
`TestDGLTurnoverMatchesTheFittedRange` asserting the turnover for every band — the evidence
for the reading is executable, not a comment.

**Remaining limit:** Kawara stops at 648 nm. The default grid runs to 1000 nm, so the red
end holds the endpoint coefficients rather than extrapolating a still-rising slope, and
reports `ExtrapolatedModel`. Masana et al. interpolate across the same gap without saying
so.

**Kocifaj 2022 Eq. 2's "missing source-area term" — RESOLVED, and the earlier entry here
was wrong.**

An earlier revision of this document claimed Eq. 2 carried no source-area term and that a
raster-derived prediction's absolute scale was therefore meaningless. That was a
misreading. Kocifaj & Bará (2019) Eq. 9 — the model Eq. 2 generalizes — defines the
quantity exactly:

> `L_i(π/2, A_0i)` is the line-of-sight radiance, measured at the detector, of the i-th
> city or town located on the horizon

`L_S` is what a photometer pointed at the horizon in the source's direction reads. It is
not a property of the source's surface and needs no area factor. No term is missing.

What *was* wrong was this repository's own code: `dataset/viirs` binned the raster into
rings **and** sectors, stacking several emitters at one azimuth. Eq. 9 sums over
**azimuthally separated** sources — one per direction. That double-counting, not the
paper, produced the N-scaling. Fixed: `Region` now takes `Sectors` (the emitter count) and
`RadialSamples` (which refines the estimate within a sector without adding emitters), and
`TestEmittersOnePerAzimuth` pins it.

One genuine gap remains, and it is narrower than it looked. Kocifaj & Bará say `L_i` "can be
inferred from satellite radiance data", citing **Elvidge et al. (2017)** — but that paper
was obtained and is an instrument and product description. It carries no conversion from a
DNB pixel to a line-of-sight radiance, so the citation is to the data rather than to a
recipe, and there appears to be no published method to implement. It does settle the unit:
average radiance in nW cm⁻² sr⁻¹. `dataset/viirs` instead sums upward radiances along each azimuth and
places the result at the radiance-weighted mean distance — which preserves Eq. 9's
structure and the relative weighting between azimuths, but is not the published inference.
Absolute scale uncalibrated; directional structure meaningful.

**Kocifaj 2022 Eq. 5 exponents — RESOLVED.** The typeset equation confirms the exponents
sit on `τ_a`, not on the coefficients:

	c₀ = 0.33 + 0.15·τ_a,  c₁ = 0.9·τ_a^0.51,  c₂ = 1.3·τ_a^1.85

Implemented as `AsymmetryParameter`. One property of the published fit is worth recording:
it is not bounded to the physical range, and around `τ_a = 0.5` with `g_a = 0.9` it
evaluates above 1, where a Henyey–Greenstein phase function is undefined. That is a limit
of the parameterization, so the value is returned together with `ErrAsymmetryOutOfRange`
rather than clamped.

The superseded analysis follows, kept because it explains why the ambiguity was real.

**Historical — why the text layer was ambiguous.**

`c₀ = 0.33 + 0.15·τ_a` is settled: it is corroborated independently by the paper's own
statement that `g → 0.33` as `τ_a → 0`, which the constant term reproduces exactly.

`c₁` and `c₂` are not. Raw PDF text extraction yields the token sequences `0.9`, `0.51`,
`a` and `1.3`, `1.85`, `a`. In `c₀` the τ glyph drops out of extraction entirely, leaving a
bare `a` for `τ_a`, so those sequences are consistent with **either** reading:

| Reading | `c₁` | `c₂` |
| :--- | :--- | :--- |
| A — exponent on `τ_a` | `0.9·τ_a^0.51` | `1.3·τ_a^1.85` |
| B — exponent on the coefficient | `0.9^0.51·τ_a` = `0.949·τ_a` | `1.3^1.85·τ_a` = `1.62·τ_a` |

Physical plausibility does not discriminate: both give `g = 0.33` at `τ_a = 0`, and both
give `g > 1` at `τ_a = 0.5, g_a = 0.9`, which is invalid for a Henyey–Greenstein
asymmetry parameter — so the formula's validity domain is bounded under either reading and
cannot be used to rule one out. Reading A has the shape of an empirical fit with distinct
exponents; Reading B would more naturally have been written as `0.95` and `1.62`.

Resolving it needs the typeset Eq. 5, or Fig. 1's plotted `g` values to test a reproduction
against. Until then `g` stays an explicit input.

**Airglow calibration state.** The `Calibrated` mode implies a fitting procedure against
recent local measurements. Which observable is fitted, over what window, and how the
resulting uncertainty is reported are open and must be settled before Phase 2.
