package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/TuSKan/astrogo/fits"
)

var errProduct = errors.New("invalid SPOC product")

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

	p.File = filepath.Base(path)

	p.SHA256 = fmt.Sprintf("%x", sha256.Sum256(raw))
	if len(file.HDUs) == 0 {
		return p, fmt.Errorf("%w: empty FITS file", errProduct)
	}

	primary := file.HDUs[0].Header()

	scope, err := primary.GetString("TELESCOP")
	if err != nil || strings.TrimSpace(scope) != "TESS" {
		return p, fmt.Errorf("%w: expected a TESS primary header", errProduct)
	}

	if p.TIC, err = primary.GetInt("TICID"); err != nil {
		return p, fmt.Errorf("read TICID: %w", err)
	}

	if p.Sector, err = primary.GetInt("SECTOR"); err != nil {
		return p, fmt.Errorf("read SECTOR: %w", err)
	}

	if p.DataRelease, err = primary.GetInt("DATA_REL"); err != nil {
		return p, fmt.Errorf("read DATA_REL: %w", err)
	}

	if p.ProcessingVersion, err = primary.GetString("PROCVER"); err != nil {
		return p, fmt.Errorf("read PROCVER: %w", err)
	}

	p.ProcessingVersion = strings.TrimSpace(p.ProcessingVersion)

	var lc *fits.BintableHDU

	for _, hdu := range file.HDUs {
		if table, ok := hdu.(*fits.BintableHDU); ok {
			if table.Batch != nil {
				defer table.Batch.Release()
			}

			name, _ := table.Header().GetString("EXTNAME")
			if strings.TrimSpace(name) == "LIGHTCURVE" {
				if lc != nil {
					return p, fmt.Errorf("%w: ambiguous LIGHTCURVE extensions", errProduct)
				}

				lc = table
			}
		}
	}

	if lc == nil {
		return p, fmt.Errorf("%w: missing LIGHTCURVE binary table", errProduct)
	}

	h := lc.Header()
	for key, want := range map[string]string{"TIMESYS": "TDB", "TIMEREF": "SOLARSYSTEM", "TIMEUNIT": "d"} {
		value, getErr := h.GetString(key)
		if getErr != nil || strings.TrimSpace(value) != want {
			return p, fmt.Errorf("%w: %s: expected %s, got %q", errProduct, key, want, value)
		}
	}

	if mid, e := h.GetFloat("TIMEPIXR"); e != nil || mid != .5 {
		return p, fmt.Errorf("%w: expected mid-exposure timestamps", errProduct)
	}

	if zero, e := h.GetFloat("TIMEZERO"); !errors.Is(e, fits.ErrKeyNotFound) && (e != nil || zero != 0) {
		return p, fmt.Errorf("%w: unsupported TIMEZERO offset", errProduct)
	}

	i, e := h.GetInt("BJDREFI")
	if e != nil {
		return p, fmt.Errorf("read BJDREFI: %w", e)
	}

	frac, e := h.GetFloat("BJDREFF")
	if e != nil {
		return p, fmt.Errorf("read BJDREFF: %w", e)
	}

	if i != 2457000 || frac != 0 {
		return p, fmt.Errorf("%w: expected the SPOC BTJD reference of 2457000", errProduct)
	}

	p.ReferenceBJD = float64(i) + frac

	p.CadenceDays, err = h.GetFloat("TIMEDEL")
	if err != nil || !finite(p.CadenceDays) || p.CadenceDays <= 0 {
		return p, fmt.Errorf("%w: invalid TIMEDEL", errProduct)
	}

	for col, want := range map[string]string{"TIME": "BJD - 2457000, days", "PDCSAP_FLUX": "e-/s", "PDCSAP_FLUX_ERR": "e-/s"} {
		u, e := lc.ColumnUnit(col)
		if e != nil || u != want {
			return p, fmt.Errorf("%w: %s: expected unit %q, got %q", errProduct, col, want, u)
		}
	}

	var cols [][]float64

	for _, name := range []string{"TIME", "PDCSAP_FLUX", "PDCSAP_FLUX_ERR", "QUALITY", "CADENCENO"} {
		col, e := lc.GetFloatColumn(name)
		if e != nil {
			return p, fmt.Errorf("read column %s: %w", name, e)
		}

		cols = append(cols, col)
	}

	p.Rows = len(cols[0])
	for j, t := range cols[0] {
		f, sig, q, cad := cols[1][j], cols[2][j], cols[3][j], cols[4][j]

		var reason string

		switch {
		case !finite(q):
			reason = "missing quality"
		case q != 0:
			reason = fmt.Sprintf("quality mask %g", q)
		case !finite(t):
			reason = "invalid time"
		case !finite(f):
			reason = "invalid flux"
		case !finite(sig) || sig <= 0:
			reason = "invalid uncertainty"
		case !finite(cad) || cad < 0 || math.Trunc(cad) != cad || cad > math.MaxInt32:
			reason = "invalid cadence number"
		}

		if reason != "" {
			p.Rejected = append(p.Rejected, rejection{Row: j + 1, Reason: reason})
			continue
		}

		p.Accepted = append(p.Accepted, sample{Row: j + 1, Cadence: int(cad), TimeBTJD: t, Flux: f, Sigma: sig})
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
