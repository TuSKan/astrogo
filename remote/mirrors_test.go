package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/internal/testutil"
)

// mirrorClient is a client whose SIMBAD endpoint is primary, with mirrors. It
// sets them in the client's own registry, since SetURL clears an endpoint's
// mirrors. It keeps the endpoint's own timeout, which a host that answers never
// meets however busy the machine is; a test with a silent one takes [impatient].
func mirrorClient(t *testing.T, primary string, mirrors ...string) *Client {
	t.Helper()

	c := NewClient()

	ep, _ := c.Lookup(SIMBAD)
	ep.URL, ep.Mirrors = primary, nil

	for _, m := range mirrors {
		ep.Mirrors = append(ep.Mirrors, Mirror{URL: m})
	}

	c.SetEndpoint(ep)

	return c
}

// impatient gives c a timeout short enough to wait out in a test, for one with a
// silent host. The hosts that answer have to within it as well, so it is no
// shorter than a busy machine needs.
func impatient(c *Client) *Client {
	c.SetAPIOptions(WithTimeout(time.Second))

	return c
}

// answeringHost is a server that answers every request with status and body,
// counting them.
func answeringHost(t *testing.T, status int, body string) (base string, asked *atomic.Int32) {
	t.Helper()

	asked = new(atomic.Int32)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)

	return srv.URL + "/sync", asked
}

// TestASilentPrimaryIsAnsweredByItsMirror: SIMBAD's primary gave no answer
// for days after the CDS incident of 2026-11-13, and every caller had to know
// to point SetURL at a mirror (#1214). Now each request method, finding the
// primary silent, asks the endpoint's mirrors in turn and returns the first
// answer, passing over a mirror that is silent too. The next request does not
// ask the primary again: it is remembered as unreachable.
func TestASilentPrimaryIsAnsweredByItsMirror(t *testing.T) {
	t.Parallel()

	form := url.Values{"QUERY": {"SELECT 1"}}

	for _, m := range []struct {
		name string
		call func(c *Client) (string, error)
	}{
		{"Get", func(c *Client) (string, error) { return read(c.Get(t.Context(), SIMBAD, "", nil)) }},
		{"PostForm", func(c *Client) (string, error) { return read(c.PostForm(t.Context(), SIMBAD, "", form)) }},
		{"PostJSON", func(c *Client) (string, error) {
			return read(c.PostJSON(t.Context(), SIMBAD, "", map[string]int{"a": 1}))
		}},
		{"GetJSON", func(c *Client) (string, error) {
			var out struct{ Answer string }

			err := c.GetJSON(t.Context(), SIMBAD, "", nil, &out)

			return out.Answer, err
		}},
	} {
		t.Run(m.name, func(t *testing.T) {
			t.Parallel()

			primary, primaryAccepted := silentHost(t)
			silentMirror, _ := silentHost(t)
			mirror, mirrorAsked := answeringHost(t, http.StatusOK, `{"Answer":"mirror"}`)

			c := impatient(mirrorClient(t, primary, silentMirror, mirror))

			for i := range 2 {
				got, err := m.call(c)
				if err != nil || !strings.Contains(got, "mirror") {
					t.Fatalf("request %d: %q, %v; want the mirror's answer", i+1, got, err)
				}
			}

			if n := primaryAccepted.Load(); n != 1 {
				t.Errorf("the silent primary was connected to %d times over two requests, want once", n)
			}

			if n := mirrorAsked.Load(); n != 2 {
				t.Errorf("the answering mirror was asked %d times, want 2", n)
			}
		})
	}
}

// read is a body's text, closing it, or the request's error.
func read(body io.ReadCloser, err error) (string, error) {
	if err != nil {
		return "", err
	}

	defer func() { _ = body.Close() }()

	b, err := io.ReadAll(body)

	return string(b), err
}

// TestAPrimaryThatRefusesTheQueryIsTheAnswer: a primary that answers 400, a
// query it refused as malformed, is the answer, and no mirror is asked to
// settle a request it would refuse too.
func TestAPrimaryThatRefusesTheQueryIsTheAnswer(t *testing.T) {
	t.Parallel()

	primary, _ := answeringHost(t, http.StatusBadRequest, "bad ADQL")
	mirror, mirrorAsked := answeringHost(t, http.StatusOK, "mirror")

	c := mirrorClient(t, primary, mirror)

	var httpErr *HTTPError
	if _, err := read(c.Get(t.Context(), SIMBAD, "", nil)); !errors.As(err, &httpErr) ||
		httpErr.StatusCode != http.StatusBadRequest || !strings.HasPrefix(err.Error(), hostOf(primary)+": ") {
		t.Errorf("Get from a primary answering 400 = %v, want its HTTPError, naming %s", err, hostOf(primary))
	}

	if n := mirrorAsked.Load(); n != 0 {
		t.Errorf("the mirror was asked %d times, want none", n)
	}
}

