package file

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"sort"
	"sync"

	"github.com/TuSKan/astrogo/internal/printable"
)

// Errors this layer raises on its own behalf. Everything else a caller sees
// comes from the backend, and the one error worth matching on across all of
// them — "it is not there" — is [fs.ErrNotExist], which every backend here
// returns and which errors.Is already understands.
var (
	// ErrNoScheme indicates a URL whose scheme no backend has registered.
	//
	// file://, http://, https:// and mem:// are always registered. Any other
	// scheme needs a backend subpackage, blank-imported for its side effect
	// and exporting nothing; none ships today, so s3://, gs://, azblob:// and
	// sftp:// all end here. See docs/storage.md for why.
	ErrNoScheme = errors.New("remote/file: no backend registered for this URL scheme")

	// ErrNoContext indicates a filesystem that cannot be canceled being used
	// where cancellation is required. See [ContextFS].
	ErrNoContext = errors.New("remote/file: backend does not support cancellation")

	// ErrReadOnly indicates a write to a filesystem that does not implement
	// [CreateFS].
	ErrReadOnly = errors.New("remote/file: backend is read-only")

	// ErrNoPath indicates a file:// URL with nothing to open.
	ErrNoPath = errors.New("remote/file: file URL has no path")

	// ErrDiscarded indicates a staged write thrown away because an earlier
	// Write failed. The object it would have replaced is untouched.
	ErrDiscarded = errors.New("remote/file: staged write discarded after a failed write")

	// ErrNotSeekable indicates a backend whose open file is not byte
	// addressable, so it cannot satisfy [File]. No backend in this package is
	// such a thing; the error exists so a future one says so plainly.
	ErrNotSeekable = errors.New("remote/file: open file is not seekable")

	// ErrHTTPStatus indicates an HTTP response astrogo cannot interpret: a
	// status with no standard error of its own, a redirect that leads nowhere, a
	// success that does not hold the file, as a 202 or a 204, or an answer to a
	// request for a part of a file that holds another part or does not say
	// which.
	//
	// The statuses that mean something specific are translated instead: 404
	// and 410 become fs.ErrNotExist, 401 and 403 become fs.ErrPermission, so a
	// caller uses errors.Is with the standard values rather than learning a
	// second vocabulary.
	//
	// Whichever of the three it matches, the error also carries the status, for
	// a caller that has to tell a server that is down from one that refuses.
	// It is read through an interface, as remote/api's HTTPError is, so one
	// check covers a file and an API call:
	//
	//	var status interface{ HTTPStatus() int }
	//	if errors.As(err, &status) && status.HTTPStatus() >= 500 {
	//		// The server failed. The object may well be there.
	//	}
	//
	// A request that got no answer has no status, and is a *url.Error.
	ErrHTTPStatus = errors.New("remote/file: unexpected HTTP status")
)

// Opener builds a filesystem from a parsed URL.
//
// The whole URL is handed over, query string included, because that is where
// scheme-specific connection detail lives — region, endpoint, path-style
// addressing — and keeping it in the URL is what lets astrogo reach a non-AWS
// S3 service with no astrogo configuration API and no AWS type in any
// signature.
type Opener func(u *url.URL) (fs.FS, error)

var (
	registryMu sync.RWMutex
	openers    = map[string]Opener{}
	opened     = map[string]fs.FS{}
)

// Register associates a URL scheme with an opener.
//
// Called from a backend package's init. Registering a scheme twice panics,
// because two backends answering for one scheme is a build-time mistake and the
// alternative is a program whose storage depends on import order.
//
// This is the whole of scheme dispatch. There is no switch on scheme anywhere
// in this package and no Backend interface beyond [fs.FS]: adding SFTP means
// adding a package that calls this, and editing nothing here.
func Register(scheme string, open Opener) {
	registryMu.Lock()
	defer registryMu.Unlock()

	if _, dup := openers[scheme]; dup {
		panic("remote/file: scheme " + scheme + " registered twice")
	}

	openers[scheme] = open
}

// Schemes returns every registered scheme, sorted.
//
// For diagnostics: an unregistered scheme is nearly always a missing blank
// import, and the fix is far more obvious when the error can list what IS
// registered.
func Schemes() []string {
	registryMu.RLock()
	defer registryMu.RUnlock()

	out := make([]string, 0, len(openers))
	for s := range openers {
		out = append(out, s)
	}

	sort.Strings(out)

	return out
}

