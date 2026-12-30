package file

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/TuSKan/astrogo/internal/printable"
	"github.com/TuSKan/astrogo/internal/transport"
)

// Registered from init — see the note on localFS's registration.
//
//nolint:gochecknoinits // the registry pattern this package is built on
func init() {
	Register("http", openHTTP)
	Register("https", openHTTP)
}

// httpFS serves objects over HTTP, read-only.
//
// # What it is for
//
// Most of astrogo's sources are an HTTP directory: NAIF's kernel listings, the
// IERS bulletin, CelesTrak's element sets. They are read with ranges rather than
// whole — an SPK kernel is gigabytes and a query wants a few hundred kilobytes
// from the middle of it — which is why this implements [File] rather than just
// handing back a body.
//
// It implements neither [CreateFS] nor [RemoveFS]. HTTP PUT and DELETE exist,
// and none of astrogo's sources accept them; a backend that claimed to write
// would be claiming something no endpoint in the registry supports.
type httpFS struct {
	base   *url.URL
	client *http.Client

	// ctx is the context WithContext bound, or nil. See [ContextFS] for why a
	// filesystem carries one at all.
	ctx context.Context //nolint:containedctx // the io/fs contract has nowhere else to put it
}

// openHTTP builds a filesystem rooted at an http:// or https:// URL.
//
// The URL is a directory prefix: a name is resolved beneath it. That matches
// every KindFile endpoint in remote's registry, each of which is documented as
// a directory-style prefix rather than one exact resource.
func openHTTP(u *url.URL) (fs.FS, error) {
	base := *u

	// Strip the query so it cannot leak into every object URL. The two
	// parameters this package understands are handled by the registry, and a
	// server-specific one belongs to the endpoint rather than to each fetch.
	base.RawQuery = ""

	if !strings.HasSuffix(base.Path, "/") {
		base.Path += "/"
	}

	return &httpFS{
		base: &base,
		client: &http.Client{
			Transport: transport.New(),

			// A ceiling, not a policy: a caller with a deadline sets one
			// through ContextFS, and a caller without one should still not
			// hang for ever on a server that accepts a connection and then
			// says nothing.
			Timeout: 30 * time.Minute,
		},
	}, nil
}

// WithContext implements [ContextFS].
func (h *httpFS) WithContext(ctx context.Context) fs.FS {
	clone := *h
	clone.ctx = ctx

	return &clone
}

// Open implements [fs.FS].
//
// The object's size is probed before the file is returned, because [fs.File]
// promises a Stat and [io.Seeker] needs an end to seek relative to. That costs
// one request, and it is the request a caller would have had to make anyway.
//
// An open file is one version of the object. When the ETag, the Last-Modified or
// the size of an answer is not that of the ones before it, the read is an error,
// and the object has to be opened again.
func (h *httpFS) Open(name string) (fs.File, error) {
	objURL, err := h.urlFor(name)
	if err != nil {
		return nil, pathError("open", name, err)
	}

	header, size, err := h.probe(objURL)
	if err != nil {
		return nil, pathError("open", name, err)
	}

	return &httpFile{
		fsys:    h,
		url:     objURL,
		name:    name,
		size:    size,
		version: httpVersion{header: header, size: size},
	}, nil
}

// Stat implements [fs.StatFS], answering the cache-hit question without
// opening anything.
func (h *httpFS) Stat(name string) (fs.FileInfo, error) {
	objURL, err := h.urlFor(name)
	if err != nil {
		return nil, pathError("stat", name, err)
	}

	header, size, err := h.probe(objURL)
	if err != nil {
		return nil, pathError("stat", name, err)
	}

	return newHTTPInfo(name, size, header), nil
}

// newHTTPInfo is the metadata of the object at name, as [httpFS.probe] found
// it.
func newHTTPInfo(name string, size int64, header http.Header) httpInfo {
	return httpInfo{
		name:    path.Base(name),
		size:    max(size, 0),
		modTime: lastModified(header),
		header:  header,
	}
}

