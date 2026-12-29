package api

import (
	"context"
	"net/http"
	"testing"
	"time"
)

// TestNextIsTheRuleOfEveryRetry: another attempt follows while there are retries
// left and the call lasts longer than the wait, which is what a 429's or a 503's
// Retry-After says and otherwise the backoff.
func TestNextIsTheRuleOfEveryRetry(t *testing.T) {
	t.Parallel()

	status := func(n, code int) Attempt { return Attempt{Number: n, StatusCode: code} }

	for name, tc := range map[string]struct {
		left       time.Duration // of the call, or no limit
		canceled   bool
		opts       []Option
		attempt    Attempt
		retryAfter string
		least      time.Duration
		most       time.Duration
		ok         bool
	}{
		"the first":                    {left: time.Hour, attempt: status(1, http.StatusBadGateway), least: 50 * time.Millisecond, most: 100 * time.Millisecond, ok: true},
		"the third":                    {left: time.Hour, attempt: status(3, http.StatusBadGateway), least: 200 * time.Millisecond, most: 400 * time.Millisecond, ok: true},
		"no answer":                    {left: time.Hour, attempt: Attempt{Number: 1}, least: 50 * time.Millisecond, most: 100 * time.Millisecond, ok: true},
		"with no deadline":             {attempt: status(1, http.StatusBadGateway), least: 50 * time.Millisecond, most: 100 * time.Millisecond, ok: true},
		"the fourth":                   {left: time.Hour, attempt: status(4, http.StatusBadGateway)},
		"the first, without retries":   {left: time.Hour, opts: []Option{WithRetries(0)}, attempt: status(1, http.StatusBadGateway)},
		"the fourth, with four":        {left: time.Hour, opts: []Option{WithRetries(4)}, attempt: status(4, http.StatusBadGateway), least: 400 * time.Millisecond, most: 800 * time.Millisecond, ok: true},
		"the tenth, with ten":          {left: time.Hour, opts: []Option{WithRetries(10)}, attempt: status(10, http.StatusBadGateway), least: time.Second, most: 2 * time.Second, ok: true},
		"a call out of time":           {left: -time.Second, attempt: status(1, http.StatusBadGateway)},
		"a call that was canceled":     {canceled: true, attempt: status(1, http.StatusBadGateway)},
		"a 503 that says when":         {left: time.Hour, attempt: status(1, http.StatusServiceUnavailable), retryAfter: "7", least: 7 * time.Second, most: 7 * time.Second, ok: true},
		"a 429 that says when":         {left: time.Hour, attempt: status(1, http.StatusTooManyRequests), retryAfter: "7", least: 7 * time.Second, most: 7 * time.Second, ok: true},
		"a 502 that says when":         {left: time.Hour, attempt: status(1, http.StatusBadGateway), retryAfter: "7", least: 50 * time.Millisecond, most: 100 * time.Millisecond, ok: true},
		"a 503 that says nonsense":     {left: time.Hour, attempt: status(1, http.StatusServiceUnavailable), retryAfter: "soon", least: 50 * time.Millisecond, most: 100 * time.Millisecond, ok: true},
		"a 503 that says after it all": {left: time.Hour, attempt: status(1, http.StatusServiceUnavailable), retryAfter: "7200"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx := t.Context()

			if tc.left != 0 {
				limited, cancel := context.WithTimeout(ctx, tc.left)
				defer cancel()

				ctx = limited
			}

			if tc.canceled {
				ended, cancel := context.WithCancel(ctx)
				cancel()

				ctx = ended
			}

			wait, ok := NewClient(DefaultTimeout, tc.opts...).Next(ctx, tc.attempt, tc.retryAfter)
			if ok != tc.ok || wait < tc.least || wait > tc.most {
				t.Errorf("Next = %v, %t; want %v to %v, %t", wait, ok, tc.least, tc.most, tc.ok)
			}
		})
	}
}

// TestRetriableIsTheClientsPolicy: a client asks the policy it was given.
func TestRetriableIsTheClientsPolicy(t *testing.T) {
	t.Parallel()

	busy, missing := Attempt{Number: 1, StatusCode: http.StatusServiceUnavailable}, Attempt{Number: 1, StatusCode: http.StatusNotFound}

	if c := NewClient(DefaultTimeout); !c.Retriable(busy) || c.Retriable(missing) {
		t.Errorf("by default a 503 is retriable: %t, and a 404: %t; want true and false", c.Retriable(busy), c.Retriable(missing))
	}

	c := NewClient(DefaultTimeout, WithRetryPolicy(func(a Attempt) bool { return a.StatusCode == http.StatusNotFound }))
	if c.Retriable(busy) || !c.Retriable(missing) {
		t.Errorf("under its own policy a 503 is retriable: %t, and a 404: %t; want false and true", c.Retriable(busy), c.Retriable(missing))
	}
}
