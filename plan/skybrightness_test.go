package plan

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/epoch"
)

// fixedDepth is a SkyDepth that always reports the same limit.
//
// A stub rather than a real sky, because what is under test here is the
// constraint's logic — soft against hard, the horizon, a target with no
// photometry — and none of that is made more convincing by a radiance engine
// behind it. The engine has its own tests; this has the interface between
// them, which is one method wide precisely so it can be stubbed like this.
type fixedDepth float64

func (d fixedDepth) LimitingMagnitudeAt(_ epoch.Time, _, _ angle.Angle) (float64, error) {
	return float64(d), nil
}

// failingDepth reports that it cannot answer.
type failingDepth struct{}

var errDepth = errors.New("no depth")

func (failingDepth) LimitingMagnitudeAt(_ epoch.Time, _, _ angle.Angle) (float64, error) {
	return 0, errDepth
}

// unaskedDepth is a SkyDepth for a target whose verdict must not depend on the
// sky: asking it is the failure.
type unaskedDepth struct{ t *testing.T }

func (d unaskedDepth) LimitingMagnitudeAt(_ epoch.Time, _, _ angle.Angle) (float64, error) {
	d.t.Helper()
	d.t.Error("the sky was asked about a target it has no bearing on")

	return 0, errDepth
}

// domainDepth is a model asked about a sky it does not cover, wrapping the
// sentinel under a cause of its own as a real one does.
type domainDepth struct{}

var errTwilight = errors.New("the Sun is up")

func (domainDepth) LimitingMagnitudeAt(_ epoch.Time, _, _ angle.Angle) (float64, error) {
	return 0, fmt.Errorf("%w: %w", ErrSkyDomainLimit, errTwilight)
}

// unaskedMagnitude is a Required for a target whose verdict must not depend on
// its magnitude.
func unaskedMagnitude(t *testing.T) func(Observable) (float64, bool) {
	t.Helper()

	return func(Observable) (float64, bool) {
		t.Error("Required was asked about a target no magnitude would make detectable")

		return -4, true
	}
}

// skyConstraintFixture is a target well above the horizon at the evaluated
// instant, and the site and context to evaluate it in.
func skyConstraintFixture(t *testing.T, vmag float64) (*Star, *Site, *coord.Context) {
	t.Helper()

	loc, err := coord.NewGeodetic(angle.LatDeg(-24.6272), angle.LonDeg(-70.4045), 2635)
	if err != nil {
		t.Fatalf("NewGeodetic: %v", err)
	}

	site, err := NewSite("Paranal", loc.Lat(), loc.Lon(), loc.Height())
	if err != nil {
		t.Fatalf("NewSite: %v", err)
	}

	when := epoch.Date(2026, time.March, 2, 5, 0, 0, 0, time.UTC)

	// Declination matching the site's latitude puts the target near the
	// zenith when it transits, so the horizon branch is not what is being
	// exercised by accident.
	star := NewStar("target", angle.Hour(16.5), angle.Deg(-24.6272), WithStarMagnitude(vmag))

	ctx := mustContext(t, when, site.Location(), site.Refraction())

	return star, site, ctx
}

// By default the constraint never rejects: it reports a margin and leaves the
// decision to a score.
//
// This is the behavior that distinguishes sky brightness from an altitude
// limit. Half a magnitude of moonlight makes a target harder, not impossible,
// and a constraint that failed it outright would drop targets a real observer
// would happily take.
func TestLimitingMagnitudeIsSoftByDefault(t *testing.T) {
	t.Parallel()

	star, site, ctx := skyConstraintFixture(t, 12)

	// A sky three magnitudes shallower than the target needs.
	c := LimitingMagnitudeConstraint{Sky: fixedDepth(9)}

	got, err := c.CheckCtx(star, site, ctx.Time(), ctx)
	if err != nil {
		t.Fatalf("CheckCtx: %v", err)
	}

	if !got.Pass {
		t.Errorf("a soft constraint rejected a target: %v", got)
	}

	if math.Abs(got.Value-(-3)) > 1e-9 {
		t.Errorf("margin is %.4f, want -3", got.Value)
	}
}