// TestAPrimaryNotServingIsAnsweredByItsMirror: a primary that answers 404, as
// SIMBAD's maintenance page did after the CDS incident, or 405, as Gaia@AIP
// answered every query on 2026-11-23, is not serving the API, nor is one
// answering 429 or 503 once its retries are spent, and a mirror answers
// instead.
func TestAPrimaryNotServingIsAnsweredByItsMirror(t *testing.T) {
	t.Parallel()

	for _, status := range []int{
		http.StatusNotFound, http.StatusMethodNotAllowed,
		http.StatusTooManyRequests, http.StatusServiceUnavailable,
	} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			t.Parallel()

			primary, primaryAsked := answeringHost(t, status, "<html>page unavailable</html>")
			mirror, _ := answeringHost(t, http.StatusOK, "mirror")

			got, err := read(mirrorClient(t, primary, mirror).Get(t.Context(), SIMBAD, "", nil))
			if err != nil || got != "mirror" {
				t.Errorf("Get from a primary answering %d = %q, %v; want the mirror's answer", status, got, err)
			}

			if primaryAsked.Load() == 0 {
				t.Errorf("the primary was never asked")
			}
		})
	}
}

// TestAMirrorWithAPartIsAskedOnlyForThat: a mirror that lists what it has is
// asked when the request says what it needs and the mirror lists all of it. It is
// passed over for any other, whose refusal by it would end the search with a 400,
// and the next mirror answers. A request that does not say is not sent to it.
func TestAMirrorWithAPartIsAskedOnlyForThat(t *testing.T) {
	t.Parallel()

	form := url.Values{"QUERY": {"SELECT 1"}}

	for name, c := range map[string]struct {
		ask  func(c *Client) (io.ReadCloser, error)
		part bool
	}{
		"all it needs": {func(c *Client) (io.ReadCloser, error) {
			return c.PostForm(t.Context(), SIMBAD, "", form, "a")
		}, true},
		"each of two": {func(c *Client) (io.ReadCloser, error) {
			return c.PostForm(t.Context(), SIMBAD, "", form, "b", "a")
		}, true},
		"one of two": {func(c *Client) (io.ReadCloser, error) {
			return c.PostForm(t.Context(), SIMBAD, "", form, "a", "c")
		}, false},
		"one of two, the missing first": {func(c *Client) (io.ReadCloser, error) {
			return c.PostForm(t.Context(), SIMBAD, "", form, "c", "a")
		}, false},
		"PostForm, not said": {func(c *Client) (io.ReadCloser, error) {
			return c.PostForm(t.Context(), SIMBAD, "", form)
		}, false},
		"Get": {func(c *Client) (io.ReadCloser, error) {
			return c.Get(t.Context(), SIMBAD, "", nil)
		}, false},
		"GetJSON": {func(c *Client) (io.ReadCloser, error) {
			var answer json.RawMessage

			err := c.GetJSON(t.Context(), SIMBAD, "", nil, &answer)

			return io.NopCloser(bytes.NewReader(answer)), err
		}, false},
		"PostJSON": {func(c *Client) (io.ReadCloser, error) {
			return c.PostJSON(t.Context(), SIMBAD, "", 1)
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			primary, primaryAsked := answeringHost(t, http.StatusNotFound, "down for maintenance")
			part, partAsked := answeringHost(t, http.StatusOK, `"the part"`)
			whole, wholeAsked := answeringHost(t, http.StatusOK, `"the whole"`)

			client := mirrorClient(t, primary, part, whole)

			ep, _ := client.Lookup(SIMBAD)
			ep.Mirrors[0].Serves = map[string]string{"a": "a", "b": "b"}
			client.SetEndpoint(ep)

			want, asked, passedOver := `"the whole"`, wholeAsked, partAsked
			if c.part {
				want, asked, passedOver = `"the part"`, partAsked, wholeAsked
			}

			got, err := read(c.ask(client))
			if err != nil || got != want {
				t.Errorf("answer %q, %v; want %q", got, err, want)
			}

			if primaryAsked.Load() != 1 || asked.Load() != 1 || passedOver.Load() != 0 {
				t.Errorf("the endpoint's host, the mirror with %s and the other were asked %d, %d and %d times, want 1, 1 and 0",
					want, primaryAsked.Load(), asked.Load(), passedOver.Load())
			}
		})
	}
}

