// Package transport makes HTTP transports that share no connection with the
// rest of the program.
//
// net/http's default transport is the program's, and anyone may close its idle
// connections: a caller of astrogo, or a test, since closing an httptest.Server
// does. That can lose an answer that has already arrived. net/http returns a
// connection to the pool before it hands over an answer with no body, such as
// one to a HEAD, and a pool closed in between fails the request with "http:
// CloseIdleConnections called". It did in CI, to a download's first request.
package transport

import "net/http"

// New returns a transport of its caller's own, configured as net/http's
// default one is now.
func New() *http.Transport {
	if def, ok := http.DefaultTransport.(*http.Transport); ok {
		return def.Clone()
	}

	return &http.Transport{Proxy: http.ProxyFromEnvironment, ForceAttemptHTTP2: true}
}
