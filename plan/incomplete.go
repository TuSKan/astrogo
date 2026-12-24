package plan

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/TuSKan/astrogo/catalog/resolve"
)

// ErrIncomplete marks a result that is usable but shorter than it should be.
//
// [VisibleDuring] queries several catalogs and fetches an ephemeris per
// candidate, and any of those can fail on its own. It skips a candidate it
// could not evaluate and returns what it found, with a non-nil error wrapping
// this sentinel that names each skip and why:
//
//	objects, err := plan.VisibleDuring(ctx, site, window, sources, prov, 6.0)
//	if errors.Is(err, plan.ErrIncomplete) {
//	    // objects is valid, and something was dropped. err says what.
//	} else if err != nil {
//	    // nothing usable came back
//	}
//
// The results returned with it are valid. The error is what tells a sky with
// two visible planets from a sky with two visible planets and an unreachable
// JPL, which the slice alone cannot. [VisibleTonight] returns it the same way,
// and [GatherVisibleCandidates] with the candidates it did gather.
//
// It is [resolve.ErrIncomplete], the value catalog.Resolver.Search returns
// with partial matches too, so one errors.Is check covers a short result from
// either package.
var ErrIncomplete = resolve.ErrIncomplete

// skips collects the reasons a result came back short.
//
// Concurrency-safe: the gatherers run under parallel.Map, and each records its
// own failures. parallel.Map's own error return cannot carry these — it is an
// errgroup, so it keeps only the first error and cancels the rest, which is
// the opposite of what a per-item skip needs.
type skips struct {
	list []skip
	mu   sync.Mutex
}

// skip is one thing left out: the stage that lost it, and why.
type skip struct {
	err   error
	stage string
}

// add records one skip. A nil err is ignored, so callers need no guard.
func (s *skips) add(stage, what string, err error) {
	if err == nil {
		return
	}

	s.merge([]skip{{stage: stage, err: fmt.Errorf("%s %q: %w", stage, what, err)}})
}

// merge records the skips of an earlier stage.
func (s *skips) merge(list []skip) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.list = append(s.list, list...)
}

// recorded returns the skips so far.
func (s *skips) recorded() []skip {
	s.mu.Lock()
	defer s.mu.Unlock()

	return slices.Clone(s.list)
}

// err returns nil when nothing was skipped, or an error wrapping
// [ErrIncomplete] and every reason collected.
func (s *skips) err() error {
	list := s.recorded()
	if len(list) == 0 {
		return nil
	}

	errs := make([]error, len(list))
	for i, k := range list {
		errs[i] = k.err
	}

	return fmt.Errorf("%w: %w", ErrIncomplete, errors.Join(errs...))
}

// maxSkipReasons is how many reasons summary spells out.
const maxSkipReasons = 5

// summary says how many things were skipped and gives the commonest reasons,
// each as its count, its stage and the error at the bottom of the chain, which
// is a sentinel when there is one. It is one line however many there were: the
// error holds the rest.
func (s *skips) summary() (n int, reasons string) {
	list := s.recorded()
	counts := map[string]int{}

	var order []string

	for _, k := range list {
		why := k.stage + ": " + rootCause(k.err).Error()
		if counts[why] == 0 {
			order = append(order, why)
		}

		counts[why]++
	}

	slices.SortStableFunc(order, func(a, b string) int { return cmp.Compare(counts[b], counts[a]) })

	more := len(order) - maxSkipReasons
	order = order[:min(len(order), maxSkipReasons)]

	for i, why := range order {
		order[i] = fmt.Sprintf("%d %s", counts[why], why)
	}

	if more > 0 {
		order = append(order, fmt.Sprintf("and %d more reasons", more))
	}

	return len(list), strings.Join(order, "; ")
}

// rootCause follows err down to an error that wraps nothing, taking the first
// of several wrapped at once: by this module's convention, the sentinel.
func rootCause(err error) error {
	for {
		if next := errors.Unwrap(err); next != nil {
			err = next

			continue
		}

		// This error's own children, not those of one further down.
		several, ok := err.(interface{ Unwrap() []error })
		if !ok {
			return err
		}

		// errors.Is steps over a nil child, so an error type may have one.
		children := several.Unwrap()

		first := slices.IndexFunc(children, func(child error) bool { return child != nil })
		if first < 0 {
			return err
		}

		err = children[first]
	}
}
