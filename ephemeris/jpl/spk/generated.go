package spk

import (
	"context"
	"fmt"
	"io/fs"
	"iter"
	"math"
	"net/url"
	"path"
	"strconv"
	"strings"

	"github.com/TuSKan/astrogo/ephemeris/core"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/remote"
)

// daySpan is a span of whole days, as Julian Dates of TDB. A kernel is asked
// of Horizons, and named in the cache, by the one around the caller's interval.
//
// Horizons reads the times of an SPK request as TDB and covers them exactly, so
// asking with the UTC times of the interval left its last 69 seconds out.
type daySpan struct{ from, to int }

// lightDays is how long before an interval a kernel has to begin, in days. A
// body is seen where it was when its light left it, so a kernel that began with
// the interval had no place to see Ceres at for the first half hour. A day is
// the light time from 173 AU. Only a comet that was last near the Sun before
// about 1855 is farther, and a caller who wants to see one at the very start of
// an interval has to ask for an earlier start.
const lightDays = 1

// needed returns what a kernel for start to end has to cover, as Julian Dates
// of TDB.
func needed(start, end epoch.Time) (from, to float64) {
	return start.TDB().JD() - lightDays, end.TDB().JD()
}

// wholeDays returns the days around what a kernel for start to end has to
// cover. It is never empty, since Horizons refuses an interval that is.
func wholeDays(start, end epoch.Time) daySpan {
	from, to := needed(start, end)

	return daySpan{from: int(math.Floor(from)), to: int(math.Floor(to)) + 1}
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

// cachedKernels yields the names of cached kernels that may hold part of want,
// or all of kernel's with no want, the likeliest first: the one that would be
// generated for want, and then one with no dates in its name, which need not
// exist. An earlier version stored every kernel without them, under the SPK-ID
// Horizons gives the body, whatever it had been asked for by.
//
// The cache is only listed for the rest. It holds every body's kernels, and is
// read again for every body of a search.
func cachedKernels(fsys remote.FS, prefix, kernel string, want *daySpan) iter.Seq[string] {
	return func(yield func(string) bool) {
		var likely []string

		if want != nil {
			likely = append(likely, generatedKey(prefix, kernel, *want))
		}

		likely = append(likely, prefix+kernel+".bsp")

		if _, id, ok := numbered(kernel); ok {
			likely = append(likely, prefix+strconv.Itoa(int(id))+".bsp")
		}

		for _, key := range likely {
			if !yield(key) {
				return
			}
		}

		// A cache that cannot be listed holds nothing as far as this is
		// concerned: the kernel is generated, as on any other miss.
		dir := path.Dir(prefix + "_")

		entries, err := fs.ReadDir(fsys, dir)
		if err != nil {
			return
		}

		stem := path.Base(generatedStem(prefix, kernel))

		for _, e := range entries {
			rest, ok := strings.CutPrefix(e.Name(), stem)
			if !ok {
				continue
			}

			span, ok := parseSpan(rest)
			if !ok || want != nil && (span == *want || span.from > want.to || want.from > span.to) {
				continue
			}

			if !yield(path.Join(dir, e.Name())) {
				return
			}
		}
	}
}

// openCached returns a cached kernel of kernel's that covers what start to end
// needs. With none it returns the name of the one that covers most of the
// interval, or "" if none covers any of it.
//
// A kernel is judged by what it declares and not by its name. One that cannot be
// read is passed over, to be generated again, and so is one stored under an
// asteroid's number that holds another body.
func openCached(ctx context.Context, fsys remote.FS, prefix, kernel string, start, end epoch.Time) (r *Reader, part string) {
	var (
		want *daySpan
		a, b float64
	)

	// Without an interval any kernel of the body's will do.
	anyDate := start.IsZero() || end.IsZero()
	if !anyDate {
		days := wholeDays(start, end)
		want = &days
		a, b = needed(start, end)
	}

	_, body, _ := numbered(kernel)

	most := -1.0 // how much of the interval part holds, in days

	for key := range cachedKernels(fsys, prefix, kernel, want) {
		if _, err := fs.Stat(fsys, key); err != nil {
			continue
		}

		r, err := openKernel(ctx, fsys, key)
		if err != nil {
			continue
		}

		from, to, ok := r.coverage(body)

		if ok && (anyDate || from <= a && b <= to) {
			return r, ""
		}

		_ = r.Close()

		// The most of the interval itself is worth more than the light time.
		if held := min(to, b) - max(from, a+lightDays); ok && held >= 0 && held > most {
			part, most = key, held
		}
	}

	return nil, part
}

// coverage returns the first and the last instant the kernel's segments of body
// hold, as Julian Dates of TDB, and whether it holds any. Zero, which is no small
// body, stands for whatever bodies it is of. A gap between two segments is not
// seen; Horizons makes a small body's kernel of one.
func (r *Reader) coverage(body core.ID) (from, to float64, ok bool) {
	summaries, err := r.ReadSummaries()
	if err != nil {
		return 0, 0, false
	}

	from, to = math.Inf(1), math.Inf(-1)

	for _, s := range summaries {
		if len(s.Doubles) < 2 || len(s.Integers) < 1 {
			return 0, 0, false
		}

		if body != 0 && core.ID(s.Integers[0]) != body {
			continue
		}

		from, to = min(from, s.Doubles[0]), max(to, s.Doubles[1])
	}

	const j2000 = 2451545.0

	return j2000 + from/86400, j2000 + to/86400, from <= to
}
