package jpl

import (
	"bytes"
	"encoding/binary"
	"errors"
	"strings"
	"testing"

	"github.com/TuSKan/astrogo/ephemeris/core"
	"github.com/TuSKan/astrogo/ephemeris/jpl/spk"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/internal/remotetest"
	"github.com/TuSKan/astrogo/internal/testutil"
	"github.com/TuSKan/astrogo/remote"
	"github.com/TuSKan/astrogo/unit"
)

// TestLoadSmallBodyKernelsRefusesAnEmptyMatch covers the defect this rule
// exists for: spk.CacheAPI returns an empty slice rather than an error when
// Horizons matches nothing, so the loop below it did nothing and the caller
// got a provider back with a nil error and only its planetary base.
func TestLoadSmallBodyKernelsRefusesAnEmptyMatch(t *testing.T) {
	p := &Provider{kernel: "Ceres"}

	err := p.loadSmallBodyKernels(nil)
	if !errors.Is(err, ErrNoSmallBodyKernel) {
		t.Fatalf("loadSmallBodyKernels(nil) = %v, want ErrNoSmallBodyKernel", err)
	}
}

// TestLoadSmallBodyKernelsNamesTheDesignation guards the part of the message
// that does the work. "Ceres" fails while "1;" succeeds, and a reader who is
// not told which designation was tried has no way to find that out.
func TestLoadSmallBodyKernelsNamesTheDesignation(t *testing.T) {
	p := &Provider{kernel: "totally-not-a-body-xyz"}

	err := p.loadSmallBodyKernels(nil)
	if err == nil {
		t.Fatal("expected an error")
	}

	if !strings.Contains(err.Error(), "totally-not-a-body-xyz") {
		t.Errorf("error does not name the designation tried: %v", err)
	}
}

// closedKernel is a kernel in memory that counts its closing.
type closedKernel struct {
	*bytes.Reader

	n *int
}

func (k closedKernel) Close() error {
	*k.n++

	return nil
}

// oneSegment is a kernel that declares one segment, of target about center in a
// NAIF frame, and holds no data for it: a file record and a summary record.
func oneSegment(target, center, frame uint32) []byte {
	kernel := make([]byte, 2*spk.RecordSize)
	order := binary.LittleEndian
	order.PutUint32(kernel[8:], 2)
	order.PutUint32(kernel[12:], 6)
	order.PutUint32(kernel[76:], 2)
	copy(kernel[88:], "LTL-IEEE")

	summary := kernel[spk.RecordSize:]
	order.PutUint64(summary[16:], 0x3ff0000000000000) // 1, as a double

	for i, v := range []uint32{target, center, frame, 2, 1000, 2000} {
		order.PutUint32(summary[40+4*i:], v)
	}

	return kernel
}

// TestLoadSmallBodyKernelsClosesWhatItDoesNotAdd: a kernel in another frame is
// refused, and neither it nor the one after it is anybody's to close any more.
func TestLoadSmallBodyKernelsClosesWhatItDoesNotAdd(t *testing.T) {
	kernel := oneSegment(20000433, 10, 17) // in ECLIPJ2000

	const kernels = 2

	var closed int

	readers := make([]*spk.Reader, 0, kernels)

	for range kernels {
		r, err := spk.NewReader(closedKernel{bytes.NewReader(kernel), &closed})
		if err != nil {
			t.Fatal(err)
		}

		readers = append(readers, r)
	}

	p := &Provider{kernel: "433"}
	if err := p.loadSmallBodyKernels(readers); !errors.Is(err, ErrUnsupportedFrame) {
		t.Fatalf("loadSmallBodyKernels = %v, want ErrUnsupportedFrame", err)
	}

	if closed != len(readers) {
		t.Errorf("%d of %d kernels were closed", closed, len(readers))
	}
}

// TestNewProviderClosesWhatItOpened: a small body is refused after the planetary
// kernel is open, and the caller has no provider to close. A search that skips a
// hundred bodies would hold that kernel open a hundred times.
func TestNewProviderClosesWhatItOpened(t *testing.T) {
	t.Cleanup(remote.Capture(remote.NAIFSPK).Restore)
	remotetest.RefuseDownloads(t, remote.JPLHorizonsSPK)
	remote.SetDataDir(testutil.FileURL(t, t.TempDir()))

	// The planetary kernel is one made here, so the test needs no network.
	naif := testutil.FileURL(t, t.TempDir())

	source, err := remote.OpenFS(t.Context(), naif)
	if err != nil {
		t.Fatal(err)
	}

	if err := remote.WriteFile(t.Context(), source, "planets/de440s.bsp", bytes.NewReader(oneSegment(3, 0, 1))); err != nil {
		t.Fatal(err)
	}

	if err := remote.SetURL(remote.NAIFSPK, naif); err != nil {
		t.Fatal(err)
	}

	var opened *Provider

	start := epoch.FromJD(2461309.4, epoch.TDB)

	_, err = NewProvider(t.Context(), core.SmallBody, "no such body",
		WithTimeInterval(start, start.Add(unit.Days(1))), func(p *Provider) { opened = p })
	if !errors.Is(err, remote.ErrDownloadDenied) {
		t.Fatalf("NewProvider = %v, want ErrDownloadDenied", err)
	}

	if len(opened.Kernels) != 1 {
		t.Fatalf("%d kernels were opened, want the planetary one", len(opened.Kernels))
	}

	// A file can be closed once.
	if err := opened.Kernels[0].Reader.Close(); err == nil {
		t.Error("the planetary kernel was still open")
	}
}
