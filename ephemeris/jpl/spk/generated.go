package spk

import (
	"context"
	"fmt"
	"io/fs"
	"math"
	"net/url"
	"path"
	"strconv"
	"strings"

	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/remote"
)

// daySpan is a span of whole days, as Julian Dates of TDB. A kernel is asked
// of Horizons, and named in the cache, by the one around the caller's interval.
//
// Horizons reads the times of an SPK request as TDB and covers them exactly, so
// asking with the UTC times of the interval left its last 69 seconds out.
type daySpan struct{ from, to int }

// wholeDays returns the days around start to end. It is never empty, since
// Horizons refuses an interval that is.
func wholeDays(start, end epoch.Time) daySpan {
	return daySpan{
		from: int(math.Floor(start.TDB().JD())),
		to:   int(math.Floor(end.TDB().JD())) + 1,
	}
}

// generatedStem is what the name of every kernel generated for kernel starts
// with. A designation can hold a slash, as C/2023 A3 does, so it is escaped.
func generatedStem(prefix, kernel string) string {
	return prefix + url.PathEscape(kernel) + "_"
}

// generatedKey is the name of the kernel generated for kernel over span.
func generatedKey(prefix, kernel string, span daySpan) string {
	return fmt.Sprintf("%s%d_%d.bsp", generatedStem(prefix, kernel), span.from, span.to)
}

// parseSpan reads the span back out of a name whose stem has been cut off.
func parseSpan(rest string) (span daySpan, ok bool) {
	rest, ok = strings.CutSuffix(rest, ".bsp")
	if !ok {
		return daySpan{}, false
	}

	a, b, ok := strings.Cut(rest, "_")
	if !ok {
		return daySpan{}, false
	}

	from, errFrom := strconv.Atoi(a)
	to, errTo := strconv.Atoi(b)

	return daySpan{from: from, to: to}, errFrom == nil && errTo == nil
}

// cachedKernels lists the cached kernels that may hold part of want, or all of
// kernel's with no want.
//
// The first is kernel's name alone, which says nothing of the dates: every
// generated kernel was once stored under it, and it is where a caller would put
// a kernel of their own.
func cachedKernels(fsys remote.FS, prefix, kernel string, want *daySpan) []string {
	keys := []string{prefix + kernel + ".bsp"}
	dir := path.Dir(prefix + "_")

	// A cache that cannot be listed holds nothing as far as this is concerned:
	// the kernel is generated, as on any other miss.
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return keys
	}

	stem := path.Base(generatedStem(prefix, kernel))

	for _, e := range entries {
		rest, ok := strings.CutPrefix(e.Name(), stem)
		if !ok {
			continue
		}

		span, ok := parseSpan(rest)
		if ok && (want == nil || span.from <= want.to && want.from <= span.to) {
			keys = append(keys, path.Join(dir, e.Name()))
		}
	}

	return keys
}

// openCached returns a cached kernel of kernel's that covers start to end. With
// none it returns the name of one that covers part of it, or "".
//
// A kernel is judged by the coverage it declares and not by its name, and one
// that cannot be read is passed over, to be generated again.
func openCached(ctx context.Context, fsys remote.FS, prefix, kernel string, start, end epoch.Time) (r *Reader, part string) {
	var want *daySpan

	// Without an interval any kernel of the body's will do.
	anyDate := start.IsZero() || end.IsZero()
	if !anyDate {
		days := wholeDays(start, end)
		want = &days
	}

	for _, key := range cachedKernels(fsys, prefix, kernel, want) {
		if _, err := fs.Stat(fsys, key); err != nil {
			continue
		}

		r, err := openKernel(ctx, fsys, key)
		if err != nil {
			continue
		}

		from, to, ok := r.coverage()

		if ok && (anyDate || from <= start.TDB().JD() && end.TDB().JD() <= to) {
			return r, ""
		}

		_ = r.Close()

		if ok && part == "" && from <= end.TDB().JD() && start.TDB().JD() <= to {
			part = key
		}
	}

	return nil, part
}

// coverage returns the first and the last instant the kernel's segments hold,
// as Julian Dates of TDB, and whether it holds any. A gap between two segments
// is not seen; Horizons makes a small body's kernel of one.
func (r *Reader) coverage() (from, to float64, ok bool) {
	summaries, err := r.ReadSummaries()
	if err != nil {
		return 0, 0, false
	}

	from, to = math.Inf(1), math.Inf(-1)

	for _, s := range summaries {
		if len(s.Doubles) < 2 {
			return 0, 0, false
		}

		from, to = min(from, s.Doubles[0]), max(to, s.Doubles[1])
	}

	const j2000 = 2451545.0

	return j2000 + from/86400, j2000 + to/86400, from <= to
}