// Boolean mode is a hard cutoff, and says by how much it failed.
func TestLimitingMagnitudeBooleanRejects(t *testing.T) {
	t.Parallel()

	star, site, ctx := skyConstraintFixture(t, 12)

	c := LimitingMagnitudeConstraint{Sky: fixedDepth(9), Boolean: true}

	got, err := c.CheckCtx(star, site, ctx.Time(), ctx)
	if err != nil {
		t.Fatalf("CheckCtx: %v", err)
	}

	if got.Pass {
		t.Error("a target three magnitudes too faint passed a hard cutoff")
	}

	if got.Reason == "" {
		t.Error("a rejection with no reason is not actionable")
	}

	// And a sky deep enough passes the same target.
	deep := LimitingMagnitudeConstraint{Sky: fixedDepth(15), Boolean: true}

	got, err = deep.CheckCtx(star, site, ctx.Time(), ctx)
	if err != nil {
		t.Fatalf("CheckCtx: %v", err)
	}

	if !got.Pass {
		t.Errorf("a sky three magnitudes deeper than needed still rejected: %v", got)
	}
}

// The score is monotonic in the margin and bounded in [0,1].
//
// Monotonicity is the property a scheduler depends on: a deeper sky must
// never lower a target's merit, or the optimizer is free to prefer a worse
// night.
func TestLimitingMagnitudeScoreIsMonotonic(t *testing.T) {
	t.Parallel()

	star, _, ctx := skyConstraintFixture(t, 12)

	prev := -1.0

	for _, depth := range []float64{6, 9, 11, 12, 13, 15, 20} {
		c := LimitingMagnitudeConstraint{Sky: fixedDepth(depth)}

		got, err := c.ScoreMultiplier(star, ctx)
		if err != nil {
			t.Fatalf("ScoreMultiplier: %v", err)
		}

		if got < 0 || got > 1 {
			t.Errorf("a sky reaching %g scores %.4f, outside [0,1]", depth, got)
		}

		if got <= prev {
			t.Errorf("a sky reaching %g scores %.4f, no better than the %.4f of the "+
				"shallower one", depth, got, prev)
		}

		prev = got
	}
}

// A target with no photometry imposes no requirement.
//
// The alternative would be a constraint that silently empties a target list:
// most deep-sky catalogs carry magnitudes, most do not carry them for every
// row, and rejecting the gaps would look like a very selective sky.
func TestLimitingMagnitudeIgnoresTargetsWithNoMagnitude(t *testing.T) {
	t.Parallel()

	_, site, ctx := skyConstraintFixture(t, 0)

	star := NewStar("unmeasured", angle.Hour(16.5), angle.Deg(-24.6272))

	c := LimitingMagnitudeConstraint{Sky: fixedDepth(6), Boolean: true}

	got, err := c.CheckCtx(star, site, ctx.Time(), ctx)
	if err != nil {
		t.Fatalf("CheckCtx: %v", err)
	}

	if !got.Pass || !got.Unknown {
		t.Errorf("a target with no magnitude met a magnitude cutoff with %+v, want an unknown pass", got)
	}

	score, err := c.ScoreMultiplier(star, ctx)
	if err != nil {
		t.Fatalf("ScoreMultiplier: %v", err)
	}

	if score != 1 {
		t.Errorf("score is %.4f, want 1 — an unmeasured target is not evidence of a bad sky",
			score)
	}
}

// A below-horizon target scores zero rather than winning.
//
// The sky is not consulted at all there. The target is reported as undetectable
// rather than given a depth, which could out-score a visible target whenever
// that one sat under moonlight.
func TestLimitingMagnitudeBelowHorizonScoresZero(t *testing.T) {
	t.Parallel()

	loc, err := coord.NewGeodetic(angle.LatDeg(-24.6272), angle.LonDeg(-70.4045), 2635)
	if err != nil {
		t.Fatalf("NewGeodetic: %v", err)
	}

	site, err := NewSite("Paranal", loc.Lat(), loc.Lon(), loc.Height())
	if err != nil {
		t.Fatalf("NewSite: %v", err)
	}

	// The north celestial pole, permanently below the horizon at -24.6.
	star := NewStar("north pole", angle.Hour(0), angle.Deg(89.9), WithStarMagnitude(2))

	ctx := mustContext(t, epoch.Date(2026, time.March, 2, 5, 0, 0, 0, time.UTC),
		site.Location(), site.Refraction())

	c := LimitingMagnitudeConstraint{Sky: fixedDepth(20)}

	score, err := c.ScoreMultiplier(star, ctx)
	if err != nil {
		t.Fatalf("ScoreMultiplier: %v", err)
	}

	if score != 0 {
		t.Errorf("a target below the horizon scored %.4f under a very deep sky; there is no "+
			"sky in that direction to be deep", score)
	}
}