// pathError is err as io/fs reports it for name, up to a "?" in it: urlFor
// makes the rest the query of the URL asked, which an error does not show.
func pathError(op, name string, err error) error {
	name, _, _ = strings.Cut(name, "?")

	return &fs.PathError{Op: op, Path: name, Err: err}
}

// context returns the bound context, or a background one.
func (h *httpFS) context() context.Context {
	if h.ctx != nil {
		return h.ctx
	}

	return context.Background()
}

// urlFor resolves an io/fs name against the base.
func (h *httpFS) urlFor(name string) (string, error) {
	if !fs.ValidPath(name) || name == "." {
		return "", fs.ErrInvalid
	}

	ref, err := url.Parse(name)
	if err != nil {
		return "", fs.ErrInvalid
	}

	// A name must not escape the base, and url.ResolveReference would happily
	// let "../.." do it. fs.ValidPath already refuses dot elements, so this is
	// belt and braces against a name that parses into one.
	if ref.IsAbs() || ref.Host != "" || strings.HasPrefix(ref.Path, "/") {
		return "", fs.ErrInvalid
	}

	return h.base.ResolveReference(ref).String(), nil
}

// probe returns an object's headers and its size, or -1 when the server does
// not say.
//
// # Why this is not just a HEAD
//
// Because a surprising number of servers will not answer one. The fallback is a
// one-byte ranged GET, whose Content-Range carries the total size even when the
// response's own Content-Length describes only the byte returned.
//
// Both halves are needed, and the order matters: HEAD is cheaper and is what a
// well-behaved server wants to be asked, and the ranged GET is what actually
// works against the ones that are not. This is transcribed from astrogo's own
// httpblob driver, where every branch below was put there by a server that
// behaved that way.
func (h *httpFS) probe(objURL string) (http.Header, int64, error) {
	ctx := h.context()

	var headHeader http.Header

	resp, err := h.do(ctx, http.MethodHead, objURL, "")
	if err == nil {
		defer drain(resp)

		if size := contentLength(resp); size > 0 {
			return resp.Header, size, nil
		}

		// The server answered but would not say how big the object is —
		// chunked transfer encoding sends no Content-Length at all, so
		// "unknown" has to be distinguishable from "empty". Fall through, for
		// a zero too: a server that counts the body it did not send to a HEAD
		// says that of every object.
		headHeader = resp.Header
	} else if !refusesHEAD(err) {
		return nil, 0, err
	}

	// A 403 on the HEAD falls through to the GET as a 405 does. A download
	// redirected to a pre-signed object-store URL is signed for GET alone, so
	// a HEAD that follows the redirect is refused: Dataverse's SFD dust map
	// answers a HEAD with a 303 and then a 403, and a ranged GET with the
	// bytes (#659). An object that really is forbidden refuses the GET too,
	// and that error is the one returned.
	ranged, rangeErr := h.do(ctx, http.MethodGet, objURL, "bytes=0-0")
	if rangeErr != nil {
		if headHeader == nil {
			return nil, 0, rangeErr
		}

		// An empty object has no first byte to give, and a server may refuse
		// to with a 416.
		if refused, ok := errors.AsType[*statusError](rangeErr); ok && refused.code == http.StatusRequestedRangeNotSatisfiable {
			return headHeader, 0, nil
		}

		// HEAD worked and only the size is unknown. Report what there is
		// rather than failing a call that mostly succeeded.
		return headHeader, -1, nil
	}

	defer drain(ranged)

	header := ranged.Header
	if headHeader != nil {
		// Prefer HEAD's headers: the ranged response describes one byte.
		header = headHeader
	}

	// A 206's own Content-Length is that of the one byte asked for.
	if ranged.StatusCode == http.StatusPartialContent {
		got, ok := parseContentRange(ranged.Header.Get("Content-Range"))
		if !ok {
			return header, -1, nil
		}

		return header, got.size, nil
	}

	return header, contentLength(ranged), nil
}

