// Package printable writes a URL, and net/http's error about one, as an error
// text may show them.
//
// A URL can hold a credential in its user info or its query: a mirror behind a
// password, or the signature of a download redirected to an object store. An
// error text ends up in logs, issue reports and CI output, where nobody looks
// for a secret.
//
// It is a package of its own because remote, remote/file and internal/testutil
// all print URLs, and testutil may not import remote.
package printable

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// malformed stands for a URL that does not parse. No part of it is shown,
// since nothing says which part is the credential.
const malformed = "(a malformed URL)"

// errNotShown ends an error whose cause goes on to quote a URL.
var errNotShown = errors.New("what follows quotes a URL, and is not shown")

// URL is raw without its user info, its query and its fragment.
func URL(raw string) string {
	u, err := url.Parse(raw)

	// "https:user:password@host" parses, as an opaque URL: one with its
	// slashes forgotten, whose user info is nowhere in particular.
	if err != nil || strings.Contains(u.Opaque, "@") {
		return malformed
	}

	u.User, u.RawQuery, u.ForceQuery, u.Fragment, u.RawFragment = nil, "", false, "", ""

	return u.String()
}

// Transport is err, a *[url.Error], with its URL as [URL] writes it. After a
// redirect that is the last URL asked, so a download's signed one. It stays a
// *url.Error, which tells a request that got no answer from one that did, and
// it keeps its cause, by which a timeout or a refused connection is
// recognized. An error of any other kind is returned as it is.
//
// A cause can quote a URL as well. net/http quotes a redirect's Location that
// does not parse, or the header line it came in, and [url.Parse] a part of
// what it was given. Such a cause is cut off where the quotation starts.
func Transport(err error) error {
	failed, ok := errors.AsType[*url.Error](err)
	if !ok {
		return err
	}

	return &url.Error{Op: failed.Op, URL: URL(failed.URL), Err: withoutURL(failed.Op, failed.Err)}
}

// withoutURL is cause, the reason a *[url.Error] for op gives, or as much of
// its text as quotes no URL.
func withoutURL(op string, cause error) error {
	text := cause.Error()
	said, _, quotes := strings.Cut(text, `"`)

	// A query starts with "?" and user info ends with "@", so a text with
	// neither shows neither. What url.Parse quotes is the exception: the port
	// it finds invalid can be the start of a password with a "/" in it.
	if !strings.ContainsAny(text, "?@") && (op != "parse" || !quotes) {
		return cause
	}

	said = strings.TrimRight(said, ": ")
	if said == "" || strings.ContainsAny(said, "?@") {
		return errNotShown
	}

	return fmt.Errorf("%s: %w", said, errNotShown)
}
