package file_test

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/remote/file"
)

// errSharingViolation is Windows' ERROR_SHARING_VIOLATION, written as a number
// for the reason errPrivilegeNotHeld is.
const errSharingViolation = syscall.Errno(32)

// holdOpen opens path the way a virus scanner or the search indexer can: for
// reading, sharing read and write but not delete. Until release is called,
// Windows refuses to replace the file. release is safe to call more than once,
// and the test calls it at cleanup.
func holdOpen(t *testing.T, path string) (release func()) {
	t.Helper()

	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}

	h, err := syscall.CreateFile(name, syscall.GENERIC_READ,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil,
		syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatalf("holding %s open: %v", path, err)
	}

	var once sync.Once

	release = func() { once.Do(func() { _ = syscall.CloseHandle(h) }) }
	t.Cleanup(release)

	return release
}

// heldDestination writes "old" to object.dat in a fresh local filesystem,
// holds it open with [holdOpen], and stages a write of "new" over it through
// bind's view of the filesystem. Closing the returned writer promotes the
// staged file onto the held destination. fsys is the filesystem unbound, to
// inspect the result with.
func heldDestination(t *testing.T, bind func(fs.FS) fs.FS) (fsys fs.FS, w io.WriteCloser, release func()) {
	t.Helper()

	dir := t.TempDir()

	fsys, err := file.OpenFS(localURL(t, dir))
	if err != nil {
		t.Fatal(err)
	}

	writeObject(t, fsys, "object.dat", "old")

	release = holdOpen(t, filepath.Join(dir, "object.dat"))

	w, err = bind(fsys).(file.CreateFS).Create("object.dat") //nolint:forcetypeassert // the local backend creates
	if err != nil {
		t.Fatal(err)
	}

	if _, err := io.WriteString(w, "new"); err != nil {
		t.Fatal(err)
	}

	return fsys, w, release
}

// writeObject writes content to name through fsys's Create.
func writeObject(t *testing.T, fsys fs.FS, name, content string) {
	t.Helper()

	w, err := fsys.(file.CreateFS).Create(name) //nolint:forcetypeassert // the local backend creates
	if err != nil {
		t.Fatal(err)
	}

	if _, err := io.WriteString(w, content); err != nil {
		t.Fatal(err)
	}

	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
}

// isHeldError reports whether err is one of the two errors a held
// destination produces.
func isHeldError(err error) bool {
	return errors.Is(err, syscall.ERROR_ACCESS_DENIED) || errors.Is(err, errSharingViolation)
}

// assertOnlyTheObject fails unless object.dat holds want and no staging file
// is left beside it.
func assertOnlyTheObject(t *testing.T, fsys fs.FS, want string) {
	t.Helper()

	got, err := fs.ReadFile(fsys, "object.dat")
	if err != nil {
		t.Fatal(err)
	}

	if string(got) != want {
		t.Errorf("object.dat holds %q, want %q", got, want)
	}

	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		t.Fatal(err)
	}

	for _, e := range entries {
		if e.Name() != "object.dat" {
			t.Errorf("%s was left beside object.dat", e.Name())
		}
	}
}

func unbound(fsys fs.FS) fs.FS { return fsys }

// TestPromotionWaitsOutAHeldDestination is #1342: a scanner or indexer holding
// the destination open made Windows refuse the promotion, and the write failed
// although the handle was gone moments later.
//
// Close runs on this goroutine right after the hold is taken, so its first
// rename always meets the held file; the hold is released 100 ms later, while
// the promotion is waiting.
func TestPromotionWaitsOutAHeldDestination(t *testing.T) {
	t.Parallel()

	fsys, w, release := heldDestination(t, unbound)

	go func() {
		time.Sleep(100 * time.Millisecond)
		release()
	}()

	if err := w.Close(); err != nil {
		t.Fatalf("Close with the destination held for 100 ms: %v.\n"+
			"  Windows refuses to replace a file another handle holds open without "+
			"FILE_SHARE_DELETE, and that lasts only as long as the handle. A promotion "+
			"must wait it out rather than fail the write.", err)
	}

	assertOnlyTheObject(t, fsys, "new")
}

// TestPromotionGivesUpOnADestinationHeldThroughout: the wait is bounded, and
// a promotion that runs out of it fails the way it did before, with the
// destination untouched and the staged file removed.
//
// It is also this file's check that the hold works: if Windows ever replaces
// a file held this way, this test fails, and the waiting may no longer be
// needed.
func TestPromotionGivesUpOnADestinationHeldThroughout(t *testing.T) {
	t.Parallel()

	fsys, w, _ := heldDestination(t, unbound)

	start := time.Now()
	err := w.Close()
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("Close replaced a destination held open without FILE_SHARE_DELETE.\n" +
			"  Windows refused that when this test was written; if it no longer does, " +
			"the promotion's wait may no longer be needed.")
	}

	if !isHeldError(err) {
		t.Fatalf("Close: %v, want ERROR_ACCESS_DENIED or ERROR_SHARING_VIOLATION", err)
	}

	t.Logf("gave up after %v: %v", elapsed, err)

	assertOnlyTheObject(t, fsys, "old")
}

// TestPromotionStopsWaitingWhenTheContextEnds: a filesystem's bound context
// ends the wait, so a caller who has canceled does not sit out the budget.
func TestPromotionStopsWaitingWhenTheContextEnds(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())

	fsys, w, _ := heldDestination(t, func(fsys fs.FS) fs.FS {
		return fsys.(file.ContextFS).WithContext(ctx) //nolint:forcetypeassert // the local backend binds contexts
	})

	cancel()

	start := time.Now()
	err := w.Close()
	elapsed := time.Since(start)

	if !errors.Is(err, context.Canceled) || !isHeldError(err) {
		t.Fatalf("Close after cancel: %v.\n"+
			"  want the rename's ERROR_ACCESS_DENIED or ERROR_SHARING_VIOLATION together "+
			"with context.Canceled", err)
	}

	if elapsed > time.Second {
		t.Errorf("Close took %v after its context was canceled; it should stop "+
			"waiting at once", elapsed)
	}

	if !strings.Contains(err.Error(), "stopped waiting") {
		t.Errorf("Close: %v, want it to say it stopped waiting", err)
	}

	assertOnlyTheObject(t, fsys, "old")
}
