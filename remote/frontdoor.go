package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/TuSKan/astrogo/logging"
	"github.com/TuSKan/astrogo/remote/api"
	"github.com/TuSKan/astrogo/remote/file"
)

// This file is the whole of astrogo's I/O surface.
//
// # Why the subpackages are not part of it
//
// remote/file and remote/api are implementation. They move bytes; this package
// decides whether bytes may move at all — which endpoint, whether the process
// is offline, whether the download policy allows a download, where the result
// is cached.
// A caller who imported either directly would be reaching past the only place
// those questions are answered.
//
// They stay separate packages because the split is real: a file has a stable
// identity, a size and range semantics, while an API's answer depends on the
// query, and putting both in one file would be one package pretending to be
// two. What changes here is only that the seam is internal.
//
// Nothing outside remote/ may import them, and that is a test rather than a
// convention: TestSubpackagesAreNotImportedDirectly in internal/docsguard
// fails on any such import. The names below are the supported way to reach
// everything they do.

// FS is a storage container addressed by URL — a local directory, an HTTP
// prefix, an S3 bucket — with names inside it.
//
// It is [io/fs.FS], the standard library's own read interface, so a caller
// already knows it: fs.Stat, fs.ReadFile, fs.WalkDir, fs.Sub and
// errors.Is(err, fs.ErrNotExist) all work, and so does anything else written
// against fs.FS. Writing is the extension interfaces this package's storage
// layer defines, reached through [WriteFile] and [RemoveFile] rather than by
// type-asserting.
type FS = fs.FS

// File is an open object: [io/fs.File] plus io.ReaderAt and io.Seeker.
//
// The two additions are what reaching into the middle of a three-gigabyte SPK
// kernel needs, and they are why astrogo names the interface at all rather than
// handing back fs.File.
type File = file.File

// OpenFS resolves a filesystem URL to an [FS], reusing one handle per distinct
// URL for the life of the process.
//
// The scheme decides the backend and nothing here does: file://, http://,
// https:// and mem:// are always available, and a further scheme becomes
// available by blank-importing its subpackage. An unregistered scheme surfaces
// as [ErrUnknownScheme] naming the schemes that are registered, rather than as
// a list this package would have to keep in step.
func OpenFS(ctx context.Context, fsURL string) (FS, error) {
	fsys, err := file.OpenFS(fsURL)
	if err != nil {
		//nolint:wrapcheck // pure delegation to remote/file, internal to this package; its errors are already prefixed
		return nil, err
	}

	return file.WithContext(ctx, fsys), nil
}

// Open opens name on fsys for random access, returning a [File].
//
// # Why this is not fsys.Open
//
// Because the obvious implementation is quadratically wrong, and measurably so.
// Every backend's own ReadAt is a single operation — a pread on a local file, a
// ranged GET over HTTP — and for astrogo's access pattern that is the wrong
// granularity: SPK segment evaluation makes thousands of hundred-byte reads
// clustered in a few regions. Measured over 2000 such reads of a 64 MiB object,
// the backend's own ReadAt costs 4.5 ms locally and 11 seconds over HTTP
// against a server on localhost, where the same reads served from resident
// chunks cost 53 µs.
//
// So this returns a File that keeps a bounded number of aligned chunks — 1 MiB
// for an object of any size, a 3 GB kernel included — and never buffers the
// object. Sequential Read and Seek pass through untouched, so a whole-object
// download is still one request.
//
// Over HTTP each chunk is a ranged request, and a server that does not support
// ranges answers it with the whole file, of which all that comes before the
// chunk is downloaded and thrown away. [GetFile] is the better way to a large
// file on such a server.
//
// A File is one version of the file. When a server says by its ETag, its
// Last-Modified or its size that it answers from another one by now, the read
// is an error, and the file has to be opened again.
func Open(ctx context.Context, fsys FS, name string, opts ...ReaderAtOption) (File, error) {
	//nolint:wrapcheck // pure delegation to remote/file, internal to this package; its errors are already prefixed
	return file.Open(ctx, fsys, name, opts...)
}

// WriteFile streams r into fsys at name.
//
// A read-only filesystem — the HTTP backend, and any source endpoint — is
// refused with [ErrReadOnly] rather than failing somewhere less obvious.
func WriteFile(ctx context.Context, fsys FS, name string, r io.Reader) error {
	//nolint:wrapcheck // pure delegation to remote/file, internal to this package; its errors are already prefixed
	return file.WriteFile(ctx, fsys, name, r)
}

