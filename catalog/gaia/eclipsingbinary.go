package gaia

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/catalog/internal/finite"
	"github.com/TuSKan/astrogo/catalog/resolve"
	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/unit"
)

// EclipsingBinary is a source the release's eclipsing-binary table,
// vari_eclipsing_binary, lists: the period and eclipses of the geometric
// model Gaia fitted to the source's G-band light curve, with the source's
// designation, position at the release's reference epoch and mean G
// magnitude, NaN where the release gives none.
//
// Gaia sampled each source a few dozen times over some three years, so a
// period can be an alias of the true one: half or twice it, where the two
// eclipses look alike. Ranking is the model's global ranking, from 0, worst,
// to 1, best, as the fraction of the light curve's variance it explains.
type EclipsingBinary struct {
	Designation         string
	Position            coord.ICRS
	G                   float64
	Period, PeriodSigma unit.Duration
	Primary, Secondary  *Eclipse
	Ranking             float64
}

// Eclipse is one eclipse of an eclipsing binary's model: its deepest point,
// in TDB, in the cycle that begins at the model's reference time; how long
// it lasts, where the model's Gaussian falls to 2% of its depth, at most 0.4
// of the period; and its depth in G magnitudes. Each comes with its standard
// uncertainty, NaN where the release gives none.
type Eclipse struct {
	Time                    epoch.Time
	TimeSigma               unit.Duration
	Duration, DurationSigma unit.Duration
	Depth, DepthSigma       float64
}

// gaiaTimeZero is the zero of the times Gaia's variability tables give:
// days of barycentric TCB from JD 2455197.5, 2010 January 1.0.
const gaiaTimeZero = 2455197.5

// EclipsingBinaries returns the sources the release's eclipsing-binary table
// lists within req.Radius of req.Center, nearest first: req.Limit of them,
// or the 100 nearest when req.Limit is not set. req.Table is ignored.
//
// A primary or secondary eclipse is nil where the model has no Gaussian for
// it: a model of cosines alone, an ellipsoidal variable's, has neither. A
// row with no source, position or positive frequency is left out. An
// answer the archive cut short returns its rows with an error that wraps
// [resolve.ErrTruncated].
func (p *Provider) EclipsingBinaries(ctx context.Context, req resolve.ConeRequest) ([]EclipsingBinary, error) {
	c, err := p.cone(req)
	if err != nil {
		return nil, err
	}

	schema := "gaiadr3"
	if p.release == DR4 {
		schema = "gaiadr4"
	}

	adql := fmt.Sprintf(`SELECT TOP %d e.source_id AS source_id, g.ra AS ra, g.dec AS dec, g.phot_g_mean_mag AS phot_g_mean_mag, `+
		`e.frequency AS frequency, e.frequency_error AS frequency_error, e.reference_time AS reference_time, e.global_ranking AS global_ranking, `+
		`%s, %s, DISTANCE(POINT('ICRS', g.ra, g.dec), POINT('ICRS', %s, %s)) AS dist `+
		`FROM %s.vari_eclipsing_binary AS e JOIN %s.gaia_source AS g ON g.source_id = e.source_id `+
		`WHERE 1=CONTAINS(POINT('ICRS', g.ra, g.dec), CIRCLE('ICRS', %s, %s, %s)) ORDER BY dist ASC`,
		c.limit, eclipseColumns("primary"), eclipseColumns("secondary"), c.ra, c.dec, schema, schema, c.ra, c.dec, c.radius)

	v := url.Values{}
	v.Set("REQUEST", "doQuery")
	v.Set("LANG", "ADQL")
	v.Set("FORMAT", responseFormat)
	v.Set("QUERY", adql)

	body, err := p.client.PostForm(ctx, p.endpoint, "", v)
	if err != nil {
		return nil, fmt.Errorf("gaia: eclipsing binaries: %w", err)
	}
	defer func() { _ = body.Close() }()

	t, err := readTable(body)
	if err != nil {
		return nil, err
	}

	binaries := binaries(t, p.release)

	if t.truncated {
		return binaries, fmt.Errorf("gaia: %w: the archive returned %d of the %d eclipsing binaries asked for",
			resolve.ErrTruncated, len(binaries), c.limit)
	}

	return binaries, nil
}

// eclipseColumns is the columns of one eclipse, which is "primary" or
// "secondary", each named as binaryFromRow reads it.
func eclipseColumns(which string) string {
	names := []string{"phase", "phase_error", "duration", "duration_error", "depth", "depth_error"}
	cols := make([]string, len(names))

	for i, name := range names {
		col := "derived_" + which + "_ecl_" + name
		cols[i] = "e." + col + " AS " + col
	}

	return strings.Join(cols, ", ")
}

// binaries is the eclipsing binaries of release r an answer's rows hold.
func binaries(t table, r Release) []EclipsingBinary {
	out := make([]EclipsingBinary, 0, len(t.rows))

	for _, row := range t.rows {
		if b, ok := binaryFromRow(row, t.col, r); ok {
			out = append(out, b)
		}
	}

	return out
}

// binaryFromRow turns one row into an eclipsing binary of release r,
// reporting false for a row that cannot be used.
func binaryFromRow(row []string, col map[string]int, r Release) (EclipsingBinary, bool) {
	number := func(name string) float64 {
		i, ok := col[name]
		if !ok || i >= len(row) || row[i] == "" {
			return math.NaN()
		}

		// NaN and the infinities parse, and VOTable allows NaN for a null
		// float: read as absent, as an empty cell is.
		v, ok := finite.Parse(row[i])
		if !ok {
			return math.NaN()
		}

		return v
	}

	i, ok := col["source_id"]
	if !ok || i >= len(row) {
		return EclipsingBinary{}, false
	}

	id, err := strconv.ParseInt(row[i], 10, 64)
	if err != nil {
		return EclipsingBinary{}, false
	}

	ra, dec, frequency := number("ra"), number("dec"), number("frequency")
	if !finite.Position(ra, dec) || !(frequency > 0) {
		return EclipsingBinary{}, false
	}

	period := 1 / frequency

	b := EclipsingBinary{
		Designation: "Gaia " + r.String() + " " + strconv.FormatInt(id, 10),
		Position:    coord.NewICRS(angle.Deg(ra), angle.Deg(dec)),
		G:           number("phot_g_mean_mag"),
		Period:      unit.Days(period),
		PeriodSigma: unit.Days(number("frequency_error") / (frequency * frequency)),
		Ranking:     number("global_ranking"),
	}

	reference := number("reference_time")
	b.Primary = eclipse(number, "primary", reference, period)
	b.Secondary = eclipse(number, "secondary", reference, period)

	return b, true
}

// eclipse reads one eclipse, which is "primary" or "secondary", of a model
// with the reference time, in days from gaiaTimeZero, and the period in
// days: nil where its phase, or the reference time, is absent.
func eclipse(number func(string) float64, which string, reference, period float64) *Eclipse {
	col := func(name string) float64 { return number("derived_" + which + "_ecl_" + name) }

	phase := col("phase")
	if math.IsNaN(phase) || math.IsNaN(reference) {
		return nil
	}

	return &Eclipse{
		// The phases count from the reference time, in cycles of the
		// model's period.
		Time:          epoch.FromJDParts(gaiaTimeZero, reference+phase*period, epoch.TCB).TDB(),
		TimeSigma:     unit.Days(col("phase_error") * period),
		Duration:      unit.Days(col("duration") * period),
		DurationSigma: unit.Days(col("duration_error") * period),
		Depth:         col("depth"),
		DepthSigma:    col("depth_error"),
	}
}
