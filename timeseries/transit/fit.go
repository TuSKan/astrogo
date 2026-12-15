package transit

import (
	"errors"
	"fmt"
	"math"
	"sort"

	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/unit"
)

// ErrInvalidInput marks a malformed geometry, exposure sequence, search
// interval, light curve or ephemeris, a light curve with no transit to fit,
// or a fit whose result float64 cannot represent or that does not converge.
var ErrInvalidInput = errors.New("transit: invalid input")

// Exposure is one flux measurement. Offset is its barycentric mid-exposure
// time from the predicted midpoint, and Width the time over which the flux
// was integrated, positive. Flux and its positive one-sigma error Sigma share
// one linear unit.
type Exposure struct {
	Offset, Width unit.Duration
	Flux, Sigma   float64
}

// Status says whether [Template.Fit] measured a midpoint and, if it did not,
// which acceptance rule withheld it. The zero Status accompanies an error.
type Status uint8

// The statuses [Template.Fit] reports. Its documentation lists the rules in
// the order Fit applies them; InsufficientCoverage covers four of them.
const (
	// Measured means every rule passed. Only a Measured result carries a
	// midpoint.
	Measured Status = iota + 1

	// InsufficientCoverage means fewer than eight exposures, or less than
	// half of one of the four intervals [Coverage] reports sampled: about
	// every trial midpoint, about the best one, or about the refined one.
	InsufficientCoverage

	// NoDip means no trial midpoint on the grid fits a positive depth,
	// though the exposures sample a transit at one or more of them.
	NoDip

	// SearchBoundary means the best trial midpoint is at an end of the
	// search interval, so the best fit may lie beyond it.
	SearchBoundary

	// AmbiguousMidpoint means another local optimum, more than one ingress
	// duration from the best, fits within Δχ² = 9 of it.
	AmbiguousMidpoint

	// WeakDepth means the depth at the refined midpoint is less than five
	// times its error, or its error is not finite because the exposures do
	// not constrain the midpoint.
	WeakDepth

	// UnconstrainedInterval means the midpoint's 95% interval,
	// Offset ± 1.96·Sigma, reaches an edge of the search interval.
	UnconstrainedInterval
)

// String names the status in lower case, as "measured" or "weak depth".
func (s Status) String() string {
	switch s {
	case Measured:
		return "measured"
	case InsufficientCoverage:
		return "insufficient coverage"
	case NoDip:
		return "no dip"
	case SearchBoundary:
		return "search boundary"
	case AmbiguousMidpoint:
		return "ambiguous midpoint"
	case WeakDepth:
		return "weak depth"
	case UnconstrainedInterval:
		return "unconstrained interval"
	default:
		return fmt.Sprintf("Status(%d)", uint8(s))
	}
}

// Coverage is the fraction of four intervals, centered on a midpoint, that
// the exposures' integration spans cover. With T14 the time
// from first to fourth contact and τ the ingress duration, from first to
// second contact, the intervals are:
type Coverage struct {
	PreBaseline  float64 // [−T14, −T14/2], the half duration before first contact
	Ingress      float64 // [−T14/2, −T14/2 + τ]
	Egress       float64 // [T14/2 − τ, T14/2]
	PostBaseline float64 // [T14/2, T14], the half duration after fourth contact
}

func (c Coverage) least() float64 { return min(c.PreBaseline, c.Ingress, c.Egress, c.PostBaseline) }

// closer reports whether c comes closer than o to the coverage Fit requires:
// a better-sampled least interval, or an equal one and more in total.
func (c Coverage) closer(o Coverage) bool {
	if a, b := c.least(), o.least(); a != b {
		return a > b
	}

	return c.PreBaseline+c.Ingress+c.Egress+c.PostBaseline > o.PreBaseline+o.Ingress+o.Egress+o.PostBaseline
}

// Measurement is the outcome of one [Template.Fit].
type Measurement struct {
	Status Status

	// Offset is the fitted midpoint, on the exposures' time axis, and Sigma
	// its one-sigma error. Both are zero unless Status is Measured.
	Offset, Sigma unit.Duration

	// Depth is the fitted instantaneous flux deficit at mid-transit, in the
	// exposures' flux unit, and DepthSigma its one-sigma error. ChiSquare is
	// the sum of squared residuals over Sigma². All three are zero unless
	// Status is Measured.
	Depth, DepthSigma, ChiSquare float64

	// Coverage is measured about the refined midpoint, or about the best
	// trial midpoint when Fit stops before refining it. When no trial
	// midpoint is sampled well enough, it is that of the trial that comes
	// closest: the best-sampled least interval, then the most in total. It
	// is zero for NoDip and for fewer than eight exposures.
	Coverage Coverage

	// Samples is the number of exposures fitted.
	Samples int
}

