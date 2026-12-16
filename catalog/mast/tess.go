package mast

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/TuSKan/astrogo/remote"
	"github.com/TuSKan/astrogo/unit"
)

// TESSLightCurve is one of a star's TESS light curves at MAST: the light
// curve the Science Processing Operations Center (SPOC) made of one sector at
// one exposure.
//
// TIC is the star's TESS Input Catalog number. Exposure is the cadence, 2
// minutes or 20 seconds. Name is the file's path under [remote.TESSTargets],
// which [remote.GetFile] fetches and fits/tess reads.
type TESSLightCurve struct {
	TIC      int64
	Sector   int
	Exposure unit.Duration
	Name     string
}

// tessProduct is the prefix of a TESS product's MAST URI, before its file
// name.
const tessProduct = "mast:TESS/product/"

// TESSLightCurves asks MAST's CAOM observation table, through [remote.MAST],
// for the SPOC light curves of the TESS Input Catalog star tic, ordered by
// sector and, within one, by exposure, the shortest first. A star that TESS
// never observed at 2 minutes or faster has none.
//
// The answer is never cached, so offline it is [remote.ErrOffline]. An
// answer that MAST reports as an error or as unfinished, one cut short, or
// one with a light curve of another star or sector is [ErrAPIError].
func TESSLightCurves(ctx context.Context, tic int64) ([]TESSLightCurve, error) {
	request, err := json.Marshal(map[string]any{
		"service": "Mast.Caom.Filtered",
		"format":  "json",
		"params": map[string]any{
			"columns": "target_name,sequence_number,t_exptime,dataURL",
			"filters": []map[string]any{
				{"paramName": "obs_collection", "values": []string{"TESS"}},
				{"paramName": "provenance_name", "values": []string{"SPOC"}},
				{"paramName": "dataproduct_type", "values": []string{"timeseries"}},
				{"paramName": "target_name", "values": []string{strconv.FormatInt(tic, 10)}},
			},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("mast: TESS light curves of TIC %d: %w", tic, err)
	}

	form := url.Values{}
	form.Set("request", string(request))

	body, err := remote.Default().PostForm(ctx, remote.MAST, "", form)
	if err != nil {
		return nil, fmt.Errorf("mast: TESS light curves of TIC %d: %w", tic, err)
	}

	defer func() { _ = body.Close() }()

	data, err := io.ReadAll(body)
	if err != nil {
		return nil, fmt.Errorf("mast: TESS light curves of TIC %d: %w", tic, err)
	}

	return parseTESSLightCurves(data, tic)
}

// parseTESSLightCurves reads a Mast.Caom.Filtered answer as the SPOC light
// curves of tic, skipping the time series that are not one sector's light
// curve: the data validation time series of a run over several sectors.
func parseTESSLightCurves(data []byte, tic int64) ([]TESSLightCurve, error) {
	var answer struct {
		Status string `json:"status"`
		Msg    string `json:"msg"`
		Paging struct {
			RowsFiltered int `json:"rowsFiltered"`
		} `json:"paging"`
		Data []struct {
			Target   string  `json:"target_name"`
			Sector   int     `json:"sequence_number"`
			Exposure float64 `json:"t_exptime"`
			DataURL  string  `json:"dataURL"`
		} `json:"data"`
	}

	if err := json.Unmarshal(data, &answer); err != nil {
		return nil, fmt.Errorf("%w: TESS light curves of TIC %d: %w", ErrAPIError, tic, err)
	}

	switch {
	case answer.Status == "ERROR":
		return nil, fmt.Errorf("%w: TESS light curves of TIC %d: %s", ErrAPIError, tic, answer.Msg)
	case answer.Status != "COMPLETE":
		return nil, fmt.Errorf("%w: TESS light curves of TIC %d: status %q", ErrAPIError, tic, answer.Status)
	case len(answer.Data) < answer.Paging.RowsFiltered:
		return nil, fmt.Errorf("%w: TESS light curves of TIC %d: %d of %d rows", ErrAPIError, tic, len(answer.Data), answer.Paging.RowsFiltered)
	}

	padded := fmt.Sprintf("%016d", tic)

	var curves []TESSLightCurve

	for _, r := range answer.Data {
		file, ok := strings.CutPrefix(r.DataURL, tessProduct)
		if !ok || r.Target != strconv.FormatInt(tic, 10) {
			return nil, fmt.Errorf("%w: asked for TIC %d's TESS light curves, given target %q's %q", ErrAPIError, tic, r.Target, r.DataURL)
		}

		if !strings.HasSuffix(file, "_lc.fits") && !strings.HasSuffix(file, "-lc.fits") {
			continue
		}

		if !plainFileName(file) || r.Sector <= 0 || r.Exposure <= 0 ||
			!strings.Contains(file, fmt.Sprintf("-s%04d-%s-", r.Sector, padded)) {
			return nil, fmt.Errorf("%w: TIC %d's light curve %s is not sector %d's at a %g-second exposure", ErrAPIError, tic, file, r.Sector, r.Exposure)
		}

		curves = append(curves, TESSLightCurve{
			TIC:      tic,
			Sector:   r.Sector,
			Exposure: unit.Seconds(r.Exposure),
			Name:     fmt.Sprintf("s%04d/%s/%s/%s/%s/%s", r.Sector, padded[0:4], padded[4:8], padded[8:12], padded[12:16], file),
		})
	}

	slices.SortFunc(curves, func(a, b TESSLightCurve) int {
		return cmp.Or(cmp.Compare(a.Sector, b.Sector), cmp.Compare(a.Exposure, b.Exposure))
	})

	return curves, nil
}

// plainFileName reports whether s is made of the characters a TESS file name
// uses, letters, digits, '-', '_' and '.', so that as the last element of a
// cache path it names a file in the star's directory and nowhere else.
func plainFileName(s string) bool {
	if s == "" || strings.Trim(s, ".") == "" {
		return false
	}

	return !strings.ContainsFunc(s, func(c rune) bool {
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9', c == '-', c == '_', c == '.':
			return false
		}

		return true
	})
}
