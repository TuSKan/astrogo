package main

import (
	"bytes"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestCommand walks the holdout fixture, four quarters with a 1% dip every
// 3.3 days, searching the first two, then again at the ephemeris the first
// run printed. The second run freezes exactly that ephemeris, searches
// nothing, and measures and vets as the first did.
func TestCommand(t *testing.T) {
	path := writeKBONUS(t, kbonusPrimary(), "BJD - 2454833", holdoutTables()...)

	var searched bytes.Buffer
	if err := command(t.Context(), []string{path}, &searched); err != nil {
		t.Fatal(err)
	}

	s := searched.String()
	for _, want := range []string{
		"KIC 5689121, Gaia DR3 2103792461826460288, in the pixels of KIC 5689116\n",
		"Held out before any search, the last max(2, ⌈N/4⌉): 3-4\n",
		"Searching the PSF photometry of quarters 1-2:",
		"Searching the aperture photometry of quarters 1-2:",
		"Frozen ephemeris, the PSF search's highest-ranked peak: 3.3",
		"Held-out quarters 3-4, measured at the frozen ephemeris:\n  PSF       5 events,",
		"Vetted at the frozen ephemeris over the usable quarters:\n",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("summary lacks %q:\n%s", want, s)
		}
	}

	if strings.Contains(s, " \n") {
		t.Errorf("summary has trailing blanks:\n%s", s)
	}

	_, after, ok := strings.Cut(s, "  -ephemeris ")
	given, _, _ := strings.Cut(after, "\n")

	e, err := parseEphemeris(given)
	if !ok || err != nil || math.Abs(e.PeriodDays-3.3) > .01 {
		t.Fatalf("printed ephemeris %q: %+v, %v", given, e, err)
	}

	w, err := walk(t.Context(), options{path: path, given: &e})
	if err != nil {
		t.Fatal(err)
	}

	if w.Frozen != e || len(w.Discovery) != 0 {
		t.Errorf("froze %+v after %d searches, want %+v exactly and no search", w.Frozen, len(w.Discovery), e)
	}

	var again bytes.Buffer
	if err := w.write(&again); err != nil {
		t.Fatal(err)
	}

	// From the frozen ephemeris on, the summaries agree but for its source.
	_, first, _ := strings.Cut(s, "  -ephemeris ")
	_, second, _ := strings.Cut(again.String(), "  -ephemeris ")

	if first != second || strings.Contains(again.String(), "Searching") || !strings.Contains(again.String(), "Frozen ephemeris, as given: ") {
		t.Errorf("at the printed ephemeris:\n%s\nwant from the ephemeris on:\n%s", again.String(), s)
	}
}

func TestCommandUsage(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.fits")

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"no product", nil, ""},
		{"-ephemeris without a value", []string{"-ephemeris"}, ""},
		{"an unknown flag", []string{"-psf", "dir", "a.fits"}, ""},
		{"an unparsable midpoint", []string{"-ephemeris", "3.3,x,3", "a.fits"}, `ephemeris value "x"`},
		{"two ephemeris values", []string{"-ephemeris", "3.3,201", "a.fits"}, "PERIOD_DAYS,MID_BTJD,DURATION_HOURS"},
		{"a duration over 0.23 of the period", []string{"-ephemeris", "3.3,201,24", "a.fits"}, "0.23 of the period"},
		{"-prf without target pixel files", []string{"-prf", t.TempDir(), "a.fits"}, "-prf needs target pixel files"},
	} {
		if err := command(t.Context(), tc.args, &bytes.Buffer{}); !errors.Is(err, errUsage) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want a usage error containing %q", tc.name, err, tc.want)
		}
	}

	if err := command(t.Context(), []string{missing}, &bytes.Buffer{}); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing product: %v", err)
	}

	if err := command(t.Context(), []string{"-prf", t.TempDir(), missing, missing}, &bytes.Buffer{}); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing product with target pixel files and a PRF: %v", err)
	}

	// Two quarters too short for the 300-row screen leave nothing to hold
	// out.
	if err := command(t.Context(), []string{writeKBONUS(t, kbonusPrimary(), "BJD - 2454833", kbonusFixture()...)}, &bytes.Buffer{}); !errors.Is(err, errCoverage) {
		t.Errorf("no usable quarter: %v, want a coverage error", err)
	}
}
