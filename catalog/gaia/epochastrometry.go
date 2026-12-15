package gaia

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"strconv"
	"strings"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/catalog/resolve"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/internal/votable"
	"github.com/TuSKan/astrogo/remote"
	"github.com/TuSKan/astrogo/unit"
)

// ErrInvalidProduct reports a Gaia DataLink product that cannot be read as
// the one asked for: one that names another release or source, lacks a PARAM
// or field read here, or holds a value its field cannot.
var ErrInvalidProduct = errors.New("gaia: invalid DataLink product")

// j2010 is J2010.0 as a Julian date, from which a DR4 epoch-astrometry product
// counts its times, in TCB.
const j2010 = 2455197.5

// EpochAstrometry is one Gaia DR4 source's epoch astrometry, as ESA's archive
// publishes it: every transit of the source across one of Gaia's two fields of
// view for which local plane coordinates could be computed, those the
// astrometric solution did not use included.
//
// SourceID and SolutionID identify the source and the solution. RA and Dec are
// the reference point, the source's DR4 position at J2017.5, about which the
// transits' local plane coordinates are a gnomonic projection. Origin is
// J2010.0 in TCB, from which every transit time is an offset. Transits are in
// the product's order.
//
// The quantities are defined in "Gaia Data Release 4: The astrometric
// solution", Sect. 5.1.
type EpochAstrometry struct {
	SourceID, SolutionID int64
	RA, Dec              angle.Angle
	Origin               epoch.Time
	Transits             []Transit
}

// Transit is one transit of a source across one of Gaia's fields of view, a
// row of an [EpochAstrometry] product. A float the product leaves null is NaN.
//
// ID is transit_id and ExcessNoise agis_source_excess_noise.
// BarycentricCorrection is obs_time_bary_corr, the correction ESA gives for
// Times: added to one, it gives the time at the solar system's barycenter.
// Zeta is the across-scan field angle of the reference point, and
// ParallaxFactorAL and ParallaxFactorAC are the transit's parallax factors
// along and across scan. EffectiveWavenumber is nu_eff_used_in_astrometry, the
// source's color as the solution used it, and EffectiveWavenumberError
// nu_eff_error, both in inverse micrometers. AcquisitionFlags and
// ProcessingFlags are transit_acq_flags and transit_proc_flags, Multipeak and
// Blended are the multipeak and blended flags, GMag is g_mag, GClass is
// g_class and ACRate is ac_rate, in pixels per second.
//
// The slices hold one element per CCD observation, in the product's order:
// usually ten, one in the sky mapper and nine in the astrometric field, and
// ESA recommends against using the sky mapper's. Times, obs_time_tcb, are the
// observations' TCB at Gaia, as offsets from the product's Origin: float64
// seconds, which keeps the published nanoseconds to within 30 ns.
// ScanPositionAngles, scan_pos_angle, are the scan's position angles, and
// ColorFactorAL and ColorFactorAC are colour_factor_al and colour_factor_ac.
//
// CentroidAL is centroid_pos_al, the image centroid's local plane coordinate
// w, along scan. CentroidAC is centroid_pos_ac, its z, across scan, which DR4
// leaves empty, and CalculatedAC is calculated_pos_ac, the z that the
// astrometric solution computed, which is a model value and not an
// observation. CentroidErrorAL and CentroidErrorAC are centroid_pos_error_al
// and centroid_pos_error_ac, and IPDErrorAL and IPDErrorAC are ipd_error_al
// and ipd_error_ac, the latter NaN for a one-dimensional window. UsedAL and
// UsedAC, used_by_agis_al and used_by_agis_ac, report whether the DR4
// astrometric solution used the observation along and across scan.
// CCDProcessingFlags are ccd_proc_flags and Gates the gates. In pixels,
// DistanceToLastChargeInjection is source_dist_to_last_ci, SubPixel is
// sub_pixel_coord and Mu is mu.
type Transit struct {
	ID                                            int64
	ExcessNoise                                   angle.Angle
	BarycentricCorrection                         unit.Duration
	Zeta                                          angle.Angle
	ParallaxFactorAL, ParallaxFactorAC            float64
	EffectiveWavenumber, EffectiveWavenumberError float64
	AcquisitionFlags, ProcessingFlags             int
	Multipeak, Blended                            bool
	GMag                                          float64
	GClass                                        int
	ACRate                                        float64

	Times                                   []unit.Duration
	ScanPositionAngles                      []angle.Angle
	ColorFactorAL, ColorFactorAC            []float64
	CentroidAL, CentroidAC, CalculatedAC    []angle.Angle
	CentroidErrorAL, CentroidErrorAC        []angle.Angle
	IPDErrorAL, IPDErrorAC                  []angle.Angle
	UsedAL, UsedAC                          []bool
	CCDProcessingFlags, Gates               []int
	DistanceToLastChargeInjection, SubPixel []float64
	Mu                                      []float64
}

