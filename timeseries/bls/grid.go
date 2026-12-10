package bls

import (
	"fmt"
	"slices"

	"github.com/TuSKan/astrogo/unit"
)

// NewGrid returns the durations and the periods from shortest to longest that
// a search of a light curve covering span needs. Each period is the one
// before times 1 + d/(4·span), d the shortest duration, so that over the span
// a transit drifts by a quarter of the shortest box from one trial to the
// next, and longest is the last. span, shortest, longest and every duration
// must be positive and finite, shortest no longer than longest, and durations
// not empty, or the error wraps [ErrInvalidInput]; a ratio that rounds to one
// is an error wrapping [ErrNumericRange]. [Search] checks the durations
// against the periods. NewGrid neither mutates nor retains durations.
func NewGrid(span, shortest, longest unit.Duration, durations []unit.Duration) (Grid, error) {
	if !positive(span) || !positive(shortest) || !positive(longest) || shortest > longest || len(durations) == 0 {
		return Grid{}, fmt.Errorf("%w: span and period bounds must be positive and finite, in order, with durations", ErrInvalidInput)
	}

	for _, d := range durations {
		if !positive(d) {
			return Grid{}, fmt.Errorf("%w: durations must be positive and finite", ErrInvalidInput)
		}
	}

	ratio := 1 + float64(slices.Min(durations))/(4*float64(span))
	if !(ratio > 1) {
		return Grid{}, fmt.Errorf("%w: the shortest duration is too short against the span to step the periods", ErrNumericRange)
	}

	var periods []unit.Duration
	for p := shortest; p < longest; p = unit.Duration(float64(p) * ratio) {
		periods = append(periods, p)
	}

	return Grid{Periods: append(periods, longest), Durations: slices.Clone(durations)}, nil
}

func positive(d unit.Duration) bool { return d > 0 && finite(float64(d)) }