// refusesHEAD reports whether err, from a HEAD, may be about the method rather
// than the object, so that probe asks with a GET before it fails: a 405, a 401
// or a 403, or a success that is not the object's.
func refusesHEAD(err error) bool {
	if errors.Is(err, fs.ErrPermission) {
		return true
	}

	refused, ok := errors.AsType[*statusError](err)

	return ok && (refused.code == http.StatusMethodNotAllowed || refused.code < http.StatusMultipleChoices)
}

// whyEnded is err, or the cause of ctx's end when err says no more than that it
// ended. net/http gives the cause itself over HTTP/1.1, but not over HTTP/2, and one
// who ends a request for want of an answer has not canceled it.
func whyEnded(ctx context.Context, err error) error {
	if ended := ctx.Err(); ended != nil && err == ended { //nolint:err113,errorlint // that error itself: one that wraps it says more
		return context.Cause(ctx) //nolint:wrapcheck // the caller's own
	}

	return err
}

// do issues one request and maps its status onto an error: a [statusError] for
// any that does not give the object, and the *url.Error net/http returns when
// there was no answer to take a status from. A 200 gives the object, and a 206
// the part of it that was asked for. No other 2xx does: a 202 is an archive
// that has yet to fetch it, and a 204 has nothing to give.
//
// The object is asked for as it is. A server that is not told may compress what
// it sends, and the size, the ranges and the ETag are then those of the
// compressed copy.
//
// A redirect loop is an answer, though net/http returns a *url.Error for it: it
// stopped following, and its response, there beside the error in this case
// alone, is the last redirect. A redirect whose Location does not parse is one
// as well, but comes with no response, and only the wording of the error would
// tell it from a host that said nothing. It is left a *url.Error.
func (h *httpFS) do(ctx context.Context, method, objURL, rng string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, objURL, nil)
	if err != nil {
		return nil, fmt.Errorf("remote/file: build %s %s: %w", method, printable.URL(objURL), printable.Transport(err))
	}

	req.Header.Set("Accept-Encoding", "identity")

	if rng != "" {
		req.Header.Set("Range", rng)
	}

	resp, err := h.client.Do(req)
	if err != nil {
		err = printable.Transport(err)

		if failed, ok := errors.AsType[*url.Error](err); ok {
			if resp != nil {
				return nil, newStatusError(resp, failed.Err.Error()) // its body is closed already
			}

			// What net/http says of a connection closed without an answer would
			// be taken for the end of the file.
			if errors.Is(failed.Err, io.EOF) {
				failed.Err = io.ErrUnexpectedEOF
			}

			failed.Err = whyEnded(ctx, failed.Err)
		}

		return nil, fmt.Errorf("remote/file: %s %s: %w", method, printable.URL(objURL), err)
	}

	switch {
	case resp.StatusCode == http.StatusOK, resp.StatusCode == http.StatusPartialContent && rng != "":
		return resp, nil
	case resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices:
		err = newStatusError(resp, "it does not hold the file")
	default:
		err = newStatusError(resp, "")
	}

	drain(resp)

	return nil, err
}

// statusError is an HTTP response that is no use: what was asked, what
// answered, and what is wrong with it when the status does not say.
//
// It is unexported on purpose. A caller matches the error it unwraps to, or
// reads the status through the interface [ErrHTTPStatus] documents, and needs
// no concrete type for either.
type statusError struct {
	method string
	url    string // the URL asked, as printable.URL writes it
	host   string // the host that answered, when redirects ended at another one
	status string // the status line, "503 Service Unavailable"
	code   int
	detail string // what is wrong, or nothing when the status says it
	after  string // its Retry-After header, or nothing when it has none
}