// A constraint with no SkyDepth says so rather than passing everything.
func TestLimitingMagnitudeRefusesWithoutASky(t *testing.T) {
	t.Parallel()

	star, site, ctx := skyConstraintFixture(t, 12)

	var c LimitingMagnitudeConstraint

	if _, err := c.CheckCtx(star, site, ctx.Time(), ctx); !errors.Is(err, ErrNoSkyDepth) {
		t.Errorf("got %v, want ErrNoSkyDepth — a zero-value constraint that silently passed "+
			"would be indistinguishable from a perfect sky", err)
	}
}

// A failing depth model surfaces its error rather than being swallowed.
func TestLimitingMagnitudePropagatesDepthErrors(t *testing.T) {
	t.Parallel()

	star, site, ctx := skyConstraintFixture(t, 12)

	c := LimitingMagnitudeConstraint{Sky: failingDepth{}}

	if _, err := c.CheckCtx(star, site, ctx.Time(), ctx); !errors.Is(err, errDepth) {
		t.Errorf("got %v, want the depth model's own error", err)
	}
}

// The custom Required hook overrides the target's own photometry.
func TestLimitingMagnitudeRequiredOverridesCatalogMagnitude(t *testing.T) {
	t.Parallel()

	star, site, ctx := skyConstraintFixture(t, 2)

	// The star is magnitude 2, but this caller wants 18 out of it.
	c := LimitingMagnitudeConstraint{
		Sky:      fixedDepth(10),
		Boolean:  true,
		Required: func(Observable) (float64, bool) { return 18, true },
	}

	got, err := c.CheckCtx(star, site, ctx.Time(), ctx)
	if err != nil {
		t.Fatalf("CheckCtx: %v", err)
	}

	if got.Pass {
		t.Error("Required was ignored: a magnitude-2 star passed a requirement of 18")
	}
}

// skyVerdict is a case of TestLimitingMagnitudeResults.
type skyVerdict struct {
	name   string
	target Observable
	sky    SkyDepth

	// want is the result under a hard cutoff that passes what it cannot
	// measure.
	want Result

	// short is the Reason a hard cutoff adds when the target is too faint. A
	// soft one leaves it to Value.
	short string

	// score is ScoreMultiplier's answer, and scoreErr its error.
	score    float64
	scoreErr error
}

