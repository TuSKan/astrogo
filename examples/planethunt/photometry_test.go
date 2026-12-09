package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TuSKan/astrogo/unit"
)

func TestRejectReason(t *testing.T) {
	nan, inf := math.NaN(), math.Inf(1)

	for _, c := range []struct {
		name        string
		quality     int
		time        unit.Duration
		flux, sigma float64
		cadence     int
		want        string
	}{
		{"accepted", 0, unit.Days(1), 1, .1, 0, ""},
		{"flagged", 16, unit.Days(1), 1, .1, 0, "quality mask 16"},
		{"flagged before invalid", 4, unit.Duration(nan), nan, -1, -1, "quality mask 4"},
		{"NaN time", 0, unit.Duration(nan), 1, .1, 0, "invalid time"},
		{"infinite time", 0, unit.Duration(inf), 1, .1, 0, "invalid time"},
		{"NaN flux", 0, unit.Days(1), nan, .1, 0, "invalid flux"},
		{"infinite flux", 0, unit.Days(1), -inf, .1, 0, "invalid flux"},
		{"zero error", 0, unit.Days(1), 1, 0, 0, "invalid uncertainty"},
		{"negative error", 0, unit.Days(1), 1, -.1, 0, "invalid uncertainty"},
		{"NaN error", 0, unit.Days(1), 1, nan, 0, "invalid uncertainty"},
		{"negative cadence", 0, unit.Days(1), 1, .1, -1, "invalid cadence number"},
	} {
		if got := rejectReason(c.quality, c.time, c.flux, c.sigma, c.cadence); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// gzipped compresses b as one gzip stream.
func gzipped(t *testing.T, b []byte) []byte {
	t.Helper()

	var buf bytes.Buffer

	z := gzip.NewWriter(&buf)
	if _, err := z.Write(b); err != nil {
		t.Fatal(err)
	}

	if err := z.Close(); err != nil {
		t.Fatal(err)
	}

	return buf.Bytes()
}

func TestReadFITS(t *testing.T) {
	plain := testProduct(t, "TDB")

	raw, err := os.ReadFile(plain)
	if err != nil {
		t.Fatal(err)
	}

	write := func(name string, b []byte) string {
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}

		return path
	}

	file, sum, err := readFITS(plain)
	if err != nil || sum != fmt.Sprintf("%x", sha256.Sum256(raw)) {
		t.Fatalf("plain file: sum %s, %v, want the SHA-256 of its bytes", sum, err)
	}

	packed := gzipped(t, raw)

	unpacked, packedSum, err := readFITS(write("lc.fits.gz", packed))
	if err != nil {
		t.Fatalf("gzipped file: %v", err)
	}

	if packedSum != fmt.Sprintf("%x", sha256.Sum256(packed)) || len(unpacked.HDUs) != len(file.HDUs) {
		t.Errorf("gzipped file: sum %s and %d HDUs, want the SHA-256 of the stored bytes and %d HDUs", packedSum, len(unpacked.HDUs), len(file.HDUs))
	}

	// The CRC-32 is the gzip trailer's first four bytes: a damaged one must
	// fail, so the whole stream is read and checked.
	damaged := bytes.Clone(packed)
	damaged[len(damaged)-8] ^= 0xff

	for _, c := range []struct{ name, path, want string }{
		{"not FITS", write("junk.fits", []byte("not a FITS file")), "decode junk.fits"},
		{"gzipped, not FITS", write("junk.fits.gz", gzipped(t, []byte("not a FITS file"))), "decode junk.fits.gz"},
		{"damaged checksum", write("damaged.fits.gz", damaged), "decompress damaged.fits.gz"},
	} {
		if _, _, err := readFITS(c.path); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want an error containing %q", c.name, err, c.want)
		}
	}

	if _, _, err := readFITS(filepath.Join(t.TempDir(), "missing.fits")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing file: %v, want os.ErrNotExist", err)
	}
}