// TestAMirrorThatListsNothingIsNotAsked: only a nil Serves means everything.
func TestAMirrorThatListsNothingIsNotAsked(t *testing.T) {
	t.Parallel()

	for _, needs := range [][]string{nil, {"a"}} {
		if (Mirror{Serves: map[string]string{}}).has(needs) {
			t.Errorf("a mirror that lists nothing has %q", needs)
		}

		if !(Mirror{}).has(needs) {
			t.Errorf("a mirror with everything has not %q", needs)
		}
	}
}

// TestPostFormPassesOnWhatTheRequestNeeds: the package's PostForm reaches the
// mirrors that the Default client's does.
//
// It is not parallel, since it serves an endpoint of the Default client.
func TestPostFormPassesOnWhatTheRequestNeeds(t *testing.T) {
	t.Cleanup(Capture(SIMBAD).Restore)

	primary, _ := answeringHost(t, http.StatusNotFound, "down for maintenance")
	part, _ := answeringHost(t, http.StatusOK, "the part")

	ep, _ := Lookup(SIMBAD)
	ep.URL, ep.Mirrors = primary, []Mirror{{URL: part, Serves: map[string]string{"a": "a"}}}
	Default().SetEndpoint(ep)

	got, err := read(PostForm(t.Context(), SIMBAD, "", url.Values{"QUERY": {"SELECT 1"}}, "a"))
	if err != nil || got != "the part" {
		t.Errorf("PostForm = %q, %v; want the mirror's answer", got, err)
	}
}

// TestAPrimaryWhoseRedirectsLeadNowhereIsAnsweredByItsMirror: a primary that
// redirects to itself, or to no place at all, serves the API no more than one
// that answers with a 404 page (#1385).
func TestAPrimaryWhoseRedirectsLeadNowhereIsAnsweredByItsMirror(t *testing.T) {
	t.Parallel()

	for name, location := range map[string]string{"to itself": "/sync", "to no place": ""} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if location != "" {
					w.Header().Set("Location", location)
				}

				w.WriteHeader(http.StatusFound)
			}))
			t.Cleanup(primary.Close)

			mirror, mirrorAsked := answeringHost(t, http.StatusOK, "mirror")

			got, err := read(mirrorClient(t, primary.URL+"/sync", mirror).
				PostForm(t.Context(), SIMBAD, "", url.Values{"QUERY": {"SELECT 1"}}))
			if err != nil || got != "mirror" || mirrorAsked.Load() != 1 {
				t.Errorf("PostForm = %q, %v, with the mirror asked %d times; want its one answer", got, err, mirrorAsked.Load())
			}
		})
	}
}

// TestAPrimaryTurningTheClientAwayIsNotWaitedOut: a primary answering 429
// with a Retry-After longer than the call's budget is not asked again, since
// the wait would outlast the call, and its mirror answers at once rather than
// after the budget is spent.
func TestAPrimaryTurningTheClientAwayIsNotWaitedOut(t *testing.T) {
	t.Parallel()

	asked := new(atomic.Int32)

	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		w.Header().Set("Retry-After", "3600")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(primary.Close)

	mirror, mirrorAsked := answeringHost(t, http.StatusOK, "mirror")

	got, err := read(mirrorClient(t, primary.URL+"/sync", mirror).Get(t.Context(), SIMBAD, "", nil))
	if err != nil || got != "mirror" {
		t.Fatalf("Get from a primary answering 429 with Retry-After: 3600 = %q, %v; want the mirror's answer", got, err)
	}

	if n := asked.Load(); n != 1 {
		t.Errorf("the primary was asked %d times, want once: a wait past the budget is not waited", n)
	}

	if n := mirrorAsked.Load(); n != 1 {
		t.Errorf("the mirror was asked %d times, want once", n)
	}
}

