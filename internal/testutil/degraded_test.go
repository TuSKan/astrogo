package testutil

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

var errControlFailed = errors.New("control rejected too")

// silentHost returns the URL of a host that accepts each connection and drops
// it at once, so no request to it is answered.
//
// A closed httptest server's URL is not that. Its port is freed when it
// closes, and under parallel tests another test's server can be given the
// same port, so the "unreachable" URL answered: TestTAPControlAsksMirrorsAsRemoteDoes
// then found its mirror never asked, failing a -race shard on a branch that
// had not touched it. This listener keeps its port for the whole test.
func silentHost(t *testing.T) string {
	t.Helper()

	var lc net.ListenConfig

	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return // closed by the cleanup
			}

			_ = conn.Close()
		}
	}()

	return "http://" + ln.Addr().String()
}

// TestSkipOnDegradedServiceAsksTheControlWhatUpstreamLeavesOpen: a degraded
// service is judged by whether it can answer a request that cannot be wrong.
// What SkipOnUpstreamFailure decides on its own is decided without a request;
// everything else, a rejection or an answer that would not parse, goes to the
// control.
func TestSkipOnDegradedServiceAsksTheControlWhatUpstreamLeavesOpen(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		err         error
		controlErr  error
		wantSkip    bool
		wantControl bool
	}{
		{"no error", nil, nil, false, false},
		{"a 503 is an outage on its own", &httpStatusError{503}, nil, true, false},
		{"a parse failure the control passes is ours", errStaticParse, nil, false, true},
		{"a parse failure the control fails too is the service's", errStaticParse, errControlFailed, true, true},
		{"a 400 the control passes is ours", &httpStatusError{400}, nil, false, true},
		{"a 400 the control fails too is the service's", &httpStatusError{400}, errControlFailed, true, true},
		{"a 404 the control fails too is the service's", &httpStatusError{404}, errControlFailed, true, true},
	} {
		fake := &fakeTB{TB: t}
		called := false

		SkipOnDegradedService(fake, tc.err, func() error {
			called = true

			return tc.controlErr
		})

		if fake.skipped != tc.wantSkip {
			t.Errorf("%s: skipped=%v, want %v", tc.name, fake.skipped, tc.wantSkip)
		}

		if called != tc.wantControl {
			t.Errorf("%s: control called=%v, want %v", tc.name, called, tc.wantControl)
		}
	}
}

// TestTAPControlAsksForOneRowAndReadsBothKindsOfFailure: the control is one
// synchronous ADQL row from the given FROM clause, and it fails on a non-200
// and on a 200 VOTable reporting a query error, since TAP services use both.
func TestTAPControlAsksForOneRowAndReadsBothKindsOfFailure(t *testing.T) {
	t.Parallel()

	// Recorded, not plain strings: a retried request can leave an earlier
	// attempt's handler writing after the test reads (#1012).
	type sent struct{ method, query string }

	var seen Recorded[sent]

	respond := func(status int, body string) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seen.Set(sent{method: r.Method, query: r.FormValue("QUERY")})

			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(srv.Close)

		return srv
	}

	ok := respond(http.StatusOK, "HIP,Vmag\n1,9.1\n")
	if err := TAPControl(context.Background(), ok.URL, `"I/239/hip_main"`, "HIP")(); err != nil {
		t.Fatalf("a 200 with a row failed the control: %v", err)
	}

	// A named column, not *: the degradation the control exists to detect is
	// a failure to resolve names, and * gives it none to fail on (#520).
	if got := seen.Get(); got.method != http.MethodPost || got.query != `SELECT TOP 1 HIP FROM "I/239/hip_main"` {
		t.Errorf("sent %s %q, want POST SELECT TOP 1 HIP FROM \"I/239/hip_main\"", got.method, got.query)
	}

	rejected := respond(http.StatusBadRequest, "<VOTABLE><INFO name=\"QUERY_STATUS\" value=\"ERROR\">Incorrect ADQL query: 1 unresolved identifiers!</INFO>")
	if err := TAPControl(context.Background(), rejected.URL, `"I/239/hip_main"`, "HIP")(); err == nil || !strings.Contains(err.Error(), "HTTP 400") {
		t.Errorf("a 400 passed the control or was not named: %v", err)
	}

	errorIn200 := respond(http.StatusOK, "<VOTABLE><INFO name=\"QUERY_STATUS\" value=\"ERROR\">no such table</INFO></VOTABLE>")
	if err := TAPControl(context.Background(), errorIn200.URL, "gaiadr3.gaia_source", "source_id")(); err == nil {
		t.Error("a 200 VOTable reporting a query error passed the control")
	}
}

