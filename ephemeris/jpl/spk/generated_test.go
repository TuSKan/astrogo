package spk

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/internal/remotetest"
	"github.com/TuSKan/astrogo/remote"
	"github.com/TuSKan/astrogo/unit"
)

// testKernel builds a kernel that declares one segment, of 433 Eros about the
// Sun, between two Julian Dates of TDB.
func testKernel(from, to float64) []byte { return bodyKernel(20000433, from, to) }

// bodyKernel is testKernel for another body.
func bodyKernel(body uint32, from, to float64) []byte {
	order := binary.LittleEndian

	head := testDAFHeader()
	order.PutUint32(head[76:80], 2) // FWD: the summaries are in record 2

	rec := make([]byte, RecordSize)
	order.PutUint64(rec[16:24], math.Float64bits(1)) // one summary
	order.PutUint64(rec[24:32], math.Float64bits((from-2451545)*86400))
	order.PutUint64(rec[32:40], math.Float64bits((to-2451545)*86400))

	for i, v := range []uint32{body, 10, 1, 21, 1, 1} {
		order.PutUint32(rec[40+4*i:], v)
	}

	return append(head, rec...)
}

// joined is one kernel with the segments of several, each of which has one.
func joined(kernels ...[]byte) []byte {
	whole := slices.Clone(kernels[0])
	rec := whole[RecordSize:]
	binary.LittleEndian.PutUint64(rec[16:24], math.Float64bits(float64(len(kernels))))

	for i, k := range kernels {
		copy(rec[24+40*i:], k[RecordSize+24:RecordSize+64])
	}

	return whole
}

// numberless is testKernel with no integers in its summaries, so that they say
// nothing about the body they are of.
func numberless(from, to float64) []byte {
	kernel := testKernel(from, to)
	binary.LittleEndian.PutUint32(kernel[12:16], 0)

	return kernel
}

func storeKernel(t *testing.T, fsys remote.FS, key string, kernel []byte) {
	t.Helper()

	if err := remote.WriteFile(t.Context(), fsys, key, bytes.NewReader(kernel)); err != nil {
		t.Fatalf("seed %s: %v", key, err)
	}
}

// horizonsServer stands in for Horizons: it makes a kernel for exactly the days
// asked for, under the body's own number as Horizons does. It returns the spans
// it was asked for so far.
func horizonsServer(t *testing.T) (asked func() []daySpan) {
	t.Helper()

	var (
		mu    sync.Mutex
		spans []daySpan
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var span daySpan

		q := r.URL.Query()
		if _, err := fmt.Sscanf(q.Get("START_TIME")+q.Get("STOP_TIME"), "'JD%d''JD%d'", &span.from, &span.to); err != nil {
			t.Errorf("interval %s to %s: %v", q.Get("START_TIME"), q.Get("STOP_TIME"), err)
		}

		mu.Lock()
		defer mu.Unlock()

		spans = append(spans, span)

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"spk_file_id":"20000433","spk":"` +
			base64.StdEncoding.EncodeToString(testKernel(float64(span.from), float64(span.to))) + `"}`))
	}))
	t.Cleanup(srv.Close)

	t.Cleanup(remote.Capture(remote.JPLHorizonsSPK).Restore)

	if err := remote.SetURL(remote.JPLHorizonsSPK, srv.URL); err != nil {
		t.Fatal(err)
	}

	return func() []daySpan {
		mu.Lock()
		defer mu.Unlock()

		return slices.Clone(spans)
	}
}

// coverageOf asks CacheAPI for one kernel and returns the days it covers.
func coverageOf(t *testing.T, fsys remote.FS, prefix, kernel string, start, end epoch.Time) (from, to float64, err error) {
	t.Helper()

	readers, err := CacheAPI(t.Context(), fsys, prefix, kernel, start, end)
	if err != nil {
		return 0, 0, err
	}

	if len(readers) != 1 {
		t.Fatalf("%d kernels, want 1", len(readers))
	}

	defer func() { _ = readers[0].Close() }()

	from, to, ok := readers[0].coverage(0)
	if !ok {
		t.Fatal("a kernel that declares no coverage")
	}

	return from, to, nil
}

