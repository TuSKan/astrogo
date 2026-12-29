package remote

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/TuSKan/astrogo/remote/file"
)

// A file whose SHA-256 is on record, which is that file or is not cached (#1382).

// anotherFile is what is on record where the source serves retriedFile.
var anotherFile = []byte("the file on record")

// recording puts body's hash on record as that of NAIFSPK's file, whatever the
// file's source serves, and returns the hash.
func recording(t *testing.T, c *Client, body []byte) string {
	t.Helper()

	sum := sha256.Sum256(body)

	ep, _ := c.Lookup(NAIFSPK)
	ep.SHA256 = map[string]string{interruptedName: hex.EncodeToString(sum[:])}
	c.SetEndpoint(ep)

	return hex.EncodeToString(sum[:])
}

// assertRefused fails t unless c refuses the file with want and has nothing
// cached. It returns the error.
func assertRefused(t *testing.T, c *Client, want error, opts ...ReadOption) error {
	t.Helper()

	_, _, refused := c.GetFile(t.Context(), NAIFSPK, interruptedName, opts...)
	if !errors.Is(refused, want) {
		t.Errorf("GetFile: %v, want %v", refused, want)
	}

	fsys, prefix, err := c.CacheDir(t.Context(), NAIFSPK)
	if err != nil {
		t.Fatal(err)
	}

	for _, key := range []string{prefix + interruptedName, file.PartialKey(prefix + interruptedName)} {
		if isCached(t, fsys, key) {
			t.Errorf("%s is left of a refused file", key)
		}
	}

	return refused
}

// moveTo has c ask for the file where another scripted source serves it.
func moveTo(t *testing.T, c *Client) *scriptedSource {
	t.Helper()

	other, s := scripted(t)

	ep, _ := other.Lookup(NAIFSPK)
	if err := c.SetURL(NAIFSPK, ep.URL); err != nil {
		t.Fatal(err)
	}

	return s
}

// TestAFileWithItsHashOnRecordIsServed, whole or in the two parts of a download
// that was cut off. The caller's own check still sees it.
func TestAFileWithItsHashOnRecordIsServed(t *testing.T) {
	t.Parallel()

	for name, script := range map[string][]answer{
		"whole":        nil,
		"in two parts": {serveRetried, cutAt(400)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, _ := scripted(t, script...)
			recording(t, c, retriedFile)

			validated := 0

			assertRetried(t, c, WithValidate(func(io.Reader) error {
				validated++

				return nil
			}))

			if validated != 1 {
				t.Errorf("the caller's check ran %d times, want once", validated)
			}
		})
	}
}

// TestAnotherFileThanTheOneOnRecordIsRefused: it is downloaded once, never
// cached, and not downloaded again while its source serves that version. The
// caller's own check is not given it.
func TestAnotherFileThanTheOneOnRecordIsRefused(t *testing.T) {
	t.Parallel()

	c, s := scripted(t)
	want := recording(t, c, anotherFile)

	unasked := WithValidate(func(io.Reader) error {
		t.Error("the caller's check was given a file that is not the one on record")

		return nil
	})

	err := assertRefused(t, c, errWrongHash, unasked)
	if !errors.Is(err, ErrDownloadFailed) || errors.Is(err, ErrRetriable) || errors.Is(err, ErrRejectedSource) {
		t.Errorf("GetFile: %v, want ErrDownloadFailed and neither ErrRetriable nor ErrRejectedSource", err)
	}

	served := sha256.Sum256(retriedFile)
	for _, part := range []string{want, hex.EncodeToString(served[:]), interruptedName} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("GetFile: %v, which does not say %s", err, part)
		}
	}

	if err := assertRefused(t, c, ErrRejectedSource, unasked); !strings.Contains(err.Error(), want) {
		t.Errorf("GetFile: %v, which does not say why the file was refused", err)
	}

	assertAsked(t, s, "HEAD", "GET bytes=0-", "HEAD")
}

