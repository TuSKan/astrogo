package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"time"

	"github.com/TuSKan/astrogo/logging"
)

// source is one place a file can be asked for: the host its endpoint is addressed
// by, or one of its mirrors, and the name the file has there.
type source struct {
	base, name string
	mirror     bool
}

func (s source) host() string { return hostOf(s.base) }

// sourcesOf is where ep's file name can be asked for: at its own host, and then at
// each of its [Endpoint.Mirrors] that has the file.
func sourcesOf(ep Endpoint, name string) []source {
	all := []source{{base: ep.URL, name: name}}

	for _, m := range ep.Mirrors {
		if there, ok := m.nameOf(name); ok {
			all = append(all, source{base: m.URL, name: there, mirror: true})
		}
	}

	return all
}

// silence is nil when one of from may be asked, and otherwise what c remembers of
// each: that it gave no answer.
func (c *Client) silence(from []source) error {
	turns := make([]turn, len(from))

	for i, s := range from {
		err := c.answering(s.host())
		if err == nil {
			return nil
		}

		turns[i] = turn{source: s, err: err}
	}

	return errorOf(turns)
}

// sourceError is a failure of the source a file is asked of, which may be over
// by the next attempt, or which another source may not have. Any other failure of
// a download, the policy's, the cache's or that of a check on the file on record,
// is not: asking again changes nothing.
//
// It is a word between an attempt and [Client.ask], which takes the mark off.
// A check or a policy may ask this package for a file of its own, and wrap the
// error it gets: with the mark still on, that file's source would pass for the
// one that is asked here.
type sourceError struct {
	error

	// final is that this source would fail the same way again.
	final bool
	// refused is that the source gave the file, and the caller's check refused it.
	// The error is the check's own, and what it matches is not the source's answer.
	refused bool
}

func (e *sourceError) Unwrap() error { return e.error }

// turn is what one call has had from one source.
type turn struct {
	source

	failures int       // the attempts that failed
	due      time.Time // when it can be asked again, zero before it was asked
	out      bool      // it is not asked again
	missing  bool      // it has no such file

	// err is that of the last attempt, or why there was none, and retriable is
	// that the client's [RetryPolicy] would have another one follow.
	err       error
	retriable bool
}

// question is one attempt at one source.
type question struct {
	source

	// others is that the call has another source to turn to, and free is when.
	others bool
	free   time.Time

	hearing *hearing
	end     context.CancelCauseFunc // of the context it is asked under, when it has others
	limit   time.Duration
	asked   time.Time
	first   bool
}

// waiting is called when the source is asked for something, and what it returns
// once that is here. In between the source has as long as an API has to answer, the
// [Endpoint]'s Timeout, before the question ends, if there is another one to turn
// to, and longer when that one is not to be asked yet. The last one left has all the
// time of the call. The time that the cache or a check on the copy takes is not the
// source's.
func (q question) waiting() (over func()) {
	if !q.others || q.limit <= 0 {
		return func() {}
	}

	wait := max(q.limit, time.Until(q.free))
	t := time.AfterFunc(wait, func() {
		q.end(fmt.Errorf("remote: %s sent nothing for %s: %w", q.host(), wait.Round(time.Millisecond), context.DeadlineExceeded))
	})

	return func() { t.Stop() }
}

// heard tells the client how the source answered, and returns its error; see
// [hearing.from]. A source that was asked after another one, and that the call left
// less time than one has to answer, is not remembered for giving none. ctx is what it
// was asked under.
func (q question) heard(ctx context.Context, err error) error {
	brief := !q.first && ctx.Err() != nil && time.Since(q.asked) < q.limit

	return q.hearing.from(q.host(), err, brief)
}

// ask calls try, which asks one of from for a file of endpoint id, until it
// succeeds, fails for a reason that is not the source's, or has no source left. The
// error is then the one source's, or a [hostsError] of all that were asked.
//
// They are asked in turn, each at once when the one before it fails. One that is
// busy or cut the file off is asked again as an API call is: by the client's
// [RetryPolicy], [WithRetries], and the waits between the attempts, a Retry-After
// among them. That wait is spent on the others, and what it has them do is not
// waited for. All of it is over when call ends. The error of a call whose caller
// ended it says so first, unless every source had said all it had to say.
//
// A host that gave no answer from the start, which [hearing.from] tells by
// [ErrUnreachable], is not asked again: the wait for it may have been most of the
// time there was. Nor is one that the client remembers for that.
//
// call is the context that try works under, with the deadline of all attempts,
// and caller the one it was made from. try gets one of its own, which ends with call
// and, while another source is left to be asked, once q's has sent nothing for a
// while; see [question.waiting].
func (c *Client) ask(caller, call context.Context, id EndpointID, from []source, heard *hearing,
	try func(ctx context.Context, q question) error,
) error {
	// Before the first attempt, during which the endpoint can be cut off.
	transport, _, err := c.transportFor(id)
	if err != nil {
		return err
	}

	turns := make([]turn, len(from))
	for i, s := range from {
		turns[i].source = s
	}

	var cut error // why the sources that are left are not asked

	for n := 0; ; n++ {
		now, other := c.next(turns)
		if now == nil {
			break
		}

		if n > 0 {
			if cut = c.until(call, id, now); cut != nil {
				break
			}
		}

		q := question{
			source: now.source, others: other != nil, hearing: heard,
			limit: transport.own.Timeout(), asked: time.Now(), first: n == 0,
		}
		if q.others {
			q.free = other.due
		}

		err := q.put(call, try)

		failed, ofSource := errors.AsType[*sourceError](err)
		if !ofSource {
			if err == nil && now.mirror {
				logging.InfoContext(call, "endpoint answered by a mirror", "endpoint", id, "mirror", now.host())
			}

			return err
		}

		now.failures++
		now.err, now.out, now.retriable = failed.error, true, false
		now.missing = !failed.refused && errors.Is(failed.error, fs.ErrNotExist)

		if attempt, retryAfter, ok := attemptOf(now.failures, failed.error); ok && !failed.final && transport.own.Retriable(attempt) {
			wait, again := transport.own.Next(call, attempt, retryAfter)
			now.retriable, now.due, now.out = true, time.Now().Add(wait), !again
		}
	}

	var open bool // a source has not said all it had to say

	// One that was never asked has not said that it does not have the file.
	for i := range turns {
		if turns[i].err == nil {
			turns[i].err = fmt.Errorf("%w: %w", errNotAsked, cut)
		}

		open = open || turns[i].retriable || errors.Is(turns[i].err, context.Cause(caller))
	}

	ended := caller.Err()
	if ended == nil || !open {
		return errorOf(turns)
	}

	// What failed last may have failed for that, and is not the host's then.
	for i := range turns {
		turns[i].retriable = false
	}

	return fmt.Errorf("%w: %w", ended, errorOf(turns))
}