// TestLimitingMagnitudeResults holds every outcome of the constraint to its
// contract, under every combination of Boolean and Missing: which of Pass and
// Unknown it sets, a Value that is always finite, a reason for whatever is not
// a plain pass, and a Result and an Evaluation that marshal to JSON.
func TestLimitingMagnitudeResults(t *testing.T) {
	t.Parallel()

	star, site, ctx := skyConstraintFixture(t, 12)

	at := func(dec float64, opts ...StarOption) *Star {
		return NewStar("target", angle.Hour(16.5), angle.Deg(dec), opts...)
	}

	const (
		below   = "target is below the horizon"
		noLight = "the target sends no light to detect"
		noMag   = "the target's magnitude is not known"
	)

	cases := []skyVerdict{
		{
			name: "deep enough", target: star, sky: fixedDepth(12.5),
			want: Result{Pass: true, Value: 0.5}, score: 1 / (1 + math.Exp(-1)),
		},
		{
			name: "exactly deep enough", target: star, sky: fixedDepth(12),
			want: Result{Pass: true}, score: 0.5,
		},
		{
			name: "too shallow", target: star, sky: fixedDepth(11.5),
			want: Result{Value: -0.5}, score: 1 / (1 + math.Exp(1)),
			short: "the sky reaches 11.50 and the target needs 12.00, short by 0.50 mag",
		},
		{
			name: "a sky that shows nothing", target: star, sky: fixedDepth(math.Inf(-1)),
			want: Result{Reason: "the sky there shows nothing"},
		},
		{
			name: "a sky with no limit", target: star, sky: fixedDepth(math.Inf(1)),
			want: Result{Pass: true, Reason: "the sky there has no limit"}, score: 1,
		},
		{
			name: "below the horizon", target: at(89.9, WithStarMagnitude(2)), sky: unaskedDepth{t},
			want: Result{Reason: below},
		},
		{
			// Where it is decides before what is known of it.
			name: "below the horizon, no magnitude", target: at(89.9), sky: unaskedDepth{t},
			want: Result{Reason: below},
		},
		{
			name: "no magnitude", target: at(-24.6272), sky: unaskedDepth{t},
			want: Result{Pass: true, Unknown: true, Reason: noMag}, score: 1,
		},
		{
			name: "a NaN magnitude", target: at(-24.6272, WithStarMagnitude(math.NaN())), sky: unaskedDepth{t},
			want: Result{Pass: true, Unknown: true, Reason: noMag}, score: 1,
		},
		{
			name: "a magnitude of -Inf", target: at(-24.6272, WithStarMagnitude(math.Inf(-1))), sky: unaskedDepth{t},
			want: Result{Pass: true, Unknown: true, Reason: noMag}, score: 1,
		},
		{
			name: "a magnitude of +Inf", target: at(-24.6272, WithStarMagnitude(math.Inf(1))), sky: unaskedDepth{t},
			want: Result{Reason: noLight},
		},
		{
			name: "a sky the model does not cover", target: star, sky: domainDepth{},
			want: Result{
				Pass: true, Unknown: true,
				Reason: "the sky is outside the depth model's domain: the Sun is up",
			},
			scoreErr: ErrSkyDomainLimit,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			for _, boolean := range []bool{false, true} {
				for _, missing := range []MissingDataPolicy{
					MissingDefault, MissingFailClosed, MissingPassUnverified, MissingDataPolicy(99),
				} {
					want := tc.want

					// Soft mode never rejects. Missing decides only for a hard
					// cutoff with nothing to go on.
					switch {
					case !boolean:
						want.Pass = true
					case want.Unknown:
						want.Pass = missing != MissingFailClosed
					case tc.short != "":
						want.Reason = tc.short
					}

					c := LimitingMagnitudeConstraint{Sky: tc.sky, Boolean: boolean, Missing: missing}
					checkSkyVerdict(t, c, tc, want, site, ctx)
				}
			}
		})
	}
}

// checkSkyVerdict holds one constraint's answers about tc's target to want and
// to tc's score.
func checkSkyVerdict(
	t *testing.T, c LimitingMagnitudeConstraint, tc skyVerdict, want Result, site *Site, ctx *coord.Context,
) {
	t.Helper()

	eval, err := IsObservable(tc.target, site, ctx.Time(), c)
	if err != nil {
		t.Fatalf("Boolean %v, Missing %v: %v", c.Boolean, c.Missing, err)
	}

	got := eval.Results[0]

	if math.Abs(got.Value-want.Value) < 1e-9 {
		want.Value = got.Value
	}

	if got != want {
		t.Errorf("Boolean %v, Missing %v: got %+v, want %+v", c.Boolean, c.Missing, got, want)
	}

	wire, err := json.Marshal(eval)
	if err != nil {
		t.Fatalf("Boolean %v, Missing %v: an Evaluation does not marshal: %v", c.Boolean, c.Missing, err)
	}

	var back struct{ Results []Result }
	if err := json.Unmarshal(wire, &back); err != nil {
		t.Fatalf("Unmarshal %s: %v", wire, err)
	}

	if len(back.Results) != 1 || back.Results[0] != got {
		t.Errorf("%+v came back from JSON as %+v", got, back.Results)
	}

	score, err := c.ScoreMultiplier(tc.target, ctx)
	if !errors.Is(err, tc.scoreErr) || math.Abs(score-tc.score) > 1e-12 {
		t.Errorf("Boolean %v, Missing %v: score %v, %v; want %v, %v",
			c.Boolean, c.Missing, score, err, tc.score, tc.scoreErr)
	}
}