// TestAJoinedFileWithAnotherHashIsFetchedWhole: the part that was here may be what
// is wrong with it, which is no reason to refuse the source.
func TestAJoinedFileWithAnotherHashIsFetchedWhole(t *testing.T) {
	t.Parallel()

	c, s := scripted(t, serveRetried, cutAt(400))
	recording(t, c, retriedFile)

	// Cut off, and then with no time to go on.
	c.SetAPIOptions(WithRetries(0))

	if _, _, err := c.GetFile(t.Context(), NAIFSPK, interruptedName); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("GetFile of a file that is cut off: %v, want io.ErrUnexpectedEOF", err)
	}

	fsys, prefix, err := c.CacheDir(t.Context(), NAIFSPK)
	if err != nil {
		t.Fatal(err)
	}

	damaged := bytes.Repeat([]byte("x"), 400)
	if err := WriteFile(t.Context(), fsys, file.PartialKey(prefix+interruptedName), bytes.NewReader(damaged)); err != nil {
		t.Fatal(err)
	}

	assertRetried(t, c)
	assertAsked(t, s, "HEAD", "GET bytes=0-", "HEAD", "GET bytes=400-", "HEAD", "GET bytes=0-")
}

// TestTheFileOnRecordThatItsCallerRefuses is the same one wherever it comes from,
// so no source is asked for it again.
func TestTheFileOnRecordThatItsCallerRefuses(t *testing.T) {
	t.Parallel()

	for name, refuse := range map[string]ReadOption{
		"WithValidate": WithValidate(func(io.Reader) error { return errRejectEverything }),
		"WithRead":     WithRead(func(FS, string) error { return errRejectEverything }),
	} {
		for how, script := range map[string][]answer{"whole": nil, "in two parts": {serveRetried, cutAt(400)}} {
			t.Run(name+", "+how, func(t *testing.T) {
				t.Parallel()

				c, s := scripted(t, script...)
				recording(t, c, retriedFile)

				if err := assertRefused(t, c, errRejectEverything, refuse); errors.Is(err, ErrDownloadFailed) {
					t.Errorf("GetFile: %v, want the check's own error", err)
				}

				asked := []string{"HEAD", "GET bytes=0-"}
				if script != nil {
					asked = append(asked, "HEAD", "GET bytes=400-")
				}

				assertAsked(t, s, asked...)
				_ = assertRefused(t, c, ErrRejectedSource, refuse)
				assertAsked(t, s, asked...)

				elsewhere := moveTo(t, c)

				_ = assertRefused(t, c, ErrRejectedSource, refuse)
				assertAsked(t, elsewhere)
			})
		}
	}
}

// serveAnother is anotherFile, whole, whatever range of it is asked for.
func serveAnother(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("ETag", `"another"`)

	_, _ = w.Write(anotherFile)
}

// TestARefusalOfTheFileOnRecordIsOfThatFileAlone: two files can be kept under one
// name, and that the caller refused one of them says nothing about the other.
func TestARefusalOfTheFileOnRecordIsOfThatFileAlone(t *testing.T) {
	t.Parallel()

	c, s := scripted(t, serveAnother, serveAnother)

	const anotherName = "another.bsp"

	one, two := sha256.Sum256(anotherFile), sha256.Sum256(retriedFile)

	ep, _ := c.Lookup(NAIFSPK)
	ep.SHA256 = map[string]string{anotherName: hex.EncodeToString(one[:]), interruptedName: hex.EncodeToString(two[:])}
	c.SetEndpoint(ep)

	name, refuse := WithCacheName("kernel.bsp"), WithValidate(func(io.Reader) error { return errRejectEverything })

	if _, _, err := c.GetFile(t.Context(), NAIFSPK, anotherName, name, refuse); !errors.Is(err, errRejectEverything) {
		t.Fatalf("GetFile: %v, want the check's own error", err)
	}

	assertRetried(t, c, name)
	assertAsked(t, s, "HEAD", "GET bytes=0-", "HEAD", "GET bytes=0-")
}