// TestCacheAPIIsPerInterval is the regression test for the cache that knew a
// kernel by its body alone: the first night's kernel answered for every other
// night, and the body was then nowhere to be found.
func TestCacheAPIIsPerInterval(t *testing.T) {
	asked := horizonsServer(t)
	fsys := tempBucket(t)

	night := epoch.FromJD(2461309.4, epoch.UTC)
	hours := func(h float64) epoch.Time { return night.Add(unit.Hours(h)) }

	for _, c := range []struct {
		name       string
		start, end epoch.Time
		requests   int
	}{
		{"the first night", hours(0), hours(10), 1},
		{"the same night again", hours(0), hours(10), 1},
		{"an hour of it", hours(4), hours(5), 1},
		{"another night", hours(240), hours(250), 2},
		{"both, and what is between", hours(0), hours(250), 3},
		{"what is between", hours(100), hours(110), 3},
		{"the first night once more", hours(0), hours(10), 3},
		// Its first instants are in the kernel already, but not the light that
		// was on its way to them.
		{"from noon the day before", hours(-33.5), hours(-30), 4},
	} {
		from, to, err := coverageOf(t, fsys, "jpl/smallbody/", "433", c.start, c.end)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}

		// From a day before, for the light that was on its way.
		if a, b := c.start.TDB().JD()-1, c.end.TDB().JD(); from > a || to < b {
			t.Errorf("%s: the kernel covers %f to %f, want %f to %f", c.name, from, to, a, b)
		}

		if got := len(asked()); got != c.requests {
			t.Errorf("%s: Horizons was asked %d times in all, want %d: %v", c.name, got, c.requests, asked())
		}
	}
}

// TestCacheAPIJudgesAKernelByItsCoverage checks the kernels an earlier version,
// or a user, left under the body's name alone, and those that are not what
// their name says.
func TestCacheAPIJudgesAKernelByItsCoverage(t *testing.T) {
	start, end := epoch.FromJD(2461309.4, epoch.TDB), epoch.FromJD(2461309.8, epoch.TDB)

	for _, c := range []struct {
		name     string
		key      string
		kernel   []byte
		requests int
	}{
		{"undated, covering", "433.bsp", testKernel(2461300, 2461310), 0},
		{"undated, covering exactly", "433.bsp", testKernel(2461308.4, 2461309.8), 0},
		{"undated, under its SPK-ID", "20000433.bsp", testKernel(2461308.4, 2461309.8), 0},
		{"undated, without the light time before", "433.bsp", testKernel(2461309.4, 2461309.8), 1},
		{"undated, another year", "433.bsp", testKernel(2460000, 2460001), 1},
		{"undated, ending too early", "433.bsp", testKernel(2461300, 2461309.7), 1},
		{"undated, starting too late", "433.bsp", testKernel(2461309.5, 2461310), 1},
		{"dated as asked, holding less than it says", "433_2461308_2461310.bsp", testKernel(2461300, 2461301), 1},
		{"undated and unreadable", "433.bsp", []byte("not a kernel"), 1},
		{"undated and empty", "433.bsp", testDAFHeader(), 1},
		{"dated, covering", "433_2461300_2461400.bsp", testKernel(2461300, 2461400), 0},
		{"dated, holding less than it says", "433_2461300_2461400.bsp", testKernel(2461300, 2461301), 1},
		{"dated and unreadable", "433_2461308_2461310.bsp", []byte("not a kernel"), 1},
		{"another body's", "4330_2461300_2461400.bsp", testKernel(2461300, 2461400), 1},
		{"no dates in the name", "433_backup.bsp", testKernel(2461300, 2461400), 1},
		{"half a date", "433_2461300_x.bsp", testKernel(2461300, 2461400), 1},
		{"another kind of file", "433_2461300_2461400", testKernel(2461300, 2461400), 1},
		{"undated, of another body", "433.bsp", bodyKernel(20248370, 2461300, 2461310), 1},
		{"dated as asked, of another body", "433_2461308_2461310.bsp", bodyKernel(20248370, 2461308, 2461310), 1},
		{"undated, covering in two segments", "433.bsp", joined(testKernel(2461300, 2461309), testKernel(2461309, 2461310)), 0},
		{"undated, covering, after another body", "433.bsp", joined(bodyKernel(20248370, 2461300, 2461301), testKernel(2461300, 2461310)), 0},
		{"undated, covering only with another body", "433.bsp", joined(testKernel(2461300, 2461301), bodyKernel(20248370, 2461300, 2461400)), 1},
		{"undated, of no body in particular", "433.bsp", numberless(2461300, 2461310), 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			asked := horizonsServer(t)
			fsys := tempBucket(t)
			storeKernel(t, fsys, c.key, c.kernel)

			readers, err := CacheAPI(t.Context(), fsys, "", "433", start, end)
			if err != nil || len(readers) != 1 {
				t.Fatalf("%d kernels and %v, want one", len(readers), err)
			}

			defer func() { _ = readers[0].Close() }()

			from, to, ok := readers[0].coverage(20000433)
			if !ok || from > start.JD() || to < end.JD() {
				t.Errorf("the kernel holds Eros: %v, from %f to %f", ok, from, to)
			}

			if got := len(asked()); got != c.requests {
				t.Errorf("Horizons was asked %d times, want %d", got, c.requests)
			}
		})
	}
}