// RemoveFile deletes name from fsys.
//
// Named RemoveFile rather than Remove because remote's surface is about files
// and a bare Remove beside [WriteFile] would read as removing a filesystem.
func RemoveFile(ctx context.Context, fsys FS, name string) error {
	//nolint:wrapcheck // pure delegation to remote/file, internal to this package; its errors are already prefixed
	return file.Remove(ctx, fsys, name)
}

// Schemes lists the URL schemes a backend has registered, sorted.
//
// A caller reaching for this is almost always answering "why did my s3:// URL
// fail" — the answer being a missing blank import — which is also what
// [ErrUnknownScheme]'s message says. It is exported because a test cannot
// import remote/file to ask, and because a program that accepts a URL from its
// own user may want to check before it gets that far.
func Schemes() []string { return file.Schemes() }

// ReaderAtOption configures the chunk cache [Open] puts in front of a file.
type ReaderAtOption = file.ReaderAtOption

// WithChunkSize sets the size of each chunk [Open] fetches and caches.
func WithChunkSize(n int64) ReaderAtOption { return file.WithChunkSize(n) }

// WithCachedChunks sets how many chunks [Open] keeps resident.
func WithCachedChunks(n int) ReaderAtOption { return file.WithCachedChunks(n) }

// ErrReaderAtClosed reports a read through a [File] that was already closed.
var ErrReaderAtClosed = file.ErrReaderAtClosed

// ErrReadOnly reports a write to a filesystem that cannot accept one.
var ErrReadOnly = file.ErrReadOnly

// ErrUnknownScheme reports a URL whose scheme has no registered backend,
// usually a missing blank import.
var ErrUnknownScheme = file.ErrNoScheme

// The request/response half of this package's surface: SIMBAD, VizieR, Gaia,
// MAST, CelesTrak, FINK, JPL's SBDB and Horizons.
//
// These are methods on [Client] rather than on a client of their own. There was
// a separate APIClient, and keeping it meant every caller held two objects that
// each answered half a question — one deciding whether a service may be
// reached, the other reaching it — and named the endpoint to both. Now that a
// policy is a value a component owns, the connections belong on it: a component
// with its own rules for talking to a service already has somewhere to put
// them.
//
// Every method resolves id through [Client.URL] first, so offline mode,
// [Client.Disable] and a URL override apply per call rather than per client. A
// non-2xx response arrives as an [HTTPError] instead of a body, so a caller
// never parses an error page as data.

// endpointTransport is how a client reaches one endpoint: own for the
// endpoint's host, and mirror, the same transport with no Authorization
// header, for its [Endpoint.Mirrors]. A token set with [WithAuthToken] is
// issued by one service for its own host, and a mirror is another operator's.
type endpointTransport struct {
	own, mirror *api.Client
}

// transportFor applies the policy gate to id and returns the transports for
// it, along with the base URL the request goes to.
//
// The gate runs first, so an endpoint this client may not reach never causes a
// transport to be built for it.
func (c *Client) transportFor(id EndpointID) (endpointTransport, string, error) {
	base, err := c.URL(id)
	if err != nil {
		return endpointTransport{}, "", err
	}

	// URL succeeded, so the endpoint is registered; a zero Timeout means it
	// registers none and api falls back to its own default.
	ep, _ := c.Lookup(id)

	c.mu.Lock()
	defer c.mu.Unlock()

	if t, ok := c.transports[id]; ok {
		return t, base, nil
	}

	opts := c.apiOpts
	if ep.IdempotentPost {
		opts = append(slices.Clip(opts), api.WithIdempotentPost())
	}

	own := api.NewClient(ep.Timeout, opts...)
	t := endpointTransport{own: own, mirror: own.WithoutAuth()}
	c.transports[id] = t

	return t, base, nil
}

// Get issues a GET against endpoint id and returns the response body, which
// the caller closes.
func Get(ctx context.Context, id EndpointID, path string, query url.Values) (io.ReadCloser, error) {
	return Default().Get(ctx, id, path, query)
}

// Get issues a GET against endpoint id and returns the response body, which
// the caller closes.
func (c *Client) Get(ctx context.Context, id EndpointID, path string, query url.Values) (io.ReadCloser, error) {
	var body io.ReadCloser

	err := c.call(ctx, id, nil, func(inner *api.Client, base string) (err error) {
		body, err = inner.Get(ctx, base, path, query)

		return err //nolint:wrapcheck // remote/api is remote's own transport, and call passes this through heard
	})

	return body, err
}