// FetchEpochAstrometry asks ESA's Gaia archive, through
// [remote.GaiaDataLink], for the epoch astrometry of the DR4 source sourceID.
// The archive can take minutes to answer.
//
// A source with no epoch astrometry, an ID that DR4 does not hold among them,
// is [resolve.ErrNotFound]. A product that cannot be read as this source's is
// [ErrInvalidProduct]: it must name Gaia DR4 and the source, give the
// reference point and every field [Transit] reads, and hold an integer or a
// boolean in every such field that is one.
func FetchEpochAstrometry(ctx context.Context, sourceID int64) (*EpochAstrometry, error) {
	q := url.Values{}
	q.Set("ID", "Gaia DR4 "+strconv.FormatInt(sourceID, 10))
	q.Set("RETRIEVAL_TYPE", "EPOCH_ASTROMETRY")
	q.Set("LINKING_PARAMETER", "SOURCE_ID")
	q.Set("FORMAT", responseFormat)

	body, err := remote.Default().Get(ctx, remote.GaiaDataLink, "", q)
	if err != nil {
		return nil, fmt.Errorf("gaia: epoch astrometry of Gaia DR4 %d: %w", sourceID, err)
	}

	defer func() { _ = body.Close() }()

	raw, err := io.ReadAll(body)
	if err != nil {
		return nil, fmt.Errorf("gaia: epoch astrometry of Gaia DR4 %d: %w", sourceID, err)
	}

	// The archive answers a source it holds no product for with an empty
	// body and a 200.
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, fmt.Errorf("gaia: epoch astrometry of Gaia DR4 %d: %w", sourceID, resolve.ErrNotFound)
	}

	ea, err := parseEpochAstrometry(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}

	if ea.SourceID != sourceID {
		return nil, fmt.Errorf("%w: asked for Gaia DR4 %d, given source %d", ErrInvalidProduct, sourceID, ea.SourceID)
	}

	return ea, nil
}

// epochAstrometryFields are the fields a product must declare: every one a
// [Transit] reads.
var epochAstrometryFields = []string{
	"transit_id", "agis_source_excess_noise", "obs_time_tcb", "obs_time_bary_corr",
	"scan_pos_angle", "zeta", "parallax_factor_al", "parallax_factor_ac",
	"colour_factor_al", "colour_factor_ac", "nu_eff_used_in_astrometry", "nu_eff_error",
	"centroid_pos_al", "centroid_pos_ac", "calculated_pos_ac",
	"centroid_pos_error_al", "centroid_pos_error_ac", "used_by_agis_al", "used_by_agis_ac",
	"transit_acq_flags", "transit_proc_flags", "ccd_proc_flags", "multipeak", "blended",
	"ipd_error_al", "ipd_error_ac", "g_mag", "g_class", "gates",
	"source_dist_to_last_ci", "ac_rate", "sub_pixel_coord", "mu",
}

// parseEpochAstrometry reads a DR4 epoch-astrometry product, in any
// serialization internal/votable reads.
func parseEpochAstrometry(r io.Reader) (*EpochAstrometry, error) {
	table, err := votable.Read(r)
	if err != nil {
		return nil, fmt.Errorf("gaia: epoch astrometry: %w", err)
	}

	if release := table.Params["release"]; release != "Gaia DR4" {
		return nil, fmt.Errorf("%w: release %q, want Gaia DR4", ErrInvalidProduct, release)
	}

	for _, field := range epochAstrometryFields {
		if _, ok := table.Column(field); !ok {
			return nil, fmt.Errorf("%w: no %s field", ErrInvalidProduct, field)
		}
	}

	params := cells{table: table}
	ea := &EpochAstrometry{
		SourceID:   params.int64Of("source_id", table.Params["source_id"]),
		SolutionID: params.int64Of("solution_id", table.Params["solution_id"]),
		Origin:     epoch.FromJD(j2010, epoch.TCB),
	}

	raDeg := params.floatOf("ra0", table.Params["ra0"])
	decDeg := params.floatOf("dec0", table.Params["dec0"])

	if params.err != nil {
		return nil, params.err
	}

	if math.IsNaN(raDeg) || math.IsInf(raDeg, 0) || math.IsNaN(decDeg) || math.IsInf(decDeg, 0) || math.Abs(decDeg) > 90 {
		return nil, fmt.Errorf("%w: reference point ra0 %v, dec0 %v", ErrInvalidProduct, raDeg, decDeg)
	}

	ea.RA, ea.Dec = angle.Deg(raDeg), angle.Deg(decDeg)
	ea.Transits = make([]Transit, 0, len(table.Rows))

	for i, row := range table.Rows {
		c := cells{table: table, row: row}
		t := c.transit()

		if c.err != nil {
			return nil, fmt.Errorf("transit %d: %w", i, c.err)
		}

		ea.Transits = append(ea.Transits, t)
	}

	return ea, nil
}

