package file

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"
)

// TestTryLockTakesAFreeLockAndRefusesAHeldOne: a free lock is taken and its
// object written, a second try in the same process is refused at once without
// an error, and release frees it for the next.
func TestTryLockTakesAFreeLockAndRefusesAHeldOne(t *testing.T) {
	fsys, dir := openLocalFS(t)
	ctx := context.Background()

	const key = "jpl/try-free.bsp"

	release, ok, err := TryLock(ctx, fsys, key)
	if err != nil || !ok {
		t.Fatalf("TryLock of a free key: ok %v, err %v", ok, err)
	}

	if _, err := os.Stat(filepath.Join(dir, "jpl", "try-free.bsp.lock")); err != nil {
		t.Errorf("held lock has no object: %v", err)
	}

	if again, ok, err := TryLock(ctx, fsys, key); err != nil || ok {
		if ok {
			again()
		}

		t.Errorf("TryLock of a held key: ok %v, err %v, want false and nil", ok, err)
	}

	release()

	if _, err := os.Stat(filepath.Join(dir, "jpl", "try-free.bsp.lock")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("released lock left its object: %v", err)
	}

	next, ok, err := TryLock(ctx, fsys, key)
	if err != nil || !ok {
		t.Fatalf("TryLock after release: ok %v, err %v", ok, err)
	}

	next()
}

// TestTryLockAndAcquireLockExcludeEachOther: the two take the same lock, so a
// download holding it refuses TryLock, and a TryLock holding it keeps a
// download waiting.
func TestTryLockAndAcquireLockExcludeEachOther(t *testing.T) {
	fsys, _ := openLocalFS(t)
	ctx := context.Background()

	const key = "try-exclusion.bin"

	held, err := AcquireLock(ctx, fsys, key, 0)
	if err != nil {
		t.Fatalf("AcquireLock: %v", err)
	}

	if release, ok, err := TryLock(ctx, fsys, key); err != nil || ok {
		if ok {
			release()
		}

		t.Errorf("TryLock while AcquireLock holds: ok %v, err %v, want false and nil", ok, err)
	}

	held()

	release, ok, err := TryLock(ctx, fsys, key)
	if err != nil || !ok {
		t.Fatalf("TryLock after AcquireLock released: ok %v, err %v", ok, err)
	}

	defer release()

	wait, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()

	if got, err := AcquireLock(wait, fsys, key, 0); err == nil {
		got()
		t.Error("AcquireLock took a lock TryLock holds")
	} else if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("AcquireLock while TryLock holds: %v, want the deadline", err)
	}
}

// TestTryLockIgnoresTheSameKeyInAnotherFilesystem: a download holding a key in
// one cache does not make TryLock of that key in another report it busy. It
// did while TryLock took AcquireLock's in-process layer, which is keyed by the
// key alone, and two clients with separate caches fetching the IERS bulletin
// at once refused each other's evictions.
func TestTryLockIgnoresTheSameKeyInAnotherFilesystem(t *testing.T) {
	one, _ := openLocalFS(t)
	other, _ := openLocalFS(t)
	ctx := context.Background()

	const key = "iers/finals2000A.data"

	held, err := AcquireLock(ctx, one, key, 0)
	if err != nil {
		t.Fatal(err)
	}

	defer held()

	release, ok, err := TryLock(ctx, other, key)
	if err != nil || !ok {
		t.Fatalf("TryLock in another filesystem: ok %v, err %v, want true", ok, err)
	}

	release()
}

// TestTryLockHonorsAnotherProcesssLock: a lock object already on disk, as
// another process's download leaves it, is honored while it is under 30
// minutes old, even at 29, and left in place.
func TestTryLockHonorsAnotherProcesssLock(t *testing.T) {
	fsys, dir := openLocalFS(t)
	lockPath := filepath.Join(dir, "foreign.bin.lock")

	for _, age := range []time.Duration{0, 29 * time.Minute} {
		if err := os.WriteFile(lockPath, nil, 0o600); err != nil {
			t.Fatal(err)
		}

		when := time.Now().Add(-age)
		if err := os.Chtimes(lockPath, when, when); err != nil {
			t.Fatal(err)
		}

		if release, ok, err := TryLock(context.Background(), fsys, "foreign.bin"); err != nil || ok {
			if ok {
				release()
			}

			t.Errorf("lock %v old: ok %v, err %v, want false and nil", age, ok, err)
		}

		if _, err := os.Stat(lockPath); err != nil {
			t.Errorf("lock %v old was removed: %v", age, err)
		}
	}
}

// TestTryLockTakesOverAStaleLock: a lock past the 30 minutes no holder
// honors is a crashed process's, taken over, and gone after release.
func TestTryLockTakesOverAStaleLock(t *testing.T) {
	fsys, dir := openLocalFS(t)
	lockPath := filepath.Join(dir, "crashed.bin.lock")

	if err := os.WriteFile(lockPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	when := time.Now().Add(-staleLockAge - time.Minute)
	if err := os.Chtimes(lockPath, when, when); err != nil {
		t.Fatal(err)
	}

	release, ok, err := TryLock(context.Background(), fsys, "crashed.bin")
	if err != nil || !ok {
		t.Fatalf("TryLock over a stale lock: ok %v, err %v", ok, err)
	}

	info, err := os.Stat(lockPath)
	if err != nil {
		t.Fatalf("taken-over lock has no object: %v", err)
	}

	if time.Since(info.ModTime()) > time.Minute {
		t.Errorf("lock object is still the stale one, written %v", info.ModTime())
	}

	release()

	if _, err := os.Stat(lockPath); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("released lock left its object: %v", err)
	}
}

