package remote

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/TuSKan/astrogo/internal/printable"
	"github.com/TuSKan/astrogo/logging"
	"github.com/TuSKan/astrogo/remote/file"
)

// readConfig carries per-GetFile options.
type readConfig struct {
	cacheName string
	validate  func(io.Reader) error
	read      func(fsys FS, key string) error
	timeout   time.Duration
	progress  func(downloaded, total int64)

	// noFallback is [WithoutCacheFallback].
	noFallback bool

	// fromStart leaves the partial of an earlier download unused. It is no
	// caller's to set: it is for the attempt that has to give a copy nothing
	// here had a part in.
	fromStart bool

	// hearing is what the call has heard from its hosts, and no caller's to set
	// either.
	hearing *hearing
}

// ReadOption customizes a single GetFile call.
type ReadOption func(*readConfig)

// WithCacheName sets the cache key when it differs from the source name —
// IERS serves finals2000A.all, which time caches as finals2000A.data.
func WithCacheName(key string) ReadOption {
	return func(c *readConfig) { c.cacheName = key }
}

// WithValidate runs f over the freshly downloaded bytes before they are
// promoted into the cache, so a corrupt fetch is never cached and never
// reused. f is not called for a cache hit. It reads a stream, not a
// buffer: a multi-GB kernel must not have to fit in memory to be checked.
//
// The source version f refused is not downloaded again by this client while
// the source still serves it: GetFile fails with [ErrRejectedSource] after
// asking the source only for its metadata. See [WithRead] for why the record
// lasts as long as the client and no longer. A download that went on from what
// an earlier one had left is first made once more from its start, since what
// was left may be what f refuses. Another host that has the file
// ([Endpoint.Mirrors]) is asked for its copy in the same call.
//
// A download that has the hash on record ([Endpoint.SHA256]) is that file,
// whatever parts or source it came from: refused, it is neither fetched once more
// nor asked for again by this client.
func WithValidate(f func(io.Reader) error) ReadOption {
	return func(c *readConfig) { c.validate = f }
}

// WithRead hands the copy GetFile found or fetched to read before GetFile
// returns, and takes an error from read to mean the copy is unusable. read is
// the caller's own use of the file, usually its parser; whatever it builds, it
// keeps by closing over a variable. GetFile returns read's error, wrapped
// only when GetFile has more to say.
//
// A copy that read refuses is never left in the cache, where every later call
// would be handed it again. What happens next depends on where it came from:
//
//   - A copy that was already cached may have been damaged where it sits, or
//     left by something other than GetFile. It is removed and fetched once
//     more in the same call, so a corrupt cache heals without the caller
//     noticing. So is a copy of which only the rest was downloaded, after an
//     earlier download was cut off.
//   - A copy this call downloaded is what the source serves. It is removed,
//     and its source version (the ETag its source reported) is recorded:
//     until the source serves a different version, GetFile fails with
//     [ErrRejectedSource] after asking only for metadata, instead of
//     downloading the same bytes to fail the same way. One download per
//     source version, not one per call, which for a gigabyte archive is the
//     difference that matters. Another host that has the file
//     ([Endpoint.Mirrors]) is asked for its copy in the same call.
//   - A download that would replace a copy already cached, a Mutable
//     source's update, is read before it replaces that copy, so a refusal
//     leaves the cached copy and its recorded ETag as they were, and an
//     offline call is still served it. Such an update is read twice
//     when it is accepted: staged, and then where GetFile returns it. So is a
//     download without a hash on record while another host is left to be asked.
//
// The record is this client's and is never written to the cache. A rejection
// is the judgment of the code that made it, and a cached one would outlive
// that code: an astrogo release that learns a source's new format would still
// be refused the file. A new process, or a new client, fetches again.
//
// A source that reports no validator at all cannot be recognized again, so
// such a version is fetched again on every call that rejects it. A read that
// fails because ctx ended says nothing about the copy, which is kept. One that
// fails because the cache could not open or read the copy says nothing about the
// source: the copy is removed, and its version is not recorded.
//
// A download that has the hash on record ([Endpoint.SHA256]) is that file,
// whatever parts or source it came from: refused, it is neither fetched once more
// nor asked for again by this client.
func WithRead(read func(fsys FS, key string) error) ReadOption {
	return func(c *readConfig) { c.read = read }
}

// WithDownloadTimeout overrides Endpoint.DownloadTimeout for one call.
func WithDownloadTimeout(d time.Duration) ReadOption {
	return func(c *readConfig) { c.timeout = d }
}

// WithoutCacheFallback has GetFile return a Mutable endpoint's cached copy
// only when the source confirms it is current. Without it, a cached copy is
// served unconfirmed when the source cannot be asked: offline, under a
// download policy that refuses, or when the source gives no usable answer.
// With it, each of those fails with its own reason. It is for a caller that
// reads the cache itself and has to know whether a copy came from the source.
// An immutable endpoint's cached copy is current by definition and is served
// either way.
func WithoutCacheFallback() ReadOption {
	return func(c *readConfig) { c.noFallback = true }
}

// WithProgress registers a callback invoked as a download progresses, with
// the bytes of the file there so far and the total (0 if unknown). A download
// that goes on from what an earlier one had left counts from there, and one
// that has to start over from zero. Never called for a cache hit.
func WithProgress(f func(downloaded, total int64)) ReadOption {
	return func(c *readConfig) { c.progress = f }
}

