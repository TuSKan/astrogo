package file

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

// SourceETagSuffix names the sidecar that says which version of its source an
// object is of: the [ETag] of a cached one, and the tag that one which is
// partially downloaded is kept under, see [ResumeTag].
//
// # A sidecar, not object metadata
//
// io/fs has no metadata map, and inventing one would mean an extension interface every
// backend had to implement to be usable as a cache — for a single string that
// only the resume path reads.
//
// A sidecar object costs one extra write per download and nothing anywhere
// else, works on every backend including ones not written yet, and is
// inspectable: a user wondering why a resume was refused can read the file. The
// failure mode is a sidecar that outlives its partial, which is inert: the next
// download starts over, as it would anyway, and overwrites it.
const SourceETagSuffix = ".etag"

// staleLockAge bounds how long a lock is honored before a new acquirer
// treats it as abandoned by a crashed holder: the most a caller of
// [AcquireLock] may ask for, and what it gets when it does not say.
const staleLockAge = 30 * time.Minute

// AcquireLock's polling interval starts low so a short download is noticed
// almost immediately, and backs off so a multi-minute kernel transfer is
// not probed every 50ms for its whole duration.
const (
	lockRetryDelayInitial = 50 * time.Millisecond
	lockRetryDelayMax     = 2 * time.Second
)

// ErrNoExclusiveCreate reports a filesystem that cannot create a name only when
// it is absent, and so cannot host the download lock.
var ErrNoExclusiveCreate = errors.New("remote/file: filesystem cannot create exclusively")

// inProcess serializes lock acquisition within this process, one key at a
// time.
//
// Kept even though the cross-process primitive is now exact, because it is
// doing something the exclusive create is not: honoring a context while
// waiting. A goroutine blocked on a lock held by another goroutine in the same
// process would otherwise have to discover the release by polling, and the
// thing being waited for is a download that may legitimately run for minutes.
var inProcess = keyedSemaphore{held: make(map[string]chan struct{})}

// keyedSemaphore hands out exclusive access per key, honoring a context
// while waiting.
//
// A plain sync.Mutex would do the exclusion but not the waiting: a caller
// blocked in Lock cannot notice its own deadline.
//
// Entries are never removed. The keys are cache keys — a few dozen kernels
// and bulletins across a process's life — so the map is bounded by what the
// process actually fetches, and reclaiming entries would need reference
// counting to no measurable end.
type keyedSemaphore struct {
	mu   sync.Mutex
	held map[string]chan struct{}
}

// acquire blocks until key is free or ctx is done, returning the release
// for the caller to run exactly once.
func (k *keyedSemaphore) acquire(ctx context.Context, key string) (release func(), err error) {
	k.mu.Lock()

	ch, ok := k.held[key]
	if !ok {
		ch = make(chan struct{}, 1)
		k.held[key] = ch
	}

	k.mu.Unlock()

	select {
	case ch <- struct{}{}:
		return func() { <-ch }, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("remote: wait for in-process lock %s: %w", key, ctx.Err())
	}
}