// TestCacheAPIServesPartWhenItCannotAsk checks what a caller gets who may not
// download: the part of the interval that is cached, and an error when none is.
func TestCacheAPIServesPartWhenItCannotAsk(t *testing.T) {
	asked := horizonsServer(t)

	remotetest.RefuseDownloads(t)

	start, end := epoch.FromJD(2461309.4, epoch.TDB), epoch.FromJD(2461311.8, epoch.TDB)

	for _, c := range []struct {
		name     string
		from, to float64
		ok       bool
	}{
		{"its start", 2461300, 2461310, true},
		{"its end", 2461311, 2461320, true},
		{"all of it but the light time before", 2461309, 2461320, true},
		{"none of it", 2461300, 2461309, false},
	} {
		for _, key := range []string{"433.bsp", fmt.Sprintf("433_%.0f_%.0f.bsp", c.from, c.to)} {
			fsys := tempBucket(t)
			storeKernel(t, fsys, key, testKernel(c.from, c.to))

			from, to, err := coverageOf(t, fsys, "", "433", start, end)

			switch {
			case c.ok && (err != nil || from != c.from || to != c.to):
				t.Errorf("%s in %s: %f to %f, %v", c.name, key, from, to, err)
			case !c.ok && !errors.Is(err, remote.ErrDownloadDenied):
				t.Errorf("%s in %s: error = %v, want the refusal", c.name, key, err)
			}
		}
	}

	// Another body's is no part of it, however much of the interval it holds.
	other := tempBucket(t)
	storeKernel(t, other, "433.bsp", bodyKernel(20248370, 2461300, 2461320))

	if _, _, err := coverageOf(t, other, "", "433", start, end); !errors.Is(err, remote.ErrDownloadDenied) {
		t.Errorf("with a kernel of another body: error = %v, want the refusal", err)
	}

	// Of several, the one that holds the most of the interval, wherever it is
	// listed: two nights' kernels, and the second one holds both nights.
	fsys := tempBucket(t)
	storeKernel(t, fsys, "433_2461308_2461310.bsp", testKernel(2461308, 2461310))
	storeKernel(t, fsys, "433_2461309_2461311.bsp", testKernel(2461309, 2461311))
	storeKernel(t, fsys, "433_2461310_2461312.bsp", testKernel(2461310, 2461312))

	from, to, err := coverageOf(t, fsys, "", "433", start, epoch.FromJD(2461310.8, epoch.TDB))
	if err != nil || from != 2461309 || to != 2461311 {
		t.Errorf("of three kernels the one served is %f to %f, %v; want the one that holds all of the interval", from, to, err)
	}

	if got := asked(); len(got) != 0 {
		t.Errorf("Horizons was asked %d times without leave", len(got))
	}

	// A caller who gave up is not handed half an answer.
	fsys = tempBucket(t)
	storeKernel(t, fsys, "433.bsp", testKernel(2461300, 2461310))

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if readers, err := CacheAPI(ctx, fsys, "", "433", start, end); err == nil || len(readers) != 0 {
		t.Errorf("after the context ended: %d kernels, %v", len(readers), err)
	}
}

