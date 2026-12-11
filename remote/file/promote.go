package file

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"syscall"
	"time"
)

// promoteBudget bounds how long a promotion waits out a held destination,
// counted from its first failure. It is the bound Go's own toolchain gives the
// same failures (cmd/internal/robustio).
const promoteBudget = 2 * time.Second

// promote renames the staged file onto its final name.
//
// # Waiting out a held destination
//
// On Windows a rename that replaces a file fails while another handle without
// FILE_SHARE_DELETE is open on it: a virus scanner or the search indexer
// reading the object just promoted, or another writer's promotion of the same
// name in flight. os.Root.Rename tries a POSIX-style replace, falls back to a
// plain one when that fails, and reports the fallback's error,
// ERROR_ACCESS_DENIED or ERROR_SHARING_VIOLATION. Either lasts only as long as
// the other handle, so it fails the write for a reason that clears on its own.
// It was seen under load, as a writer's failed Close in a test of concurrent
// writers (#1342).
//
// So a promotion that fails with one of [renameRetryErrors] is tried again,
// after a wait that starts at 1 ms and grows by a random fraction of itself,
// until it succeeds, fails some other way, or [promoteBudget] has passed. That
// is robustio's backoff and bound. Off Windows the list is empty: a POSIX
// rename replaces its destination whoever holds it open, so no rename failure
// there is cured by waiting.
//
// A denial that waiting cannot cure, a destination that is a directory, is the
// same ERROR_ACCESS_DENIED, so it is reported only once the budget has passed.
//
// The filesystem's bound context ends the wait: a caller who cancels gets the
// last rename error together with the context's.
func (w *stagedWrite) promote() error {
	var (
		done  <-chan struct{} // nil, which never fires, when no context is bound
		start time.Time
		wait  = time.Millisecond
	)

	if w.ctx != nil {
		done = w.ctx.Done()
	}

	for {
		err := w.root.Rename(w.staging, w.final)
		if err == nil || !renameMayClear(err) {
			return err //nolint:wrapcheck // Close names the operation and the object
		}

		if start.IsZero() {
			start = time.Now()
		} else if time.Since(start)+wait >= promoteBudget {
			return err //nolint:wrapcheck // Close names the operation and the object
		}

		timer := time.NewTimer(wait)

		select {
		case <-done:
			timer.Stop()

			return fmt.Errorf("%w (stopped waiting: %w)", err, context.Cause(w.ctx))
		case <-timer.C:
		}

		wait += time.Duration(rand.Int64N(int64(wait))) //nolint:gosec // jitter spreads retries; it guards nothing
	}
}

// renameMayClear reports whether a failed rename is one of
// [renameRetryErrors], a failure that waiting can cure.
func renameMayClear(err error) bool {
	return slices.ContainsFunc(renameRetryErrors, func(errno syscall.Errno) bool {
		return errors.Is(err, errno)
	})
}
