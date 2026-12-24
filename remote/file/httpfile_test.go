package file

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

var errBodyClose = errors.New("the connection is gone")

// stuckBody is a response body whose Close fails.
type stuckBody struct{ io.Reader }

func (stuckBody) Close() error { return errBodyClose }

// TestClosingAnOpenBodyShowsNoCredential: the error of a body that does not
// close names the object, and neither the user info nor the query its URL was
// asked with. No server can make net/http's own Close fail, so the body is not
// one of its.
func TestClosingAnOpenBodyShowsNoCredential(t *testing.T) {
	t.Parallel()

	f := &httpFile{
		url:  "https://astronomer:hunter2@mirror.example/pub/de440s.bsp?key=5ec2e7",
		body: stuckBody{strings.NewReader("")},
	}

	err := f.Close()
	if !errors.Is(err, errBodyClose) {
		t.Fatalf("Close = %v, want %v", err, errBodyClose)
	}

	want := "remote/file: close https://mirror.example/pub/de440s.bsp: " + errBodyClose.Error()
	if err.Error() != want {
		t.Errorf("Close = %q, want %q", err, want)
	}
}

// TestARequestThatCannotBeBuiltShowsNoCredential: net/http puts the whole URL
// in its error for one it cannot read. No name gets that far, since urlFor
// refuses it first, so do is called itself.
func TestARequestThatCannotBeBuiltShowsNoCredential(t *testing.T) {
	t.Parallel()

	const bad = "https://astronomer:hunter2@mirror.example/pub/%zz?key=5ec2e7"

	h := &httpFS{client: http.DefaultClient}

	resp, err := h.do(t.Context(), http.MethodGet, bad, "")
	if err == nil {
		_ = resp.Body.Close()

		t.Fatalf("a request for %s was sent", bad)
	}

	if !strings.HasPrefix(err.Error(), "remote/file: build GET ") {
		t.Errorf("%q does not say what failed", err)
	}

	for _, secret := range []string{"astronomer", "hunter2", "5ec2e7"} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("%q shows %q", err, secret)
		}
	}
}