// AcquireLock blocks until it holds an exclusive lock on cacheKey within fsys,
// or ctx is done. Call the returned release exactly once — defer it
// immediately, including on the caller's own error paths.
//
// A lock older than staleAfter is taken to be a crashed holder's and stolen.
// Zero, or anything past 30 minutes, means 30 minutes. A caller who knows how
// long a live holder can take — remote.GetFile, from the download timeout every
// holder of that entry runs under — passes that, so a small file's lock left
// by a crash is not waited out for half an hour.
//
// Exclusion is in two layers. Within this process it is [inProcess], which
// makes waiting cancellable. Across processes it is [CreateExclFS], which
// astrogo's local backend implements with O_CREATE|O_EXCL inside an [os.Root].
//
// O_CREATE|O_EXCL is indivisible in the kernel, so there is exactly one way to
// lose and it is [fs.ErrExist].
//
// The layering still matters for a reason beyond belt-and-braces: `go test
// ./...` runs each package as its own process and several of them want the same
// JPL kernel, so the cross-process case is the common one.
func AcquireLock(ctx context.Context, fsys fs.FS, cacheKey string, staleAfter time.Duration) (release func(), err error) {
	lockKey := cacheKey + ".lock"
	delay := lockRetryDelayInitial

	stale := staleLockAge
	if staleAfter > 0 && staleAfter < stale {
		stale = staleAfter
	}

	bound := WithContext(ctx, fsys)

	xfs, ok := bound.(CreateExclFS)
	if !ok {
		return nil, fmt.Errorf("remote: lock %s: %w", lockKey, ErrNoExclusiveCreate)
	}

	// Not re-wrapped: acquire already names the key and what was being
	// waited for, and a second layer saying the same thing makes the
	// message longer without making it more specific.
	releaseInProcess, err := inProcess.acquire(ctx, lockKey)
	if err != nil {
		return nil, err
	}

	// Every path out of the loop below that is not a successful acquire has
	// to hand the in-process slot back, or the next caller for this key
	// waits on a holder that no longer exists.
	defer func() {
		if err != nil {
			releaseInProcess()
		}
	}()

	for {
		// Checked here as well as in the backend, because this loop is where a
		// canceled caller must stop and the backend is not obliged to be the
		// one that notices. Every backend in this package does — see
		// [localFS.WithContext] — but a lock handed to a caller who has gone is
		// bad enough to be worth one comparison per attempt.
		//
		// An io/fs write takes no context, so nothing on the write path asks
		// for the caller; this check is the one place that does, and its test
		// keeps it from being dropped.
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("remote: wait for lock %s: %w", lockKey, err)
		}

		w, cerr := xfs.CreateExcl(lockKey)

		switch {
		case cerr == nil:
			closeErr := w.Close()
			if closeErr != nil {
				return nil, fmt.Errorf("remote: create lock %s: %w", lockKey, closeErr)
			}

			// release runs from the caller's defer, possibly after ctx was
			// canceled, and must still delete the lock — otherwise it leaks
			// until staleLockAge lets someone steal it.
			//
			// The in-process slot is handed back after the object is gone, not
			// before: releasing it first would let the next goroutine in this
			// process reach CreateExcl while the lock object is still there,
			// and spin until it is deleted.
			return func() {
				_ = Remove(context.WithoutCancel(ctx), fsys, lockKey)

				releaseInProcess()
			}, nil

		case errors.Is(cerr, fs.ErrExist):
			// Someone else got there first; wait below and try again.

		default:
			return nil, fmt.Errorf("remote: create lock %s: %w", lockKey, cerr)
		}

		if info, serr := fs.Stat(bound, lockKey); serr == nil &&
			time.Since(info.ModTime()) > stale {
			// Abandoned by a crashed holder; steal it next loop.
			_ = Remove(ctx, fsys, lockKey)
		}

		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("remote: wait for lock %s: %w", lockKey, ctx.Err())
		case <-time.After(delay):
		}

		if delay *= 2; delay > lockRetryDelayMax {
			delay = lockRetryDelayMax
		}
	}
}

// TryLock takes the lock [AcquireLock] takes on cacheKey, but only when no live
// holder has it: ok is false, with a nil error, when one does, and nothing
// waits. A lock object that is there but cannot be looked at is an error. A lock older than 30 minutes, the longest any AcquireLock caller
// honors one, is a crashed holder's and is taken over. Call release exactly
// once when ok is true.
//
// It is for work that must not overlap a download of cacheKey and has no
// reason to wait for one, such as removing what the download would write.
//
// Only the lock object excludes, not AcquireLock's in-process layer, which is
// keyed by cacheKey alone: through it a download of the same key into another
// filesystem would refuse this one. Nothing is lost, since that layer exists to
// make waiting cancellable and TryLock does not wait. An AcquireLock caller
// in this process that reaches the lock object after TryLock waits for it, as
// it waits for another process.
func TryLock(ctx context.Context, fsys fs.FS, cacheKey string) (release func(), ok bool, err error) {
	lockKey := cacheKey + ".lock"

	xfs, isExcl := WithContext(ctx, fsys).(CreateExclFS)
	if !isExcl {
		return nil, false, fmt.Errorf("remote: lock %s: %w", lockKey, ErrNoExclusiveCreate)
	}

	// Twice at most: once, and once more after a lock that was stale, or was
	// released between the two calls, is gone.
	for range 2 {
		w, cerr := xfs.CreateExcl(lockKey)

		switch {
		case cerr == nil:
			if closeErr := w.Close(); closeErr != nil {
				return nil, false, fmt.Errorf("remote: create lock %s: %w", lockKey, closeErr)
			}

			return func() { _ = Remove(context.WithoutCancel(ctx), fsys, lockKey) }, true, nil

		case !errors.Is(cerr, fs.ErrExist):
			return nil, false, fmt.Errorf("remote: create lock %s: %w", lockKey, cerr)
		}

		info, serr := fs.Stat(WithContext(ctx, fsys), lockKey)
		if errors.Is(serr, fs.ErrNotExist) {
			continue
		}

		if serr != nil {
			return nil, false, fmt.Errorf("remote: stat lock %s: %w", lockKey, serr)
		}

		if time.Since(info.ModTime()) <= staleLockAge {
			break
		}

		_ = Remove(ctx, fsys, lockKey)
	}

	return nil, false, nil
}

