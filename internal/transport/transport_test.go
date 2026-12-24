package transport

import (
	"net/http"
	"testing"
	"time"
)

// roundTripper is a default transport that is not net/http's own type, as a
// program that records its requests may install.
type roundTripper struct{ http.RoundTripper }

// TestNewCopiesTheDefaultTransport: what a program sets on the default one,
// such as its proxy or a shorter handshake, holds for the new one, and a change
// to the new one does not reach the default. It is not parallel, since it
// changes the default.
func TestNewCopiesTheDefaultTransport(t *testing.T) {
	was := http.DefaultTransport

	t.Cleanup(func() { http.DefaultTransport = was })

	def := &http.Transport{TLSHandshakeTimeout: 7 * time.Second, MaxConnsPerHost: 3}
	http.DefaultTransport = def

	own := New()
	if own == def || own.TLSHandshakeTimeout != 7*time.Second || own.MaxConnsPerHost != 3 {
		t.Errorf("New() has a handshake timeout of %v and %d connections a host, want a copy of the default's 7s and 3", own.TLSHandshakeTimeout, own.MaxConnsPerHost)
	}

	own.DisableKeepAlives = true
	if def.DisableKeepAlives || New().DisableKeepAlives {
		t.Error("a change to one transport reached another")
	}

	http.DefaultTransport = roundTripper{def}

	if own := New(); own.Proxy == nil || !own.ForceAttemptHTTP2 {
		t.Error("with a default of another type, New() reads no proxy from the environment or speaks no HTTP/2")
	}
}