// TestTAPControlPassesOnlyAnAnswerNamingTheColumn: a 200 is not an answer
// unless it is one. An archive under maintenance can serve its own web page
// with a 200, and a control that passed it would fail the test on the outage.
// Gaia@AIP answers in a VOTable whatever FORMAT asks for, and ESA in CSV, so
// both are an answer.
func TestTAPControlPassesOnlyAnAnswerNamingTheColumn(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, body string
		pass       bool
	}{
		{"a CSV header naming it", "source_id\n1373388291955864320\n", true},
		{"a quoted CSV header in another case", "\"Source_ID\"\r\n1\r\n", true},
		{"a VOTable FIELD naming it", `<?xml version="1.0"?><VOTABLE><RESOURCE type="results">` +
			`<INFO name="QUERY_STATUS" value="OK" /><TABLE><FIELD name="source_id" datatype="long"/>` +
			`<DATA><TABLEDATA><TR><TD>458508482075716864</TD></TR></TABLEDATA></DATA></TABLE></RESOURCE></VOTABLE>`, true},
		{"a maintenance page", "<!doctype html>\n<html><head><title>Page unavailable</title></head>" +
			"<body>The archive is down for maintenance.</body></html>\n", false},
		{"a CSV naming another column", "main_id\nM   4\n", false},
		{"an empty body", "", false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(tc.body))
		}))

		err := TAPControl(context.Background(), srv.URL, "gaiadr3.gaia_source", "source_id")()

		srv.Close()

		if (err == nil) != tc.pass {
			t.Errorf("%s: control error %v, want pass=%v", tc.name, err, tc.pass)
		}
	}
}

// TestHTTPControlPassesOnlyAnAnswerHoldingTheValue: the control is the GET it
// is given, and only a 200 holding the value passes. A page served with a 200,
// an error status and a host that does not answer all fail it.
func TestHTTPControlPassesOnlyAnAnswerHoldingTheValue(t *testing.T) {
	t.Parallel()

	const want = `"OBJECT_NAME":"ISS (ZARYA)"`

	unreachable := silentHost(t)

	for _, tc := range []struct {
		name   string
		status int
		body   string
		pass   bool
	}{
		{"the answer", http.StatusOK, `[{"OBJECT_NAME":"ISS (ZARYA)","NORAD_CAT_ID":25544}]`, true},
		{"a maintenance page", http.StatusOK, "<html><body>Down for maintenance.</body></html>", false},
		{"an empty answer", http.StatusOK, "[]", false},
		{"the answer under an error status", http.StatusServiceUnavailable, `[{"OBJECT_NAME":"ISS (ZARYA)"}]`, false},
		{"a 404", http.StatusNotFound, "not found", false},
	} {
		var sent Recorded[string]

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sent.Set(r.Method + " " + r.URL.RequestURI())
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(tc.body))
		}))

		err := HTTPControl(context.Background(), srv.URL+"/gp.php?CATNR=25544&FORMAT=JSON", want)()

		srv.Close()

		if (err == nil) != tc.pass {
			t.Errorf("%s: control error %v, want pass=%v", tc.name, err, tc.pass)
		}

		if got := sent.Get(); got != "GET /gp.php?CATNR=25544&FORMAT=JSON" {
			t.Errorf("%s: sent %q, want the GET it was given", tc.name, got)
		}
	}

	if err := HTTPControl(context.Background(), unreachable+"/gp.php", want)(); err == nil {
		t.Error("a host that does not answer passed the control")
	}

	if err := HTTPControl(context.Background(), "://no scheme", want)(); err == nil {
		t.Error("a URL that cannot be requested passed the control")
	}

	// An answer that ends before the length it declared, though what arrived
	// holds the value: a body that could not be read whole is not an answer.
	cut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "1000")
		_, _ = w.Write([]byte(`[{"OBJECT_NAME":"ISS (ZARYA)"`))
	}))
	t.Cleanup(cut.Close)

	if err := HTTPControl(context.Background(), cut.URL, want)(); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("an answer cut short: err %v, want io.ErrUnexpectedEOF", err)
	}
}

