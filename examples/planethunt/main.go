// Command planethunt searches a cached SPOC light curve with astrogo.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/TuSKan/astrogo/catalog/gaia"
)

var errUsage = errors.New("usage: planethunt tess FILE.fits | planethunt timing CONFIG.json FILE.fits | planethunt kepler FILE.fits [REPORTED_PERIOD_DAYS] | planethunt holdout FILE.fits [PERIOD_DAYS MID_BTJD DURATION_HOURS] | planethunt vet FILE.fits PERIOD_DAYS MID_BTJD DURATION_HOURS | planethunt localize [-prf DIR] FILE.fits PERIOD_DAYS MID_BTJD DURATION_HOURS TPF.fits [TPF.fits ...]")

type report struct {
	Product product
	Search  settings
	Ranked  []peak
}

func run(path string) (report, error) {
	p, err := readProduct(path)
	if err != nil {
		return report{}, err
	}

	// A discovery search knows no ephemeris, so it masks nothing.
	if err := p.detrend(nil); err != nil {
		return report{}, err
	}

	cfg, ranked, err := search(p.Accepted)
	if err != nil {
		return report{}, err
	}

	labelAliases(ranked, cfg.SpanDays)

	return report{p, cfg, ranked}, nil
}

func main() {
	if err := command(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// localize parses the localize command's arguments: -prf names the
// directory holding the Kepler PRF files, kplrMM.O_2011265_prf.fits, and
// without it the PRF is not fitted.
func localize(args []string) error {
	flags := flag.NewFlagSet("localize", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	dir := flags.String("prf", "", "")

	if err := flags.Parse(args); err != nil || flags.NArg() < 5 {
		return errUsage
	}

	args = flags.Args()

	e, err := parseEphemeris(args[1:4])
	if err != nil {
		return err
	}

	var prf *prfLibrary
	if *dir != "" {
		prf = newPRFLibrary(*dir)
	}

	provider, err := gaia.New(gaia.DefaultEndpoint)
	if err != nil {
		return fmt.Errorf("gaia: %w", err)
	}

	return localizeCommand(context.Background(), provider, prf, args[0], e, args[4:], os.Stdout)
}

func command(args []string) error {
	if len(args) == 3 && args[0] == "timing" {
		return timingCommand(args[1], args[2], os.Stdout)
	}

	if (len(args) == 2 || len(args) == 3) && args[0] == "kepler" {
		reported := ""
		if len(args) == 3 {
			reported = args[2]
		}

		return keplerCommand(args[1], reported, os.Stdout)
	}

	if (len(args) == 2 || len(args) == 5) && args[0] == "holdout" {
		var given *ephemeris

		if len(args) == 5 {
			e, err := parseEphemeris(args[2:])
			if err != nil {
				return err
			}

			given = &e
		}

		return holdoutCommand(args[1], given, os.Stdout)
	}

	if len(args) == 5 && args[0] == "vet" {
		e, err := parseEphemeris(args[2:])
		if err != nil {
			return err
		}

		return vetCommand(args[1], e, os.Stdout)
	}

	if len(args) > 0 && args[0] == "localize" {
		return localize(args[1:])
	}

	if len(args) != 2 || args[0] != "tess" {
		return errUsage
	}

	r, err := run(args[1])
	if err != nil {
		return err
	}

	if err := json.NewEncoder(os.Stdout).Encode(r); err != nil {
		return fmt.Errorf("write discovery report: %w", err)
	}

	return nil
}
