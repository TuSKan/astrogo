package mast

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/catalog/internal/finite"
	"github.com/TuSKan/astrogo/catalog/resolve"
	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/remote"
	"github.com/TuSKan/astrogo/unit"
)

// TESSLightCurve is one of a star's TESS light curves at MAST: the light
// curve the Science Processing Operations Center (SPOC) made of one sector at
// one exposure.
//
// TIC is the star's TESS Input Catalog number. Exposure is the cadence, 2
// minutes or 20 seconds. Name is the file's path under [remote.TESSTargets],
// which [remote.GetFile] fetches and fits/tess reads. Position is where the
// TESS Input Catalog places the star, at epoch J2000.
type TESSLightCurve struct {
	TIC      int64
	Sector   int
	Exposure unit.Duration
	Name     string
	Position coord.ICRS
}

// tessProduct is the prefix of a TESS product's MAST URI, before its file
// name.
const tessProduct = "mast:TESS/product/"

// tessColumns are the CAOM columns a light curve is read from.
const tessColumns = "target_name,sequence_number,t_exptime,dataURL,s_ra,s_dec"

// tessFilters select the rows of TESS's SPOC time series.
const tessFilters = `{"paramName":"obs_collection","values":["TESS"]},` +
	`{"paramName":"provenance_name","values":["SPOC"]},` +
	`{"paramName":"dataproduct_type","values":["timeseries"]}`

// tessRequest is the Mast.Caom.Filtered request for the SPOC time series of
// one star, whose TIC, an integer, fills its one verb.
const tessRequest = `{"service":"Mast.Caom.Filtered","format":"json","params":{` +
	`"columns":"` + tessColumns + `","filters":[` + tessFilters + `,` +
	`{"paramName":"target_name","values":["%d"]}]}}`

// tessConeRequest is the Mast.Caom.Filtered.Position request for the SPOC
// time series in a cone, whose right ascension, declination and radius, in
// degrees, fill its three verbs.
const tessConeRequest = `{"service":"Mast.Caom.Filtered.Position","format":"json","params":{` +
	`"columns":"` + tessColumns + `","filters":[` + tessFilters + `],` +
	`"position":"%s, %s, %s"}}`

// TESSLightCurves asks MAST's CAOM observation table, through [remote.MAST],
// for the SPOC light curves of the TESS Input Catalog star tic, ordered by
// sector and, within one, by exposure, the shortest first. A star that TESS
// never observed at 2 minutes or faster has none.
//
// The answer is never cached, so offline it is [remote.ErrOffline]. An
// answer that MAST reports as an error or as unfinished, one cut short, or
// one with a light curve of another star or sector, or of no position, is
// [ErrAPIError].
func TESSLightCurves(ctx context.Context, tic int64) ([]TESSLightCurve, error) {
	what := fmt.Sprintf("TESS light curves of TIC %d", tic)

	data, err := askTESS(ctx, fmt.Sprintf(tessRequest, tic), what)
	if err != nil {
		return nil, err
	}

	return parseTESSLightCurves(data, tic)
}

// TESSLightCurvesWithin asks MAST's CAOM observation table, through
// [remote.MAST], for the SPOC light curves of every star whose TESS Input
// Catalog position is within radius of center, ordered by TIC number and
// then as [TESSLightCurves] orders one star's. A center with proper motion
// is moved to epoch J2000 first, the catalog's. A radius that is NaN,
// infinite or negative is [resolve.ErrInvalidRadius], a center that is not
// a position is [coord.ErrNotFinite] or [coord.ErrLatitudeRange], and one
// that SOFA cannot move to J2000 is [coord.ErrPropagationFailed], each sent
// nowhere.
//
// MAST takes from seconds to minutes to search a cone, and the time does not
// follow the cone's size. The answer is never cached, so offline it is
// [remote.ErrOffline]. An answer that MAST reports as an error or as
// unfinished, one cut short, or one with a light curve whose star, sector or
// position is not its own, is [ErrAPIError].
func TESSLightCurvesWithin(ctx context.Context, center coord.ICRS, radius angle.Angle) ([]TESSLightCurve, error) {
	rad := radius.Degrees()
	if math.IsNaN(rad) || math.IsInf(rad, 0) || rad < 0 {
		return nil, fmt.Errorf("mast: %w: %g deg", resolve.ErrInvalidRadius, rad)
	}

	if err := center.Validate(); err != nil {
		return nil, fmt.Errorf("mast: cone center: %w", err)
	}

	if !finite.Is(center.RA().Degrees()) {
		return nil, fmt.Errorf("mast: cone center: %w", coord.ErrNotFinite)
	}

	at, err := coord.PropagateEpoch(center, epoch.J2000())
	if err != nil {
		return nil, fmt.Errorf("mast: cone center: %w", err)
	}

	ra, dec := math.Mod(at.RA().Degrees(), 360), at.Dec().Degrees()
	if ra < 0 {
		ra += 360
	}

	// Every number goes out as the shortest decimal that reads back to the
	// same float64, never in exponent form.
	format := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

	what := fmt.Sprintf("TESS light curves within %g deg of %g, %g", rad, ra, dec)

	data, err := askTESS(ctx, fmt.Sprintf(tessConeRequest, format(ra), format(dec), format(rad)), what)
	if err != nil {
		return nil, err
	}

	return parseTESSCone(data, at, radius)
}

// askTESS posts a CAOM request to MAST and reads its whole answer.
func askTESS(ctx context.Context, request, what string) ([]byte, error) {
	form := url.Values{}
	form.Set("request", request)

	body, err := remote.Default().PostForm(ctx, remote.MAST, "", form)
	if err != nil {
		return nil, fmt.Errorf("mast: %s: %w", what, err)
	}

	defer func() { _ = body.Close() }()

	data, err := io.ReadAll(body)
	if err != nil {
		return nil, fmt.Errorf("mast: %s: %w", what, err)
	}

	return data, nil
}