// GetFile ensures endpoint id's object named name is present and current
// in the cache, returning the cache [FS] and the key within it. The caller
// reads it however it needs — [Open], fs.ReadFile, or anything else written
// against fs.FS.
//
// An immutable endpoint's cache entry is reused on existence alone; a
// Mutable one is revalidated against the source's current ETag first. A
// miss downloads, which asks the download policy (ErrDownloadDenied when it
// refuses), is logged, and is serialized against other processes doing the
// same.
//
// In offline mode ([SetOffline]) a cached entry is served without contacting
// the source, Mutable or not, and only a miss fails, with ErrOffline. So is a
// Mutable entry whose source cannot be asked whether it is current: one that
// gives no answer within the endpoint's download timeout, or answers with an
// error. That source is asked once, under that timeout, and [WithoutCacheFallback]
// turns these fallbacks off: one that fails is then asked again, as below.
//
// A source that is busy or fails, or cuts the download off, is asked again as an
// API is: under the client's [RetryPolicy], and by default up to three times. The
// download has the endpoint's download timeout for all its attempts and the waits
// between them, and so has the question whether a cached copy is current. The
// error of a source that failed to the end matches [ErrRetriable]. One that gives
// its first request no answer is asked once, whatever the policy says, and the
// error is [ErrUnreachable].
//
// A file that other hosts have too ([Endpoint.Mirrors]) is asked of each of them
// before any is asked again, whatever the one before said or sent. When none gives
// it, the error holds what each said, and one that has no such file makes it match
// fs.ErrNotExist only when all of them say so. An error of the download policy or of
// the cache may come alone, and so may that of a check of the caller's on the last
// copy there was, or on a file whose hash is on record.
//
// A download that is cut off keeps what arrived, and the next attempt, of this
// call or of a later one, asks only for the rest, when the source proves that it
// still serves the same bytes; [file.ResumeTag] says what proves it. A file whose
// hash is on record needs no such proof, since the whole is checked: it goes on
// from what any of its hosts left.
//
// A file that changes while it is downloaded fails the call, or has it start
// over, when the source shows the change by its ETag, its Last-Modified or its
// size. A source that gives none of them, or the same ones for two versions,
// cannot be held to one: [WithValidate] can check what is in the copy.
//
// A download of a file whose hash is on record ([Endpoint.SHA256]) is cached only
// when it has that hash. Any other fails with [ErrDownloadFailed], and until its
// source serves another version with [ErrRejectedSource], unless the source gives
// neither an ETag nor a Last-Modified to know a version by.
func GetFile(ctx context.Context, id EndpointID, name string, opts ...ReadOption) (fsys FS, key string, err error) {
	return Default().GetFile(ctx, id, name, opts...)
}

// GetFile ensures endpoint id's object named name is present and current in
// this client's cache, returning that cache [FS] and the key within it. See
// the package-level [GetFile]; the download policy, offline and URL decisions
// it makes are this client's, and the cache it fills is this client's.
func (c *Client) GetFile(ctx context.Context, id EndpointID, name string, opts ...ReadOption) (fsys FS, key string, err error) {
	cfg := readConfig{hearing: c.hearing(ctx)}
	for _, opt := range opts {
		opt(&cfg)
	}

	fsys, key, got, err := c.getFile(ctx, id, name, cfg)
	if err != nil || cfg.read == nil {
		return fsys, key, err
	}

	return c.readCopy(ctx, id, name, cfg, fsys, key, got)
}

// fetched describes what one getFile call downloaded.
type fetched struct {
	// whole is that it downloaded all of the copy it returns, or a copy with the
	// hash on record. It did not when the copy was cached, nor when it went on
	// from the partial of a download that was cut off: either may have been
	// damaged where it sat, so what is wrong with the copy is not known to be
	// wrong with the source.
	whole bool
	// version is the source's, of a copy at least part of which was downloaded.
	version sourceVersion
	// stored is that the copy is in the cache, though its version may not be.
	stored bool
}

// readCopy hands the copy getFile returned to cfg.read, and deals with one that
// read refuses as [WithRead] documents: a copy that was already cached, in whole
// or in part, is removed and fetched once more, and a copy just downloaded is
// removed and its source version rejected.
func (c *Client) readCopy(ctx context.Context, id EndpointID, name string, cfg readConfig,
	fsys FS, key string, got fetched,
) (FS, string, error) {
	for healing := false; ; healing = true {
		readErr := cfg.read(fsys, key)

		switch {
		case readErr == nil:
			return fsys, key, nil
		case ctx.Err() != nil:
			return nil, "", readErr
		}

		if err := c.discard(ctx, fsys, key, got, readErr); err != nil {
			return nil, "", errors.Join(readErr, err)
		}

		// A copy this call downloaded is what the source serves, and one
		// fetched to heal has had its chance: there is nothing fresher.
		if got.whole || healing {
			return nil, "", readErr
		}

		// Not from a partial either, which was here as the refused copy was.
		cfg.fromStart = true

		var err error
		if fsys, key, got, err = c.getFile(ctx, id, name, cfg); err != nil {
			return nil, "", fmt.Errorf("%w; fetching a fresh copy: %w", readErr, err)
		}
	}
}

// discard removes a copy cfg.read refused, with the source ETag recorded beside
// it, first rejecting its source version when this call is the one that
// downloaded it.
func (c *Client) discard(ctx context.Context, fsys FS, key string, got fetched, readErr error) error {
	if got.whole {
		c.reject(key, got.version, readErr)
	}

	if err := file.Remove(ctx, fsys, key); err != nil {
		//nolint:wrapcheck // pure delegation to remote/file, internal to this package; its errors are already prefixed
		return err
	}

	// Only a Mutable endpoint's copy has one. Its failure is ignored: alone,
	// the sidecar is inert, since unchanged() reads it only beside a cached
	// object, and the next copy fetched overwrites it.
	_ = file.Remove(ctx, fsys, key+file.SourceETagSuffix)

	return nil
}