// PartialKey names the in-progress body for cacheKey.
func PartialKey(cacheKey string) string { return cacheKey + ".part" }

// ResumePoint reports how many bytes of cacheKey a previous attempt already
// fetched that can be gone on from, when tag is that of the source as it is now,
// see [ResumeTag]. It returns 0 when there is no partial, or an empty one, and
// also when that was recorded under another tag or under none, or when tag is "".
//
// It leaves the partial where it is. The first bytes of a download that starts
// over replace it, and a source that gives none has cost nothing: another host of
// the file can still go on from it.
//
// A partial whose ETag sidecar exists but cannot be read is not resumed: the
// error is returned, and the caller must not start over,
// since a fresh download is written over the partial: a transient sharing
// violation on Windows must not throw away what a multi-gigabyte download has
// fetched so far.
func ResumePoint(ctx context.Context, fsys fs.FS, cacheKey, tag string) (int64, error) {
	bound := WithContext(ctx, fsys)
	pKey := PartialKey(cacheKey)

	info, err := fs.Stat(bound, pKey)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}

	// A partial that is there but cannot be looked at is left alone, like one
	// whose sidecar cannot be read.
	if err != nil {
		return 0, fmt.Errorf("remote: stat partial %s: %w", pKey, err)
	}

	if info.Size() <= 0 {
		return 0, nil
	}

	recorded, err := readETag(bound, pKey)
	if err != nil {
		return 0, err
	}

	if tag == "" || recorded != tag {
		return 0, nil
	}

	return info.Size(), nil
}

// RecordedETag returns the source ETag recorded beside key when it was
// fetched, or "" when there is none.
//
// remote's cache-freshness check needs it, which is why this is exported where
// the rest of the sidecar handling is not.
//
// A sidecar that cannot be read also gives "", which is "cannot tell" to the
// freshness check: it re-downloads rather than trusting a cache it cannot
// verify.
func RecordedETag(ctx context.Context, fsys fs.FS, key string) string {
	tag, _ := readETag(WithContext(ctx, fsys), key)

	return tag
}

// ETag returns a validator for an object: a token that changes when the object
// does, used to decide whether a cached copy is still current. It does not prove
// two objects the same to the byte, as [ResumeTag] does.
//
// Two sources, in order.
//
// The server's own ETag, when there is one. [fs.FileInfo] has no such field and
// should not grow one — it is an HTTP concept that means nothing on a local
// disk — so the HTTP backend puts its response header in Sys, which is the
// standard library's own escape hatch for exactly this.
//
// Otherwise a weak validator synthesized from size and modification time. It is
// weaker than a real ETag and says so in its shape — a file replaced with
// different content of the same length in the same nanosecond would not be
// noticed — which is why the server's is preferred whenever offered.
//
// When there is neither, "" — meaning "cannot tell", which every caller here
// treats as "assume changed" rather than as "unchanged". A zero modification
// time is the case that produces it: a backend that reports no time at all has
// told us nothing, and a validator built from nothing would match itself
// forever.
//
// It is on record beside cached copies, and written otherwise it would have each
// of them fetched again.
func ETag(info fs.FileInfo) string {
	if header, ok := info.Sys().(http.Header); ok {
		if tag := strings.Trim(header.Get("ETag"), `"`); tag != "" {
			return tag
		}
	}

	mod := info.ModTime()
	if mod.IsZero() {
		return ""
	}

	return "W/" + strconv.FormatInt(info.Size(), 10) + "-" + strconv.FormatInt(mod.UnixNano(), 10)
}