// TestCacheAPIWithoutAnInterval checks that a caller who names no dates is given
// whatever is cached, and is told when that is nothing.
func TestCacheAPIWithoutAnInterval(t *testing.T) {
	asked := horizonsServer(t)

	for _, key := range []string{"433.bsp", "433_2461300_2461310.bsp"} {
		fsys := tempBucket(t)
		storeKernel(t, fsys, key, testKernel(2461300, 2461310))

		if from, _, err := coverageOf(t, fsys, "", "433", epoch.Time{}, epoch.Time{}); err != nil || from != 2461300 {
			t.Errorf("%s: a kernel from %f, %v", key, from, err)
		}
	}

	// A kernel that holds nothing is as good as none, and so is another body's.
	empty, other := tempBucket(t), tempBucket(t)
	storeKernel(t, empty, "433.bsp", testDAFHeader())
	storeKernel(t, other, "433.bsp", bodyKernel(20248370, 2461300, 2461310))

	for _, fsys := range []remote.FS{tempBucket(t), empty, other} {
		if _, err := CacheAPI(t.Context(), fsys, "", "433", epoch.Time{}, epoch.Time{}); !errors.Is(err, ErrNoInterval) {
			t.Errorf("with nothing cached: error = %v, want ErrNoInterval", err)
		}
	}

	if got := asked(); len(got) != 0 {
		t.Errorf("Horizons was asked for %v", got)
	}
}

// openFiles counts the files of a filesystem that are open.
type openFiles struct {
	fs.FS

	n *int
}

type countedFile struct {
	remote.File

	n *int
}

func (o openFiles) Open(name string) (fs.File, error) {
	f, err := o.FS.Open(name)
	if err != nil {
		return nil, err //nolint:wrapcheck // the filesystem's own answer
	}

	rf, ok := f.(remote.File)
	if !ok {
		return nil, fs.ErrInvalid
	}

	*o.n++

	return countedFile{rf, o.n}, nil
}

func (o openFiles) ReadDir(name string) ([]fs.DirEntry, error) {
	return fs.ReadDir(o.FS, name) //nolint:wrapcheck // the filesystem's own answer
}

func (c countedFile) Close() error {
	*c.n--

	return c.File.Close() //nolint:wrapcheck // the file's own answer
}

// TestCacheAPIClosesTheKernelsItPassesOver: one that does not cover the
// interval, or cannot be read, is opened to find that out, and an open file cannot
// be replaced or deleted on Windows.
func TestCacheAPIClosesTheKernelsItPassesOver(t *testing.T) {
	remotetest.RefuseDownloads(t)

	start, end := epoch.FromJD(2461309.4, epoch.TDB), epoch.FromJD(2461311.8, epoch.TDB)

	for _, last := range []float64{2461310, 2461320} { // part of the interval, and all of it
		fsys := tempBucket(t)
		storeKernel(t, fsys, "433.bsp", testKernel(2461300, 2461301))
		storeKernel(t, fsys, "20000433.bsp", []byte("not a kernel"))
		storeKernel(t, fsys, "433_2461300_2461320.bsp", testKernel(2461300, last))

		var n int

		readers, err := CacheAPI(t.Context(), openFiles{fsys, &n}, "", "433", start, end)
		if err != nil {
			t.Fatal(err)
		}

		if n != 1 {
			t.Errorf("%d files are open, want the one kernel returned", n)
		}

		_ = readers[0].Close()
	}
}

// TestCacheAPIClosesTheKernelsOfAFailedList: a name that matches several bodies
// is a kernel for each, and a caller who is given an error has none of them to
// close.
func TestCacheAPIClosesTheKernelsOfAFailedList(t *testing.T) {
	const list = `{"result":"  ID#      Name                               Designation  IAU/aliases/other\n` +
		`  -------  ---------------------------------- -----------  -------------------\n` +
		`  433      Eros                               A898 PA                    \n` +
		`  434      Hungaria                           A898 RB                    \n` +
		`  435      Ella                               A898 RC                    \n\n"}`

	start, end := epoch.FromJD(2461309.4, epoch.TDB), epoch.FromJD(2461309.8, epoch.TDB)
	fsys := tempBucket(t)
	storeKernel(t, fsys, "433.bsp", testKernel(2461300, 2461310))
	storeKernel(t, fsys, "434.bsp", bodyKernel(20000434, 2461300, 2461310))

	// The name is tried in three forms, and then the third body on its own.
	commands := answers(t, list, list, list, `{"error":"no kernel for this one"}`)

	var n int

	readers, err := CacheAPI(t.Context(), openFiles{fsys, &n}, "", "three bodies", start, end)
	if !errors.Is(err, ErrHorizonsRefused) || len(readers) != 0 {
		t.Fatalf("%d kernels and %v, want none and the refusal", len(readers), err)
	}

	if got := commands(); len(got) != 4 || got[3] != "'435;'" {
		t.Fatalf("precondition: Horizons was sent %q, want the third body last", got)
	}

	if n != 0 {
		t.Errorf("%d files are open, want none", n)
	}
}

