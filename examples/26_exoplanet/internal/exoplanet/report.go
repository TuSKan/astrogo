package exoplanet

import (
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/TuSKan/astrogo/timeseries/pixel"
	"github.com/TuSKan/astrogo/timeseries/vet"
)

// write prints the walkthrough as plain text.
func (w walkthrough) write(out io.Writer) error {
	var b strings.Builder

	w.writeProduct(&b)

	for _, d := range w.Discovery {
		writeDiscovery(&b, d, w.Searched)
	}

	e := w.Frozen
	fmt.Fprintf(&b, "\nFrozen ephemeris, the PSF search's highest-ranked peak: %.7f days from BTJD %.5f, a %.2f-hour box\n",
		e.PeriodDays, e.MidBTJD, e.DurationHours)

	fmt.Fprintf(&b, "\nHeld-out quarters %s, measured at the frozen ephemeris:\n", quarterList(w.HeldOut))

	for _, h := range w.Holdout {
		fmt.Fprintf(&b, "  %-9s %s\n", h.Extraction, combined(h.Combined, true))
	}

	w.writeVet(&b)
	w.writeLocalize(&b)
	w.writeArchive(&b)

	if _, err := io.WriteString(out, b.String()); err != nil {
		return fmt.Errorf("write summary: %w", err)
	}

	return nil
}

func (w walkthrough) writeProduct(b *strings.Builder) {
	p := w.Product

	fmt.Fprintf(b, "KIC %d", p.KIC)

	if p.GaiaID != "" {
		fmt.Fprintf(b, ", %s", p.GaiaID)
	}

	fmt.Fprintf(b, ", in the pixels of KIC %d\n", p.OriginTarget)
	fmt.Fprintf(b, "  %s\n  SHA-256 %s\n  HLSPVER %s, PROCVER %s, VERSION %s\n", p.File, p.SHA256, p.Version, p.ProcessingVersion, p.SoftwareVersion)

	rows, quarters := 0, make([]int, 0, len(p.Quarters))
	for _, q := range p.Quarters {
		rows += q.Rows
		quarters = append(quarters, q.Quarter)
	}

	fmt.Fprintf(b, "  %d rows in %d quarters: %s\n", rows, len(quarters), quarterList(quarters))

	for _, x := range []extraction{p.PSF, p.Aperture} {
		fmt.Fprintf(b, "  %s photometry, %s with %s: %d rows kept%s\n", x.Name, x.FluxColumn, x.SigmaColumn, len(x.accepted), rejected(x.Rejected))
	}

	fmt.Fprintf(b, "\nUsable quarters, with a PSF fraction of at least 0.5 and 300 PSF rows: %s\n", quarterList(w.Usable))
	fmt.Fprintf(b, "Held out before any search, the last max(2, ⌈N/4⌉): %s\n", quarterList(w.HeldOut))
}

func writeDiscovery(b *strings.Builder, d discovery, quarters []int) {
	s := d.Search

	fmt.Fprintf(b, "\nSearching the %s photometry of quarters %s: %d rows detrended%s\n", d.Extraction, quarterList(quarters), d.Rows, rejected(d.Rejected))
	fmt.Fprintf(b, "  %.1f days from BTJD %.4f, %d periods from %.2f to %.2f days, boxes of %s hours\n",
		s.SpanDays, s.FirstBTJD, s.TrialCount, s.MinPeriodDays, s.MaxPeriodDays, series(s.DurationHours))
	fmt.Fprintf(b, "  %4s  %11s  %7s  %13s  %8s  %8s  %s\n", "rank", "period (d)", "box (h)", "depth (ppm)", "power", "transits", "aliases")

	for i, p := range d.Peaks {
		aliases := make([]string, 0, len(p.Aliases))
		for _, a := range p.Aliases {
			aliases = append(aliases, fmt.Sprintf("%d/%d of %d", a.Numerator, a.Denominator, a.Rank))
		}

		rowf(b, "  %4d  %11.6f  %7.2f  %13s  %8.1f  %8d  %s", i+1, p.PeriodDays, p.DurationHours,
			fmt.Sprintf("%.0f ± %.0f", 1e6*p.Depth, 1e6*p.DepthSigma), p.Power, p.SampledCycles, strings.Join(aliases, ", "))
	}
}

