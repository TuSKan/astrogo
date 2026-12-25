package testutil

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"syscall"
	"testing"

	"github.com/TuSKan/astrogo/internal/horizonsfault"
)

// httpStatusError is any error carrying an HTTP status, matched structurally. Using a
// local type here rather than remote/api's keeps this package free of the
// cloud dependency tree, and proves the classifier works for any error that
// reports a status — not only remote/api's.
type httpStatusError struct{ code int }

func (e *httpStatusError) Error() string { return fmt.Sprintf("http %d", e.code) }

func (e *httpStatusError) HTTPStatus() int { return e.code }

// hostsError is the error of one request that every host asked failed, as
// remote marks its own.
type hostsError []error

func (e hostsError) Error() string { return errors.Join(e...).Error() }

func (e hostsError) Unwrap() []error { return e }

func (hostsError) OneRequest() {}

// errStaticParse stands in for a decode failure, which is astrogo's problem.
var errStaticParse = errors.New("invalid character 'x'")

// errHorizonsRefusal is Horizons declining a request, in its own words: a
// permanent fact about what was asked for, which no retry will change.
var errHorizonsRefusal = errors.New("jpl: horizons declined to generate an SPK: " +
	"SPK creation is not available for pre-computed objects in the major body index")

func TestUpstreamFailureClassification(t *testing.T) {
	timeout := &net.DNSError{IsTimeout: true}

	cases := []struct {
		name string
		err  error
		want bool
	}{
		// The upstream is broken or throttling: not our defect.
		{"500 server error", &httpStatusError{500}, true},
		{"502 bad gateway", &httpStatusError{502}, true},
		{"503 unavailable", &httpStatusError{503}, true},
		{"429 rate limited", &httpStatusError{429}, true},
		{"408 request timeout", &httpStatusError{408}, true},
		{"deadline exceeded", context.DeadlineExceeded, true},

		// Dropped mid-transfer: not a timeout, so it needs its own arm.
		// This is the case that failed CI on #51, which had not touched
		// the network at all.
		{"connection reset", &net.OpError{Err: syscall.ECONNRESET}, true},
		{"wrapped connection reset", fmt.Errorf("read: %w", &net.OpError{Err: syscall.ECONNRESET}), true},
		{"connection aborted", &net.OpError{Err: syscall.ECONNABORTED}, true},
		{"broken pipe", &net.OpError{Err: syscall.EPIPE}, true},
		{"truncated response", io.ErrUnexpectedEOF, true},
		{"network timeout", timeout, true},
		{"wrapped 500", fmt.Errorf("norad: fetch failed: %w", &httpStatusError{500}), true},

		// A service declining to serve a request that carried no credential.
		// CelesTrak answers a burst this way — an IIS "Forbidden: Access is
		// denied" page — and serves the same query normally a minute later.
		{"403 forbidden", &httpStatusError{403}, true},
		{"wrapped 403", fmt.Errorf("norad: fetch failed: %w", &httpStatusError{403}), true},

		// Horizons reporting a fault on its own server, in the body of a 200,
		// which every path to it wraps as the same sentinel (#858).
		{"Horizons server fault", fmt.Errorf("jpl: API error: %w: wldini(): missing required file LTKERNL",
			horizonsfault.ErrServerFault), true},

		// We sent a bad request: exactly what these tests exist to catch.
		{"400 bad request", &httpStatusError{400}, false},
		{"404 not found", &httpStatusError{404}, false},
		// 401 is the opposite of the 403 above and not a near-duplicate of it.
		// It says the service wants authentication, which for an endpoint
		// astrogo believes is public means astrogo's model of that endpoint is
		// wrong — the URL moved, or the service grew an auth requirement.
		{"401 unauthorized", &httpStatusError{401}, false},

		// Several hosts were asked for one request, and none served it. A 404
		// is a verdict only when no other host failed to give one.
		{"a 404, and a mirror that did not answer", fmt.Errorf("resolving: %w",
			hostsError{&httpStatusError{404}, fmt.Errorf("no answer: %w", context.DeadlineExceeded)}), true},
		{"a 405, and a mirror's 503", hostsError{&httpStatusError{405}, &httpStatusError{503}}, true},
		{"a 503, and a mirror's 404", hostsError{&httpStatusError{503}, &httpStatusError{404}}, true},
		{"a 404, and a mirror that did not answer, beside a sentinel", fmt.Errorf("%w: %w", errStaticParse,
			hostsError{&httpStatusError{404}, &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}}), true},
		{"a 404 from every host", hostsError{&httpStatusError{404}, &httpStatusError{404}}, false},
		{"a redirect to nowhere, and a mirror that did not answer",
			hostsError{&httpStatusError{302}, context.DeadlineExceeded}, true},
		{"a redirect to nowhere, and a mirror's 404", hostsError{&httpStatusError{302}, &httpStatusError{404}}, false},
		{"a redirect to nowhere from the one host", hostsError{&httpStatusError{302}}, false},
		{"a mirror's 300 after a silent host", hostsError{&httpStatusError{300}, context.DeadlineExceeded}, false},
		{"a 404, and a mirror's answer astrogo could not read", hostsError{&httpStatusError{404}, errStaticParse}, false},
		{"a mirror's 400 after a 404", hostsError{&httpStatusError{400}, &httpStatusError{404}}, false},
		{"a mirror's 400 after a 503 and a host that did not answer",
			hostsError{&httpStatusError{400}, &httpStatusError{503}, context.DeadlineExceeded}, false},
		{"a 404 beside a sentinel", fmt.Errorf("%w: %w", errStaticParse, &httpStatusError{404}), false},
		{"a 503 beside a sentinel", fmt.Errorf("%w: %w", errStaticParse, &httpStatusError{503}), true},

		// Several requests in one error. A refusal of any is a verdict on it,
		// whatever became of the others and whichever comes first.
		{"a file no server has, and an outage of another", errors.Join(&httpStatusError{404}, io.ErrUnexpectedEOF), false},
		{"an outage of a file, and another no server has", errors.Join(&httpStatusError{503}, &httpStatusError{404}), false},
		{"a file cut off, and a query refused", errors.Join(io.ErrUnexpectedEOF, &httpStatusError{400}), false},
		{"two outages", errors.Join(errStaticParse, context.DeadlineExceeded, &httpStatusError{503}), true},
		{"two requests, each a 404 and a mirror that did not answer", fmt.Errorf("%w: %w", errStaticParse, errors.Join(
			hostsError{&httpStatusError{404}, context.DeadlineExceeded},
			fmt.Errorf("asking again: %w", hostsError{&httpStatusError{404}, context.DeadlineExceeded}))), true},
		{"two requests, one refused by every host", errors.Join(
			hostsError{&httpStatusError{404}, context.DeadlineExceeded},
			fmt.Errorf("asking again: %w", hostsError{&httpStatusError{404}, &httpStatusError{404}})), false},

		{"parse failure", errStaticParse, false},
		{"Horizons refusal", errHorizonsRefusal, false},

		// A file remote could not fetch carries its status under the error
		// io/fs names it by, and the status decides. That error alone does not:
		// it is also what the local disk answers, which is no outage.
		{"a file refused with a 403", &fs.PathError{Op: "stat", Path: "2902710", Err: &httpStatusError{403}}, true},
		{"a file no server has", &fs.PathError{Op: "stat", Path: "2902710", Err: &httpStatusError{404}}, false},
		{"permission denied, by no server", &fs.PathError{Op: "open", Path: "2902710", Err: fs.ErrPermission}, false},

		// The network never carried the request. Delegated to Unreachable
		// rather than restated here, and these cases are the reason a caller
		// no longer needs to consult both predicates — see #371.
		//
		// The DNS case used to be pinned to false, under the label "connection
		// refused", which it is not. That expectation was the gap: a name that
		// does not resolve is no more astrogo's doing than a 503.
		{"dns failure", &net.DNSError{IsNotFound: true}, true},
		{"refused dial", &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}, true},
		{"host unreachable", &net.OpError{Op: "dial", Err: syscall.EHOSTUNREACH}, true},

		// A caller that gave up on its own budget still says nothing about the
		// network, and Unreachable declines it — but the deadline arm above
		// claims it first, deliberately, because a service too slow to answer
		// within the endpoint's timeout is the service's problem.
		{"canceled by the caller", context.Canceled, false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			reason, got := UpstreamFailure(c.err)
			if got != c.want {
				t.Fatalf("UpstreamFailure(%v) = %v, want %v", c.err, got, c.want)
			}

			if (reason != "") != got {
				t.Errorf("UpstreamFailure(%v) gives the reason %q with %v", c.err, reason, got)
			}
		})
	}
}

