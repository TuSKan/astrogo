package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"

	"github.com/TuSKan/astrogo/fits"
	"github.com/TuSKan/astrogo/fits/tess"
)

// sample is one accepted exposure. Row is one-based within its table; a
// Kepler product has a table per quarter, so Quarter completes the row's
// identity there and is zero for TESS.
type sample struct {
	Quarter               int `json:",omitempty"`
	Row, Cadence, Segment int
	TimeBTJD, Flux, Sigma float64
}

type rejection struct {
	Quarter int `json:",omitempty"`
	Row     int
	Reason  string
}

// product is one SPOC light curve. DataRelease and ProcessingVersion are the
// primary header's DATA_REL and PROCVER: the archive's release notes are
// keyed to them, including the reprocessing that corrected early sectors'
// timestamps by up to 2 s, so a timing result is traceable to the product it came
// from.
type product struct {
	File, SHA256              string
	TIC, Sector, Rows         int
	DataRelease               int
	ProcessingVersion         string
	ReferenceBJD, CadenceDays float64
	Accepted                  []sample
	Rejected                  []rejection
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// release frees the Arrow batches of a file's tables.
func release(file *fits.File) {
	for _, hdu := range file.HDUs {
		if table, ok := hdu.(*fits.BintableHDU); ok && table.Batch != nil {
			table.Batch.Release()
		}
	}
}

// readProduct reads a SPOC light curve through fits/tess and applies the
// example's row rules. The light curve's origin is BTJD 0, so a time offset
// in days is the row's BTJD.
func readProduct(path string) (product, error) {
	var p product

	raw, err := os.ReadFile(path)
	if err != nil {
		return p, fmt.Errorf("read product: %w", err)
	}

	file, err := fits.Read(bytes.NewReader(raw))
	if err != nil {
		return p, fmt.Errorf("decode FITS: %w", err)
	}

	defer release(file)

	lc, err := tess.ReadLightCurve(file)
	if err != nil {
		return p, fmt.Errorf("read SPOC light curve: %w", err)
	}

	p = product{
		File: filepath.Base(path), SHA256: fmt.Sprintf("%x", sha256.Sum256(raw)),
		TIC: lc.TIC, Sector: lc.Sector, Rows: len(lc.TimeOffsets), DataRelease: lc.DataRelease, ProcessingVersion: lc.ProcessingVersion,
		ReferenceBJD: lc.Origin.JD(), CadenceDays: lc.Cadence.Days(),
	}

	for j, t := range lc.TimeOffsets {
		f, sig, q, cad := lc.Flux[j], lc.FluxSigma[j], lc.Quality[j], lc.Cadences[j]

		var reason string

		switch {
		case q != 0:
			reason = fmt.Sprintf("quality mask %d", q)
		case !finite(t.Days()):
			reason = "invalid time"
		case !finite(f):
			reason = "invalid flux"
		case !finite(sig) || sig <= 0:
			reason = "invalid uncertainty"
		case cad < 0:
			reason = "invalid cadence number"
		}

		if reason != "" {
			p.Rejected = append(p.Rejected, rejection{Row: j + 1, Reason: reason})
			continue
		}

		p.Accepted = append(p.Accepted, sample{Row: j + 1, Cadence: cad, TimeBTJD: t.Days(), Flux: f, Sigma: sig})
	}

	return p, nil
}

// detrend sorts the accepted rows by time, splits them into segments at gaps
// longer than half a day, and divides each row's flux and error by the median
// raw flux within ±0.5 day in its segment, then subtracts one from the flux.
// Rows for which masked reports true still get normalized but are left out
// of every median, so a known transit does not pull down the baseline around
// it; nil masks nothing. A row whose window holds fewer than five unmasked
// rows is rejected. Every median is read from raw flux, so normalizing one
// row cannot change its neighbor's.
func (p *product) detrend(masked func(btjd float64) bool) {
	rows := slices.Clone(p.Accepted)
	p.Accepted = nil

	slices.SortStableFunc(rows, func(a, b sample) int {
		if a.TimeBTJD < b.TimeBTJD {
			return -1
		}

		if a.TimeBTJD > b.TimeBTJD {
			return 1
		}

		return 0
	})

	var scratch []float64

	segment := 0

	for first := 0; first < len(rows); {
		last := first + 1
		for last < len(rows) && rows[last].TimeBTJD-rows[last-1].TimeBTJD <= .5 {
			last++
		}

		segment++

		lo, hi := first, first
		for _, row := range rows[first:last] {
			for lo < last && rows[lo].TimeBTJD < row.TimeBTJD-.5 {
				lo++
			}

			for hi < last && rows[hi].TimeBTJD <= row.TimeBTJD+.5 {
				hi++
			}

			scratch = scratch[:0]

			for _, r := range rows[lo:hi] {
				if masked == nil || !masked(r.TimeBTJD) {
					scratch = append(scratch, r.Flux)
				}
			}

			if len(scratch) < 5 {
				p.Rejected = append(p.Rejected, rejection{Quarter: row.Quarter, Row: row.Row, Reason: "fewer than five local samples"})
				continue
			}

			slices.Sort(scratch)
			m := len(scratch) / 2

			median := scratch[m]
			if len(scratch)%2 == 0 {
				median = .5*scratch[m-1] + .5*median
			}

			if median <= 0 || !finite(median) {
				p.Rejected = append(p.Rejected, rejection{Quarter: row.Quarter, Row: row.Row, Reason: "invalid local median"})
				continue
			}

			row.Flux = row.Flux/median - 1
			row.Sigma /= median
			row.Segment = segment
			p.Accepted = append(p.Accepted, row)
		}

		first = last
	}
}