// TestARefusalIsForgottenOnceAnotherVersionIsFetched: a source that goes back to
// the version refused is asked for it again, since the caller may take it by now.
func TestARefusalIsForgottenOnceAnotherVersionIsFetched(t *testing.T) {
	t.Parallel()

	c, s := scripted(t, serveAnother, serveAnother)
	refuse := WithValidate(func(io.Reader) error { return errRejectEverything })

	_ = assertRefused(t, c, errRejectEverything, refuse)

	assertRetried(t, c)

	fsys, prefix, err := c.CacheDir(t.Context(), NAIFSPK)
	if err != nil {
		t.Fatal(err)
	}

	if err := c.EvictCached(t.Context(), prefix+interruptedName); err != nil {
		t.Fatal(err)
	}

	s.mu.Lock()
	s.script = []answer{serveAnother, serveAnother}
	s.mu.Unlock()

	if _, key, err := c.GetFile(t.Context(), NAIFSPK, interruptedName); err != nil {
		t.Errorf("GetFile of the version refused before: %v", err)
	} else if got := readCached(t, fsys, key); got != string(anotherFile) {
		t.Errorf("cached %q, want %q", got, anotherFile)
	}
}

// TestSetURLKeepsTheHashOnRecord: another place for a file is not another file.
// Nor is what one place served wrong a reason not to ask the next.
func TestSetURLKeepsTheHashOnRecord(t *testing.T) {
	t.Parallel()

	c, _ := scripted(t)
	recording(t, c, anotherFile)
	_ = assertRefused(t, c, errWrongHash)

	elsewhere := moveTo(t, c)

	_ = assertRefused(t, c, errWrongHash)
	assertAsked(t, elsewhere, "HEAD", "GET bytes=0-")
}

// TestACachedCopyIsNotHashed: it is served as it is, without a request.
func TestACachedCopyIsNotHashed(t *testing.T) {
	t.Parallel()

	c, s := scripted(t)
	assertRetried(t, c)
	recording(t, c, anotherFile)
	assertRetried(t, c)
	assertAsked(t, s, "HEAD", "GET bytes=0-")
}

// TestAFileThatCannotBeHashedIsNotTheSourcesFault: the cache failed, and the
// source is not refused for it.
func TestAFileThatCannotBeHashedIsNotTheSourcesFault(t *testing.T) {
	t.Parallel()

	c, fc, _ := newFaultCache(t.Context(), t)

	other, _ := scripted(t)

	ep, _ := other.Lookup(NAIFSPK)
	if err := c.SetURL(NAIFSPK, ep.URL); err != nil {
		t.Fatal(err)
	}

	recording(t, c, retriedFile)

	_, prefix, err := c.CacheDir(t.Context(), NAIFSPK)
	if err != nil {
		t.Fatal(err)
	}

	partial := file.PartialKey(prefix + interruptedName)
	fault := WithProgress(func(int64, int64) { fc.openErr[partial] = errCacheFault })

	if _, _, err := c.GetFile(t.Context(), NAIFSPK, interruptedName, fault); !errors.Is(err, errCacheFault) || errors.Is(err, errWrongHash) {
		t.Errorf("GetFile: %v, want the cache's own error", err)
	}

	delete(fc.openErr, partial)
	assertRetried(t, c)
}

// TestHashesOnRecord holds the registry to what [Endpoint.SHA256] says of itself.
func TestHashesOnRecord(t *testing.T) {
	t.Parallel()

	var (
		sha  = regexp.MustCompile(`^[0-9a-f]{64}$`)
		with []EndpointID
	)

	for _, ep := range NewClient().Endpoints() {
		if len(ep.SHA256) == 0 {
			continue
		}

		with = append(with, ep.ID)

		if ep.Kind != KindFile || ep.Mutable {
			t.Errorf("%s has hashes on record, and is not an endpoint of files that never change", ep.ID)
		}

		for name, sum := range ep.SHA256 {
			if !sha.MatchString(sum) || !slices.Contains(ep.Files, name) {
				t.Errorf("%s has the hash %q for %q, and its files are %q", ep.ID, sum, name, ep.Files)
			}
		}
	}

	if want := []EndpointID{SFDDustMap}; !slices.Equal(with, want) {
		t.Errorf("endpoints with hashes on record: %v, want %v", with, want)
	}
}

// TestALookedUpHashIsACopy: writing to it does not change what is on record.
func TestALookedUpHashIsACopy(t *testing.T) {
	t.Parallel()

	c := NewClient()

	ep, _ := c.Lookup(SFDDustMap)
	want := maps.Clone(ep.SHA256)

	clear(ep.SHA256)

	if again, _ := c.Lookup(SFDDustMap); !maps.Equal(again.SHA256, want) {
		t.Errorf("the hashes on record became %v, want %v", again.SHA256, want)
	}
}