// getFile is GetFile without cfg.read: it finds the object in the cache or
// fetches it, and reports which.
func (c *Client) getFile(ctx context.Context, id EndpointID, name string, cfg readConfig) (fsys FS, key string, got fetched, err error) {
	ep, ok := c.Lookup(id)
	if !ok {
		return nil, "", fetched{}, fmt.Errorf("%w: %q", ErrUnknownEndpoint, id)
	}

	// URL is the offline/Disable gate. A disabled endpoint fails here,
	// before any cache directory is resolved or lock taken, and the source
	// below is never opened for a URL the caller may not reach.
	//
	// Offline mode alone waits for the cache to be looked at. It forbids
	// contacting the source, not reading what is already here: the
	// air-gapped deployment the README documents pre-seeds the cache and
	// then goes offline, and until #633 every pre-seeded kernel was refused
	// with ErrOffline.
	_, gateErr := c.URL(id)

	offline := errors.Is(gateErr, ErrOffline) && ep.Enabled
	if gateErr != nil && !offline {
		return nil, "", fetched{}, gateErr
	}

	if !ep.Kind.cacheable() {
		return nil, "", fetched{}, fmt.Errorf("%w: %q", ErrNotFileEndpoint, id)
	}

	cacheName := cfg.cacheName
	if cacheName == "" {
		cacheName = name
	}

	if cacheName == "" {
		return nil, "", fetched{}, fmt.Errorf("%w: endpoint %q", ErrCacheNameRequired, id)
	}

	cacheFS, prefix, err := c.CacheDir(ctx, id)
	if err != nil {
		return nil, "", fetched{}, err
	}

	cacheKey := prefix + cacheName

	// An immutable endpoint's cache hit is answered before the source is
	// ever resolved, so a fully-cached kernel stays readable even when its
	// source is unreachable — no network, no credentials, no driver.
	// Offline, a Mutable endpoint's cached object is served too: it cannot
	// be revalidated without the source, and offline mode is the caller
	// saying there is none to ask. Unless the caller wants only a copy the
	// source confirmed (WithoutCacheFallback).
	if !ep.Mutable || (offline && !cfg.noFallback) {
		if exists, existsErr := file.Exists(ctx, cacheFS, cacheKey); existsErr == nil && exists {
			return cacheFS, cacheKey, fetched{}, nil
		}
	}

	if offline {
		return nil, "", fetched{}, gateErr
	}

	// The download policy first, before any request, through CheckDownload.
	//
	// A caller whose policy refuses can only be given what is already here.
	// Asking a mutable source whether its cached copy is current gives such
	// a caller nothing it could act on: a request its policy refused and,
	// against a source that does not answer, the whole of the endpoint's
	// timeout. The lazy EOP load sat out 17 s of it with every uncovered
	// lookup in the process queued behind it, to be handed the bulletin its
	// own cached read had just found (#964). So it is served what is cached,
	// as offline mode serves it, and refused only when nothing is.
	//
	// Refused before the source is even opened, so the error is the policy's
	// whether or not the source is reachable, the actionable blocker from
	// the caller's side. And before the lock, which another process can hold
	// for as long as its download takes, or a crashed one until the lock goes
	// stale after half an hour, all of it to be refused at the end (#424).
	// transfer asks again, about the size the source reports, when it is
	// another one.
	if err := c.CheckDownload(id, name, ep.ApproxSize); err != nil {
		if !cfg.noFallback {
			if exists, existsErr := file.Exists(ctx, cacheFS, cacheKey); existsErr == nil && exists {
				return cacheFS, cacheKey, fetched{}, nil
			}
		}

		return nil, "", fetched{}, err
	}

	// The endpoint's own host is the first, and the only one that knows whether the
	// copy of a Mutable file is current: such an endpoint has no mirrors.
	from := sourcesOf(ep, name)
	own := from[0]

	srcFS, err := openSource(ctx, id, own)
	if err != nil {
		return nil, "", fetched{}, err
	}

	timeout := cmp.Or(cfg.timeout, ep.DownloadTimeout, DefaultDownloadTimeout)

	// Whether what is cached is current, which the source is asked of a Mutable
	// copy: once, or again while it fails.
	//
	// Every question to the source is asked under the timeout the download it
	// may lead to has. Only the download used to be, and a source that drops
	// packets cost a lookup four connect timeouts, three of them outside the
	// endpoint's download timeout (#1279).
	probe := func(again bool) (fresh bool, err error) {
		call, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()

		heard := func(err error) error { return cfg.hearing.from(own.host(), err, false) }

		if !again {
			return freshInCache(call, ep, srcFS, cacheFS, name, cacheKey, heard)
		}

		err = c.ask(ctx, call, id, []source{own}, cfg.hearing, func(context.Context, question) (err error) {
			fresh, err = freshInCache(call, ep, srcFS, cacheFS, name, cacheKey, heard)
			if errors.Is(err, errSourceUnasked) {
				return &sourceError{error: err}
			}

			return err
		})

		return fresh, err
	}

	// A host that gave no answer is not asked again inside the client's
	// cooldown, for a file as for an API call: one outage costs a program one
	// timeout, not one per file. OpenNGC's two CSVs waited one out each.
	if silent := c.silence(from); silent != nil {
		if !cfg.noFallback {
			if exists, existsErr := file.Exists(ctx, cacheFS, cacheKey); existsErr == nil && exists {
				return cacheFS, cacheKey, fetched{}, nil
			}
		}

		return nil, "", fetched{}, fmt.Errorf("%w: %s: %w", ErrDownloadFailed, name, silent)
	}

	// A caller that has the copy to fall back on is not worth a second question,
	// nor the wait before it. To one that has not, this is the answer it came for.
	fresh, freshErr := probe(cfg.noFallback)

	switch {
	case freshErr == nil && fresh:
		return cacheFS, cacheKey, fetched{}, nil
	case errors.Is(freshErr, errSourceUnasked):
		// A source that could not be asked whether the cached copy is current
		// has not said it is stale. The copy is served as offline mode and a
		// refusing policy serve it, and the source is not asked again: one that
		// did not answer this question will not answer the download's. A
		// cached OpenNGC catalog was refused on a machine with no network,
		// and a stale IERS bulletin cost the lazy load 84 s (#1279).
		if cfg.noFallback || ctx.Err() != nil {
			return nil, "", fetched{}, fmt.Errorf("%w: %w", ErrDownloadFailed, freshErr)
		}

		return cacheFS, cacheKey, fetched{}, nil
	}

	// The lock spans the "still missing? then download" decision, not just
	// the transfer: without it two callers both observe the miss and both
	// write. go test runs each package as its own process and several
	// share one JPL kernel, so this is a cross-process race that no
	// in-process mutex can fix.
	// Every holder of this lock downloads under the same timeout, so one older
	// than twice it is not downloading: it crashed, and its lock is stolen
	// rather than waited out — for the IERS bulletin's 30 s, after a minute
	// instead of half an hour, the lazy EOP load's mutex held the while (#445).
	release, err := file.AcquireLock(ctx, cacheFS, cacheKey, 2*timeout)
	if err != nil {
		//nolint:wrapcheck // pure delegation to remote/file, internal to this package; its errors are already prefixed
		return nil, "", fetched{}, err
	}

	defer release()

	// Whoever held the lock before us may have filled the entry already. A copy
	// stored since this call began is one to fall back on, as above: a call made a
	// moment later would be served it.
	nowFresh, nowErr := probe(false)
	stored := errors.Is(freshErr, errNotCached) && errors.Is(nowErr, errSourceUnasked)

	if nowErr == nil && nowFresh || stored && !cfg.noFallback && ctx.Err() == nil {
		return cacheFS, cacheKey, fetched{}, nil
	}

	// Or have found that the host gives no answer, which each caller in the queue
	// would wait for in turn.
	if silent := c.silence(from); silent != nil {
		return nil, "", fetched{}, fmt.Errorf("%w: %s: %w", ErrDownloadFailed, name, silent)
	}

	got, err = c.fetchInto(ctx, id, ep, from, srcFS, cacheFS, name, cacheKey, timeout, cfg)
	if err != nil {
		// A failed fetch is not the same as a missing file. Before failing,
		// this asks the question the caller asked once more: is the object
		// there and current. It costs one Stat on a path that is already
		// failing, re-runs the freshness check the cache hit above uses, and
		// swallows nothing, so a fetch that failed for any other reason still
		// finds nothing and still fails.
		//
		// It was added when two processes could both download one key and the
		// loser's staging rename failed while the winner's completed (#241).
		// The exclusive lock and the pid-named staging file have closed that
		// race; the check stays because it is the right question, not a
		// workaround.
		//
		// Whether a Mutable copy is current, only its source can say. It was asked
		// about the one here under the lock, where nobody but this call can have
		// replaced it since. So it is asked only of a copy that this call has stored,
		// without the version to go beside it.
		if !ep.Mutable || got.stored {
			if fresh, freshErr := probe(false); freshErr == nil && fresh {
				return cacheFS, cacheKey, fetched{}, nil
			}
		}

		// The endpoint rather than the file, which every error fetchInto
		// returns already names.
		return nil, "", fetched{}, fmt.Errorf("remote: fetch from %s: %w", id, err)
	}

	return cacheFS, cacheKey, got, nil
}

