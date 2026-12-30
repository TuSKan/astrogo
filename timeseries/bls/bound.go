package bls

import "math"

// slackFor is the most that the difference of two prefix sums of groups can be
// off, given the sums of their weights and of their absolute weighted fluxes, and
// that the sums a fit takes from the tree can be off as well. Each is within some
// tens of roundings of those totals, a rounding being 2⁻⁵³ of one, and this is 2¹³
// of them.
//
// It is infinite, which has [order.weaker] report nothing, for totals so large or
// so small that a product of the ones it compares could leave the range of a
// float64.
func slackFor(weight, absolute float64) sums {
	const relative = 0x1p-40

	if !(weight >= 1/widest && weight <= widest && absolute <= widest) {
		return sums{math.Inf(1), math.Inf(1)}
	}

	return sums{relative * weight, relative * absolute}
}

// widest is the largest weight, weighted flux or power that [order.weaker] works
// with, and its inverse the smallest weight or power. The largest product there
// is of a power and three weights.
const widest = 0x1p200

// weaker reports whether the box of the groups from lo to hi certainly has less
// than power. lo and hi are as [order.sides] takes them.
//
// It takes the box and its baseline from differences of three prefix sums, where a
// fit walks the tree, and allows for their rounding, so that a box it reports is
// one whose fit would lose. One it does not report may be weaker too: that is for
// the fit to say, as of every box with a side so light that a difference tells
// little of it. No box is reported for a power of zero, which is that of no box
// yet.
func (o *order) weaker(lo, hi int, power float64) bool {
	if !(power >= 1/widest && power <= widest) {
		return false
	}

	n := o.groups
	total := o.prefix[n]

	var in, out sums
	if hi > n {
		out = o.prefix[lo].minus(o.prefix[hi-n])
		in = total.minus(out)
	} else {
		in = o.prefix[hi].minus(o.prefix[lo])
		out = total.minus(in)
	}

	// Above it a weight is known to three parts in 2²⁰.
	if least := 0x1p20 * o.slack.weight; !(in.weight >= least && out.weight >= least) {
		return false
	}

	// The most that the box's depth times both weights can be. Each side's flux and
	// weight are off by at most two slacks here and one in the fit. That moves the
	// product by a flux's slack times the other side's weight, and by a weight's
	// times the other side's flux, and each, over both sides, by no more than three
	// times the slack of the flux times all the weight: six in all.
	most := out.flux*in.weight - in.flux*out.weight + 8*o.slack.flux*total.weight
	if most <= 0 {
		return true
	}

	// The power is half the depth's square times the box's weight. Three weights
	// known to three parts in 2²⁰ leave the comparison good to one in 2¹⁶.
	return most*most*(1+0x1p-16) < 2*power*in.weight*out.weight*out.weight
}

func (a sums) minus(b sums) sums {
	return sums{a.weight - b.weight, a.flux - b.flux}
}