func (w walkthrough) writeVet(b *strings.Builder) {
	fmt.Fprintf(b, "\nVetted at the frozen ephemeris over the usable quarters:\n")

	for _, v := range w.Vet.Extractions {
		fmt.Fprintf(b, "  %-9s %s\n", v.Extraction, combined(v.Primary, false))

		var tests []string

		if v.OddEvenSigma != nil {
			tests = append(tests, fmt.Sprintf("odd − even %.2fσ", *v.OddEvenSigma))
		}

		if v.Secondary != nil {
			tests = append(tests, fmt.Sprintf("secondary %.1f ± %.1f ppm", 1e6*v.Secondary.Depth, 1e6*v.Secondary.Sigma))
		}

		fmt.Fprintf(b, "  %9s %s\n", "", strings.Join(tests, ", "))
		fmt.Fprintf(b, "  %9s %s\n", "", controls(v.Controls))

		names := make([]string, len(v.Flags))
		for i, f := range v.Flags {
			names[i] = string(f)
		}

		flags := strings.Join(names, ", ")
		if flags == "" {
			flags = "none"
		}

		fmt.Fprintf(b, "  %9s flags: %s\n", "", flags)
	}

	if r := w.Vet.ApertureToPSF; r != nil {
		fmt.Fprintf(b, "  The aperture shows %.3f ± %.3f of the PSF depth.\n", r.Ratio, r.Sigma)
	}

	fmt.Fprintf(b, "  A dip on the star would show the on-target ratio of it, FLFRCSAP × median PSF flux / median aperture flux:\n")

	fmt.Fprintf(b, "  %7s  %9s  %15s\n", "quarter", "on-target", "aperture/PSF")

	for _, q := range w.Vet.Quarters {
		measured := "-"
		if r := q.ApertureToPSF; r != nil {
			measured = fmt.Sprintf("%.3f ± %.3f", r.Ratio, r.Sigma)
		}

		fmt.Fprintf(b, "  %7d  %9.3f  %15s\n", q.Quarter, q.OnTargetRatio, measured)
	}
}

func (w walkthrough) writeLocalize(b *strings.Builder) {
	r := w.Localize

	fmt.Fprintf(b, "\nLocated on the pixels of KIC %d at the frozen ephemeris:\n", w.Product.OriginTarget)
	fmt.Fprintf(b, "  %7s  %9s  %6s  %6s  %-27s  %13s  %s\n", "quarter", "exposures", "events", "pixels", "nearest the deepest pixel", "centroid test", "free PRF fit from the star")

	for _, q := range r.Quarters {
		events, pixels, deepest := "-", "-", "-"
		if d := q.Difference; d != nil {
			events, pixels, deepest = strconv.Itoa(len(d.Cycles)), strconv.Itoa(d.ValidPixels), deepestNearest(*d, q.Sources, r.Neighbors)
		}

		centroid := "-"
		if c := q.Centroid; c != nil {
			centroid = fmt.Sprintf("%d events", c.Events)
		}

		free := "-"
		if q.PRF != nil && q.PRF.Free != nil {
			free = fmt.Sprintf("%.2f pixels", math.Hypot(q.PRF.Free.FromStar[0], q.PRF.Free.FromStar[1]))
		}

		rowf(b, "  %7d  %9d  %6s  %6s  %-27s  %13s  %s", q.Quarter, q.Exposures, events, pixels, deepest, centroid, free)
	}

	fmt.Fprintf(b, "  %-30s  %7s  %6s  %11s  %8s  %8s  %8s\n", "Gaia source", "sep (″)", "ΔV", "centroid χ²", "Δχ²", "PRF χ²", "Δχ²")

	for _, n := range r.Neighbors {
		dv, prf, prfDelta := "-", "-", "-"
		if n.DeltaV != nil {
			dv = fmt.Sprintf("%+.2f", *n.DeltaV)
		}

		if n.PRFChi2 != nil {
			prf = fmt.Sprintf("%.1f", *n.PRFChi2)
		}

		if n.PRFDeltaChi2 != nil {
			prfDelta = fmt.Sprintf("%.1f", *n.PRFDeltaChi2)
		}

		fmt.Fprintf(b, "  %-30s  %7.2f  %6s  %11.1f  %8.1f  %8s  %8s%s\n", n.Designation, n.SeparationArcsec, dv, n.CentroidChi2, n.DeltaChi2, prf, prfDelta, role(n))
	}

	fmt.Fprintf(b, "  The centroid test has %d degrees of freedom; no shift at all gives χ² %.1f.\n", r.CentroidDegreesOfFreedom, r.NoShiftChi2)
}