// openSource is the filesystem at s, of endpoint id, bound to ctx. Its error names
// the endpoint too, because a URL set with [SetURL] that does not parse is not
// shown.
func openSource(ctx context.Context, id EndpointID, s source) (FS, error) {
	fsys, err := OpenFS(ctx, s.base)
	if err != nil {
		return nil, fmt.Errorf("remote: open the source of %s at %s: %w", id, printable.URL(s.base), err)
	}

	return fsys, nil
}

// Exists reports whether endpoint id currently serves an object at name.
// It is a metadata-only probe that transfers no body and so never asks the
// download policy — a caller may use it to discover what is available before
// deciding whether to download it.
//
// A missing object is (false, nil): the source answered and it is not
// there. Any other failure returns an error, so "missing" is never
// confused with "could not tell". A source that is busy or fails is asked again
// as [GetFile] asks it, within the endpoint's download timeout. Of a file that has
// [Endpoint.Mirrors], one host that has it is enough, and it is missing when none
// has.
func Exists(ctx context.Context, id EndpointID, name string) (bool, error) {
	return Default().Exists(ctx, id, name)
}

// Exists reports whether endpoint id currently serves an object at name, as
// this client may see it. See the package-level [Exists].
func (c *Client) Exists(ctx context.Context, id EndpointID, name string) (bool, error) {
	ep, ok := c.Lookup(id)
	if !ok {
		return false, fmt.Errorf("%w: %q", ErrUnknownEndpoint, id)
	}

	if _, err := c.URL(id); err != nil {
		return false, err
	}

	call, cancel := context.WithTimeout(ctx, cmp.Or(ep.DownloadTimeout, DefaultDownloadTimeout))
	defer cancel()

	from, missing := sourcesOf(ep, name), 0

	err := c.ask(ctx, call, id, from, c.hearing(ctx), func(ctx context.Context, q question) error {
		src, err := openSource(ctx, id, q.source)
		if err != nil {
			return &sourceError{error: err, final: true}
		}

		over := q.waiting()
		exists, err := file.Exists(ctx, src, q.name)

		over()

		switch err = q.heard(ctx, err); {
		case err != nil:
			return &sourceError{error: err}
		case !exists:
			missing++

			return &sourceError{error: fs.ErrNotExist, final: true}
		default:
			return nil
		}
	})

	// Said by every source, not read from the error: that of one that cannot be
	// opened, a directory that is not there, can match fs.ErrNotExist too.
	if missing == len(from) {
		return false, nil
	}

	return err == nil, err
}

// errNotCached is a freshness check that found no copy to ask about.
var errNotCached = errors.New("remote: not in the cache")