// OpenFS resolves a URL to a filesystem.
//
// One filesystem is built per distinct URL and reused for the life of the
// process, which is what the cache and source handles want: an fs.FS here is a
// configuration value rather than a connection, safe to share, and rebuilding
// one per fetch would re-resolve credentials on every call.
//
// Per-call context does not go here — see [ContextFS]. The shared value is
// context-free by construction, and a caller binds its own with [WithContext]
// or [RequireContext], so one registered filesystem serves any number of
// concurrent callers with different deadlines.
//
// # Two portable query parameters
//
// Handled here rather than in each backend, so every scheme gets them and no
// backend has to remember:
//
//   - ?prefix=sub/dir/ scopes the filesystem to that subtree, reading through
//     fs.Sub and keeping the backend's writes and cancellation.
//   - ?key=exact/object.dat serves one object under whatever name the caller
//     asks for. It is the supported way to point an endpoint at a single file,
//     since a bare single-object URL leaves no room for a name. It is
//     read-only, and keeps cancellation so a download can go through it.
func OpenFS(rawURL string) (fs.FS, error) {
	registryMu.RLock()

	cached, hit := opened[rawURL]

	registryMu.RUnlock()

	if hit {
		return cached, nil
	}

	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("remote/file: %w", printable.Transport(err)) // it says "parse" itself
	}

	registryMu.RLock()

	open, known := openers[u.Scheme]

	registryMu.RUnlock()

	if !known {
		return nil, fmt.Errorf("remote/file: %q: %w (registered: %v)",
			u.Scheme, ErrNoScheme, Schemes())
	}

	fsys, err := open(u)
	if err != nil {
		return nil, fmt.Errorf("remote/file: open %s: %w", redact(u), err)
	}

	if fsys, err = applyQueryWrappers(u, fsys); err != nil {
		return nil, err
	}

	registryMu.Lock()

	// Another goroutine may have won the race; keep whichever is already
	// there so every caller of one URL gets one value.
	if existing, dup := opened[rawURL]; dup {
		fsys = existing
	} else {
		opened[rawURL] = fsys
	}

	registryMu.Unlock()

	return fsys, nil
}

// applyQueryWrappers implements ?prefix= and ?key=, each keeping the
// capabilities of the filesystem it wraps; see wrappers.go.
func applyQueryWrappers(u *url.URL, fsys fs.FS) (fs.FS, error) {
	q := u.Query()

	if prefix := q.Get("prefix"); prefix != "" {
		// fs.Sub wants a valid path: no leading or trailing slash, no dot
		// elements. Trimming the trailing slash is the one accommodation,
		// because writing a prefix with one is the natural thing to do.
		scoped, err := scopePrefix(fsys, trimSlashes(prefix))
		if err != nil {
			return nil, err
		}

		if had, has := capabilities(fsys), capabilities(scoped); has != had {
			return nil, fmt.Errorf("%w: ?prefix= over %T keeps %v of %v", errCapabilitiesLost, fsys, has, had)
		}

		fsys = scoped
	}

	if key := q.Get("key"); key != "" {
		single := newSingleObject(fsys, trimSlashes(key))

		// Writes are dropped on purpose (see singleObject); cancellation is not.
		if had, has := capabilities(fsys)&capContext, capabilities(single); has != had {
			return nil, fmt.Errorf("%w: ?key= over %T keeps %v of %v", errCapabilitiesLost, fsys, has, had)
		}

		fsys = single
	}

	return fsys, nil
}

func trimSlashes(s string) string {
	for len(s) > 0 && s[0] == '/' {
		s = s[1:]
	}

	for len(s) > 0 && s[len(s)-1] == '/' {
		s = s[:len(s)-1]
	}

	return s
}

// redact removes userinfo from a URL before it reaches an error message.
//
// sftp:// URLs carry credentials, and an error string ends up in logs, issue
// reports and CI output. url.URL.Redacted replaces only the password; the
// username is worth keeping since it is diagnostic, which is why this is
// Redacted rather than something stricter.
func redact(u *url.URL) string { return u.Redacted() }
