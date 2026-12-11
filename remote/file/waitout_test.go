package file

import (
	"context"
	"errors"
	"testing"
	"time"
)

// These test waitOut, the loop a promotion waits out a held destination with,
// against a fake operation, so it runs on every system. The tests with a real
// held destination are in promote_windows_test.go, since only Windows refuses
// such a rename.

var (
	errHeld   = errors.New("held")
	errOther  = errors.New("other")
	errCaller = errors.New("the caller gave up")
)

func heldMayClear(err error) bool { return errors.Is(err, errHeld) }

// failing returns an operation that fails with errHeld until it has been
// called n times, and then succeeds, with the count of calls so far.
func failing(n int) (op func() error, calls *int) {
	calls = new(int)

	return func() error {
		*calls++
		if *calls <= n {
			return errHeld
		}

		return nil
	}, calls
}

func TestWaitOutRetriesUntilTheFailureClears(t *testing.T) {
	t.Parallel()

	op, calls := failing(3)

	if err := waitOut(nil, time.Minute, heldMayClear, op); err != nil { //nolint:staticcheck // a nil context is the unbound filesystem's
		t.Fatalf("waitOut: %v, want nil once the failure clears", err)
	}

	if *calls != 4 {
		t.Errorf("op ran %d times, want 4: three failures and the success", *calls)
	}
}

func TestWaitOutReturnsAFailureItCannotClearAtOnce(t *testing.T) {
	t.Parallel()

	calls := 0

	err := waitOut(nil, time.Second, heldMayClear, func() error { //nolint:staticcheck // a nil context is the unbound filesystem's
		calls++

		return errOther
	})
	if !errors.Is(err, errOther) {
		t.Fatalf("waitOut: %v, want %v", err, errOther)
	}

	if calls != 1 {
		t.Errorf("op ran %d times; a failure mayClear rejects must not be retried", calls)
	}
}

func TestWaitOutGivesUpAfterItsBudget(t *testing.T) {
	t.Parallel()

	op, calls := failing(1 << 30)

	err := waitOut(nil, 20*time.Millisecond, heldMayClear, op) //nolint:staticcheck // a nil context is the unbound filesystem's
	if !errors.Is(err, errHeld) {
		t.Fatalf("waitOut: %v, want the last failure, %v", err, errHeld)
	}

	if *calls < 2 {
		t.Errorf("op ran %d times; a failure mayClear accepts must be retried "+
			"before the budget runs out", *calls)
	}
}

func TestWaitOutStopsWhenTheContextEnds(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancelCause(t.Context())
	calls := 0

	// The second attempt cancels, so the context ends while waitOut waits,
	// long before the budget would.
	err := waitOut(ctx, 5*time.Second, heldMayClear, func() error {
		calls++
		if calls == 2 {
			cancel(errCaller)
		}

		return errHeld
	})

	if !errors.Is(err, errHeld) || !errors.Is(err, errCaller) {
		t.Fatalf("waitOut after cancel: %v, want both the last failure and the "+
			"context's cause", err)
	}

	if calls < 2 {
		t.Errorf("op ran %d times, want at least 2", calls)
	}
}