// freshInCache reports whether cacheKey already holds current content for
// ep+name, so GetFile can skip the transfer entirely. With no copy at all the
// error is [errNotCached]. A Mutable copy whose source could not be asked is not
// fresh, and the error wraps [errSourceUnasked]. heard is told how the question
// ended.
func freshInCache(ctx context.Context, ep Endpoint, srcFS, cacheFS FS, name, cacheKey string,
	heard func(error) error,
) (bool, error) {
	exists, err := file.Exists(ctx, cacheFS, cacheKey)
	if err != nil {
		return false, fmt.Errorf("remote: check cache %s: %w", cacheKey, err)
	}

	if !exists {
		return false, errNotCached
	}

	if !ep.Mutable {
		return true, nil
	}

	return unchanged(ctx, srcFS, cacheFS, name, cacheKey, heard)
}

// errSourceUnasked is a Mutable copy's freshness check that got no usable
// answer from the source: no answer within the timeout, or an error status.
var errSourceUnasked = errors.New("remote: the source could not be asked whether the cached copy is current")

// unchanged compares the source ETag recorded beside the cached object at
// fetch time against the source's current one. A source that no longer has
// the object has answered, and the copy is not current. One that could not be
// asked at all is reported as [errSourceUnasked], which is not the same: it
// has not said the copy is stale.
//
// The recorded ETag is deliberately not the cached object's own. A local
// copy's identity, its modification time and size, has nothing to do with the
// source's ETag, so comparing the two would never match and every reuse check
// would degrade into a full re-download. [io/fs.FileInfo] has no ETag field in
// any case: what is compared is what the source said, written down when the
// object was fetched. See file.SourceETagSuffix for where it is written down.
//
// When neither side offers an ETag the fallback is size equality. That is
// weaker and is meant to be: it is the difference between re-downloading the
// IERS bulletin every process start and re-downloading it when it actually
// grows, and an endpoint whose content changes without changing size is one
// astrogo would need a checksum for regardless.
func unchanged(ctx context.Context, srcFS, cacheFS FS, name, cacheKey string, heard func(error) error) (bool, error) {
	want, err := fs.Stat(cacheFS, cacheKey)
	if err != nil {
		return false, nil //nolint:nilerr // a cached copy that cannot be stated is not current, and is fetched again
	}

	// Read first: once the source has used up the time there is, the cache refuses.
	recorded := file.RecordedETag(ctx, cacheFS, cacheKey)

	got, err := fs.Stat(file.WithContext(ctx, srcFS), name)
	if err = heard(err); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}

	if err != nil {
		return false, fmt.Errorf("%w: %w", errSourceUnasked, err)
	}

	// A source that gives no size is asked for a byte, to learn it from that answer,
	// and one that then says nothing has not told it. Nor does a tag that is made of
	// the size, for want of the source's own, then say that the copy is another one.
	current := file.ETag(got)
	untold := ctx.Err() != nil && current == file.ETag(untagged{got})

	if recorded != "" && current != "" {
		if same := sameVersion(recorded, current); same || !untold {
			return same, nil
		}
	}

	if err := ctx.Err(); err != nil {
		return false, fmt.Errorf("%w: %w", errSourceUnasked, err)
	}

	return want.Size() > 0 && want.Size() == got.Size(), nil
}

// sameVersion compares two of a source's [file.ETag] as weak ones, which is what
// HTTP asks of a cache's check. The one on record came with the file and the
// current one with its metadata, and a server can write W/"x" in one and "x" in
// the other.
func sameVersion(a, b string) bool {
	return strings.TrimPrefix(a, `W/"`) == strings.TrimPrefix(b, `W/"`)
}

// fetchInto downloads ep's file name into cacheFS/cacheKey, from the first of the
// sources in from that gives it. own is the filesystem of the first one, which is
// open already. It owns all policy — the download policy, timeout, retries,
// progress, resume, validation — for every backend uniformly; a filesystem only
// moves bytes. Its caller has asked the download policy about the endpoint's
// registered size, and transfer asks it about the size the source reports, when it
// is another one.
func (c *Client) fetchInto(caller context.Context, id EndpointID, ep Endpoint, from []source, own, cacheFS FS,
	name, cacheKey string, timeout time.Duration, cfg readConfig,
) (fetched, error) {
	ctx, cancel := context.WithTimeout(caller, timeout)
	defer cancel()

	// The file on record, which this client has read and refused: no source has
	// a better one, so none is asked.
	if sum := ep.SHA256[name]; sum != "" {
		if err := c.notRejected(name, cacheKey, recordedVersion(sum)); err != nil {
			return fetched{}, err
		}
	}

	var (
		got   fetched
		sofar = progressOf{allowed: []int64{ep.ApproxSize}}
	)

	err := c.ask(caller, ctx, id, from, cfg.hearing, func(asking context.Context, q question) (err error) {
		src := own
		if q.mirror {
			if src, err = openSource(asking, id, q.source); err != nil {
				return &sourceError{error: fmt.Errorf("%w: %w", ErrDownloadFailed, err), final: true}
			}
		}

		// A Downloadable endpoint's backend must be cancellable, because a
		// multi-gigabyte fetch a caller cannot abandon is a defect rather than an
		// inconvenience. This is the check the storage plan requires, and it fails
		// here — before any byte moves — rather than at ctrl-C.
		if src, err = file.RequireContext(asking, src); err != nil {
			return &sourceError{error: fmt.Errorf("%w: %s: %w", ErrDownloadFailed, name, err), final: true}
		}

		got, err = c.transfer(ctx, asking, id, ep, q, src, cacheFS, name, cacheKey, cfg, &sofar)

		// All that failed is the partial, so the file is fetched from its start,
		// which is what would have happened without one.
		if errors.Is(err, errPartialUnusable) {
			cfg.fromStart = true
			got, err = c.transfer(ctx, asking, id, ep, q, src, cacheFS, name, cacheKey, cfg, &sofar)
		}

		// The partial that was here is gone once this call has one of its own,
		// which the next attempt may go on from.
		if sofar.began {
			cfg.fromStart = false
		}

		return err
	})

	// A host that was not asked, for having given no answer a while ago or because the
	// call was over, has an error that says nothing of this file.
	if (errors.Is(err, ErrUnreachable) || errors.Is(err, errNotAsked)) && !errors.Is(err, ErrDownloadFailed) {
		err = fmt.Errorf("%w: %s: %w", ErrDownloadFailed, name, err)
	}

	return got, err
}