// TestLimitingMagnitudeRefusesANaNDepth keeps a defective model from passing
// for a sky, deep or shallow, or for missing data.
func TestLimitingMagnitudeRefusesANaNDepth(t *testing.T) {
	t.Parallel()

	star, site, ctx := skyConstraintFixture(t, 12)

	for _, boolean := range []bool{false, true} {
		c := LimitingMagnitudeConstraint{Sky: fixedDepth(math.NaN()), Boolean: boolean}

		if got, err := c.CheckCtx(star, site, ctx.Time(), ctx); !errors.Is(err, errDepthNaN) {
			t.Errorf("Boolean %v: CheckCtx = %+v, %v; want errDepthNaN", boolean, got, err)
		}

		if got, err := c.ScoreMultiplier(star, ctx); !errors.Is(err, errDepthNaN) {
			t.Errorf("Boolean %v: ScoreMultiplier = %v, %v; want errDepthNaN", boolean, got, err)
		}
	}
}

// TestLimitingMagnitudeRequiredCanBeUnknown holds the hook's false to the same
// rule as a target without photometry, and not to the target's own magnitude.
func TestLimitingMagnitudeRequiredCanBeUnknown(t *testing.T) {
	t.Parallel()

	star, site, ctx := skyConstraintFixture(t, 30)

	c := LimitingMagnitudeConstraint{
		Sky:      unaskedDepth{t},
		Boolean:  true,
		Missing:  MissingFailClosed,
		Required: func(Observable) (float64, bool) { return 0, false },
	}

	got, err := c.CheckCtx(star, site, ctx.Time(), ctx)
	if err != nil {
		t.Fatalf("CheckCtx: %v", err)
	}

	if got.Pass || !got.Unknown {
		t.Errorf("a requirement the hook does not know gives %+v, want an unknown failure", got)
	}

	// The number beside a false means nothing, whatever it is.
	c.Required = func(Observable) (float64, bool) { return math.Inf(1), false }

	got, err = c.CheckCtx(star, site, ctx.Time(), ctx)
	if err != nil {
		t.Fatalf("CheckCtx: %v", err)
	}

	if !got.Unknown {
		t.Errorf("a hook's (+Inf, false) gives %+v, want an unknown failure", got)
	}
}

// TestLimitingMagnitudeBelowHorizonAsksNobody: neither the sky nor Required has
// a say about a target that is not up.
func TestLimitingMagnitudeBelowHorizonAsksNobody(t *testing.T) {
	t.Parallel()

	_, site, ctx := skyConstraintFixture(t, 12)
	down := NewStar("down", angle.Hour(0), angle.Deg(89.9), WithStarMagnitude(2))

	c := LimitingMagnitudeConstraint{Sky: unaskedDepth{t}, Boolean: true, Required: unaskedMagnitude(t)}

	got, err := c.CheckCtx(down, site, ctx.Time(), ctx)
	if err != nil {
		t.Fatalf("CheckCtx: %v", err)
	}

	if want := (Result{Reason: "target is below the horizon"}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

// lostShadow is a satellite whose ephemeris fails when asked for the shadow.
type lostShadow struct{ *Star }

func (lostShadow) inShadow(*coord.Context) (bool, error) { return false, errDepth }

// TestLimitingMagnitudePropagatesShadowErrors: failing to find out whether a
// satellite is lit does not make it one of unknown magnitude.
func TestLimitingMagnitudePropagatesShadowErrors(t *testing.T) {
	t.Parallel()

	star, site, ctx := skyConstraintFixture(t, 12)
	c := LimitingMagnitudeConstraint{Sky: unaskedDepth{t}, Boolean: true}

	if got, err := c.CheckCtx(lostShadow{star}, site, ctx.Time(), ctx); !errors.Is(err, errDepth) {
		t.Errorf("got %+v, %v; want the shadow check's own error", got, err)
	}
}
