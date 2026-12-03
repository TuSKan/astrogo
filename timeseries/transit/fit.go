package transit

import (
	"errors"
	"fmt"
	"math"

	"github.com/TuSKan/astrogo/epoch"

	"github.com/TuSKan/astrogo/unit"
)

// ErrInput identifies unsupported or malformed photometry, geometry or search settings.
var ErrInput = errors.New("transit: invalid input")

// Exposure supplies a barycentric mid-exposure offset from the predicted
// midpoint and the time span over which the flux was averaged.
type Exposure struct {
	Offset, Width unit.Duration
	Flux, Sigma   float64
}

// Measurement describes an event. Offset and Sigma are usable only for Measured.
// Coverage gives the fractions of preceding baseline, ingress, egress and
// following baseline sampled within one outer half-duration of each edge.
type Measurement struct {
	Status                       string
	Offset, Sigma                unit.Duration
	Depth, DepthSigma, ChiSquare float64
	Coverage                     [4]float64
	Samples                      int
}

// Measured identifies events with a supported minimum and adequate coverage.
const Measured = "measured"

// Midpoint applies a measured offset to the barycentric TDB seed used to
// prepare the event. The returned instant can be passed to plan.TransitEphemeris.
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
type data struct {
	p               []point
	sumW, xx, noise float64
}

func prepare(rows []Exposure) (data, error) {
	d := data{noise: math.Inf(1), p: make([]point, len(rows))}
	for i, r := range rows {
		if !finite(r.Offset.Seconds()) || !finite(r.Width.Seconds()) || !finite(r.Flux) || !finite(r.Sigma) || r.Width <= 0 || r.Sigma <= 0 ||
			(i > 0 && r.Offset <= rows[i-1].Offset) {
			return data{}, fmt.Errorf("%w: exposures require increasing finite offsets, finite flux and positive widths and errors", ErrInput)
		}

		d.noise = min(d.noise, r.Sigma)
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
		return d, fmt.Errorf("%w: unrepresentable weighted baseline", ErrInput)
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

func covered(p []point, lo, hi float64) float64 {
	end := lo
	length := 0.

	for _, v := range p {
		left, right := max(end, v.t-v.width/2), min(hi, v.t+v.width/2)
		if right > left {
			length += right - left
			end = right
		}
	}

	return length / (hi - lo)
}

// Fit measures one event within ±halfSearch of the seed. Pass a sorted local
// window containing both baselines. Timing errors include the profiled depth
// and baseline and a 5, 10 and 20 minute block-residual variance estimate.
func (m *Template) Fit(rows []Exposure, halfSearch unit.Duration) (Measurement, error) {
	h := halfSearch.Seconds()
	if m == nil || len(m.value) == 0 || !finite(h) || h <= 0 || h+m.outer >= m.period/2 {
		return Measurement{}, fmt.Errorf("%w: invalid template or midpoint search interval", ErrInput)
	}

	d, err := prepare(rows)
	if err != nil {
		return Measurement{}, err
	}

	result := Measurement{Samples: len(rows), Status: "insufficient coverage"}
	if len(rows) < 8 {
		return result, nil
	}

	g := make([]float64, len(rows))
	// Resolve ingress on the coarse grid before refining the best minimum.
	steps := math.Ceil(2 * h / ((m.outer - m.inner) / 8))
	if !finite(steps) || steps > 10000 {
		return Measurement{}, fmt.Errorf("%w: midpoint search too wide for ingress resolution", ErrInput)
	}

	n := max(8, int(steps))
	step := 2 * h / float64(n)
	best := 0

	scores := make([]float64, n+1)
	for i := range scores {
		scores[i], _, _ = d.profile(m, -h+float64(i)*step, g)
		if scores[i] > scores[best] {
			best = i
		}
	}

	if scores[best] <= 0 {
		result.Status = "no dip"
		return result, nil
	}

	if best == 0 || best == n {
		result.Status = "search boundary"
		return result, nil
	}

	for i := 1; i < n; i++ {
		if math.Abs(float64(i-best)*step) > m.outer-m.inner && scores[i] >= scores[i-1] && scores[i] >= scores[i+1] && scores[best]-scores[i] < 9*d.noise*d.noise {
			result.Status = "ambiguous midpoint"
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

	result.Coverage = [4]float64{covered(d.p, c-2*m.outer, c-m.outer), covered(d.p, c-m.outer, c-m.inner), covered(d.p, c+m.inner, c+m.outer), covered(d.p, c+m.outer, c+2*m.outer)}
	for _, v := range result.Coverage {
		if v < .5 {
			return result, nil
		}
	}

	_, depth, norm := d.profile(m, c, g)
	if norm <= 0 || depth <= 0 {
		result.Status = "no dip"
		return result, nil
	}

	derivative := make([]float64, len(g))

	delta := min(.25, (m.outer-m.inner)/1000)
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

	if !(info > 0) || !finite(info) {
		result.Status = "unresolved midpoint"
		return result, nil
	}

	scale := max(d.noise*d.noise, chi/float64(len(rows)-4))

	depthSigma := math.Sqrt(scale * (1/norm + cross/norm*(cross/norm)/info))
	if !finite(depthSigma) || depth < 5*depthSigma {
		result.Status = "weak depth"
		return result, nil
	}

	variance := max(scale/info, d.stationaryVariance(c, m.outer, depth, info, g, derivative))

	for _, block := range []float64{300, 600, 1200} {
		for _, phase := range []float64{0, .5} {
			last := -1.
			blocks := 0
			sum, sq := 0., 0.

			for i, p := range d.p {
				id := math.Floor((p.t-d.p[0].t)/block + phase)
				if id != last {
					sq += sum * sum
					sum = 0
					last = id
					blocks++
				}

				sum += influence[i] / info
			}

			if blocks > 1 {
				variance = max(variance, (sq+sum*sum)*float64(blocks)/float64(blocks-1))
			}
		}
	}

	sigma := math.Sqrt(variance)
	if !finite(sigma) || sigma <= 0 || math.Abs(c)+1.96*sigma >= h {
		result.Status = "unconstrained interval"
		return result, nil
	}

	result.Status = Measured
	result.Offset = unit.Seconds(c)
	result.Sigma = unit.Seconds(sigma)
	result.Depth = depth
	result.DepthSigma = depthSigma

	result.ChiSquare = chi / (d.noise * d.noise)
	if !finite(result.ChiSquare) {
		return Measurement{}, fmt.Errorf("%w: unrepresentable chi square", ErrInput)
	}

	return result, nil
}