// progressOf is what the attempts of one download have done, so that the next one
// does not repeat it.
type progressOf struct {
	// allowed is the sizes that the download policy has allowed. It is asked about
	// another one only: it may be a question to whoever is at the keyboard.
	allowed []int64
	// logged is that the log says of the download.
	logged bool
	// began is that a partial in the cache is this download's own.
	began bool
}

// allow asks the download policy about size, which is what s says of the file,
// unless it has allowed that already. Its answer can come when the time for the download is over, which is no fault of the
// source or of the cache, and would be put down to one of them later.
func (p *progressOf) allow(ctx context.Context, c *Client, id EndpointID, s source, name string, size int64) error {
	if slices.Contains(p.allowed, size) {
		return nil
	}

	if err := c.checkDownload(id, s.base, name, size); err != nil {
		return err
	}

	p.allowed = append(p.allowed, size)

	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%w: %s: the call was over before the download policy had answered: %w", ErrDownloadFailed, name, err)
	}

	return nil
}

// errPartialUnusable is a download that went on from the partial of an earlier
// one, which turned out not to fit the source.
var errPartialUnusable = errors.New("remote: the partial download does not fit the source")

// errSourceChanged is a source that was written to while it was copied.
var errSourceChanged = errors.New("remote: the source changed while it was copied")

// errWrongLength is a complete download that is not as long as the source said
// the file is.
var errWrongLength = errors.New("remote: the download is not as long as the file")

// errWrongHash is a complete download that is not the file on record, whose
// SHA-256 [Endpoint.SHA256] holds.
var errWrongHash = errors.New("remote: the download is not the file on record")