// errNotAsked is a source that had no turn before the call was over.
var errNotAsked = errors.New("not asked")

// put is try, asked q under a context that q can end before call when it has
// others.
func (q question) put(call context.Context, try func(ctx context.Context, q question) error) error {
	if !q.others {
		return try(call, q)
	}

	ctx, end := context.WithCancelCause(call)
	defer end(nil)

	q.end = end

	return try(ctx, q)
}

// next is the turn to take, or nil when every source is out: the first of those
// that are due the earliest, so one that was not asked yet comes before one that is
// asked again. other is the one to take after it, if there is one.
func (c *Client) next(turns []turn) (now, other *turn) {
	for i := range turns {
		t := &turns[i]

		if t.failures == 0 && !t.out {
			t.err = c.answering(t.host())
			t.out = t.err != nil
		}

		switch {
		case t.out:
		case now == nil:
			now = t
		case t.due.Before(now.due):
			now, other = t, now
		case other == nil, t.due.Before(other.due):
			other = t
		}
	}

	return now, other
}

// until waits until t is due. Its error is why the source may not be asked then:
// call has ended, or the endpoint was cut off, by [Client.SetOffline] or
// [Client.Disable], which can be during the wait too.
func (c *Client) until(call context.Context, id EndpointID, t *turn) error {
	if call.Err() != nil {
		return callEnded(call)
	}

	if _, err := c.URL(id); err != nil || t.failures == 0 {
		return err
	}

	wait := max(0, time.Until(t.due))

	// At Warn, as a download is logged: a source can have a call wait for
	// minutes, which otherwise looks like a hang.
	logging.WarnContext(call, "asking the source again", "endpoint", id, "host", t.host(),
		"attempt", t.failures+1, "wait", wait.Round(time.Millisecond), "error", t.err)

	select {
	case <-call.Done():
		return callEnded(call)
	case <-time.After(wait):
		_, err := c.URL(id)

		return err
	}
}

func callEnded(call context.Context) error {
	return fmt.Errorf("the call ended: %w", context.Cause(call))
}

// errorOf is the error of a call that every one of turns failed, or was not asked
// for: the source's own when there is one to ask, and otherwise a [hostsError].
//
// That one matches no error of a source that has no such file, unless none has it:
// the file may be at one that could not be asked for it, or that sent it and had it
// refused.
func errorOf(turns []turn) error {
	var hosts, others []error

	for _, t := range turns {
		err := t.err
		if t.retriable {
			err = fmt.Errorf("%w: %w", ErrRetriable, err)
		}

		if len(turns) == 1 {
			return err
		}

		// ErrUnreachable's text names its host.
		if !errors.Is(err, ErrUnreachable) {
			err = fmt.Errorf("%s: %w", t.host(), err)
		}

		hosts = append(hosts, err)
		if !t.missing {
			others = append(others, err)
		}
	}

	if others == nil {
		others = hosts
	}

	return &hostsError{said: hosts, matched: others}
}

// hearing is what a call made under caller has heard from the hosts it asked for a
// file. A call has one for all its questions, those about a cached copy and those
// of a download alike.
type hearing struct {
	client   *Client
	caller   context.Context //nolint:containedctx // one call's, and does not outlive it
	answered map[string]bool
}

func (c *Client) hearing(caller context.Context) *hearing {
	return &hearing{client: c, caller: caller, answered: map[string]bool{}}
}

// from takes in how one question about a file ended: the host it was asked of, and
// the source's own error. It returns that error, as [ErrUnreachable] when the host
// is [silent] and has not answered the call before, which the client then
// remembers, unless the host had only a brief time to answer. One that has answered
// is only failing.
func (h *hearing) from(host string, err error, brief bool) error {
	switch {
	case !silent(err):
		h.answered[host] = true
		_ = h.client.heard(h.caller, host, nil) // it answered, whatever it said

		return err
	case h.answered[host]:
		return err
	case brief && h.caller.Err() == nil:
		return fmt.Errorf("%w: %s: %w", ErrUnreachable, host, err)
	default:
		return h.client.heard(h.caller, host, err)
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

// sourceReader is the body of a download, from the source q asks. It holds the
// source's own error apart from that of the cache it is copied to, and says whether
// the source gave anything.
type sourceReader struct {
	r    io.Reader
	q    question
	gave bool
	err  error
}

func (s *sourceReader) Read(p []byte) (int, error) {
	over := s.q.waiting()
	n, err := s.r.Read(p)

	over()

	s.gave = s.gave || n > 0

	if err != nil && err != io.EOF {
		s.err = err
	}

	return n, err //nolint:wrapcheck // the source's own error, passed through
}
