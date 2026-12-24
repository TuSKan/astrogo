package sbdb

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/catalog/resolve"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/remote"
)

// kindCounts is how many requests arrived for each kind of body.
type kindCounts struct{ asteroids, comets atomic.Int32 }

// manyBodies serves the SBDB Query API with more asteroids than the default
// limit and a few comets, honoring the request's limit as SBDB does, and
// records the last limit asked for and how many requests arrived per kind.
func manyBodies(t *testing.T, asteroids, comets int, lastLimit *atomic.Int64, requests *kindCounts) {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("sb-kind") == "c" {
			requests.comets.Add(1)
		} else {
			requests.asteroids.Add(1)
		}

		limit, err := strconv.Atoi(r.URL.Query().Get("limit"))
		if err != nil {
			http.Error(w, "no limit", http.StatusBadRequest)
			return
		}

		lastLimit.Store(int64(limit))

		n, field := asteroids, "H"
		if r.URL.Query().Get("sb-kind") == "c" {
			n, field = comets, "M1"
		}

		rows := make([]string, 0, min(n, limit))
		for i := range min(n, limit) {
			rows = append(rows, fmt.Sprintf(`["%d Body", "%d", %g, 0.15, "MBA", 0.1]`, i+1, 20000000+i, 3+float64(i)/100))
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"signature":{"version":"1.0"},"fields":["full_name","spkid","%s","G","class","e"],"data":[%s],"count":%d}`,
			field, strings.Join(rows, ","), len(rows))
	}))
	t.Cleanup(server.Close)
	t.Cleanup(remote.Capture().Restore)

	if err := remote.SetURL(remote.JPLSBDBQuery, server.URL); err != nil {
		t.Fatal(err)
	}
}

// TestSearchBrightSaysWhenItIsCut: with no limit of the caller's own, a kind
// with more candidates than the default of 50 gives its 50 brightest and then
// an error wrapping resolve.ErrTruncated, and the cut list is not cached
// (#776). It used to stop at 50 silently, a list that looked complete.
//
// "Not cached" is held per call: each one must reach the server for both
// kinds. It used to require exactly 4 requests over the two calls, and a
// request that outlasted the endpoint's timeout under load was retried and
// counted twice (#975). A retry only adds requests, so it cannot hide a call
// served from the cache, which makes none.
func TestSearchBrightSaysWhenItIsCut(t *testing.T) {
	var (
		lastLimit atomic.Int64
		requests  kindCounts
	)

	manyBodies(t, 120, 3, &lastLimit, &requests)

	prov := New()

	for pass := range 2 {
		var (
			got    []resolve.Target
			errSaw error
		)

		asteroidsBefore, cometsBefore := requests.asteroids.Load(), requests.comets.Load()

		prov.SearchBright(context.Background(), resolve.BrightRequest{MaxVMag: 9})(func(tgt resolve.Target, err error) bool {
			if err != nil {
				errSaw = err

				return true
			}

			got = append(got, tgt)

			return true
		})

		if len(got) != 53 {
			t.Errorf("pass %d: %d targets, want the 50 brightest asteroids and all 3 comets", pass, len(got))
		}

		if !errors.Is(errSaw, resolve.ErrTruncated) {
			t.Errorf("pass %d: error %v, want ErrTruncated after a list cut at the default", pass, errSaw)
		}

		if requests.asteroids.Load() == asteroidsBefore || requests.comets.Load() == cometsBefore {
			t.Errorf("pass %d asked the server for %d asteroid and %d comet lists, want at least one of each: "+
				"a cut list must not be served from the cache", pass,
				requests.asteroids.Load()-asteroidsBefore, requests.comets.Load()-cometsBefore)
		}
	}

	if lastLimit.Load() != 51 {
		t.Errorf("asked for %d rows per kind, want one past the default of 50", lastLimit.Load())
	}
}

// TestSearchBrightKeepsTheCallersLimit: a limit the caller set is what they
// asked for, so a list that stops there is complete for them.
func TestSearchBrightKeepsTheCallersLimit(t *testing.T) {
	var (
		lastLimit atomic.Int64
		requests  kindCounts
	)

	manyBodies(t, 120, 3, &lastLimit, &requests)

	var (
		got    []resolve.Target
		errSaw error
	)

	New().SearchBright(context.Background(), resolve.BrightRequest{MaxVMag: 9, Limit: 5})(func(tgt resolve.Target, err error) bool {
		if err != nil {
			errSaw = err

			return true
		}

		got = append(got, tgt)

		return true
	})

	if errSaw != nil || len(got) != 8 {
		t.Errorf("got %d targets and %v, want 5 asteroids, 3 comets and no error", len(got), errSaw)
	}

	if lastLimit.Load() != 5 {
		t.Errorf("asked for %d rows per kind, want the caller's 5", lastLimit.Load())
	}
}

// TestDatedSearchesShareOneAnswer: SBDB is sent the same queries whatever the
// date is, so asking about another day costs it nothing. A cut list still says
// it is cut each time, and a failure is not remembered.
func TestDatedSearchesShareOneAnswer(t *testing.T) {
	var (
		lastLimit atomic.Int64
		requests  kindCounts
	)

	manyBodies(t, 120, 3, &lastLimit, &requests)

	prov := New()
	search := func(ctx context.Context, day int) (int, error) { return searchDay(ctx, prov, day, 9) }

	ended, cancel := context.WithCancel(t.Context())
	cancel()

	if _, err := search(ended, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("on an ended context: %v, want context.Canceled", err)
	}

	first, err := search(t.Context(), 0)
	if !errors.Is(err, resolve.ErrTruncated) || first < 50 {
		t.Fatalf("the first day: %d bodies and %v, want 50 or more and ErrTruncated", first, err)
	}

	// Counted from here: a request that times out under load is sent again.
	asteroids, comets := requests.asteroids.Load(), requests.comets.Load()

	for day := 1; day < 5; day++ {
		n, err := search(t.Context(), day)
		if n != first || !errors.Is(err, resolve.ErrTruncated) {
			t.Errorf("day %d: %d bodies and %v, want %d and ErrTruncated", day, n, err, first)
		}
	}

	if a, c := requests.asteroids.Load()-asteroids, requests.comets.Load()-comets; a != 0 || c != 0 {
		t.Errorf("four more days sent %d asteroid and %d comet queries, want none", a, c)
	}

	// Another limit is another query, whose answer does not take the place of the
	// first: four limits asked of the same nights in turn are sent once each.
	for _, limit := range []float64{8, 7, 6} {
		asteroids, comets = requests.asteroids.Load(), requests.comets.Load()

		if _, err := searchDay(t.Context(), prov, 0, limit); !errors.Is(err, resolve.ErrTruncated) {
			t.Fatalf("to magnitude %v: %v, want ErrTruncated", limit, err)
		}

		if a, c := requests.asteroids.Load()-asteroids, requests.comets.Load()-comets; a == 0 || c == 0 {
			t.Errorf("magnitude %v sent %d asteroid and %d comet queries, want both", limit, a, c)
		}
	}

	asteroids, comets = requests.asteroids.Load(), requests.comets.Load()

	for day := range 3 {
		for _, limit := range []float64{9, 8, 7, 6} {
			if _, err := searchDay(t.Context(), prov, day, limit); !errors.Is(err, resolve.ErrTruncated) {
				t.Fatalf("to magnitude %v: %v, want ErrTruncated", limit, err)
			}
		}
	}

	if a, c := requests.asteroids.Load()-asteroids, requests.comets.Load()-comets; a != 0 || c != 0 {
		t.Errorf("the four limits asked in turn sent %d asteroid and %d comet queries more, want none", a, c)
	}

	// Nor does the answer to a search for a few bodies serve one for them all.
	few := New()

	for _, err := range few.SearchBright(t.Context(), resolve.BrightRequest{MaxVMag: 9, At: epoch.FromJD(2461309, epoch.UTC), Limit: 5}) {
		if err != nil {
			t.Fatal(err)
		}
	}

	if n, err := searchDay(t.Context(), few, 0, 9); n != first || !errors.Is(err, resolve.ErrTruncated) {
		t.Errorf("after a search for five: %d bodies and %v, want %d and ErrTruncated", n, err, first)
	}
}

// searchDay counts what prov finds on a day, down to a magnitude.
func searchDay(ctx context.Context, prov *Provider, day int, limit float64) (n int, err error) {
	at := epoch.FromJD(2461309+float64(day), epoch.UTC)

	for _, e := range prov.SearchBright(ctx, resolve.BrightRequest{MaxVMag: limit, At: at}) {
		if e != nil {
			return n, e
		}

		n++
	}

	return n, nil
}

// TestADatedListIsNotAnUndatedOne: a search with no date lists what could ever
// be bright, and one with a date what can be then. Neither answers for the other,
// whichever a provider is asked for first.
func TestADatedListIsNotAnUndatedOne(t *testing.T) {
	var (
		lastLimit atomic.Int64
		requests  kindCounts
	)

	manyBodies(t, 20, 4, &lastLimit, &requests)

	dated := func(prov *Provider) error {
		_, err := searchDay(t.Context(), prov, 0, 9)

		return err
	}
	undated := func(prov *Provider) error {
		for _, err := range prov.SearchBright(t.Context(), resolve.BrightRequest{MaxVMag: 9}) {
			if err != nil {
				return err
			}
		}

		return nil
	}

	for name, searches := range map[string][2]func(*Provider) error{
		"undated first": {undated, dated}, "dated first": {dated, undated},
	} {
		prov := New()

		for i, search := range searches {
			before := requests.comets.Load()

			if err := search(prov); err != nil {
				t.Fatal(err)
			}

			if requests.comets.Load() == before {
				t.Errorf("%s: search %d was answered by the one before it", name, i+1)
			}
		}
	}
}

// TestADatedAnswerIsNotKeptForGood: a comet SBDB lists after a provider's first
// dated search has to be in a later one, of the same date too, for as long as the
// provider lives. An answer stands for an hour, and a few are all such searches
// leave in it, however many limits and dates they ask for.
func TestADatedAnswerIsNotKeptForGood(t *testing.T) {
	var (
		lastLimit atomic.Int64
		requests  kindCounts
	)

	manyBodies(t, 20, 4, &lastLimit, &requests)

	prov := New()

	// age makes every answer prov holds this much older.
	age := func(by time.Duration) {
		for query, a := range prov.bulk {
			a.at = a.at.Add(-by)
			prov.bulk[query] = a
		}
	}

	search := func(day int, limit float64) (asked bool) {
		asteroids, comets := requests.asteroids.Load(), requests.comets.Load()

		if _, err := searchDay(t.Context(), prov, day, limit); err != nil {
			t.Fatal(err)
		}

		a, c := requests.asteroids.Load()-asteroids, requests.comets.Load()-comets
		if (a == 0) != (c == 0) {
			t.Errorf("day %d to magnitude %v: %d asteroid and %d comet queries, want both or neither", day, limit, a, c)
		}

		return a > 0
	}

	search(0, 9)

	for _, c := range []struct {
		after time.Duration
		day   int
		asked bool
	}{
		{59 * time.Minute, 0, false},
		{2 * time.Minute, 0, true}, // 61 minutes old, however often it was used
		{59 * time.Minute, 1, false},
		{2 * time.Minute, 1, true},
	} {
		age(c.after)

		if got := search(c.day, 9); got != c.asked {
			t.Errorf("day %d, %v later: SBDB was asked: %v, want %v", c.day, c.after, got, c.asked)
		}
	}

	// What is too old to be given goes when the next answer comes.
	age(61 * time.Minute)
	search(0, 8)

	if len(prov.bulk) != 2 {
		t.Errorf("the provider holds %d answers, want the two of the last hour", len(prov.bulk))
	}

	// Of those that are not, the latest stay.
	for limit := range 10 {
		age(time.Minute)
		search(0, float64(limit))
	}

	if len(prov.bulk) != bulkMost {
		t.Errorf("the provider holds %d answers, want %d", len(prov.bulk), bulkMost)
	}

	if search(1, 9) || search(1, 6) || !search(1, 5) {
		t.Error("the answers for the last four limits are not the ones kept")
	}
}