// transfer is one attempt of [Client.fetchInto]'s, at the source q asks, from src,
// which is that source's filesystem, bound to asking. That ends when the source is
// left for another. The cache is used under ctx, the call's, which goes on. An error
// that is the source's is a [sourceError].
func (c *Client) transfer(ctx, asking context.Context, id EndpointID, ep Endpoint, q question, src, cacheFS FS,
	name, cacheKey string, cfg readConfig, sofar *progressOf,
) (fetched, error) {
	// Opened first, and everything about the file asked of the open one, so that
	// the version on record is the one whose bytes are read.
	over := q.waiting()
	f, err := src.Open(q.name)

	over()

	if err = q.heard(asking, err); err != nil {
		return fetched{}, &sourceError{error: fmt.Errorf("%w: %w", ErrDownloadFailed, err)}
	}

	defer func() { _ = f.Close() }()

	// The time ran out while the source was opened, which it can be without the
	// size it was asked for last. Said here, since the next thing to meet it is
	// the cache.
	if asking.Err() != nil {
		return fetched{}, &sourceError{error: fmt.Errorf("%w: %s: %w", ErrDownloadFailed, name, context.Cause(asking))}
	}

	info, err := f.Stat()
	if err != nil {
		return fetched{}, &sourceError{error: fmt.Errorf("%w: %w", ErrDownloadFailed, err)}
	}

	// What a copy of this version is on record as, and what a part of it is.
	version, tag := sourceVersion{q.base + q.name, file.ETag(info)}, partialTag(ep, name, q.source, file.ResumeTag(info))

	if err := c.notRejected(name, cacheKey, version); err != nil {
		return fetched{}, &sourceError{error: err, final: true}
	}

	if err := sofar.allow(ctx, c, id, q.source, name, info.Size()); err != nil {
		return fetched{}, err
	}

	// late is err, unless that is only the end of the time for the download: the
	// cache can be the first to meet it, and is not to blame for it. One that the
	// operating system refused, and that waited for it to give way until the time
	// ended, is.
	late := func(err error) error {
		_, refused := errors.AsType[syscall.Errno](err)
		if ended := ctx.Err(); ended != nil && errors.Is(err, ended) && !refused {
			return &sourceError{error: fmt.Errorf("%w: %s: %w", ErrDownloadFailed, name, ended)}
		}

		return err
	}

	var offset int64

	if !cfg.fromStart {
		if offset, err = file.ResumePoint(ctx, cacheFS, cacheKey, tag); err != nil {
			return fetched{}, late(fmt.Errorf("%w: %s: %w", ErrDownloadFailed, name, err))
		}
	}

	// At Warn, which the default logger shows: a download is a choice the
	// caller can see and refuse with SetPolicy, and a multi-gigabyte one
	// otherwise looks like a hang. A cache hit logs nothing.
	if !sofar.logged {
		sofar.logged = true

		logging.WarnContext(ctx, "downloading", "endpoint", id, "cache_key", cacheKey,
			"size", sizeLabel(info.Size()), "bytes", info.Size())
	}

	// Resuming means starting the body where the partial stopped. Seek rather
	// than a range parameter: every backend here returns a File, the HTTP one
	// turns a seek into a ranged GET, and the local one into a plain lseek
	// rather than a second open. A source that cannot is read from its start.
	if offset > 0 {
		if seeker, ok := f.(io.Seeker); !ok {
			offset = 0
		} else if _, err := seeker.Seek(offset, io.SeekStart); err != nil {
			return fetched{}, &sourceError{error: fmt.Errorf("%w: %s: %w", ErrDownloadFailed, name, err)}
		}
	}

	// Which version this is, its first bytes say. The metadata came before them,
	// and a source can change in between, or describe a file otherwise than it
	// serves it.
	source := &sourceReader{r: f, q: q}
	body, empty := begin(source)

	// The time ran out before the first byte came. Said here, since the cache would
	// refuse to be written to by then and be blamed for it.
	if source.err != nil && !source.gave && asking.Err() != nil {
		return fetched{}, &sourceError{error: fmt.Errorf("%w: %s: %w", ErrDownloadFailed, name, source.err)}
	}

	served, err := f.Stat()
	if err != nil {
		return fetched{}, &sourceError{error: fmt.Errorf("%w: %w", ErrDownloadFailed, err)}
	}

	servedTag := partialTag(ep, name, q.source, file.ResumeTag(served))
	if offset > 0 && (servedTag != tag || empty && served.Size() != offset) {
		return fetched{}, fmt.Errorf("%w: %s", errPartialUnusable, name)
	}

	// A source whose metadata always has another ETag than its file has a Mutable
	// one fetched by every call: for all it says, the copy is out of date.
	if now := versionOnRecord(info, served); now != version.etag {
		version.etag = now

		if err := c.notRejected(name, cacheKey, version); err != nil {
			return fetched{}, &sourceError{error: err, final: true}
		}
	}

	if err := sofar.allow(ctx, c, id, q.source, name, served.Size()); err != nil {
		return fetched{}, err
	}

	info, tag = served, servedTag

	if cfg.progress != nil {
		body = &progressReader{r: body, total: info.Size(), read: offset, onProgress: cfg.progress}
	}

	// What the staged download must pass before it is promoted over cacheKey,
	// besides having the length the source gave.
	//
	// The validator, always. And the caller's reader when a copy is cached
	// already: promoted first and read after, a download the reader refused had
	// replaced that copy by the time it was refused, and removing it left
	// nothing, so one bad answer from a source destroyed the copy that worked
	// (#1047). Read before promotion, a refusal leaves the cached copy and its
	// recorded ETag as they were, as a validator's always has. GetFile still
	// hands the copy it returns to the reader afterwards, so a reader sees the
	// key it is given, and only an update pays for the second read.
	//
	// So does a file that another host is left to be asked for, which it is when the
	// reader refuses this one's. Not one with a hash on record: with that hash it is
	// the same from every host, and the reader's refusal ends the call.
	sum := ep.SHA256[name]

	var checks []func(fs.FS, string) error

	if cfg.validate != nil {
		checks = append(checks, streamed(cfg.validate))
	}

	if cfg.read != nil {
		cached, err := file.Exists(ctx, cacheFS, cacheKey)
		if err == nil && cached || q.others && sum == "" {
			checks = append(checks, cfg.read)
		}
	}

	// Only a check's own refusal rejects the version. A transfer or a write
	// that failed says nothing about what the source serves.
	var refused error

	// The hash comes before the caller's checks, which are then of the file on
	// record: one that refuses it would refuse it from anywhere.
	onRecord := false

	check := func(fsys fs.FS, key string) error {
		// The file is open still, and its size may have been said since.
		now, err := f.Stat()
		if err != nil {
			return fmt.Errorf("stat the source: %w", err)
		}

		if !now.ModTime().Equal(info.ModTime()) {
			return errSourceChanged
		}

		if err := asLongAs(fsys, key, now.Size()); err != nil {
			return err
		}

		if sum != "" {
			if err := hasSum(fsys, key, sum); err != nil {
				if errors.Is(err, errWrongHash) {
					refused = err
				}

				return err
			}

			onRecord = true
		}

		for _, c := range checks {
			if refused = c(fsys, key); refused != nil {
				return refused
			}
		}

		return nil
	}

	err = file.StageAndPromote(ctx, cacheFS, cacheKey, body, offset, tag, check)
	sofar.began = sofar.began || source.gave

	// The host gave the whole of it, or a status, whatever another call heard from
	// it meanwhile. One that broke off can have been silent since.
	var status interface{ HTTPStatus() int }
	if source.err == nil || errors.As(source.err, &status) {
		_ = q.heard(asking, nil)
	}

	if err != nil {
		if offset > 0 && !onRecord {
			if left, leftErr := file.Exists(ctx, cacheFS, file.PartialKey(cacheKey)); leftErr == nil && !left {
				return fetched{}, fmt.Errorf("%w: %w", errPartialUnusable, err)
			}
		}

		// A caller's check that refused the copy is not a failed download: the
		// error is the check's own.
		if refused != nil {
			switch {
			case ctx.Err() != nil:
			case onRecord:
				c.reject(cacheKey, recordedVersion(sum), refused)
			case offset == 0:
				c.reject(cacheKey, version, refused)
			}

			err = namingFile(name, cfg, err)

			ended := ctx.Err()

			switch {
			case errors.Is(refused, errWrongHash):
				return fetched{}, &sourceError{error: fmt.Errorf("%w: %w", ErrDownloadFailed, err), final: true}
			case ended != nil && errors.Is(refused, ended): // the time ended while it read the copy
				return fetched{}, &sourceError{error: fmt.Errorf("%w: %w", ErrDownloadFailed, err)}
			case onRecord, cacheFailed(refused, cacheKey): // no host has a better one
				return fetched{}, err
			default:
				return fetched{}, &sourceError{error: err, final: true, refused: true}
			}
		}

		err = fmt.Errorf("%w: %w", ErrDownloadFailed, namingFile(name, cfg, err))

		switch {
		case source.err != nil:
			return fetched{}, &sourceError{error: err}
		case errors.Is(err, errSourceChanged), errors.Is(err, errWrongLength):
			return fetched{}, &sourceError{error: err, final: true}
		default:
			return fetched{}, late(err)
		}
	}

	got := fetched{whole: offset == 0 || onRecord, version: version, stored: true}
	if onRecord {
		got.version = recordedVersion(sum)
	}

	// A version GetFile could fetch is not one it rejected: rejection stops
	// the fetch above. Whatever this file was there that was rejected is gone.
	c.forgetRejection(cacheKey, version.url)

	// Only a Mutable endpoint keeps its ETag. unchanged() is the sole reader of
	// one, and it runs only for those — so an immutable kernel, which is the
	// multi-gigabyte case and the one a user is most likely to go looking at in
	// their cache directory, gets the object and nothing beside it.
	if !ep.Mutable {
		return got, nil
	}

	if err := file.WriteETag(ctx, cacheFS, cacheKey, version.etag); err != nil {
		return got, fmt.Errorf("%w: %w", ErrDownloadFailed, namingFile(name, cfg, err))
	}

	return got, nil
}