// tessRow is one row of a CAOM answer: a time series of one star.
type tessRow struct {
	Target   string   `json:"target_name"`
	Sector   int      `json:"sequence_number"`
	Exposure float64  `json:"t_exptime"`
	DataURL  string   `json:"dataURL"`
	RA       *float64 `json:"s_ra"`
	Dec      *float64 `json:"s_dec"`
}

// readTESSRows reads a CAOM answer's rows, refusing an answer that MAST
// reports as an error or as unfinished, or one cut short.
func readTESSRows(data []byte, what string) ([]tessRow, error) {
	var answer struct {
		Status string `json:"status"`
		Msg    string `json:"msg"`
		Paging struct {
			RowsFiltered int `json:"rowsFiltered"`
		} `json:"paging"`
		Data []tessRow `json:"data"`
	}

	if err := json.Unmarshal(data, &answer); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrAPIError, what, err)
	}

	switch {
	case answer.Status == "ERROR":
		return nil, fmt.Errorf("%w: %s: %s", ErrAPIError, what, answer.Msg)
	case answer.Status != "COMPLETE":
		return nil, fmt.Errorf("%w: %s: status %q", ErrAPIError, what, answer.Status)
	case len(answer.Data) < answer.Paging.RowsFiltered:
		return nil, fmt.Errorf("%w: %s: %d of %d rows", ErrAPIError, what, len(answer.Data), answer.Paging.RowsFiltered)
	}

	return answer.Data, nil
}

// lightCurve reads the row as the light curve of tic, which the row's target
// must name. A time series that is not one sector's light curve, the data
// validation time series of a run over sectors, is not one: ok is false.
func (r tessRow) lightCurve(tic int64) (c TESSLightCurve, ok bool, err error) {
	file, inArchive := strings.CutPrefix(r.DataURL, tessProduct)
	if !inArchive || r.Target != strconv.FormatInt(tic, 10) {
		return c, false, fmt.Errorf("%w: TIC %d's TESS light curve is target %q's %q", ErrAPIError, tic, r.Target, r.DataURL)
	}

	if !strings.HasSuffix(file, "_lc.fits") && !strings.HasSuffix(file, "-lc.fits") {
		return c, false, nil
	}

	padded := fmt.Sprintf("%016d", tic)

	if !plainFileName(file) || r.Sector <= 0 || !(r.Exposure > 0) || math.IsInf(r.Exposure, 0) ||
		!strings.Contains(file, fmt.Sprintf("-s%04d-%s-", r.Sector, padded)) {
		return c, false, fmt.Errorf("%w: TIC %d's light curve %s is not sector %d's at a %g-second exposure", ErrAPIError, tic, file, r.Sector, r.Exposure)
	}

	if r.RA == nil || r.Dec == nil || !finite.Position(*r.RA, *r.Dec) {
		return c, false, fmt.Errorf("%w: TIC %d's light curve %s has no position", ErrAPIError, tic, file)
	}

	return TESSLightCurve{
		TIC:      tic,
		Sector:   r.Sector,
		Exposure: unit.Seconds(r.Exposure),
		Name:     fmt.Sprintf("s%04d/%s/%s/%s/%s/%s", r.Sector, padded[0:4], padded[4:8], padded[8:12], padded[12:16], file),
		Position: coord.NewICRS(angle.Deg(*r.RA), angle.Deg(*r.Dec)),
	}, true, nil
}

// parseTESSLightCurves reads a CAOM answer as the SPOC light curves of tic.
func parseTESSLightCurves(data []byte, tic int64) ([]TESSLightCurve, error) {
	rows, err := readTESSRows(data, fmt.Sprintf("TESS light curves of TIC %d", tic))
	if err != nil {
		return nil, err
	}

	var curves []TESSLightCurve

	for _, r := range rows {
		c, ok, err := r.lightCurve(tic)
		if err != nil {
			return nil, err
		}

		if ok {
			curves = append(curves, c)
		}
	}

	sortTESS(curves)

	return curves, nil
}

// parseTESSCone reads a CAOM answer as the SPOC light curves of the stars
// within radius of center. MAST's search can also give a star just outside,
// whose time series' footprint reaches into the cone; it is left out.
func parseTESSCone(data []byte, center coord.ICRS, radius angle.Angle) ([]TESSLightCurve, error) {
	rows, err := readTESSRows(data, fmt.Sprintf("TESS light curves within %g deg", radius.Degrees()))
	if err != nil {
		return nil, err
	}

	var curves []TESSLightCurve

	for _, r := range rows {
		tic, err := strconv.ParseInt(r.Target, 10, 64)
		if err != nil || tic <= 0 {
			return nil, fmt.Errorf("%w: TESS time series of target %q, not a TIC number", ErrAPIError, r.Target)
		}

		c, ok, err := r.lightCurve(tic)
		if err != nil {
			return nil, err
		}

		if ok && coord.Separation(center, c.Position).Radians() <= radius.Radians() {
			curves = append(curves, c)
		}
	}

	sortTESS(curves)

	return curves, nil
}

// sortTESS orders light curves by star, then by sector and, within one, by
// exposure, the shortest first.
func sortTESS(curves []TESSLightCurve) {
	slices.SortFunc(curves, func(a, b TESSLightCurve) int {
		return cmp.Or(cmp.Compare(a.TIC, b.TIC), cmp.Compare(a.Sector, b.Sector), cmp.Compare(a.Exposure, b.Exposure))
	})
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
