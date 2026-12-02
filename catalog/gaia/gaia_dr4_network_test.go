//go:build network

package gaia

import (
	"context"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/TuSKan/astrogo/angle"
	"github.com/TuSKan/astrogo/catalog/resolve"
	"github.com/TuSKan/astrogo/coord"
	"github.com/TuSKan/astrogo/epoch"
	"github.com/TuSKan/astrogo/internal/testutil"
	"github.com/TuSKan/astrogo/unit"
)

// TestGaiaDR4ConeFindsBarnardsStar: Barnard's star, as SIMBAD gives it at
// J2000, is sought at DR4's J2017.5 and found first in a 5″ cone, as DR4
// 4472832822427129472, holding at J2017.5 with linear motion and a V near
// its measured 9.51.
func TestGaiaDR4ConeFindsBarnardsStar(t *testing.T) {
	control := requireRelease(t, DefaultEndpoint, DR4)

	prov, err := New("", WithRelease(DR4))
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	barnard := coord.NewICRSWithKinematics(angle.Deg(269.4520769586), angle.Deg(4.6933649666),
		angle.Arcsec(-0.8015510), angle.Arcsec(10.3623940), angle.Arcsec(0.5469759), unit.KmPerSec(-110.11), epoch.J2000())

	rows, err := resolve.Drain(prov.ConeSearch(ctx, resolve.ConeRequest{Center: barnard, Radius: angle.Arcsec(5), Limit: 5}), 0)
	if err != nil {
		testutil.SkipOnDegradedService(t, err, control)
		t.Fatalf("ConeSearch: %v", err)
	}

	if len(rows) == 0 {
		t.Fatal("no DR4 source within 5″ of Barnard's star")
	}

	star := rows[0]

	testutil.AssertEqual(t, "Designation", star.Designation, "Gaia DR4 4472832822427129472")
	testutil.AssertEqual(t, "AstrometryModel", star.AstrometryModel, "")

	if got := star.Epoch.TCB().JD(); math.Abs(got-j2017p5) > 1e-6 {
		t.Errorf("Epoch JD %.6f (TCB), want J2017.5", got)
	}

	// The DR4 relation is fitted to 0.012 mag on Landolt's standards; an M4
	// dwarf at BP−RP 2.84 is near its red end, and gives 9.58.
	if !star.HasVMag || math.Abs(star.VMag-9.51) > 0.15 {
		t.Errorf("V = %.3f (has %v), want near 9.51", star.VMag, star.HasVMag)
	}
}

// TestGaiaDR4ReadsTheBrightStars: Vega, which DR4's gaia_source leaves out,
// is in a DR4 cone around its bright-star position, with that solution's
// parallax and no V. Wezen's gaia_source source, whose own solution has no
// parallax, takes the parallax of its bright-star solution and keeps its V.
func TestGaiaDR4ReadsTheBrightStars(t *testing.T) {
	control := requireRelease(t, DefaultEndpoint, DR4)

	prov, err := New("", WithRelease(DR4))
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	rows, err := resolve.Drain(prov.ConeSearch(ctx, resolve.ConeRequest{Center: vega, Radius: angle.Arcsec(5), Limit: 5}), 0)
	if err != nil {
		testutil.SkipOnDegradedService(t, err, control)
		t.Fatalf("ConeSearch: %v", err)
	}

	if len(rows) == 0 || rows[0].Designation != "Gaia DR4 2097893839636294656" {
		t.Fatalf("the cone around Vega holds %+v, want Vega's bright-star solution first", rows)
	}

	if v := rows[0]; v.HasVMag || math.Abs(v.Parallax.Arcseconds()*1000-130.013) > 0.001 {
		t.Errorf("Vega: parallax %.4f mas, V %.2f (has %v); want 130.013 mas and no V", v.Parallax.Arcseconds()*1000, v.VMag, v.HasVMag)
	}

	rows, err = resolve.Drain(prov.ResolveIdentifiers(ctx, []resolve.Identifier{resolve.ParseIdentifier("Gaia DR4 5611037089022251776")}), 0)
	if err != nil {
		testutil.SkipOnDegradedService(t, err, control)
		t.Fatalf("ResolveIdentifiers: %v", err)
	}

	if len(rows) != 1 {
		t.Fatalf("%d rows for Wezen, want 1: %+v", len(rows), rows)
	}

	if w := rows[0]; !w.HasVMag || math.Abs(w.Parallax.Arcseconds()*1000-1.4584) > 0.001 ||
		!slices.Contains(w.Aliases, "Gaia DR4 5611037106190188928") {
		t.Errorf("Wezen: parallax %.4f mas, V %.2f (has %v), aliases %v; want 1.4584 mas, a V, and its solution's designation",
			w.Parallax.Arcseconds()*1000, w.VMag, w.HasVMag, w.Aliases)
	}
}

// TestGaiaDR4ResolvesDR3AndDR4Designations: SIMBAD's "Gaia DR3" designation
// of Barnard's star brings back its DR4 source through ESA's cross-match,
// carrying the DR3 designation; a DR4 designation brings back its own
// source, here one whose astrometry is a binary star's orbit.
func TestGaiaDR4ResolvesDR3AndDR4Designations(t *testing.T) {
	control := requireRelease(t, DefaultEndpoint, DR4)

	prov, err := New("", WithRelease(DR4))
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	ids := []resolve.Identifier{
		resolve.ParseIdentifier("Gaia DR3 4472832130942575872"),
		resolve.ParseIdentifier("Gaia DR4 2149893094590648960"),
	}

	rows, err := resolve.Drain(prov.ResolveIdentifiers(ctx, ids), 0)
	if err != nil {
		testutil.SkipOnDegradedService(t, err, control)
		t.Fatalf("ResolveIdentifiers: %v", err)
	}

	want := map[string]struct {
		alias, model string
	}{
		"Gaia DR4 4472832822427129472": {"Gaia DR3 4472832130942575872", ""},
		"Gaia DR4 2149893094590648960": {"", "nss_two_body_orbit"},
	}

	if len(rows) != len(want) {
		t.Errorf("%d rows, want %d", len(rows), len(want))
	}

	for _, r := range rows {
		w, ok := want[r.Designation]
		if !ok {
			t.Errorf("unexpected %s", r.Designation)
			continue
		}

		if w.alias != "" && (len(r.Aliases) != 1 || r.Aliases[0] != w.alias) {
			t.Errorf("%s: aliases %v, want [%s]", r.Designation, r.Aliases, w.alias)
		}

		if r.AstrometryModel != w.model {
			t.Errorf("%s: AstrometryModel %q, want %q", r.Designation, r.AstrometryModel, w.model)
		}

		if r.AstrometricError.RA <= 0 || r.AstrometricError.PmDec <= 0 {
			t.Errorf("%s carries no errors: %+v", r.Designation, r.AstrometricError)
		}
	}
}
