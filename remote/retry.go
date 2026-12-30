package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"time"

	"github.com/TuSKan/astrogo/logging"
)

// sourceError is a failure of the source a file is asked of, which may be over
// by the next attempt. Any other failure of a download, the policy's, the
// cache's or that of a check on the copy, is not: asking again changes nothing.
//
// It is a word between an attempt and [Client.retry], which takes the mark off.
// A check or a policy may ask this package for a file of its own, and wrap the
// error it gets: with the mark still on, that file's source would pass for the
// one that is asked here.
type sourceError struct{ error }

func (e *sourceError) Unwrap() error { return e.error }

// retry calls try, which asks host for a file of endpoint id, until it succeeds
// or fails for good, and returns its last error. It keeps to the rule of an API
// call: the client's [RetryPolicy], [WithRetries], and the waits between the
// attempts, a Retry-After among them, all of it before call ends.
//
// A host that gave no answer from the start, which [Client.hearing] tells by
// [ErrUnreachable], is not asked again: the wait for it may have been most of the
// time there was.
//
// call is the context that try works under, with the deadline of all attempts,
// and caller the one it was made from.
func (c *Client) retry(caller, call context.Context, id EndpointID, host string, try func() error) error {
	// Before the first attempt, during which the endpoint can be cut off.
	transport, _, err := c.transportFor(id)
	if err != nil {
		return err
	}

	for n := 1; ; n++ {
		err = try()

		source, ofSource := errors.AsType[*sourceError](err)
		if !ofSource {
			return err
		}

		err = source.error

		attempt, retryAfter, failed := attemptOf(n, err)
		if !failed || !transport.own.Retriable(attempt) {
			return err
		}

		// Not once the endpoint was cut off meanwhile, by [Client.SetOffline] or
		// [Client.Disable], which can be during the wait too.
		_, gateErr := c.URL(id)

		wait, again := transport.own.Next(call, attempt, retryAfter)
		if again = again && gateErr == nil; again {
			// At Warn, as a download is logged: a source can have a call wait for
			// minutes, which otherwise looks like a hang.
			logging.WarnContext(call, "asking the source again", "endpoint", id, "host", host,
				"attempt", n+1, "wait", wait, "error", err)

			select {
			case <-call.Done():
				again = false
			case <-time.After(wait):
				_, gateErr = c.URL(id)
				again = gateErr == nil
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

// hearing returns what a call made under caller tells of each question about a
// file: the host it was asked of, and the source's own error. It returns that
// error, as [ErrUnreachable] when the host is [silent] and has not answered the
// call before, which the client then remembers. One that has is only failing.
//
// A call has one of these for all its questions, those about a cached copy and
// those of a download alike.
func (c *Client) hearing(caller context.Context) func(host string, err error) error {
	answered := map[string]bool{}

	return func(host string, err error) error {
		switch {
		case !silent(err):
			answered[host] = true
			_ = c.heard(caller, host, nil) // it answered, whatever it said

			return err
		case answered[host]:
			return err
		default:
			return c.heard(caller, host, err)
		}
	}
}

// silent reports whether err, a source's own, is that of one which gave no answer
// at all. A file is asked for with a HEAD first, so a source that gives a GET none
// has answered already.
func silent(err error) bool {
	request, ok := errors.AsType[*url.Error](err)

	return ok && request.Op == "Head"
}

// attemptOf is err, the source's own, with which attempt n of a file ended, as a
// [RetryPolicy] sees it, with the Retry-After header of the answer. It is no
// attempt that failed when it is that of none of a busy, a failing or a slow
// source: a file that changed while it was read or goes on after its end, or a
// host with no answer at all. One that ends too early may have been cut off, and
// is asked for again.
func attemptOf(n int, err error) (a Attempt, retryAfter string, failed bool) {
	if errors.Is(err, ErrUnreachable) {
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
	case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, context.DeadlineExceeded), noAnswerIn(err):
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