// newStatusError is resp as an error. net/http follows redirects itself, and
// resp.Request is the request the last of them led to: the one asked is found
// by going back over them.
func newStatusError(resp *http.Response, detail string) *statusError {
	asked := resp.Request
	for asked.Response != nil {
		asked = asked.Response.Request
	}

	e := &statusError{
		method: asked.Method,
		url:    printable.URL(asked.URL.String()),
		status: strings.TrimSpace(resp.Status),
		code:   resp.StatusCode,
		detail: detail,
		after:  resp.Header.Get("Retry-After"),
	}

	if last := resp.Request.URL.Host; last != asked.URL.Host {
		e.host = last
	}

	return e
}

// Error names the host that answered when it is not the one asked: a service
// that is down may send every request to a status page elsewhere, whose
// refusal says nothing about the object.
func (e *statusError) Error() string {
	msg := "remote/file: " + e.method + " " + e.url + ": " + e.status
	if e.host != "" {
		msg += ", answered by " + e.host
	}

	if e.detail != "" {
		msg += ": " + e.detail
	}

	return msg
}

// HTTPStatus returns the status code of the response, as remote/api's
// HTTPError does.
func (e *statusError) HTTPStatus() int { return e.code }

// RetryAfter returns the response's Retry-After header, empty for none.
func (e *statusError) RetryAfter() string { return e.after }

// Unwrap returns the error a caller matches with errors.Is; see
// [ErrHTTPStatus].
func (e *statusError) Unwrap() error {
	switch e.code {
	case http.StatusNotFound, http.StatusGone:
		return fs.ErrNotExist
	case http.StatusUnauthorized, http.StatusForbidden:
		return fs.ErrPermission
	default:
		return ErrHTTPStatus
	}
}

// drain closes a response body, reading what is left so the connection can be
// reused rather than dropped.
func drain(resp *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	_ = resp.Body.Close()
}

// contentLength returns the body length a response declares, or -1 for none.
//
// Chunked transfer encoding sends no Content-Length at all — rclone's WebDAV
// server does exactly this — so "unknown" must be distinguishable from "empty".
func contentLength(resp *http.Response) int64 {
	if resp.ContentLength >= 0 {
		return resp.ContentLength
	}

	if cl := resp.Header.Get("Content-Length"); cl != "" {
		if n, err := strconv.ParseInt(cl, 10, 64); err == nil {
			return n
		}
	}

	return -1
}

// contentRange is what the Content-Range of a 206 says: the offsets of the
// first and the last byte the response holds, and the size of the whole object,
// -1 when the server does not know it.
type contentRange struct{ first, last, size int64 }

// parseContentRange reads "bytes 0-99/1234", or "bytes 0-99/*" for an unknown
// size. It reports false for anything else, and for numbers that cannot be.
func parseContentRange(v string) (contentRange, bool) {
	unit, v, _ := strings.Cut(strings.TrimSpace(v), " ")
	span, size, _ := strings.Cut(v, "/")
	first, last, _ := strings.Cut(span, "-")

	got := contentRange{parseOffset(first), parseOffset(last), parseOffset(size)}
	ok := strings.EqualFold(unit, "bytes") &&
		0 <= got.first && got.first <= got.last && (got.last < got.size || size == "*")

	return got, ok
}

// parseOffset reads an unsigned decimal, and is -1 for anything else.
func parseOffset(s string) int64 {
	n, err := strconv.ParseUint(s, 10, 63)
	if err != nil {
		return -1
	}

	return int64(n) // it was given the 63 bits an int64 holds
}

// lastModified parses the header, returning the zero time when absent or
// unparseable — which fs.FileInfo permits and which is honest about a server
// that did not say.
func lastModified(header http.Header) time.Time {
	if header == nil {
		return time.Time{}
	}

	t, err := http.ParseTime(header.Get("Last-Modified"))
	if err != nil {
		return time.Time{}
	}

	return t
}