func TestSkipOnUpstreamFailureIgnoresNil(t *testing.T) {
	// A nil error must not skip: the call succeeded and the assertions
	// that follow are the point of the test.
	SkipOnUpstreamFailure(t, nil)
}

func TestSkipOnUpstreamFailureSkipsA500(t *testing.T) {
	fake := &fakeTB{TB: t}
	SkipOnUpstreamFailure(fake, &httpStatusError{503})

	if !fake.skipped {
		t.Fatal("a 503 must skip, not fail: the service is down, astrogo is not")
	}
}

func TestSkipOnUpstreamFailureKeepsA404(t *testing.T) {
	fake := &fakeTB{TB: t}
	SkipOnUpstreamFailure(fake, &httpStatusError{404})

	if fake.skipped {
		t.Fatal("a 404 must not skip: astrogo built a request the service rejected")
	}
}

// TestSkipOnUpstreamFailureAloneCoversAnUnreachableHost is the point of #371:
// one call, not two.
//
// Before this, a refused dial reached SkipOnUpstreamFailure and was declined,
// so a call site that wanted the whole question answered had to consult
// Unreachable first. Four did. The rest of the repository mostly did not, and
// reached for a skip on any error instead.
func TestSkipOnUpstreamFailureAloneCoversAnUnreachableHost(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"a refused dial", &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}},
		{"a name that does not resolve", &net.DNSError{IsNotFound: true}},
	} {
		fake := &fakeTB{TB: t}
		SkipOnUpstreamFailure(fake, tc.err)

		if !fake.skipped {
			t.Errorf("%s must skip through SkipOnUpstreamFailure alone; a caller "+
				"should not have to ask Unreachable as well", tc.name)
		}
	}
}

// TestSkipOnUpstreamFailureKeepsAParseFailure guards the other direction: the
// widening must not have turned this into a predicate that skips on anything.
func TestSkipOnUpstreamFailureKeepsAParseFailure(t *testing.T) {
	fake := &fakeTB{TB: t}
	SkipOnUpstreamFailure(fake, errStaticParse)

	if fake.skipped {
		t.Fatal("a decode failure must not skip: it is astrogo reading a response wrong")
	}
}

// fakeTB records whether Skipf was called instead of skipping the real test.
type fakeTB struct {
	testing.TB

	skipped bool
}

func (f *fakeTB) Helper() {}

func (f *fakeTB) Skipf(string, ...any) { f.skipped = true }