// writeArchive sets the frozen ephemeris beside the KOIs the NASA Exoplanet
// Archive lists for the star.
func (w walkthrough) writeArchive(b *strings.Builder) {
	a := w.Archive

	if len(a.KOIs) == 0 {
		fmt.Fprintf(b, "\nThe NASA Exoplanet Archive's cumulative KOI table lists no Kepler object of interest for KIC %d.\n", a.KIC)

		return
	}

	fmt.Fprintf(b, "\nThe NASA Exoplanet Archive's cumulative KOI table, for KIC %d:\n", a.KIC)

	for _, k := range a.KOIs {
		name := k.Name
		if k.Planet != nil && *k.Planet != "" {
			name += ", " + *k.Planet
		}

		ke := k.ephemeris()
		rowf(b, "  %s, %s: %.9f ± %.9f days from BTJD %.6f ± %.6f, a %.2f-hour transit %.0f ppm deep",
			name, k.Disposition, ke.PeriodDays, k.PeriodError, ke.MidBTJD, k.MidError, ke.DurationHours, k.DepthPPM)
	}

	m := a.Match
	if m == nil {
		fmt.Fprintf(b, "  The frozen ephemeris predicts none of their transits, nor an alias of one.\n")

		return
	}

	if m.Numerator != 1 || m.Denominator != 1 {
		fmt.Fprintf(b, "  The frozen period is %d/%d of %s's.\n", m.Numerator, m.Denominator, m.KOI.Name)

		return
	}

	longer, period := "longer", m.PeriodDays
	if period < 0 {
		longer, period = "shorter", -period
	}

	within := "within"
	if period > m.GridStepDays {
		within = "beyond"
	}

	later, mid := "later", m.MidMinutes
	if mid < 0 {
		later, mid = "earlier", -mid
	}

	transit := "the same transit"
	if m.Cycles != 0 {
		transit = fmt.Sprintf("the transit %d cycles on", m.Cycles)
	}

	fmt.Fprintf(b, "  The frozen ephemeris predicts %s's transits.\n", m.KOI.Name)
	fmt.Fprintf(b, "  Its period is %.7f days %s than the archive's, %s the %.7f-day step of the search's period grid there.\n",
		period, longer, within, m.GridStepDays)
	fmt.Fprintf(b, "  Its midpoint is %.1f minutes %s than the archive's prediction for %s.\n", mid, later, transit)
}

