package gaia

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/catalog/resolve"
	"github.com/TuSKan/astrogo/coord"
)

// acruxB is α Cru B's row in DR4's bright_source_astrometry. It places B
// 3.3 mas from α Cru A's row, though the two stars are about 4″ apart, with a
// parallax and proper motion of its own. DR4's documentation lists α Cru B
// among the known issues of its very bright sources. Read, the row would be
// a second star at Acrux A's place.
const acruxB = "6053808308391810048"

// brightQuery reads the full solutions in DR4's bright_source_astrometry.
// The table holds the stars too bright for Gaia's ordinary observations,
// solved from the ones it took of them in a mode of their own (VO sync), and
// gaia_source leaves them out. A full solution has a parallax and a proper
// motion. The table's other rows give a position and nothing more, and are
// not read, nor is α Cru B's.
//
// The table publishes no photometry. matched_source_id names the source in
// Gaia's core solution that ESA matched the star to, which gaia_source need
// not hold, and is 0 where it matched none.
const brightQuery = "SELECT " + astrometry + ", g.matched_source_id AS matched_source_id" +
	" FROM gaiadr4.bright_source_astrometry AS g" +
	" WHERE g.parallax IS NOT NULL AND g.pmra IS NOT NULL AND g.pmdec IS NOT NULL" +
	" AND g.source_id <> " + acruxB

// brightSolutions is how many rows brightQuery answers: DR4 publishes 21
// full solutions, α Cru B's among them. It only says how short a cut answer
// fell.
const brightSolutions = 20

// brightStars is DR4's full bright-star solutions, each read as a target
// whose aliases carry the source it was matched to. They are asked once and
// kept like any answer.
func (p *Provider) brightStars(ctx context.Context) ([]resolve.Target, error) {
	stars, err := resolve.Drain(p.query(ctx, brightQuery, fmt.Sprintf("gaia:%v:bright:%s", p.release, p.endpoint), brightSolutions), 0)
	if err != nil {
		return nil, fmt.Errorf("gaia: bright stars: %w", err)
	}

	return stars, nil
}

// brightened is answer with DR4's bright-star solutions in it, as brighten
// puts them, and keep picks which unmatched solutions join it. The solutions
// are asked for when the iteration starts, and a failure to get them is the
// iteration's error.
func (p *Provider) brightened(ctx context.Context, answer resolve.SeqIterator[resolve.Target], keep func(resolve.Target) bool) resolve.SeqIterator[resolve.Target] {
	return func(yield func(resolve.Target, error) bool) {
		bright, err := p.brightStars(ctx)
		if err != nil {
			yield(resolve.Target{}, err)
			return
		}

		brighten(answer, bright, keep)(yield)
	}
}

// brighten yields answer's targets and then the bright-star solutions in
// bright that no target took. A target that a solution's aliases name takes
// that solution's astrometry in place of its own: position, motion,
// parallax, epoch and errors. It keeps its photometry and V, which the
// bright-star table does not publish, and takes the solution's designation
// as an alias. A solution no target took is yielded as a target of its own
// where keep accepts it.
//
// It stops at answer's first error. A truncation is the exception, and is
// passed on after the rest.
func brighten(answer resolve.SeqIterator[resolve.Target], bright []resolve.Target, keep func(resolve.Target) bool) resolve.SeqIterator[resolve.Target] {
	return func(yield func(resolve.Target, error) bool) {
		taken := make([]bool, len(bright))

		var cut error

		for t, err := range answer {
			if errors.Is(err, resolve.ErrTruncated) {
				cut = err
				continue
			}

			if err != nil {
				yield(resolve.Target{}, err)
				return
			}

			for i, b := range bright {
				if slices.Contains(b.Aliases, t.Designation) {
					t = withAstrometry(t, b)
					taken[i] = true
				}
			}

			if !yield(t, nil) {
				return
			}
		}

		for i, b := range bright {
			if taken[i] || !keep(b) {
				continue
			}

			if !yield(b, nil) {
				return
			}
		}

		if cut != nil {
			yield(resolve.Target{}, cut)
		}
	}
}

// withAstrometry is t placed by bright-star solution b, a linear one, with
// b's designation among its aliases. t may share its aliases with a cached
// answer, which keeps its own.
func withAstrometry(t, b resolve.Target) resolve.Target {
	t.Coord, t.Epoch = b.Coord, b.Epoch
	t.PmRA, t.PmDec, t.Parallax = b.PmRA, b.PmDec, b.Parallax
	t.AstrometricError = b.AstrometricError
	t.AstrometryModel = b.AstrometryModel
	t.Aliases = append(slices.Clip(t.Aliases), b.Designation)

	return t
}

// inCone reports whether a target lies within radius of center.
func inCone(center coord.ICRS, radius angle.Angle) func(resolve.Target) bool {
	return func(t resolve.Target) bool {
		return coord.Separation(center, t.Coord).Radians() <= radius.Radians()
	}
}

// nearest yields seq's targets nearest center first, and no more than limit
// of them, then a truncation seq ended with. It stops at seq's first other
// error, having yielded nothing.
func nearest(seq resolve.SeqIterator[resolve.Target], center coord.ICRS, limit int) resolve.SeqIterator[resolve.Target] {
	return func(yield func(resolve.Target, error) bool) {
		type candidate struct {
			t   resolve.Target
			sep float64
		}

		var (
			found []candidate
			cut   error
		)

		for t, err := range seq {
			if errors.Is(err, resolve.ErrTruncated) {
				cut = err
				continue
			}

			if err != nil {
				yield(resolve.Target{}, err)
				return
			}

			found = append(found, candidate{t, coord.Separation(center, t.Coord).Radians()})
		}

		slices.SortStableFunc(found, func(a, b candidate) int { return cmp.Compare(a.sep, b.sep) })

		for _, c := range found[:min(limit, len(found))] {
			if !yield(c.t, nil) {
				return
			}
		}

		if cut != nil {
			yield(resolve.Target{}, cut)
		}
	}
}