// Midpoint returns seed advanced by a Measured result's Offset, where seed is
// the barycentric TDB instant the exposures' offsets were measured from. It
// returns false for any other status, or a seed that is not a finite TDB
// instant. The result can be passed to plan.TransitEphemeris.
func (r Measurement) Midpoint(seed epoch.Time) (epoch.Time, bool) {
	if r.Status != Measured || seed.Scale() != epoch.TDB || !finite(seed.JD()) {
		return epoch.Time{}, false
	}

	return seed.Add(r.Offset), true
}

type point struct{ t, width, x, y, w float64 }

// data retains flux and a time coordinate orthogonal to a constant under the
// measurement weights. Removing the local line before projection is equivalent
// to fitting intercept, slope, and transit depth simultaneously.
// width is the longest exposure.
type data struct {
	p                      []point
	sumW, xx, noise, width float64
}

func prepare(rows []Exposure) (data, error) {
	d := data{noise: math.Inf(1), p: make([]point, len(rows))}
	for i, r := range rows {
		if !finite(r.Offset.Seconds()) || !finite(r.Width.Seconds()) || !finite(r.Flux) || !finite(r.Sigma) || r.Width <= 0 || r.Sigma <= 0 ||
			(i > 0 && r.Offset <= rows[i-1].Offset) {
			return data{}, fmt.Errorf("%w: exposures require increasing finite offsets, finite flux and positive widths and errors", ErrInvalidInput)
		}

		d.noise = min(d.noise, r.Sigma)
		d.width = max(d.width, r.Width.Seconds())
	}

	if len(rows) == 0 {
		return d, nil
	}

	var tx, fy float64

	for i, r := range rows {
		w := d.noise / r.Sigma * (d.noise / r.Sigma)
		p := point{t: r.Offset.Seconds(), width: r.Width.Seconds(), y: r.Flux - rows[0].Flux, w: w}
		d.p[i] = p
		tx += w * p.t
		fy += w * p.y
		d.sumW += w
	}

	var xy float64

	for i := range d.p {
		p := &d.p[i]
		p.x = (p.t - tx/d.sumW)
		p.y -= fy / d.sumW
		d.xx += p.w * p.x * p.x
		xy += p.w * p.x * p.y
	}

	if len(rows) > 1 && (!finite(d.xx) || d.xx <= 0 || !finite(xy)) {
		return d, fmt.Errorf("%w: unrepresentable weighted baseline", ErrInvalidInput)
	}

	if d.xx > 0 {
		for i := range d.p {
			p := &d.p[i]
			p.y -= p.x * xy / d.xx
		}
	}

	return d, nil
}

// residualize removes the same weighted intercept and slope from a template.
func (d data) residualize(g []float64) float64 {
	var sum, cross, norm float64
	for i, p := range d.p {
		sum += p.w * g[i]
		cross += p.w * p.x * g[i]
	}

	for i, p := range d.p {
		g[i] -= sum/d.sumW + p.x*(cross/d.xx)
		norm += p.w * g[i] * g[i]
	}

	return norm
}

func (d data) profile(m *Template, c float64, g []float64) (score, depth, norm float64) {
	for i, p := range d.p {
		g[i] = m.average(p.t-c, p.width)
	}

	norm = d.residualize(g)
	if norm <= 0 {
		return 0, 0, 0
	}

	for i, p := range d.p {
		depth -= p.w * p.y * g[i]
	}

	depth /= norm
	if depth > 0 {
		score = depth * depth * norm
	}

	return score, depth, norm
}

// covered is the fraction of [lo, hi] the exposures' integration spans cover,
// counting overlapping exposures once. It reads only the exposures the
// longest one's width lets reach the interval.
func (d data) covered(lo, hi float64) float64 {
	end := lo
	length := 0.

	first := sort.Search(len(d.p), func(i int) bool { return d.p[i].t+d.width/2 > lo })
	for _, v := range d.p[first:] {
		if v.t-d.width/2 >= hi {
			break
		}

		left, right := max(end, v.t-v.width/2), min(hi, v.t+v.width/2)
		if right > left {
			length += right - left
			end = right
		}
	}

	return length / (hi - lo)
}