// call sends one request to endpoint id through do, which is handed the
// transport and a base URL: the endpoint's own, and then, while each host in
// turn is not serving the API, each of its [Endpoint.Mirrors]. Not serving is
// no answer ([ErrUnreachable]), a redirect that leads nowhere, a 404 or a 405,
// or a 429 or a 5xx once the retries are spent; any other answer ends the
// search. The error of a request that a host was asked for is a [hostsError].
//
// needs is what the request reads, where its caller says so. A mirror that has
// only a part of the API is passed over unless that part holds all of it: the
// refusal such a host gives says nothing about the request.
//
// A mirror is asked with no Authorization header, so a token never reaches a
// host it was not issued for. A host remembered as unreachable is passed over
// without being asked, so after one silent request to SIMBAD's primary the
// next goes straight to a mirror (#1214).
func (c *Client) call(ctx context.Context, id EndpointID, needs []string, do func(inner *api.Client, base string) error) error {
	t, base, err := c.transportFor(id)
	if err != nil {
		return err
	}

	ep, _ := c.Lookup(id)
	bases := []string{base}

	for _, m := range ep.Mirrors {
		if m.has(needs) {
			bases = append(bases, m.URL)
		}
	}

	var failed []error

	for i, b := range bases {
		host := hostOf(b)

		inner := t.own
		if i > 0 {
			inner = t.mirror
		}

		err := c.answering(host)
		if err == nil {
			err = c.heard(ctx, host, do(inner, b))
		}

		if err == nil {
			if i > 0 {
				logging.InfoContext(ctx, "endpoint answered by a mirror", "endpoint", id, "mirror", host)
			}

			return nil
		}

		// ErrUnreachable's text names its host. A status does not.
		if !errors.Is(err, ErrUnreachable) {
			err = fmt.Errorf("%s: %w", host, err)
		}

		if !notServing(err) || ctx.Err() != nil {
			failed = append([]error{err}, failed...)

			return &hostsError{said: failed, matched: failed}
		}

		failed = append(failed, err)
	}

	return &hostsError{said: failed, matched: failed}
}

// hostsError is the error of one request: what each host asked for it said, in
// the order they were asked, except that the answer that ended the search comes
// first. So errors.As finds that answer, and otherwise the first host's, while
// errors.Is asks all of them: a query a mirror refused is still [ErrRetriable]
// when the host before it was only busy.
type hostsError struct {
	said    []error // by each host
	matched []error // those of them that errors.Is and errors.As see
}

func (e *hostsError) Error() string { return errors.Join(e.said...).Error() }

func (e *hostsError) Unwrap() []error { return e.matched }

// OneRequest tells these errors from those of several requests, which
// errors.Join holds the same way. Of one request, a host that failed might have
// served what another did not have; internal/testutil's UpstreamFailure reads
// a 404 by that.
func (e *hostsError) OneRequest() {}

// notServing reports whether err says the host is not serving the API, so a
// mirror may answer: no answer; a redirect that was not followed to an answer,
// being one of a loop or naming no place; a 404 or a 405, a path or a method the
// host does not serve; a 429, the host turning this client away; or a 5xx. A
// query a host refuses, a 400, would be refused by a mirror too, and is the
// answer.
func notServing(err error) bool {
	if errors.Is(err, ErrUnreachable) {
		return true
	}

	var status *HTTPError
	if !errors.As(err, &status) {
		return false
	}

	switch status.StatusCode {
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusTooManyRequests:
		return true
	default:
		redirect := status.StatusCode > http.StatusMultipleChoices && status.StatusCode < http.StatusBadRequest

		return redirect || status.StatusCode >= http.StatusInternalServerError
	}
}

// GetJSON issues a GET against endpoint id and decodes the response into out.
func GetJSON(ctx context.Context, id EndpointID, path string, query url.Values, out any) error {
	return Default().GetJSON(ctx, id, path, query, out)
}

// GetJSON issues a GET against endpoint id and decodes the response into out.
func (c *Client) GetJSON(ctx context.Context, id EndpointID, path string, query url.Values, out any) error {
	return c.call(ctx, id, nil, func(inner *api.Client, base string) error {
		return inner.GetJSON(ctx, base, path, query, out)
	})
}

