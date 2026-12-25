package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// TestARedirectLoopIsAnAnswer: a service whose redirects go round in a circle has
// answered. The error has the status of the last redirect, says why it was not
// followed, and is not that of a service that gave no answer.
func TestARedirectLoopIsAnAnswer(t *testing.T) {
	t.Parallel()

	var asked atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		http.Redirect(w, r, "/again", http.StatusFound)
	}))
	t.Cleanup(srv.Close)

	_, err := NewClient(DefaultTimeout).Get(t.Context(), srv.URL, "", nil)

	var answer *HTTPError
	if !errors.As(err, &answer) || errors.Is(err, ErrNoResponse) || errors.Is(err, ErrRetriable) {
		t.Fatalf("Get: %v, want an HTTPError, and neither ErrNoResponse nor ErrRetriable", err)
	}

	if want := "stopped after 10 redirects"; answer.StatusCode != http.StatusFound || answer.Body != want {
		t.Errorf("Get: status %d that says %q, want 302 and %q", answer.StatusCode, answer.Body, want)
	}

	if n := asked.Load(); n != 10 {
		t.Errorf("the service was asked %d times, want net/http's 10, once each", n)
	}
}
