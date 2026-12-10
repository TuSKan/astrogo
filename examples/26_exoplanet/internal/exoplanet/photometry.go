package exoplanet

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"math"
	"slices"

	"github.com/TuSKan/astrogo/fits"
	"github.com/TuSKan/astrogo/remote"
	"github.com/TuSKan/astrogo/timeseries"
	"github.com/TuSKan/astrogo/unit"
)

// sample is one accepted exposure: Row is one-based within its quarter's
// table, and TimeBTJD is BJD_TDB − 2457000.
type sample struct {
	Quarter, Row, Cadence int
	TimeBTJD, Flux, Sigma float64
}

// rejection is a row the example did not keep, and why.
type rejection struct {
	Quarter, Row int
	Reason       string
}

// The reasons a row is not kept.
const (
	rejectQuality     = "a quality flag"
	rejectTime        = "an invalid time"
	rejectFlux        = "an invalid flux"
	rejectSigma       = "an invalid error"
	rejectCadence     = "an invalid cadence number"
	rejectDetrend     = "fewer than five neighbors or no positive median to detrend by"
	detrendHalfWindow = .5 // days
)

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// fetchFITS fetches the file name of a MAST archive through remote, which
// downloads it once into astrogo's cache, and returns it decoded, gzipped or
// not, with the SHA-256 of its bytes as stored.
func fetchFITS(ctx context.Context, id remote.EndpointID, name string) (*fits.File, string, error) {
	fsys, key, err := remote.GetFile(ctx, id, name)
	if err != nil {
		return nil, "", fmt.Errorf("fetch %s: %w", name, err)
	}

	raw, err := fs.ReadFile(fsys, key)
	if err != nil {
		return nil, "", fmt.Errorf("read %s: %w", name, err)
	}

	sum := fmt.Sprintf("%x", sha256.Sum256(raw))

	if bytes.HasPrefix(raw, []byte{0x1f, 0x8b}) {
		if raw, err = gunzip(raw); err != nil {
			return nil, sum, fmt.Errorf("decompress %s: %w", name, err)
		}
	}

	file, err := fits.Read(bytes.NewReader(raw))
	if err != nil {
		return nil, sum, fmt.Errorf("decode %s: %w", name, err)
	}

	return file, sum, nil
}

// gunzip decompresses a whole gzip stream, so its checksum is checked.
func gunzip(raw []byte) ([]byte, error) {
	z, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("read gzip header: %w", err)
	}

	out, err := io.ReadAll(z)
	if err != nil {
		return nil, fmt.Errorf("read gzip stream: %w", err)
	}

	if err := z.Close(); err != nil {
		return nil, fmt.Errorf("close gzip stream: %w", err)
	}

	return out, nil
}

// rejectReason is why a row fails the example's row rules, or "" if it
// passes them: a zero quality flag, a finite time and flux, a finite positive
// error and a non-negative cadence number.
func rejectReason(quality int, t unit.Duration, flux, sigma float64, cadence int) string {
	switch {
	case quality != 0:
		return rejectQuality
	case !finite(t.Days()):
		return rejectTime
	case !finite(flux):
		return rejectFlux
	case !finite(sigma) || sigma <= 0:
		return rejectSigma
	case cadence < 0:
		return rejectCadence
	}

	return ""
}

// detrend sorts one quarter's rows by time and normalizes them with
// timeseries.Detrend: each row's flux and error divided by the median raw
// flux within ±half a day, never across a gap longer than half a day, then
// one subtracted from the flux. A row whose window holds fewer than five
// rows, or whose median is not positive, is rejected.
func detrend(rows []sample) ([]sample, []rejection, error) {
	rows = slices.Clone(rows)
	slices.SortStableFunc(rows, func(a, b sample) int { return cmp.Compare(a.TimeBTJD, b.TimeBTJD) })

	lc, kept, err := timeseries.Detrend(lightCurve(rows, 0), unit.Days(2*detrendHalfWindow), unit.Days(detrendHalfWindow), 5, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("detrend: %w", err)
	}

	var (
		accepted []sample
		rejected []rejection
	)

	next := 0

	for i, row := range rows {
		if next < len(kept) && kept[next] == i {
			row.Flux, row.Sigma = lc.Flux[next], lc.FluxSigma[next]
			accepted = append(accepted, row)
			next++

			continue
		}

		rejected = append(rejected, rejection{Quarter: row.Quarter, Row: row.Row, Reason: rejectDetrend})
	}

	return accepted, rejected, nil
}