// coverage is the [Coverage] of a transit at midpoint c.
func (m *Template) coverage(d data, c float64) Coverage {
	return Coverage{
		PreBaseline:  d.covered(c-2*m.outer, c-m.outer),
		Ingress:      d.covered(c-m.outer, c-m.inner),
		Egress:       d.covered(c+m.inner, c+m.outer),
		PostBaseline: d.covered(c+m.outer, c+2*m.outer),
	}
}

// Fit measures the midpoint of one transit. rows are its exposures, in
// strictly increasing Offset, spanning the event and a baseline on each side.
// Each exposure's flux is modeled as
//
//	a + b·t − Depth·s(t − c)
//
// with s the template averaged over the exposure's Width. At every trial
// midpoint c the intercept a, slope b and Depth are fitted by weighted least
// squares, weights 1/Sigma², and the best c is the one that most reduces χ².
// Trials span ±halfSearch on a grid no coarser than an eighth of the ingress
// duration τ, and the best is refined to a millisecond between its neighbors.
//
// The rules a measurement must pass, in the order Fit applies them, each with
// the status that reports its failure:
//
//   - at least eight exposures (InsufficientCoverage);
//   - a trial midpoint about which at least half of each interval [Coverage]
//     lists is sampled, since a dip or its absence can be judged only where
//     a transit is sampled (InsufficientCoverage);
//   - a positive depth at some trial (NoDip);
//   - the same coverage about the best trial (InsufficientCoverage);
//   - a best trial inside the search interval (SearchBoundary);
//   - no rival optimum more than τ away within Δχ² = 9 (AmbiguousMidpoint);
//   - the same coverage about the refined midpoint (InsufficientCoverage);
//   - a depth of at least five times its error (WeakDepth);
//   - a 95% interval inside the search (UnconstrainedInterval).
//
// Sigma is the largest of three estimates of the midpoint's variance. The
// first is the fit's own, scaled by the reduced χ² when that exceeds one. The
// second propagates the residuals' autocovariance, estimated from the
// baseline exposures at lags up to the transit duration T14 and tapered
// linearly to zero there, as Newey & West (1987, Econometrica 55, 703) taper
// theirs.
// The third sums each exposure's influence on the midpoint over consecutive
// blocks of τ/2, τ and 2τ, each grid at two phases, and corrects each block
// for the share of the residuals the fit absorbed there. Noise correlated
// over times like τ, the time-averaging scale of Pont, Zucker & Queloz (2006,
// MNRAS 373, 231), moves an ingress or an egress as a whole and so the
// midpoint, and it is what the last two estimates measure. Noise correlated
// over times shorter than an exposure is averaged within it and cannot be
// measured from the exposures. Sigma is itself estimated: when the exposures
// span only a few stretches of noise correlated over times like τ, its own
// scatter gives the misses heavier tails than a normal distribution's, and a
// longer baseline narrows them. The timeseries.transit.recovery suites in
// docs/VALIDATION.md measure Sigma's coverage on injected transits.
//
// Fit returns an error wrapping [ErrInvalidInput] for a nil or zero Template;
// a halfSearch that is not positive, or that would reach the neighboring
// transits (halfSearch + T14/2 ≥ Period/2); a search needing more than 10000
// trials; malformed exposures; or a result float64 cannot represent. It does
// not modify the Template, so concurrent fits can share one.
func (m *Template) Fit(rows []Exposure, halfSearch unit.Duration) (Measurement, error) {
	h := halfSearch.Seconds()
	if m == nil || len(m.value) == 0 || !finite(h) || h <= 0 || h+m.outer >= m.period/2 {
		return Measurement{}, fmt.Errorf("%w: invalid template or midpoint search interval", ErrInvalidInput)
	}

	d, err := prepare(rows)
	if err != nil {
		return Measurement{}, err
	}

	result := Measurement{Samples: len(rows), Status: InsufficientCoverage}
	if len(rows) < 8 {
		return result, nil
	}

	tau := m.outer - m.inner
	g := make([]float64, len(rows))
	// Resolve ingress on the coarse grid before refining the best minimum.
	steps := math.Ceil(2 * h / (tau / 8))
	if steps > 10000 {
		return Measurement{}, fmt.Errorf("%w: midpoint search too wide for ingress resolution", ErrInvalidInput)
	}

	n := max(8, int(steps))
	step := 2 * h / float64(n)
	best, sampled := 0, false

	scores := make([]float64, n+1)
	for i := range scores {
		c := -h + float64(i)*step

		scores[i], _, _ = d.profile(m, c, g)
		if scores[i] > scores[best] {
			best = i
		}

		if cov := m.coverage(d, c); cov.least() >= .5 {
			sampled = true
		} else if !sampled && (i == 0 || cov.closer(result.Coverage)) {
			result.Coverage = cov
		}
	}

	if !sampled {
		return result, nil
	}

	result.Coverage = Coverage{}

	if scores[best] <= 0 {
		result.Status = NoDip
		return result, nil
	}

	if result.Coverage = m.coverage(d, -h+float64(best)*step); result.Coverage.least() < .5 {
		return result, nil
	}

	if best == 0 || best == n {
		result.Status = SearchBoundary
		return result, nil
	}

	// Scores are χ² reductions in units of the smallest Sigma squared.
	for i := 1; i < n; i++ {
		if math.Abs(float64(i-best)*step) > tau && scores[i] >= scores[i-1] && scores[i] >= scores[i+1] && scores[best]-scores[i] < 9*d.noise*d.noise {
			result.Status = AmbiguousMidpoint
			return result, nil
		}
	}

	lo, hi := -h+float64(best-1)*step, -h+float64(best+1)*step
	for i := 0; i < 70 && hi-lo > .001; i++ {
		a, b := (2*lo+hi)/3, (lo+2*hi)/3
		sa, _, _ := d.profile(m, a, g)

		sb, _, _ := d.profile(m, b, g)
		if sa < sb {
			lo = a
		} else {
			hi = b
		}
	}

	c := (lo + hi) / 2

	if result.Coverage = m.coverage(d, c); result.Coverage.least() < .5 {
		return result, nil
	}

	// The refined midpoint lies between grid neighbors of a positive score, so
	// its depth is positive; were it not, WeakDepth below would catch it.
	_, depth, norm := d.profile(m, c, g)

	derivative := make([]float64, len(g))

	delta := min(.25, tau/1000)
	for i, p := range d.p {
		derivative[i] = depth * (m.average(p.t-c+delta, p.width) - m.average(p.t-c-delta, p.width)) / (2 * delta)
	}

	d.residualize(derivative)

	var cross float64
	for i, p := range d.p {
		cross += p.w * g[i] * derivative[i]
	}

	info, chi := 0., 0.

	influence := make([]float64, len(g))
	for i, p := range d.p {
		slope := derivative[i] - g[i]*cross/norm
		derivative[i] = slope
		info += p.w * slope * slope
		residual := p.y + depth*g[i]
		chi += p.w * residual * residual
		influence[i] = p.w * slope * residual
	}

	// The weights are scaled so the smallest Sigma has weight one, which makes
	// d.noise² the unit of chi.
	scale := max(d.noise*d.noise, chi/float64(len(rows)-4))

	depthSigma := math.Sqrt(scale * (1/norm + cross/norm*(cross/norm)/info))
	if !finite(depthSigma) || depth < 5*depthSigma {
		result.Status = WeakDepth
		return result, nil
	}

	variance := max(scale/info, d.stationaryVariance(c, m.outer, depth, info, g, derivative))

	// Each block's summed influence is divided by one less the block's share
	// of the timing information, the bias reduction of Bell & McCaffrey (2002,
	// Survey Methodology 28, 169). The fit shrinks the residuals of a block
	// that holds a share h of the information by 1 − h in expectation, and the
	// blocks holding ingress and egress hold nearly all of it: uncorrected,
	// they would read half the variance even of white noise. No block is
	// longer than first to third contact, so ingress and egress never share
	// one.
	for _, block := range []float64{tau / 2, tau, min(2*tau, m.outer+m.inner)} {
		for _, phase := range []float64{0, .5} {
			last, sum, share, total := math.Floor(phase), 0., 0., 0.

			for i, p := range d.p {
				if id := math.Floor((p.t-d.p[0].t)/block + phase); id != last {
					total += sum * sum / (1 - share)
					sum, share, last = 0, 0, id
				}

				sum += influence[i]
				share += p.w * derivative[i] * derivative[i] / info
			}

			total += sum * sum / (1 - share)
			variance = max(variance, total/(info*info))
		}
	}

	sigma := math.Sqrt(variance)
	if !finite(sigma) || math.Abs(c)+1.96*sigma >= h {
		result.Status = UnconstrainedInterval
		return result, nil
	}

	result.Status = Measured
	result.Offset = unit.Seconds(c)
	result.Sigma = unit.Seconds(sigma)
	result.Depth = depth
	result.DepthSigma = depthSigma

	result.ChiSquare = chi / (d.noise * d.noise)
	if !finite(result.ChiSquare) {
		return Measurement{}, fmt.Errorf("%w: unrepresentable chi square", ErrInvalidInput)
	}

	return result, nil
}