// ResumeTag returns the tag that a partial download of the object info describes
// is kept under, or "" when nothing proves that every version of the object with
// that tag has the same bytes. A download goes on from a partial only when three
// tags are equal, and not "": the partial's, that of the source as it is now, and
// that of the answer that gives the rest.
//
// This is what proves it:
//
//   - A strong ETag, "x", which promises just that. A weak one, W/"x", says that
//     the bytes may differ, and a header written like neither promises nothing.
//     Beside either of those, nothing else counts.
//   - Without an ETag, a Last-Modified together with the size, when the same
//     answer was given a day later or more, by its Date and its Age: a file that
//     is written to after that answer gets a later one. RFC 9110, section
//     8.8.2.2, takes it for strong for that reason. Many archives, NAIF's among
//     them, give no more.
//   - Without a server, as for a file:// source, the size and a modification
//     time that counts fractions of a second. A file can be written to twice
//     within a whole one.
//
// A Last-Modified from before there were web servers, or a Date that is yet to
// come, is that of a clock that is wrong, and proves nothing. A file replaced by
// one that was given the same time, and has the same size, is not noticed.
//
// Two objects can have the same tag, since it tells apart the versions of one. A
// caller whose source can become another one keeps a partial under the name of its
// source as well.
func ResumeTag(info fs.FileInfo) string {
	mod := info.ModTime().UTC()

	header, served := info.Sys().(http.Header)
	if !served {
		if mod.Nanosecond() == 0 {
			return ""
		}

		return ETag(info)
	}

	switch etag := header.Get("ETag"); {
	case strongETag(etag):
		return etag
	case etag != "":
		return ""
	}

	date, err := http.ParseTime(header.Get("Date"))
	if err != nil || mod.Year() < firstWebServer || time.Until(date) > clockMargin {
		return ""
	}

	// A cache can write its own time as the Date. How long ago the server
	// answered, its Age then says. One that keeps the server's Date is taken to
	// be older than it is, which errs on the safe side.
	if value := header.Get("Age"); value != "" {
		age, err := strconv.ParseUint(value, 10, 31) // seconds: RFC 9111, section 1.2.2
		if err != nil {
			return ""
		}

		date = date.Add(-time.Duration(age) * time.Second)
	}

	if date.Sub(mod) < clockMargin {
		return ""
	}

	// The size too, for a file replaced by one that was given the same time. No
	// ETag header ends like this, and none that an earlier astrogo recorded
	// begins like this: it took the quotes off, and held a Last-Modified to be
	// proof whatever the Date.
	return `"` + mod.Format(http.TimeFormat) + `", ` + strconv.FormatInt(info.Size(), 10) + " bytes"
}

// clockMargin is how far apart two clocks may be, that by which a file is dated
// and that by which an answer is: a file written to after an answer that is this
// much later than its Last-Modified cannot get the same one again. RFC 7232,
// section 2.2.2, allowed a minute, which covers clocks that drift. One that takes
// its local time for GMT is up to 14 hours off, and a day covers that and the
// drift. It does not cover two that do so on opposite sides of the date line,
// which are up to 26 hours apart. A day costs only that a file published since
// yesterday is fetched from its start.
const clockMargin = 24 * time.Hour

// firstWebServer is the year in which there was one for the public. A server
// that does not know when a file was written may give the zero of some clock,
// the same for every version of the file: 1601 is that of Windows, 1970 of
// Unix, and 1980 of a ZIP archive.
const firstWebServer = 1991

// strongETag reports whether an ETag header is written as a strong one, "x".
func strongETag(header string) bool {
	tag, opened := strings.CutPrefix(header, `"`)
	tag, closed := strings.CutSuffix(tag, `"`)

	return opened && closed && tag != "" && !strings.Contains(tag, `"`)
}

// readETag returns the ETag recorded beside a staged object, or "".
func readETag(fsys fs.FS, key string) (string, error) {
	var err error

	// A sidecar written a moment ago can be held open by a virus scanner or
	// an indexer on Windows, which fails the open with a sharing violation for
	// a few milliseconds. Missing is final; anything else is tried again.
	for attempt := range etagReadAttempts {
		if attempt > 0 {
			time.Sleep(etagReadRetryDelay)
		}

		var b []byte

		b, err = fs.ReadFile(fsys, key+SourceETagSuffix)
		if err == nil {
			return strings.TrimSpace(string(b)), nil
		}

		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
	}

	return "", fmt.Errorf("remote: read ETag of %s: %w", key, err)
}