// TestTryLockNeedsExclusiveCreate: a filesystem that cannot create a name only
// when it is absent cannot host the lock, and says so.
func TestTryLockNeedsExclusiveCreate(t *testing.T) {
	_, ok, err := TryLock(context.Background(), fstest.MapFS{}, "k")
	if ok || !errors.Is(err, ErrNoExclusiveCreate) {
		t.Errorf("TryLock on a MapFS: ok %v, err %v, want ErrNoExclusiveCreate", ok, err)
	}
}

// errLockFault is what lockFS's injected failures return.
var errLockFault = errors.New("injected lock fault")

// lockFS answers TryLock's CreateExcl and Stat of the lock as a test sets,
// each list in turn: a nil CreateExcl answer creates, and a nil Stat answer
// reports a fresh lock.
type lockFS struct {
	fstest.MapFS

	excl     []error
	closeErr error
	stat     []error
}

func (l *lockFS) CreateExcl(string) (io.WriteCloser, error) {
	err := l.excl[0]
	l.excl = l.excl[1:]

	if err != nil {
		return nil, err
	}

	return closeFailer{l.closeErr}, nil
}

func (l *lockFS) Stat(name string) (fs.FileInfo, error) {
	err := l.stat[0]
	l.stat = l.stat[1:]

	if err != nil {
		return nil, err
	}

	l.MapFS[name] = &fstest.MapFile{ModTime: time.Now()}

	return l.MapFS.Stat(name) //nolint:wrapcheck // a test double passing the map's answer through
}

// closeFailer is a lock object whose Close returns err.
type closeFailer struct{ err error }

func (closeFailer) Write(p []byte) (int, error) { return len(p), nil }
func (c closeFailer) Close() error              { return c.err }

// TestTryLockReportsWhatItCannotDo: a lock object that cannot be written or
// closed, or that is there but cannot be looked at, is an error and no lock.
// One released between TryLock's create and its look is taken on the second
// try.
func TestTryLockReportsWhatItCannotDo(t *testing.T) {
	ctx := context.Background()

	for name, l := range map[string]*lockFS{
		"create": {MapFS: fstest.MapFS{}, excl: []error{errLockFault}},
		"close":  {MapFS: fstest.MapFS{}, excl: []error{nil}, closeErr: errLockFault},
		"stat":   {MapFS: fstest.MapFS{}, excl: []error{fs.ErrExist}, stat: []error{errLockFault}},
	} {
		if release, ok, err := TryLock(ctx, l, "k"); ok || !errors.Is(err, errLockFault) {
			if ok {
				release()
			}

			t.Errorf("failing %s: ok %v, err %v, want the fault", name, ok, err)
		}
	}

	released := &lockFS{MapFS: fstest.MapFS{}, excl: []error{fs.ErrExist, nil}, stat: []error{fs.ErrNotExist}}

	release, ok, err := TryLock(ctx, released, "k")
	if err != nil || !ok {
		t.Fatalf("lock released between create and look: ok %v, err %v, want it taken", ok, err)
	}

	release()
}

// TestStagingOwner maps every bookkeeping name this package writes back to its
// cache key, the local backend's own write staging included, and leaves every
// other name as it is.
func TestStagingOwner(t *testing.T) {
	t.Parallel()

	for name, want := range map[string]string{
		"jpl/de440s.bsp":                      "jpl/de440s.bsp",
		"jpl/de440s.bsp.lock":                 "jpl/de440s.bsp",
		"jpl/de440s.bsp.part":                 "jpl/de440s.bsp",
		"jpl/de440s.bsp.resume":               "jpl/de440s.bsp",
		"iers/finals2000A.data.etag":          "iers/finals2000A.data",
		"jpl/de440s.bsp.part.etag":            "jpl/de440s.bsp",
		"jpl/de440s.bsp.resume.etag":          "jpl/de440s.bsp",
		stagingName("jpl/de440s.bsp", 7):      "jpl/de440s.bsp",
		stagingName("jpl/de440s.bsp.part", 3): "jpl/de440s.bsp",
		stagingName("iers/f.data.etag", 12):   "iers/f.data",
		"top.csv.lock":                        "top.csv",
		// Not the backend's staging, which numbers both parts.
		"k.astrogo-ab-1.part": "k.astrogo-ab-1",
		"k.astrogo-1.part":    "k.astrogo-1",
		"k.astrogo--1.part":   "k.astrogo--1",
		// A bare suffix names no object.
		"jpl/.lock": "jpl/.lock",
		// Containing a suffix is not ending in one.
		"jpl/de440s.part.bsp": "jpl/de440s.part.bsp",
	} {
		if got := StagingOwner(name); got != want {
			t.Errorf("StagingOwner(%q) = %q, want %q", name, got, want)
		}
	}
}
