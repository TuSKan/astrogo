//go:build validation

package gaia

import (
	"context"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/catalog/resolve"
	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/internal/testutil"
	"github.com/TuSKan/astrogo/remote"
)

// The archives return the same DR3.
//
// # Why ESA is still registered
//
// [DefaultEndpoint] is Gaia@AIP, on measured speed and availability, and each
// archive's endpoint has the other two as mirrors. That is only defensible if
// they actually agree, because a faster service returning different sources is
// not a mirror, it is a second catalog wearing the same name. DR3 is a fixed
// data release — no archive can be more current than another — so any
// disagreement here is a service defect rather than an update, and worth
// failing over.
//
// Each host is asked on its own: ESA's endpoint is pinned to it with SetURL,
// which clears the mirrors, so an archive that is down cannot be answered for
// by another and compared with itself. The hosts are ESA's endpoint and its
// mirrors as registered, so a mirror added there is checked here. A host that
// is down is skipped; the others are still compared.
func TestArchivesAgree(t *testing.T) {
	// The north galactic pole, and a field sized against the cap rather than
	// picked round. A result that reaches the limit is cut at the limit, and a
	// comparison would then test where each service cut. This field holds
	// about 340 sources against a limit of 2000, measured, so no archive is
	// near truncating; a much smaller one returned two, which agrees
	// trivially and would go on agreeing however wrong an archive became.
	req := resolve.ConeRequest{
		Center: coord.NewICRS(angle.Deg(192.859), angle.Deg(27.128)),
		Radius: angle.Deg(0.2),
		Limit:  2000,
	}

	esa, _ := remote.Lookup(remote.GaiaTAP)
	hosts := append([]string{esa.URL}, esa.Mirrors...)

	if len(hosts) < 2 {
		t.Fatalf("ESA's endpoint has mirrors %v; this test compares it with them", esa.Mirrors)
	}

	got := make(map[string]map[string]coord.ICRS, len(hosts))

	for _, host := range hosts {
		t.Run(host, func(t *testing.T) {
			got[host] = coneFrom(t, host, req)
		})
	}

	// The first host that answered is the reference, ESA's when it did.
	var ref string

	for _, host := range hosts {
		if _, ok := got[host]; ok && ref == "" {
			ref = host
		}
	}

	if len(got) < 2 {
		t.Skipf("%d of the %d archives answered; nothing to compare", len(got), len(hosts))
	}

	if len(got[ref]) == 0 {
		t.Fatalf("%s returned nothing; this field should not be empty", ref)
	}

	for _, host := range hosts {
		if theirs, ok := got[host]; ok && host != ref {
			compareArchives(t, ref, got[ref], host, theirs)
		}
	}
}

// coneFrom runs req against the one archive at host, its mirrors cleared, and
// returns the sources by ID. It skips when the archive is down: a front end
// that accepts the connection and then stops answering, as ESA's did
// routinely, one answering with its own timeout, as ESA's replied to every
// query with a 408 and "Job timeout/aborted" (#595), one answering with its
// own error page, a 200 carrying HTML, and one refusing every request with a
// 4xx, as Gaia@AIP answered every query with a 405 on 2026-11-23 (#1252). The
// shared classifier knows the first two, and the control, a query that cannot
// be wrong, tells the others apart from a fault of ours.
func coneFrom(t *testing.T, host string, req resolve.ConeRequest) map[string]coord.ICRS {
	t.Helper()

	scope := remote.Capture(remote.GaiaTAP)
	t.Cleanup(scope.Restore)

	if err := remote.SetURL(remote.GaiaTAP, host); err != nil {
		t.Fatalf("SetURL(%s): %v", host, err)
	}

	control := requireArchive(t, remote.GaiaTAP)

	p, err := New(remote.GaiaTAP)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	found := make(map[string]coord.ICRS)

	for tar, err := range p.ConeSearch(ctx, req) {
		if err != nil {
			testutil.SkipOnDegradedService(t, err, control)

			t.Fatalf("cone search: %v", err)
		}

		found[tar.ID] = tar.Coord
	}

	if len(found) >= req.Limit {
		t.Skipf("%d sources, at or above the %d cap; a truncated result cannot be compared as a set",
			len(found), req.Limit)
	}

	t.Logf("%d sources", len(found))

	return found
}

// compareArchives requires the archive at host to return the sources ref
// returned, at the same positions.
func compareArchives(t *testing.T, ref string, refs map[string]coord.ICRS, host string, theirs map[string]coord.ICRS) {
	t.Helper()

	// Set equality first, because a missing source is the difference that
	// matters most: a caller gets no second chance at a source that was never
	// returned, whereas a shifted position is at least visible.
	for id := range refs {
		if _, ok := theirs[id]; !ok {
			t.Errorf("Gaia DR3 %s is in %s's answer and not %s's", id, ref, host)
		}
	}

	for id := range theirs {
		if _, ok := refs[id]; !ok {
			t.Errorf("Gaia DR3 %s is in %s's answer and not %s's", id, host, ref)
		}
	}

	// Positions next. Both read the same stored double, so this is not a
	// tolerance on astrometry — it is a check that neither service is rounding
	// or reprojecting on the way out. A milliarcsecond is far looser than that
	// and far tighter than any real difference would be.
	const tolMas = 1.0

	var worst float64

	var worstID string

	for id, a := range refs {
		e, ok := theirs[id]
		if !ok {
			continue
		}

		sep := coord.Separation(a, e).Arcsec() * 1000

		if sep > worst {
			worst, worstID = sep, id
		}
	}

	if worst > tolMas {
		t.Errorf("Gaia DR3 %s sits %.3f mas apart between %s and %s, over the %.1f mas "+
			"they should agree to — both read the same stored position", worstID, worst, ref, host, tolMas)
	}

	t.Logf("%s and %s: %d sources, worst positional difference %.4f mas", ref, host, len(refs), worst)
}