// etagReadAttempts and etagReadRetryDelay bound how long readETag waits out a
// sidecar it cannot open: three tries over 50 ms.
const (
	etagReadAttempts   = 3
	etagReadRetryDelay = 25 * time.Millisecond
)

// WriteETag records sourceETag beside key, where [RecordedETag] reads it back.
// An empty ETag writes nothing, which reads back as "cannot tell".
//
// Exported because whether a cached object keeps its ETag is a policy question
// and policy lives in remote: only a Mutable endpoint's freshness check ever
// reads one, so an immutable kernel — the multi-gigabyte case — gets no sidecar
// at all. Inside this package it records the tag of a partial download, whatever
// the endpoint is.
func WriteETag(ctx context.Context, fsys fs.FS, key, sourceETag string) error {
	if sourceETag == "" {
		return nil
	}

	return WriteFile(ctx, fsys, key+SourceETagSuffix, strings.NewReader(sourceETag))
}

// StageAndPromote writes body into a staging object, checks it, and only
// then promotes it to cacheKey. Nothing a reader can observe at cacheKey is
// ever partial or unchecked.
//
// check, when not nil, is handed fsys, bound to ctx, and the staged object's
// key. An error from it leaves cacheKey as it was: whatever was cached there
// before is neither replaced nor removed. It is handed a key rather than a
// stream so that a caller's own reader, which opens the file however it needs
// to, can decide before the cached copy is replaced.
//
// The staging object is the partial, at [PartialKey], and offset is what
// [ResumePoint] made of it: body goes on where the partial ends, or starts the
// file over when offset is zero.
//
// A body that ends in an error leaves what it gave as the partial for the next
// attempt, also when ctx has ended, recorded under tag, that of the answer that
// gave it, see [ResumeTag]. When that is "", nothing could go on from it, and it
// is not kept. A body that gives nothing before the error leaves everything as it
// was. The partial is removed when it is what failed: check refused it, or the
// source has other bytes at offset than those that go on from it. So a caller
// whose offset was not zero, and who finds no partial after an error, can start
// over.
//
// A filesystem here replaces an object and adds to none, so going on from a
// partial costs one copy of it, made once body has given its first bytes.
//
// Two calls for one cacheKey must not overlap: see [AcquireLock].
func StageAndPromote(ctx context.Context, fsys fs.FS, cacheKey string,
	body io.Reader, offset int64, tag string, check func(fsys fs.FS, key string) error,
) error {
	pKey := PartialKey(cacheKey)

	if err := writePartial(ctx, fsys, pKey, body, offset, tag); err != nil {
		return err
	}

	if check != nil {
		if err := check(WithContext(ctx, fsys), pKey); err != nil {
			// A check that ctx ended says nothing about the copy.
			if ctx.Err() == nil {
				_ = discardPartial(ctx, fsys, pKey)
			}

			return fmt.Errorf("remote: validate %s: %w", cacheKey, err)
		}
	}

	if err := promote(ctx, fsys, cacheKey, pKey); err != nil {
		return err
	}

	// A leftover is inert: it is this same version, and complete.
	_ = discardPartial(ctx, fsys, pKey)

	return nil
}

// promote copies the staged object to cacheKey.
//
// A copy rather than a rename because io/fs has no rename and astrogo's
// backends deliberately do not add one: the local backend's Create already
// renames its own staging file into place atomically, so this copy lands
// through that same promotion and a reader never sees a partial cacheKey. On a
// store with no rename at all — an object store — a copy is what a rename would
// have been anyway.
func promote(ctx context.Context, fsys fs.FS, cacheKey, writeKey string) error {
	r, err := WithContext(ctx, fsys).Open(writeKey)
	if err != nil {
		return fmt.Errorf("remote: read staging %s: %w", writeKey, err)
	}

	defer func() { _ = r.Close() }()

	if err := WriteFile(ctx, fsys, cacheKey, r); err != nil {
		return fmt.Errorf("remote: promote %s: %w", cacheKey, err)
	}

	return nil
}