// TestCacheAPINamesASlash checks a designation that is not a file name.
func TestCacheAPINamesASlash(t *testing.T) {
	asked := horizonsServer(t)
	fsys := tempBucket(t)

	start, end := epoch.FromJD(2461309.4, epoch.TDB), epoch.FromJD(2461309.8, epoch.TDB)

	// The longer interval's kernel holds the shorter one, and is found by going
	// through the names of the cache.
	for _, end := range []epoch.Time{end.Add(unit.Days(3)), end.Add(unit.Days(3)), end} {
		if _, _, err := coverageOf(t, fsys, "jpl/comets/", "C/2023 A3", start, end); err != nil {
			t.Fatal(err)
		}
	}

	if got := asked(); len(got) != 1 {
		t.Errorf("Horizons was asked %d times, want once", len(got))
	}
}

// TestCacheAPIReadsTheEndAsUTC: a kernel that ends at the reading of the
// caller's UTC clock, but in TDB, ends 69 seconds before the interval does.
func TestCacheAPIReadsTheEndAsUTC(t *testing.T) {
	for _, c := range []struct {
		ends     float64 // seconds after the end's reading
		requests int
	}{{0, 1}, {68, 1}, {70, 0}} {
		asked := horizonsServer(t)
		fsys := tempBucket(t)
		storeKernel(t, fsys, "433.bsp", testKernel(2461300, 2461309.75+c.ends/86400))

		start, end := epoch.FromJD(2461309.5, epoch.UTC), epoch.FromJD(2461309.75, epoch.UTC)
		if _, _, err := coverageOf(t, fsys, "", "433", start, end); err != nil {
			t.Fatal(err)
		}

		if got := len(asked()); got != c.requests {
			t.Errorf("a kernel ending %g s after the reading: Horizons was asked %d times, want %d", c.ends, got, c.requests)
		}
	}
}

// unlisted is a cache that says it was listed.
type unlisted struct {
	fs.FS

	n *int
}

func (u unlisted) ReadDir(name string) ([]fs.DirEntry, error) {
	*u.n++

	return fs.ReadDir(u.FS, name) //nolint:wrapcheck // the filesystem's own answer
}

// TestCacheAPIListsTheCacheLast: the folder holds every body's kernels, and a
// search opens a kernel for each of a hundred bodies.
func TestCacheAPIListsTheCacheLast(t *testing.T) {
	remotetest.RefuseDownloads(t)

	start, end := epoch.FromJD(2461309.4, epoch.TDB), epoch.FromJD(2461309.8, epoch.TDB)

	for _, c := range []struct {
		key   string
		lists int
	}{{"433_2461308_2461310.bsp", 0}, {"433.bsp", 0}, {"433_2461300_2461320.bsp", 1}} {
		fsys := tempBucket(t)
		storeKernel(t, fsys, c.key, testKernel(2461300, 2461320))

		var n int

		readers, err := CacheAPI(t.Context(), unlisted{fsys, &n}, "", "433", start, end)
		if err != nil {
			t.Fatalf("%s: %v", c.key, err)
		}

		_ = readers[0].Close()

		if n != c.lists {
			t.Errorf("%s: the cache was listed %d times, want %d", c.key, n, c.lists)
		}
	}
}

