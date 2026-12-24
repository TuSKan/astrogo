package printable

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"syscall"
	"testing"
)

// signed is a URL with a credential in its user info and one in its query, and
// secrets are the parts of it that no text may show.
const signed = "https://astronomer:hunter2@store.example/k.fits?X-Amz-Signature=5ec2e7"

var (
	secrets = []string{"astronomer", "hunter", "Signature", "5ec2e7"}

	errQuoted   = errors.New(`failed to parse Location header "` + signed + `": invalid`)
	errUnquoted = errors.New("no route to " + signed)
	errNoURL    = errors.New("not from net/http")
)

// parseError is what url.Parse says of raw.
func parseError(t *testing.T, raw string) error {
	t.Helper()

	u, err := url.Parse(raw)
	if err == nil {
		t.Fatalf("%q parses, as %v", raw, u)
	}

	return err //nolint:wrapcheck // the error under test
}

// TestURLShowsNoCredential: a URL is printed without its user info, its query
// and its fragment, and one that does not parse is not printed at all, since
// its credentials are nowhere in particular.
func TestURLShowsNoCredential(t *testing.T) {
	t.Parallel()

	for raw, want := range map[string]string{
		signed: "https://store.example/k.fits",
		"https://astronomer:hunter2@mirror.example:8443/pub/de440s.bsp":        "https://mirror.example:8443/pub/de440s.bsp",
		"https://store.example/k.fits#5ec2e7":                                  "https://store.example/k.fits",
		"https://store.example/k.fits?":                                        "https://store.example/k.fits",
		"https://example.com/O3(2014)_223K%20nm.csv":                           "https://example.com/O3(2014)_223K%20nm.csv",
		"file:///D:/cache?create_dir=true":                                     "file:///D:/cache",
		"https:astronomer:hunter2@mirror.example/pub/":                         malformed,
		"https://astronomer:hunter2@mirror.example:port/k.fits?Signature=5ec2": malformed,
		"https://astronomer:hunter/2@mirror.example/k.fits":                    malformed,
		"https://mirror.example/%zz?X-Amz-Signature=5ec2e7":                    malformed,
	} {
		if got := URL(raw); got != want {
			t.Errorf("URL(%q) = %q, want %q", raw, got, want)
		}
	}
}

// TestTransportKeepsTheCauseAndDropsTheURL: the error stays a *url.Error with
// the cause a caller recognizes an outage by, and its text shows no
// credential, neither from its URL nor from a cause that quotes one.
func TestTransportKeepsTheCauseAndDropsTheURL(t *testing.T) {
	t.Parallel()

	get := func(cause error) error { return &url.Error{Op: "Get", URL: signed, Err: cause} }

	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{
			"a refused connection", get(syscall.ECONNREFUSED),
			`Get "https://store.example/k.fits": ` + syscall.ECONNREFUSED.Error(),
		},
		{
			"a cause quoting the URL", get(errQuoted),
			`Get "https://store.example/k.fits": failed to parse Location header: ` + errNotShown.Error(),
		},
		{
			"a cause holding the URL unquoted", get(errUnquoted),
			`Get "https://store.example/k.fits": ` + errNotShown.Error(),
		},
		{
			"a password read as a port", parseError(t, "https://astronomer:hunter/2@mirror.example/"),
			`parse "` + malformed + `": invalid port: ` + errNotShown.Error(),
		},
		{
			"a URL with no scheme", parseError(t, ":"),
			`parse "` + malformed + `": missing protocol scheme`,
		},
	} {
		got := Transport(tc.err)

		if got.Error() != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}

		if _, ok := errors.AsType[*url.Error](got); !ok {
			t.Errorf("%s: %v is no longer a *url.Error", tc.name, got)
		}
	}

	if got := Transport(get(syscall.ECONNREFUSED)); !errors.Is(got, syscall.ECONNREFUSED) {
		t.Errorf("%v lost the cause it had", got)
	}

	if got := Transport(errNoURL); !errors.Is(got, errNoURL) {
		t.Errorf("an error that is no *url.Error became %v", got)
	}
}

// TestTransportOfARedirectThatCannotBeFollowed: net/http quotes a Location it
// cannot parse whole, and a header line it cannot read. The wording is its own,
// so this asks net/http for it, and fails if it stops quoting them.
func TestTransportOfARedirectThatCannotBeFollowed(t *testing.T) {
	t.Parallel()

	for name, location := range map[string]string{
		"a bad escape":        "http://astronomer:hunter2@store.example/%zz?X-Amz-Signature=5ec2e7",
		"a bad port":          "http://astronomer:hunter2@store.example:port/k?X-Amz-Signature=5ec2e7",
		"a control character": "http://astronomer:hunter2@store.example/k\x7f?X-Amz-Signature=5ec2e7",
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", location)
			w.WriteHeader(http.StatusFound)
		}))
		t.Cleanup(srv.Close)

		req, err := http.NewRequestWithContext(t.Context(), http.MethodHead, srv.URL+"/k.fits", nil)
		if err != nil {
			t.Fatal(err)
		}

		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			_ = resp.Body.Close()

			t.Errorf("%s: net/http followed the redirect", name)

			continue
		}

		if !strings.Contains(err.Error(), "5ec2e7") {
			t.Errorf("%s: net/http does not quote the Location, so this tests nothing: %v", name, err)
		}

		got := Transport(err).Error()

		for _, secret := range secrets {
			if strings.Contains(got, secret) {
				t.Errorf("%s: %q shows %q", name, got, secret)
			}
		}

		if !strings.Contains(got, srv.URL+"/k.fits") || !strings.Contains(got, "header") {
			t.Errorf("%s: %q does not name the URL asked and the header at fault", name, got)
		}
	}
}