// TestWhenNoHostAnswersEachIsNamed: with the primary and every mirror silent,
// the error is ErrUnreachable and names each host. A request the caller's own
// context ended asks no mirror after the host it was waiting on.
func TestWhenNoHostAnswersEachIsNamed(t *testing.T) {
	t.Parallel()

	primary, _ := silentHost(t)
	mirror, mirrorAccepted := silentHost(t)

	_, err := read(impatient(mirrorClient(t, primary, mirror)).Get(t.Context(), SIMBAD, "", nil))
	if !errors.Is(err, ErrUnreachable) {
		t.Fatalf("Get with every host silent = %v, want ErrUnreachable", err)
	}

	for _, host := range []string{hostOf(primary), hostOf(mirror)} {
		if !strings.Contains(err.Error(), host) {
			t.Errorf("the error does not name %s: %v", host, err)
		}
	}

	if n := mirrorAccepted.Load(); n != 1 {
		t.Errorf("the silent mirror was connected to %d times, want once", n)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()

	primary2, _ := silentHost(t)
	mirror2, mirror2Accepted := silentHost(t)

	if _, err := read(mirrorClient(t, primary2, mirror2).Get(ctx, SIMBAD, "", nil)); err == nil {
		t.Fatal("Get under a context that ended succeeded")
	}

	if n := mirror2Accepted.Load(); n != 0 {
		t.Errorf("after the caller's own context ended, a mirror was connected to %d times, want none", n)
	}
}

// TestAMirrorsSilenceIsNoVerdictOnTheRequest: a primary down behind a page that
// says 404, and a mirror too slow, are an outage to a live test, also while the
// mirror is only remembered as silent. The 404 alone is not.
func TestAMirrorsSilenceIsNoVerdictOnTheRequest(t *testing.T) {
	t.Parallel()

	primary, _ := answeringHost(t, http.StatusNotFound, "This page is currently unavailable")
	mirror, _ := silentHost(t)

	c := impatient(mirrorClient(t, primary, mirror))

	for i := range 2 {
		_, err := read(c.Get(t.Context(), SIMBAD, "", nil))
		if _, outage := testutil.UpstreamFailure(err); err == nil || !outage {
			t.Errorf("request %d: %v, want an outage", i+1, err)
		}
	}

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()

	slow, _ := silentHost(t)

	_, err := read(mirrorClient(t, primary, slow).Get(ctx, SIMBAD, "", nil))
	if _, outage := testutil.UpstreamFailure(err); !errors.Is(err, context.DeadlineExceeded) || !outage {
		t.Errorf("a mirror still silent at the caller's deadline: %v, want an outage", err)
	}

	other, _ := answeringHost(t, http.StatusNotFound, "no such page")

	_, err = read(mirrorClient(t, primary, other).Get(t.Context(), SIMBAD, "", nil))
	if reason, outage := testutil.UpstreamFailure(err); err == nil || outage {
		t.Errorf("a 404 from every host: %v, taken for an outage: %q", err, reason)
	}
}

// TestAMirrorsRefusalKeepsWhatTheOthersSaid: with the primary busy and a mirror
// silent, a mirror that refuses the query ends the search with its 400, which
// errors.As finds. The error also names each host with what it said, and says
// that the primary may answer later: Gaia@AIP and ESA were down on 2026-12-16
// when ARI Heidelberg, which serves DR4 alone, refused a DR3 query, and only the
// refusal was reported (#1366).
func TestAMirrorsRefusalKeepsWhatTheOthersSaid(t *testing.T) {
	t.Parallel()

	busy, _ := answeringHost(t, http.StatusServiceUnavailable, "down for maintenance")
	silent, _ := silentHost(t)
	refusing, _ := answeringHost(t, http.StatusBadRequest, "Unknown table")
	last, lastAsked := answeringHost(t, http.StatusOK, "mirror")

	_, err := read(impatient(mirrorClient(t, busy, silent, refusing, last)).Get(t.Context(), SIMBAD, "", nil))

	var status *HTTPError
	if !errors.As(err, &status) || status.StatusCode != http.StatusBadRequest {
		t.Fatalf("Get = %v, want the mirror's 400 first", err)
	}

	if !errors.Is(err, ErrRetriable) || !errors.Is(err, ErrUnreachable) {
		t.Errorf("the error drops the primary's 503 or the silent mirror: %v", err)
	}

	lines := strings.Split(err.Error(), "\n")
	want := [][2]string{
		{hostOf(refusing), "Unknown table"}, {hostOf(busy), "down for maintenance"}, {hostOf(silent), "no answer"},
	}

	if len(lines) != len(want) {
		t.Fatalf("the error has %d lines, want one for each of %d hosts: %v", len(lines), len(want), err)
	}

	for i, w := range want {
		if !strings.Contains(lines[i], w[0]) || !strings.Contains(lines[i], w[1]) {
			t.Errorf("line %d is %q, want host %s and %q", i+1, lines[i], w[0], w[1])
		}
	}

	if n := lastAsked.Load(); n != 0 {
		t.Errorf("the mirror after the refusal was asked %d times, want none", n)
	}
}

// TestSetURLClearsTheMirrors: a URL the caller chose with SetURL is the one
// asked, so it clears the endpoint's mirrors, and Reset brings them back.
func TestSetURLClearsTheMirrors(t *testing.T) {
	t.Parallel()

	c := NewClient()

	before, _ := c.Lookup(SIMBAD)
	if len(before.Mirrors) == 0 {
		t.Fatal("SIMBAD has no mirrors registered")
	}

	if err := c.SetURL(SIMBAD, "https://proxy.invalid/sync"); err != nil {
		t.Fatal(err)
	}

	if after, _ := c.Lookup(SIMBAD); len(after.Mirrors) != 0 {
		t.Errorf("after SetURL, SIMBAD's mirrors are %v, want none", after.Mirrors)
	}

	c.Reset()

	if reset, _ := c.Lookup(SIMBAD); len(reset.Mirrors) != len(before.Mirrors) {
		t.Errorf("after Reset, SIMBAD's mirrors are %v, want %v", reset.Mirrors, before.Mirrors)
	}
}

// TestAMirrorIsNotSentTheToken: a token a caller sets is issued by the
// endpoint's own service, and a mirror is another operator's host. The primary
// is asked with it; the mirror that answers when the primary is not serving is
// asked without it, by every request method, POST included.
func TestAMirrorIsNotSentTheToken(t *testing.T) {
	t.Parallel()

	var primaryAuth, mirrorAuth atomic.Value

	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryAuth.Store(r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(primary.Close)

	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mirrorAuth.Store(r.Header.Get("Authorization") + " " + r.URL.String())

		_, _ = io.WriteString(w, `{"Answer":"mirror"}`)
	}))
	t.Cleanup(mirror.Close)

	c := mirrorClient(t, primary.URL+"/sync", mirror.URL+"/sync")
	c.SetAPIOptions(WithAuthToken("Token", "s3cret"))

	for name, call := range map[string]func() error{
		"Get":      func() error { _, err := read(c.Get(t.Context(), SIMBAD, "", nil)); return err },
		"PostForm": func() error { _, err := read(c.PostForm(t.Context(), SIMBAD, "", url.Values{"Q": {"1"}})); return err },
	} {
		primaryAuth.Store("")
		mirrorAuth.Store("")

		if err := call(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}

		if got := primaryAuth.Load(); got != "Token s3cret" {
			t.Errorf("%s: the primary was sent Authorization %q, want the caller's token", name, got)
		}

		if got, _ := mirrorAuth.Load().(string); strings.Contains(got, "s3cret") {
			t.Errorf("%s: the mirror was sent the token: %q", name, got)
		}
	}
}