// writePartial makes the partial at pKey what it holds up to offset followed by
// body, with tag on record beside it. An error from body leaves behind what
// [StageAndPromote] says it does.
//
// Nothing is written before body has given a byte. A source that refuses, or is
// out of service, costs no copy of a partial that may be gigabytes, and leaves
// no tag of a download that never began.
//
// # The order of the writes
//
// A partial beside the tag of another version would be continued with that
// version's bytes. So a download from the start first removes the old partial,
// and goes no further if it cannot, then records the tag, and only then writes
// the new one. A crash anywhere between leaves a tag with no partial, which is
// inert. One that goes on from a partial leaves the tag alone, and replaces the
// partial in one step with a longer one of the same version.
//
// The tag is read again before a partial is kept. A download that takes longer
// than its lock is honored, [staleLockAge], can be joined by another, which by
// then has put its own there.
func writePartial(ctx context.Context, fsys fs.FS, pKey string, body io.Reader, offset int64, tag string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("remote: open staging %s: %w", pKey, err)
	}

	// What arrived before ctx ended is still to be kept, and a download that
	// ran out of time is the one with the most of it.
	caller := ctx
	ctx = context.WithoutCancel(ctx)
	bound := WithContext(ctx, fsys)

	cfs, ok := bound.(CreateFS)
	if !ok {
		return fmt.Errorf("remote: open staging %s: %w", pKey, ErrReadOnly)
	}

	var (
		first   = make([]byte, 32<<10)
		n       int
		bodyErr error
	)

	for n == 0 && bodyErr == nil {
		n, bodyErr = body.Read(first)
	}

	switch {
	case bodyErr == nil:
		body = io.MultiReader(bytes.NewReader(first[:n]), body)
	case n > 0:
		// An error that came with bytes is not to be asked for again: a source
		// that is read after it may go on with other bytes.
		body = io.MultiReader(bytes.NewReader(first[:n]), readerFunc(func([]byte) (int, error) {
			return 0, bodyErr //nolint:wrapcheck // the body's own error, which is wrapped below
		}))
	case bodyErr == io.EOF && offset > 0:
		return nil // the partial was all of it
	case bodyErr != io.EOF:
		// From the start, the partial there is not the one it was asked to go on
		// from, and another host may still do so.
		if offset > 0 && contradictsPartial(caller, bodyErr) {
			_ = discardPartial(ctx, fsys, pKey)
		}

		return fmt.Errorf("remote: write staging %s: %w", pKey, bodyErr)
	}

	if offset == 0 {
		if err := discardPartial(ctx, fsys, pKey); err != nil {
			return err
		}

		if err := WriteETag(ctx, fsys, pKey, tag); err != nil {
			return fmt.Errorf("remote: record etag for %s: %w", pKey, err)
		}
	}

	w, err := cfs.Create(pKey)
	if err != nil {
		return fmt.Errorf("remote: open staging %s: %w", pKey, err)
	}

	added, err := appendTo(caller, w, bound, pKey, offset, body)

	switch {
	case contradictsPartial(caller, err):
		abort(w)

		_ = discardPartial(ctx, fsys, pKey)
	case err != nil && (added == 0 || tag == "" || RecordedETag(ctx, fsys, pKey) != tag):
		abort(w)
	default:
		err = errors.Join(err, commit(w))
	}

	if err != nil {
		return fmt.Errorf("remote: write staging %s: %w", pKey, err)
	}

	return nil
}

// commit closes w, the write of a partial, once what it holds is on the disk. A
// file system can write a file's name and length down before its bytes, and after
// a power cut the next download would go on from the zeros that are there
// instead. A writer to no disk, as that of a mem:// filesystem, has no Sync.
func commit(w io.WriteCloser) error {
	if disk, ok := w.(interface{ Sync() error }); ok {
		if err := disk.Sync(); err != nil {
			abort(w)

			return fmt.Errorf("sync: %w", err)
		}
	}

	return w.Close() //nolint:wrapcheck // writePartial names the object
}

