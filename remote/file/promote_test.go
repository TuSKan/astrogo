package file_test

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/remote/file"
)

// TestAPromotionThatWaitingCannotCureFailsAtOnce: only a held destination is
// waited out. A staged file that has vanished is reported by the first rename,
// not after the time a held destination is given.
func TestAPromotionThatWaitingCannotCureFailsAtOnce(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	fsys, err := file.OpenFS(localURL(t, dir))
	if err != nil {
		t.Fatal(err)
	}

	w, err := fsys.(file.CreateFS).Create("object.dat") //nolint:forcetypeassert // the local backend creates
	if err != nil {
		t.Fatal(err)
	}

	if _, err := io.WriteString(w, "new"); err != nil {
		t.Fatal(err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	removed := 0

	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".part") {
			if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
				t.Fatalf("removing the staged file: %v", err)
			}

			removed++
		}
	}

	if removed != 1 {
		t.Fatalf("found %d staged files in %v, want 1", removed, entries)
	}

	start := time.Now()
	err = w.Close()
	elapsed := time.Since(start)

	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Close of a vanished staged file: %v, want fs.ErrNotExist", err)
	}

	if elapsed > 500*time.Millisecond {
		t.Errorf("Close took %v to report a vanished staged file; only a held "+
			"destination is worth waiting for", elapsed)
	}
}