// answers stands in for Horizons with one answer after another, the last for
// good, and returns the commands it was sent.
func answers(t *testing.T, bodies ...string) (commands func() []string) {
	t.Helper()

	var (
		mu   sync.Mutex
		sent []string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()

		body := bodies[min(len(sent), len(bodies)-1)]
		sent = append(sent, r.URL.Query().Get("COMMAND"))

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(remote.Capture(remote.JPLHorizonsSPK).Restore)

	if err := remote.SetURL(remote.JPLHorizonsSPK, srv.URL); err != nil {
		t.Fatal(err)
	}

	return func() []string {
		mu.Lock()
		defer mu.Unlock()

		return slices.Clone(sent)
	}
}

func kernelOf(id string) string {
	return `{"spk_file_id":"` + id + `","spk":"` + base64.StdEncoding.EncodeToString(testKernel(2461300, 2461320)) + `"}`
}

// TestCacheAPIKeepsNothingAfterAFault: Horizons can answer 200 with a fault of
// its own server. The next command used to be tried then, and for a number that
// one names another body: its kernel was stored as this one's, and every call
// after gave it with no error.
func TestCacheAPIKeepsNothingAfterAFault(t *testing.T) {
	start, end := epoch.FromJD(2461309.4, epoch.TDB), epoch.FromJD(2461309.8, epoch.TDB)
	fault := `{"error":"` + horizonsCIFault + `"}`
	folded := strings.NewReplacer("required file", `required\n   file`, "not declared", `not\n   declared`).Replace(fault)

	for _, c := range []struct{ fault, kernel, command, id string }{
		{fault, "433", "'433;'", "20000433"},
		{fault, "C/2023 A3", "'C/2023 A3'", "1003947"},
		{folded, "C/2023 A3", "'C/2023 A3'", "1003947"},
	} {
		commands := answers(t, c.fault, kernelOf(c.id))
		fsys := tempBucket(t)

		if _, _, err := coverageOf(t, fsys, "", c.kernel, start, end); !errors.Is(err, ErrHorizonsInternalFault) {
			t.Errorf("%s: error = %v, want the fault", c.kernel, err)
		}

		if entries, err := fs.ReadDir(fsys, "."); err == nil && len(entries) != 0 {
			t.Errorf("%s: %d files were stored", c.kernel, len(entries))
		}

		// The next call asks again, and for the same thing.
		if _, _, err := coverageOf(t, fsys, "", c.kernel, start, end); err != nil {
			t.Errorf("%s, once it is over: %v", c.kernel, err)
		}

		if got := commands(); !slices.Equal(got, []string{c.command, c.command}) {
			t.Errorf("%s: Horizons was sent %q, want %s twice", c.kernel, got, c.command)
		}
	}
}

// TestCacheAPIRefusesAnotherBody: a number says which SPK-ID the answer has to
// have. An answer with another is not stored under that number.
func TestCacheAPIRefusesAnotherBody(t *testing.T) {
	start, end := epoch.FromJD(2461309.4, epoch.TDB), epoch.FromJD(2461309.8, epoch.TDB)

	answers(t, kernelOf("20248370"))

	fsys := tempBucket(t)

	for range 2 {
		if _, _, err := coverageOf(t, fsys, "", "433", start, end); !errors.Is(err, ErrWrongSmallBody) {
			t.Errorf("error = %v, want ErrWrongSmallBody", err)
		}
	}
}

// TestWholeDaysHoldTheInterval checks the days asked for, whose ends Horizons
// reads as TDB: 69 seconds after the same reading of a UTC clock.
func TestWholeDaysHoldTheInterval(t *testing.T) {
	t.Parallel()

	noon := epoch.FromJD(2461309, epoch.TDB)

	for _, c := range []struct {
		name       string
		start, end epoch.Time
		want       daySpan
	}{
		{"within a day", noon.Add(unit.Hours(1)), noon.Add(unit.Hours(2)), daySpan{2461308, 2461310}},
		{"an instant", noon, noon, daySpan{2461308, 2461310}},
		{"noon to noon", noon, noon.Add(unit.Hours(24)), daySpan{2461308, 2461311}},
		{"just before noon", noon.Add(unit.Seconds(-1)), noon.Add(unit.Seconds(1)), daySpan{2461307, 2461310}},
		{"up to noon UTC", noon, epoch.FromJD(2461310, epoch.UTC), daySpan{2461308, 2461311}},
	} {
		if got := wholeDays(c.start, c.end); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