// appendTo writes the first offset bytes of the partial at pKey into w, then
// body, and returns how many bytes body gave. The partial is closed again by
// then: Windows does not replace a file that is open. fsys is not bound to ctx,
// whose end stops the copy of the partial, which is there already, but not the
// writing down of what body gives.
func appendTo(ctx context.Context, w io.Writer, fsys fs.FS, pKey string, offset int64, body io.Reader) (added int64, err error) {
	if offset > 0 {
		old, err := fsys.Open(pKey)
		if err != nil {
			return 0, fmt.Errorf("read partial: %w", err)
		}

		_, err = io.CopyN(w, readerFunc(func(p []byte) (int, error) {
			if err := ctx.Err(); err != nil {
				return 0, err //nolint:wrapcheck // the caller's own, wrapped below
			}

			return old.Read(p)
		}), offset)
		_ = old.Close()

		if err != nil {
			return 0, fmt.Errorf("copy partial: %w", err)
		}
	}

	return io.Copy(w, body) //nolint:wrapcheck // writePartial names the object, and the source's errors name the source
}

// readerFunc is a function as an [io.Reader].
type readerFunc func(p []byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

// contradictsPartial reports whether err, from a source asked for the bytes
// after a partial, says that it has none that go on from it: it serves another
// version by now, or answers with another range than the one asked for, or with a
// part of the file as if it were the whole. Any other error, a cut-off transfer
// or a server out of service, says nothing about the partial. Nor does that of a
// call its caller has ended, ctx, since it wraps the caller's reason, which can be
// what the source of another file said.
func contradictsPartial(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return false
	}

	if errors.Is(err, errChanged) || errors.Is(err, errTooShort) {
		return true
	}

	answer, ok := errors.AsType[*statusError](err)
	if !ok {
		return false
	}

	switch answer.code {
	case http.StatusOK, http.StatusPartialContent, http.StatusRequestedRangeNotSatisfiable:
		return true
	default:
		return false
	}
}

// discardPartial removes the partial at pKey, and then the tag beside it: the
// other way round, a crash or a failure between the two would leave a partial
// that says nothing of its version. A missing one is no error. It does its work
// after ctx has ended too, since what it leaves behind can be gigabytes.
func discardPartial(ctx context.Context, fsys fs.FS, pKey string) error {
	ctx = context.WithoutCancel(ctx)

	for _, key := range []string{pKey, pKey + SourceETagSuffix} {
		// A file just written can be held open by a virus scanner, on Windows.
		err := waitOut(ctx, promoteBudget, renameMayClear, func() error { return Remove(ctx, fsys, key) })
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("remote: discard partial: %w", err)
		}
	}

	return nil
}

// stagingSuffixes are the name suffixes this package appends to a cache key for
// its own bookkeeping. remote recognizes and skips them when it walks a cache
// directory through IsStagingName, so the list itself stays unexported: an
// exported slice is one any importer could edit in place (#542).
var stagingSuffixes = []string{".lock", ".part", SourceETagSuffix}

// IsStagingName reports whether name is one of this package's bookkeeping
// objects rather than a cached object in its own right.
func IsStagingName(name string) bool {
	base := path.Base(name)

	for _, suffix := range stagingSuffixes {
		if strings.HasSuffix(base, suffix) {
			return true
		}
	}

	return false
}

// StagingOwner returns the cache key a bookkeeping object ([IsStagingName])
// belongs to, and any other name unchanged. Every suffix this package appends
// comes off: the lock, the partial body, the recorded ETag, and the local
// backend's write staging, "<name>.astrogo-<pid>-<seq>.part", so
// "k.part.etag" and "k.part.astrogo-12-3.part" both belong to "k".
func StagingOwner(name string) string {
	if !IsStagingName(name) {
		return name
	}

	dir, base := path.Split(name)
	owner := strings.TrimSuffix(trimWriteStaging(base), SourceETagSuffix)

	for _, suffix := range []string{".lock", ".part"} {
		if trimmed, ok := strings.CutSuffix(owner, suffix); ok {
			owner = trimmed

			break
		}
	}

	if owner == "" {
		return name
	}

	return dir + owner
}

// trimWriteStaging removes the suffix [stagingName] appends, when base ends
// with one.
func trimWriteStaging(base string) string {
	rest, ok := strings.CutSuffix(base, ".part")
	if !ok {
		return base
	}

	i := strings.LastIndex(rest, ".astrogo-")
	if i <= 0 {
		return base
	}

	pid, seq, ok := strings.Cut(rest[i+len(".astrogo-"):], "-")
	if !ok || !allDigits(pid) || !allDigits(seq) {
		return base
	}

	return rest[:i]
}

// allDigits reports whether s is a non-empty run of ASCII digits.
func allDigits(s string) bool {
	if s == "" {
		return false
	}

	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}

	return true
}