// TestFileControlFailsOnlyForAnOutage: the control asks a file's source for one
// byte, and it fails for the answers UpstreamFailure calls an outage and for no
// other, so an archive that no longer has a file fails the test that wants it.
func TestFileControlFailsOnlyForAnOutage(t *testing.T) {
	t.Parallel()

	var asked Recorded[string]

	respond := func(status int) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			asked.Set(r.Method + " " + r.Header.Get("Range"))
			w.WriteHeader(status)
		}))
		t.Cleanup(srv.Close)

		return srv.URL
	}

	for _, tc := range []struct {
		name string
		url  string
		pass bool
	}{
		{"a 206", respond(http.StatusPartialContent), true},
		{"a 200, the range ignored", respond(http.StatusOK), true},
		{"a 404", respond(http.StatusNotFound), true},
		{"a 401", respond(http.StatusUnauthorized), true},
		{"a 403", respond(http.StatusForbidden), false},
		{"a 408", respond(http.StatusRequestTimeout), false},
		{"a 429", respond(http.StatusTooManyRequests), false},
		{"a 503", respond(http.StatusServiceUnavailable), false},
		{"no answer", silentHost(t), false},
		{"a URL nothing can be asked at", "https://no such host", true},
	} {
		err := FileControl(t.Context(), tc.url+"/kplr23.2_2011265_prf.fits")()
		if (err == nil) != tc.pass {
			t.Errorf("%s: control error %v, want pass=%v", tc.name, err, tc.pass)
		}

		if _, outage := UpstreamFailure(err); err != nil && !outage {
			t.Errorf("%s: the control failed for %v, which UpstreamFailure does not call an outage", tc.name, err)
		}
	}

	if got, want := asked.Get(), "GET bytes=0-0"; got != want {
		t.Errorf("sent %q, want %q", got, want)
	}
}

// TestControlsOutliveTheDefaultConnections: a control hears the answer it was
// given whoever closes net/http's default connections meanwhile, as another
// test that closes its server does. The trace closes them where net/http would
// have put the connection back and not yet handed over the answer. It asks the
// server to close the connection, which nothing will use again.
func TestControlsOutliveTheDefaultConnections(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !r.Close {
			t.Errorf("%s %s keeps its connection open", r.Method, r.URL.Path)
		}

		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)

	for name, control := range map[string]func(context.Context) error{
		"file": func(ctx context.Context) error { return FileControl(ctx, srv.URL+"/a.fits")() },
		"HTTP": func(ctx context.Context) error { return HTTPControl(ctx, srv.URL, "x")() },
		"TAP":  func(ctx context.Context) error { return TAPControl(ctx, srv.URL, "b", "a")() },
	} {
		returned := make(chan struct{})
		ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{PutIdleConn: func(error) {
			http.DefaultClient.CloseIdleConnections()

			select {
			case <-returned:
			case <-time.After(100 * time.Millisecond):
			}
		}})

		err := control(ctx)

		close(returned)

		if err == nil || !strings.Contains(err.Error(), "503") {
			t.Errorf("%s control = %v, want the 503 it was answered with", name, err)
		}
	}
}

// TestFileControlReadsTheAnswer: a source that stops partway through its answer
// is failing, whatever its status said. And one that ignores the range sends a
// file of any size, which the control is not there to read: the server here
// sends the most a control reads and then waits for it to hang up.
func TestFileControlReadsTheAnswer(t *testing.T) {
	t.Parallel()

	send := func(w http.ResponseWriter, n int) {
		w.Header().Set("Content-Length", strconv.Itoa(1<<30))
		_, _ = w.Write(make([]byte, n))
		_ = http.NewResponseController(w).Flush()
	}

	cut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		send(w, 10)
		panic(http.ErrAbortHandler) // closes the connection
	}))
	t.Cleanup(cut.Close)

	err := FileControl(t.Context(), cut.URL)()
	if _, outage := UpstreamFailure(err); !outage {
		t.Errorf("a source that hung up partway: control error %v, want an outage", err)
	}

	whole := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		send(w, controlBodyLimit)
		<-r.Context().Done()
	}))
	t.Cleanup(whole.Close)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	if err := FileControl(ctx, whole.URL)(); err != nil {
		t.Errorf("a source that ignores the range: control error %v, want it to stop at %d bytes", err, controlBodyLimit)
	}
}