// deepestNearest names the neighbor whose place is nearest the center of
// the difference image's deepest valid pixel, the star, the target or
// another source, and gives its distance in pixels. A source within half a
// pixel each way is in the pixel; a star near a pixel's edge shares its dip
// with the pixel across it, which may then be the deeper.
func deepestNearest(d pixel.DifferenceImage, places []sourcePixel, neighbors []neighbor) string {
	deepest := -1

	for k, valid := range d.Valid {
		if valid && (deepest < 0 || d.Depth[k] > d.Depth[deepest]) {
			deepest = k
		}
	}

	if deepest < 0 || len(places) == 0 {
		return "-"
	}

	column, row := float64(deepest%d.Columns), float64(deepest/d.Columns)
	nearest, distance := 0, math.Inf(1)

	for i, s := range places {
		if r := math.Hypot(s.Pixel[0]-column, s.Pixel[1]-row); r < distance {
			nearest, distance = i, r
		}
	}

	name := "another source"

	switch {
	case neighbors[nearest].Star:
		name = "the star"
	case neighbors[nearest].Target:
		name = "the target"
	}

	return fmt.Sprintf("%s, %.2f pixels", name, distance)
}

func role(n neighbor) string {
	switch {
	case n.Star:
		return "  the star"
	case n.Target:
		return "  the target"
	}

	return ""
}

// combined describes a combination of events, with its two errors when
// errors is true.
func combined(c *vet.Combined, errors bool) string {
	if c == nil {
		return "no events"
	}

	s := fmt.Sprintf("%d events, depth %.1f ± %.1f ppm, SNR %.1f", c.Events, 1e6*c.Depth, 1e6*c.Sigma, c.SNR)
	if errors {
		s += fmt.Sprintf(" (white error %.1f, cluster error %.1f)", 1e6*c.WhiteSigma, 1e6*c.ClusterSigma)
	}

	return s
}

// controls describes the phase controls: their scatter, the depth over it,
// and the transit's rank, (1 + k)/(1 + n) for k of the n controls at least as
// deep.
func controls(c vet.PhaseControls) string {
	n := len(c.Measurements)
	s := fmt.Sprintf("%d phase controls of %d offsets", n, c.Offsets)

	if c.DepthScatter != nil && c.DepthOverScatter != nil && c.Rank != nil {
		s += fmt.Sprintf(": scatter %.1f ppm, depth %.1f times it, rank %.0f/%d", 1e6**c.DepthScatter, *c.DepthOverScatter, *c.Rank*float64(n+1), n+1)
	}

	return s
}

// rejected counts rejections by reason, in the order of first appearance.
func rejected(rs []rejection) string {
	if len(rs) == 0 {
		return ""
	}

	var reasons []string

	counts := map[string]int{}

	for _, r := range rs {
		if counts[r.Reason] == 0 {
			reasons = append(reasons, r.Reason)
		}

		counts[r.Reason]++
	}

	parts := make([]string, len(reasons))
	for i, reason := range reasons {
		parts[i] = fmt.Sprintf("%d for %s", counts[reason], reason)
	}

	return "; rejected " + strings.Join(parts, ", ")
}

// quarterList writes sorted quarters with runs as ranges: 1-4, 6-8, 10.
func quarterList(qs []int) string {
	qs = slices.Sorted(slices.Values(qs))

	var parts []string

	for i := 0; i < len(qs); {
		j := i
		for j+1 < len(qs) && qs[j+1] == qs[j]+1 {
			j++
		}

		if j > i {
			parts = append(parts, fmt.Sprintf("%d-%d", qs[i], qs[j]))
		} else {
			parts = append(parts, strconv.Itoa(qs[i]))
		}

		i = j + 1
	}

	if len(parts) == 0 {
		return "none"
	}

	return strings.Join(parts, ", ")
}

func series(xs []int) string {
	s := make([]string, len(xs))
	for i, x := range xs {
		s[i] = strconv.Itoa(x)
	}

	return strings.Join(s, ", ")
}

// rowf writes one table row, without trailing blanks.
func rowf(b *strings.Builder, format string, args ...any) {
	b.WriteString(strings.TrimRight(fmt.Sprintf(format, args...), " "))
	b.WriteByte('\n')
}
