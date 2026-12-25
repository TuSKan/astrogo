package remotetest_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/TuSKan/astrogo/internal/remotetest"
	"github.com/TuSKan/astrogo/remote"
)

// TestMirrorURLsAreThoseWithWhatTheRequestNeeds: a mirror that lists what it
// has is among them only for a request whose every need it lists, and one with
// everything always is.
func TestMirrorURLsAreThoseWithWhatTheRequestNeeds(t *testing.T) {
	ep := remote.Endpoint{Mirrors: []remote.Mirror{
		{URL: "part", Serves: map[string]string{"a": "a", "b": "b"}},
		{URL: "all"},
		{URL: "nothing", Serves: map[string]string{}},
	}}

	for _, c := range []struct {
		needs, want []string
	}{
		{nil, []string{"all"}},
		{[]string{"a"}, []string{"part", "all"}},
		{[]string{"b", "a"}, []string{"part", "all"}},
		{[]string{"a", "c"}, []string{"all"}},
		{[]string{"c", "a"}, []string{"all"}},
	} {
		if got := remotetest.MirrorURLs(ep, c.needs...); !slices.Equal(got, c.want) {
			t.Errorf("MirrorURLs(%q) = %q, want %q", c.needs, got, c.want)
		}
	}

	if got := remotetest.MirrorURLs(remote.Endpoint{}, "a"); len(got) != 0 {
		t.Errorf("an endpoint with no mirrors has %q", got)
	}
}

// TestRefuseDownloadsRefusesOnlyWhatItIsGiven: named endpoints are refused
// with ErrRefused inside remote.ErrDownloadDenied, and the others are not.
func TestRefuseDownloadsRefusesOnlyWhatItIsGiven(t *testing.T) {
	remotetest.RefuseDownloads(t, remote.NAIFSPK)

	err := remote.CheckDownload(remote.NAIFSPK, "de440s.bsp", 32<<20)
	if !errors.Is(err, remote.ErrDownloadDenied) || !errors.Is(err, remotetest.ErrRefused) {
		t.Errorf("CheckDownload(NAIFSPK) = %v, want ErrDownloadDenied wrapping ErrRefused", err)
	}

	if err := remote.CheckDownload(remote.OpenNGC, "NGC.csv", 4<<20); err != nil {
		t.Errorf("CheckDownload(OpenNGC) = %v, want nil: only NAIFSPK was refused", err)
	}
}

// TestRefuseDownloadsWithNoIDsRefusesEverything covers the empty list.
func TestRefuseDownloadsWithNoIDsRefusesEverything(t *testing.T) {
	remotetest.RefuseDownloads(t)

	for _, id := range []remote.EndpointID{remote.NAIFSPK, remote.OpenNGC, remote.IERSFinals2000A} {
		if err := remote.CheckDownload(id, "x", 1); !errors.Is(err, remotetest.ErrRefused) {
			t.Errorf("CheckDownload(%s) = %v, want ErrRefused", id, err)
		}
	}
}

// TestRefuseDownloadsPutsTheDefaultBack: once the test that refused ends,
// downloads are allowed again.
func TestRefuseDownloadsPutsTheDefaultBack(t *testing.T) {
	t.Run("refusing", func(t *testing.T) {
		remotetest.RefuseDownloads(t)
	})

	if err := remote.CheckDownload(remote.NAIFSPK, "de440s.bsp", 32<<20); err != nil {
		t.Errorf("after the refusing test ended, CheckDownload = %v, want nil", err)
	}
}