// PostForm posts form to endpoint id and returns the response body, which the
// caller closes.
//
// needs names everything the request reads, in the words of [Mirror.Serves],
// such as "gaiadr4" for a query of Gaia DR4's tables. It is not sent, and it
// changes nothing while the endpoint's own host answers. When that host is not
// serving, it decides which mirrors may be asked: one that has only a part of
// the API is asked only if needs is given and the mirror lists all of it.
// Without needs such a mirror is passed over, so the request has one host fewer
// to fall back on, and its error does not mention that host.
func PostForm(ctx context.Context, id EndpointID, path string, form url.Values, needs ...string) (io.ReadCloser, error) {
	return Default().PostForm(ctx, id, path, form, needs...)
}

// PostForm posts form to endpoint id and returns the response body, which the
// caller closes. needs names what the request reads; see the package-level
// [PostForm].
func (c *Client) PostForm(ctx context.Context, id EndpointID, path string, form url.Values, needs ...string) (io.ReadCloser, error) {
	var body io.ReadCloser

	err := c.call(ctx, id, needs, func(inner *api.Client, base string) (err error) {
		body, err = inner.PostForm(ctx, base, path, form)

		return err //nolint:wrapcheck // remote/api is remote's own transport, and call passes this through heard
	})

	return body, err
}

// PostJSON posts payload as JSON to endpoint id and returns the response body,
// which the caller closes.
func PostJSON(ctx context.Context, id EndpointID, path string, payload any) (io.ReadCloser, error) {
	return Default().PostJSON(ctx, id, path, payload)
}

// PostJSON posts payload as JSON to endpoint id and returns the response body,
// which the caller closes.
func (c *Client) PostJSON(ctx context.Context, id EndpointID, path string, payload any) (io.ReadCloser, error) {
	var body io.ReadCloser

	err := c.call(ctx, id, nil, func(inner *api.Client, base string) (err error) {
		body, err = inner.PostJSON(ctx, base, path, payload)

		return err //nolint:wrapcheck // remote/api is remote's own transport, and call passes this through heard
	})

	return body, err
}

// Close releases the idle connections of every transport this client opened.
//
// Optional, and usually wrong to call on [Default]: its connections are shared
// by everything in the process that has not built a client of its own, and
// they are reused rather than leaked. A component holding a [Client.Clone] owns
// its connections and may close them when it is done.
func (c *Client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	var errs []error

	for id, t := range c.transports {
		if err := t.own.Close(); err != nil {
			errs = append(errs, fmt.Errorf("remote: close %s: %w", id, err))
		}
	}

	clear(c.transports)

	return errors.Join(errs...)
}

// APIOption configures the transports a [Client] builds; see
// [Client.SetAPIOptions].
type APIOption = api.Option

// HTTPError is a non-2xx response, carrying its status and body. A 300 is none:
// its body is data, the list of what a request matches.
type HTTPError = api.HTTPError

// RetryPolicy decides whether a failed attempt is worth repeating, of an API
// call or of a download. It is not asked about a file whose source gives its first
// request no answer: that is [ErrUnreachable].
type RetryPolicy = api.RetryPolicy

// Attempt is one request's outcome, as [RetryPolicy] sees it.
type Attempt = api.Attempt

// DefaultRetryPolicy retries 429, 5xx other than 501, and transport failures, a
// download that is cut off among them.
func DefaultRetryPolicy(a Attempt) bool { return api.DefaultRetryPolicy(a) }

// DefaultAPITimeout is the per-request timeout an endpoint that registers none
// falls back to.
const DefaultAPITimeout = api.DefaultTimeout

// The options [Client.SetAPIOptions] takes. Each forwards to the same option
// below, so the whole configuration surface is reachable without the
// subpackage.

// WithTimeout overrides the endpoint's registered per-request timeout.
func WithTimeout(d time.Duration) APIOption { return api.WithTimeout(d) }

// WithMinInterval paces requests, leaving at least d between them — for a
// service that asks callers not to hammer it.
func WithMinInterval(d time.Duration) APIOption { return api.WithMinInterval(d) }

// WithAuthToken sets the bearer token sent with every request.
func WithAuthToken(scheme, token string) APIOption { return api.WithAuthToken(scheme, token) }

// WithRetries sets how many times a failed request, or a failed download, is
// repeated: three times without it, and never with zero.
func WithRetries(n int) APIOption { return api.WithRetries(n) }

// WithUserAgent overrides the User-Agent header.
func WithUserAgent(ua string) APIOption { return api.WithUserAgent(ua) }

// WithRetryPolicy replaces the rule deciding whether an attempt is repeated, of a
// request or of a download.
func WithRetryPolicy(p RetryPolicy) APIOption { return api.WithRetryPolicy(p) }
