//go:build network

package gaia

import (
	"context"
	"errors"
	"net"
	"net/url"
	"reflect"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/catalog/resolve"
	"github.com/TuSKan/astrogo/internal/testutil"
	"github.com/TuSKan/astrogo/remote"
)

// requireDataLink skips t when ESA's DataLink service cannot be reached, and
// fails it when the endpoint does not resolve for any reason but the caller's
// own choice.
func requireDataLink(t *testing.T) {
	t.Helper()

	raw, err := remote.URL(remote.GaiaDataLink)
	if err != nil {
		if errors.Is(err, remote.ErrOffline) || errors.Is(err, remote.ErrEndpointDisabled) {
			t.Skipf("%s is not resolvable: %v", remote.GaiaDataLink, err)
		}

		t.Fatalf("resolving %s: %v", remote.GaiaDataLink, err)
	}

	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("%s resolves to %q, which does not parse: %v", remote.GaiaDataLink, raw, err)
	}

	testutil.RequireReachable(t, net.JoinHostPort(u.Hostname(), "443"))
}

// TestFetchEpochAstrometryMatchesTheFixture: ESA's archive still serves
// Barnard's star's DR4 epoch astrometry as the fixture holds it, value for
// value. The archive took up to 97 s to answer when the fixture was taken;
// a slower answer skips rather than failing.
func TestFetchEpochAstrometryMatchesTheFixture(t *testing.T) {
	requireDataLink(t)

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	got, err := FetchEpochAstrometry(ctx, barnardDR4)
	if err != nil {
		testutil.SkipOnUpstreamFailure(t, err)
		t.Fatalf("FetchEpochAstrometry: %v", err)
	}

	want := readEpochFixture(t, "binary2.xml")

	for _, diff := range differences(reflect.ValueOf(*got), reflect.ValueOf(*want), "EpochAstrometry", 0) {
		t.Error(diff)
	}
}

// TestFetchEpochAstrometryFindsNoneForADR3Source: Barnard's star's DR3 source
// ID names no DR4 source, and the archive's empty answer is
// resolve.ErrNotFound.
func TestFetchEpochAstrometryFindsNoneForADR3Source(t *testing.T) {
	requireDataLink(t)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	_, err := FetchEpochAstrometry(ctx, 4472832130942575872)
	if !errors.Is(err, resolve.ErrNotFound) {
		testutil.SkipOnUpstreamFailure(t, err)
		t.Fatalf("%v, want resolve.ErrNotFound", err)
	}
}