// partialTag is what a partial download of ep's file name, from s, is kept under:
// tag, its [file.ResumeTag], and the source it came from. That tag compares versions
// of one file, while an endpoint can have several hosts, [SetURL] can point it at
// another, and [WithCacheName] can have two files under one cache key. The source is
// there as a hash, since a URL can hold a credential. No tag stays none.
//
// A file whose hash is on record needs neither: whatever the parts came from, the
// whole is checked, so what one host left another can go on from.
func partialTag(ep Endpoint, name string, s source, tag string) string {
	if sum := ep.SHA256[name]; sum != "" {
		return "sha256:" + sum
	}

	if tag == "" {
		return ""
	}

	from := sha256.Sum256([]byte(s.base + "\x00" + s.name))

	return tag + " of " + hex.EncodeToString(from[:])
}

// versionOnRecord is the [file.ETag] to keep beside a copy of the file that was
// served, for the next call to compare with that of the source's metadata, which
// found is. Metadata without an ETag gives one made of the size and the time, and
// the file's own ETag would never match it.
func versionOnRecord(found, served fs.FileInfo) string {
	if made := file.ETag(untagged{served}); made != "" && file.ETag(found) == file.ETag(untagged{found}) {
		return made
	}

	return file.ETag(served)
}

// untagged is an object without the headers it came with.
type untagged struct{ fs.FileInfo }

func (untagged) Sys() any { return nil }

// notRejected refuses version v of name when this client has refused it before:
// the same bytes would fail the same way, so they are not fetched.
func (c *Client) notRejected(name, cacheKey string, v sourceVersion) error {
	r, rejected := c.rejection(cacheKey, v)
	if !rejected {
		return nil
	}

	return fmt.Errorf("%w: %s, at source version %s, failed: %s", ErrRejectedSource, name, v.etag, r.cause)
}

// begin reads the first bytes of r, which is when a source is asked for them,
// and returns all of r, its error included, and whether it ends there.
func begin(r io.Reader) (body io.Reader, empty bool) {
	var (
		first = make([]byte, 32<<10)
		n     int
		err   error
	)

	for n == 0 && err == nil {
		n, err = r.Read(first)
	}

	switch err {
	case nil:
		return io.MultiReader(bytes.NewReader(first[:n]), r), false
	case io.EOF:
		return bytes.NewReader(first[:n]), n == 0
	default:
		return io.MultiReader(bytes.NewReader(first[:n]), failedReader{err}), false
	}
}

// failedReader is a source that failed: it is not to be asked again, which has an
// HTTP one go on with whatever it serves by then.
type failedReader struct{ err error }

func (r failedReader) Read([]byte) (int, error) { return 0, r.err }

// asLongAs refuses the object at key unless it holds size bytes. A size of zero
// refuses nothing: a source that does not say how long the file is reports it.
func asLongAs(fsys fs.FS, key string, size int64) error {
	if size == 0 {
		return nil
	}

	info, err := fs.Stat(fsys, key)
	if err != nil {
		return fmt.Errorf("stat staging %s: %w", key, err)
	}

	if info.Size() != size {
		return fmt.Errorf("%w: %d bytes of %d", errWrongLength, info.Size(), size)
	}

	return nil
}

// hasSum refuses the object at key unless sum is its SHA-256, in lowercase hex.
func hasSum(fsys fs.FS, key, sum string) error {
	f, err := fsys.Open(key)
	if err != nil {
		return fmt.Errorf("open staging %s: %w", key, err)
	}

	defer func() { _ = f.Close() }()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return fmt.Errorf("read staging %s: %w", key, err)
	}

	if got := hex.EncodeToString(h.Sum(nil)); got != sum {
		return fmt.Errorf("%w: its SHA-256 is %s, not %s", errWrongHash, got, sum)
	}

	return nil
}

// namingFile is err, from storing the download of name, saying which file it
// was. Such an error names the key the file is cached under, which says it
// already unless [WithCacheName] made it another name: IERS's finals2000A.all
// is stored as finals2000A.data.
func namingFile(name string, cfg readConfig, err error) error {
	if name == "" || cfg.cacheName == "" || cfg.cacheName == name {
		return err
	}

	return fmt.Errorf("%s: %w", name, err)
}

// streamed adapts a [WithValidate] function to a check on a staged key: it
// streams the object rather than buffering it, so a multi-GB kernel needs no
// memory to be checked.
func streamed(validate func(io.Reader) error) func(fs.FS, string) error {
	return func(fsys fs.FS, key string) error {
		r, err := fsys.Open(key)
		if err != nil {
			return fmt.Errorf("read staging %s: %w", key, err)
		}

		verr := validate(r)
		closeErr := r.Close()

		return errors.Join(verr, closeErr)
	}
}

// progressReader reports the running byte count after every Read that
// returns data.
type progressReader struct {
	r          io.Reader
	total      int64
	read       int64
	onProgress func(downloaded, total int64)
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 {
		p.read += int64(n)
		p.onProgress(p.read, p.total)
	}

	//nolint:wrapcheck // must forward io.EOF unwrapped: io.Copy identity-checks it
	return n, err
}