// TestMirrorsAreOtherHostsOfAnAPI: every registered mirror belongs to an API
// endpoint, is an https URL, and is on a host other than the endpoint's own
// and the other mirrors', since a request is passed over by host. One that lists
// what it has lists something, by the names a request gives, since a mirror is
// sent the request unchanged, and belongs to an endpoint whose requests say what
// they need, or it would never be asked.
func TestMirrorsAreOtherHostsOfAnAPI(t *testing.T) {
	t.Parallel()

	for _, ep := range Endpoints() {
		if len(ep.Mirrors) == 0 {
			continue
		}

		if ep.Kind != KindAPI {
			t.Errorf("%s: mirrors on a KindFile endpoint, which no request method serves", ep.ID)
		}

		hosts := map[string]bool{hostOf(ep.URL): true}

		for _, m := range ep.Mirrors {
			u, err := url.Parse(m.URL)
			if err != nil || u.Scheme != "https" || u.Host == "" {
				t.Errorf("%s: mirror %q is not an https URL", ep.ID, m.URL)
			}

			if hosts[hostOf(m.URL)] {
				t.Errorf("%s: mirror %q shares a host with the endpoint or another mirror", ep.ID, m.URL)
			}

			hosts[hostOf(m.URL)] = true

			if m.Serves != nil && len(m.Serves) == 0 {
				t.Errorf("%s: mirror %q lists nothing, so it is never asked", ep.ID, m.URL)
			}

			if m.Serves != nil && ep.ID != GaiaAIP && ep.ID != GaiaTAP {
				t.Errorf("%s: mirror %q has only a part, and no request to this endpoint says what it needs", ep.ID, m.URL)
			}

			for need, there := range m.Serves {
				if need != there {
					t.Errorf("%s: mirror %q calls %q %q, and a request is not rewritten for it", ep.ID, m.URL, need, there)
				}
			}
		}
	}
}
