package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/TuSKan/astrogo/logging"
)

// sourceError is a failure of the source a file is asked of, which may be over
// by the next attempt. Any other failure of a download, the policy's, the
// cache's or that of a check on the copy, is not: asking again changes nothing.
type sourceError struct{ error }

func (e *sourceError) Unwrap() error { return e.error }

// retry calls try, which asks host for a file of endpoint id, until it succeeds
// or fails for good, and returns its last error. It keeps to the rule of an API
// call: the client's [RetryPolicy], [WithRetries], and the waits between the
// attempts, a Retry-After among them, all of it before call ends.
//
// A host that gives no answer to the first attempt is not asked again, and is
// remembered as such: the wait for it may have been most of the time there was.
//
// call is the context that try works under, with the deadline of all attempts,
// and caller the one it was made from.
func (c *Client) retry(caller, call context.Context, id EndpointID, host string, try func() error) error {
	for n := 1; ; n++ {
		err := try()
		if n == 1 {
			err = c.heard(caller, host, err)
		}

		attempt, retryAfter, failed := attemptOf(n, err)
		if !failed {
			return err
		}

		// Not once the endpoint was cut off meanwhile, by [Client.SetOffline] or
		// [Client.Disable].
		t, _, gateErr := c.transportFor(id)
		if gateErr != nil || !t.own.Retriable(attempt) {
			return err
		}

		wait, again := t.own.Next(call, attempt, retryAfter)
		if again {
			logging.InfoContext(call, "asking the source again", "endpoint", id, "host", host,
				"attempt", n+1, "wait", wait, "error", err)

			select {
			case <-call.Done():
				again = false
			case <-time.After(wait):
			}
		}

		if ended := caller.Err(); ended != nil {
			return fmt.Errorf("%w: %w", ended, err)
		}

		if !again {
			return fmt.Errorf("%w: %w", ErrRetriable, err)
		}
	}
}

// attemptOf is err, with which attempt n of a file ended, as a [RetryPolicy]
// sees it, with the Retry-After header of the answer. It is no attempt that
// failed when there is no error, when the error is not the source's, or when it
// is one that no other attempt would change: a file that is of another version or
// another length, or a host with no answer at all.
func attemptOf(n int, err error) (a Attempt, retryAfter string, failed bool) {
	if _, ok := errors.AsType[*sourceError](err); !ok || errors.Is(err, ErrUnreachable) {
		return Attempt{}, "", false
	}

	var (
		status interface{ HTTPStatus() int }
		wait   interface{ RetryAfter() string }
	)

	if errors.As(err, &wait) {
		retryAfter = wait.RetryAfter()
	}

	switch {
	case errors.As(err, &status):
		return Attempt{Number: n, StatusCode: status.HTTPStatus()}, retryAfter, true
	case errors.Is(err, io.ErrUnexpectedEOF), noAnswerIn(err):
		return Attempt{Number: n, Err: err}, "", true
	default:
		return Attempt{}, "", false
	}
}

// sourceReader is the body of a download. It holds the source's own error apart
// from that of the cache it is copied to, and says whether the source gave
// anything.
type sourceReader struct {
	r    io.Reader
	gave bool
	err  error
}

func (s *sourceReader) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	s.gave = s.gave || n > 0

	if err != nil && err != io.EOF {
		s.err = err
	}

	return n, err //nolint:wrapcheck // the source's own error, passed through
}