// transit reads the row c holds.
func (c *cells) transit() Transit {
	return Transit{
		ID:                       c.int64Of("transit_id", c.value("transit_id")),
		ExcessNoise:              mas(c.float("agis_source_excess_noise")),
		BarycentricCorrection:    unit.Seconds(c.float("obs_time_bary_corr") / 1e9),
		Zeta:                     angle.Deg(c.float("zeta")),
		ParallaxFactorAL:         c.float("parallax_factor_al"),
		ParallaxFactorAC:         c.float("parallax_factor_ac"),
		EffectiveWavenumber:      c.float("nu_eff_used_in_astrometry"),
		EffectiveWavenumberError: c.float("nu_eff_error"),
		AcquisitionFlags:         c.intOf("transit_acq_flags", c.value("transit_acq_flags")),
		ProcessingFlags:          c.intOf("transit_proc_flags", c.value("transit_proc_flags")),
		Multipeak:                c.boolOf("multipeak", c.value("multipeak")),
		Blended:                  c.boolOf("blended", c.value("blended")),
		GMag:                     c.float("g_mag"),
		GClass:                   c.intOf("g_class", c.value("g_class")),
		ACRate:                   c.float("ac_rate"),

		Times:                         c.times("obs_time_tcb"),
		ScanPositionAngles:            each(c.floats("scan_pos_angle"), angle.Deg),
		ColorFactorAL:                 c.floats("colour_factor_al"),
		ColorFactorAC:                 c.floats("colour_factor_ac"),
		CentroidAL:                    each(c.floats("centroid_pos_al"), mas),
		CentroidAC:                    each(c.floats("centroid_pos_ac"), mas),
		CalculatedAC:                  each(c.floats("calculated_pos_ac"), mas),
		CentroidErrorAL:               each(c.floats("centroid_pos_error_al"), mas),
		CentroidErrorAC:               each(c.floats("centroid_pos_error_ac"), mas),
		IPDErrorAL:                    each(c.floats("ipd_error_al"), mas),
		IPDErrorAC:                    each(c.floats("ipd_error_ac"), mas),
		UsedAL:                        c.bools("used_by_agis_al"),
		UsedAC:                        c.bools("used_by_agis_ac"),
		CCDProcessingFlags:            c.ints("ccd_proc_flags"),
		Gates:                         c.ints("gates"),
		DistanceToLastChargeInjection: c.floats("source_dist_to_last_ci"),
		SubPixel:                      c.floats("sub_pixel_coord"),
		Mu:                            c.floats("mu"),
	}
}

// cells reads the values of one row of a table, or its PARAMs, keeping the
// first value that is not of its field's kind as err.
type cells struct {
	table *votable.Table
	row   []string
	err   error
}

func (c *cells) value(field string) string { return c.table.Value(c.row, field) }

// fail records that field holds s, which is not of its kind.
func (c *cells) fail(field, s string) {
	if c.err == nil {
		c.err = fmt.Errorf("%w: %s holds %q", ErrInvalidProduct, field, s)
	}
}

func (c *cells) float(field string) float64 { return c.floatOf(field, c.value(field)) }

// floatOf reads s as a float, NaN when it is empty: a null.
func (c *cells) floatOf(field, s string) float64 {
	if s == "" {
		return math.NaN()
	}

	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		c.fail(field, s)

		return math.NaN()
	}

	return v
}

func (c *cells) int64Of(field, s string) int64 {
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		c.fail(field, s)
	}

	return v
}

func (c *cells) intOf(field, s string) int {
	v, err := strconv.Atoi(s)
	if err != nil {
		c.fail(field, s)
	}

	return v
}

// boolOf reads s as true or false, in any spelling the VOTable specification
// gives them. A null, which no bool can hold, is not one.
func (c *cells) boolOf(field, s string) bool {
	switch strings.ToLower(s) {
	case "t", "1", "true":
		return true
	case "f", "0", "false":
		return false
	default:
		c.fail(field, s)

		return false
	}
}

func (c *cells) floats(field string) []float64 {
	parts := strings.Fields(c.value(field))
	out := make([]float64, len(parts))

	for i, s := range parts {
		out[i] = c.floatOf(field, s)
	}

	return out
}

func (c *cells) ints(field string) []int {
	parts := strings.Fields(c.value(field))
	out := make([]int, len(parts))

	for i, s := range parts {
		out[i] = c.intOf(field, s)
	}

	return out
}

func (c *cells) bools(field string) []bool {
	parts := strings.Fields(c.value(field))
	out := make([]bool, len(parts))

	for i, s := range parts {
		out[i] = c.boolOf(field, s)
	}

	return out
}

// times reads a field of whole nanoseconds as offsets in seconds, splitting
// each into whole seconds and the rest first so it is rounded once.
func (c *cells) times(field string) []unit.Duration {
	parts := strings.Fields(c.value(field))
	out := make([]unit.Duration, len(parts))

	for i, s := range parts {
		ns := c.int64Of(field, s)
		out[i] = unit.Seconds(float64(ns/1e9) + float64(ns%1e9)/1e9)
	}

	return out
}

// mas is v milliarcseconds.
func mas(v float64) angle.Angle { return angle.Arcsec(v / 1000) }

// each applies f to every element of vs.
func each[T any](vs []float64, f func(float64) T) []T {
	out := make([]T, len(vs))
	for i, v := range vs {
		out[i] = f(v)
	}

	return out
}