// TestFileControlShowsNoCredential: a control's error goes into the log of a
// public CI run. It shows neither the user info and query of the URL asked, nor
// those of one the source redirects to, which signs a download.
func TestFileControlShowsNoCredential(t *testing.T) {
	t.Parallel()

	withSecrets := func(u string) string {
		return strings.Replace(u, "://", "://astronomer:hunter2@", 1) + "/k.fits?X-Amz-Signature=5ec2e7"
	}

	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(refusing.Close)

	silent := silentHost(t)

	redirecting := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", withSecrets(silent))
		w.WriteHeader(http.StatusSeeOther)
	}))
	t.Cleanup(redirecting.Close)

	cutting := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = w.Write(make([]byte, 10))
		_ = http.NewResponseController(w).Flush()

		panic(http.ErrAbortHandler)
	}))
	t.Cleanup(cutting.Close)

	// A URL that cannot be read is no outage, so the control passes and only
	// the request's own error could show it.
	unread := firstByte(t.Context(), withSecrets("https://mirror.example/%zz"))
	if unread == nil {
		t.Error("a URL that cannot be read was asked for its first byte")
	} else {
		for _, secret := range []string{"astronomer", "hunter2", "5ec2e7"} {
			if strings.Contains(unread.Error(), secret) {
				t.Errorf("a URL that cannot be read: %q shows %q", unread, secret)
			}
		}
	}

	for name, source := range map[string]string{
		"a refusal":                       refusing.URL,
		"no answer":                       silent,
		"no answer from a second host":    redirecting.URL,
		"an answer that stops partway in": cutting.URL,
	} {
		err := FileControl(t.Context(), withSecrets(source))()
		if err == nil {
			t.Errorf("%s: the control passed", name)

			continue
		}

		if !strings.Contains(err.Error(), source+"/k.fits") {
			t.Errorf("%s: %q does not name the file asked for", name, err)
		}

		for _, secret := range []string{"astronomer", "hunter2", "X-Amz-Signature", "5ec2e7"} {
			if strings.Contains(err.Error(), secret) {
				t.Errorf("%s: %q shows %q", name, err, secret)
			}
		}
	}
}

// TestTAPControlAsksMirrorsAsRemoteDoes: remote asks an endpoint's mirrors in
// turn while a host is not serving the API, and the control has to ask the
// host that answered. Asking only the primary, it failed while SIMBAD's CDS
// host answered every request with a 404 page and a mirror served them, so a
// defect in the mirror's answer would have been skipped as an outage.
func TestTAPControlAsksMirrorsAsRemoteDoes(t *testing.T) {
	t.Parallel()

	const answer = "main_id\nM   4\n"

	type host struct {
		status int
		body   string
	}

	unreachable := silentHost(t)

	for _, tc := range []struct {
		name        string
		unreachable bool
		hosts       []host
		pass        bool
		asked       []int32
	}{
		{"a primary answering decides alone", false,
			[]host{{http.StatusOK, answer}, {http.StatusOK, answer}}, true, []int32{1, 0}},
		{"a 404 page passes to the mirror", false,
			[]host{{http.StatusNotFound, "<html>Page unavailable</html>"}, {http.StatusOK, answer}}, true, []int32{1, 1}},
		{"a 5xx passes to the mirror", false,
			[]host{{http.StatusServiceUnavailable, ""}, {http.StatusOK, answer}}, true, []int32{1, 1}},
		{"a 405 passes to the mirror", false,
			[]host{{http.StatusMethodNotAllowed, ""}, {http.StatusOK, answer}}, true, []int32{1, 1}},
		{"a 429 passes to the mirror", false,
			[]host{{http.StatusTooManyRequests, "Too many requests"}, {http.StatusOK, answer}}, true, []int32{1, 1}},
		{"a redirect to no place passes to the mirror", false,
			[]host{{http.StatusFound, ""}, {http.StatusOK, answer}}, true, []int32{1, 1}},
		{"a serving mirror's rejection decides", false,
			[]host{{http.StatusBadGateway, ""}, {http.StatusBadRequest, "unresolved identifiers"}}, false, []int32{1, 1}},
		{"a primary's rejection is the answer", false,
			[]host{{http.StatusBadRequest, "unresolved identifiers"}, {http.StatusOK, answer}}, false, []int32{1, 0}},
		{"a primary's 200 page is the answer", false,
			[]host{{http.StatusOK, "<html>maintenance</html>"}, {http.StatusOK, answer}}, false, []int32{1, 0}},
		{"no host serving fails", false,
			[]host{{http.StatusNotFound, ""}, {http.StatusInternalServerError, ""}}, false, []int32{1, 1}},
		{"an unreachable primary passes to the mirror", true,
			[]host{{http.StatusOK, answer}}, true, []int32{1}},
	} {
		asked := make([]atomic.Int32, len(tc.hosts))
		urls := make([]string, 0, len(tc.hosts)+1)

		if tc.unreachable {
			urls = append(urls, unreachable)
		}

		for i, h := range tc.hosts {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				asked[i].Add(1)
				w.WriteHeader(h.status)
				_, _ = w.Write([]byte(h.body))
			}))
			t.Cleanup(srv.Close)

			urls = append(urls, srv.URL)
		}

		err := TAPControl(context.Background(), urls[0], "basic", "main_id", urls[1:]...)()
		if (err == nil) != tc.pass {
			t.Errorf("%s: control error %v, want pass=%v", tc.name, err, tc.pass)
		}

		for i := range asked {
			if got := asked[i].Load(); got != tc.asked[i] {
				t.Errorf("%s: host %d asked %d times, want %d", tc.name, i, got, tc.asked[i])
			}
		}
	}
}
