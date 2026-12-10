// Command planethunt walks one Kepler Bonus Background light curve through
// astrogo's time-series packages, as Planethunt checks KIC 5689121: it
// searches part of the light curve for a periodic dip, freezes the best
// ephemeris, measures the quarters it held out, vets the transit, and, given
// the target pixel files, asks which Gaia source the dip is on. It prints a
// plain-text summary.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/TuSKan/astrogo/catalog/gaia"
)

var errUsage = errors.New("usage: planethunt [-ephemeris PERIOD_DAYS,MID_BTJD,DURATION_HOURS] [-prf DIR] KBONUS.fits [TPF.fits ...]")

func main() {
	if err := command(context.Background(), os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// command parses the arguments, walks the light curve and writes the
// summary to out. -ephemeris freezes a given ephemeris instead of searching
// for one. -prf names the directory holding the Kepler PRF files,
// kplrMM.O_2011265_prf.fits, to fit to the difference images; it needs
// target pixel files, and the target pixel files need the Gaia archive.
func command(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("planethunt", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	given := flags.String("ephemeris", "", "")
	dir := flags.String("prf", "", "")

	if err := flags.Parse(args); err != nil || flags.NArg() < 1 {
		return errUsage
	}

	o := options{path: flags.Arg(0), tpfs: flags.Args()[1:]}

	if *given != "" {
		e, err := parseEphemeris(*given)
		if err != nil {
			return err
		}

		o.given = &e
	}

	if *dir != "" {
		if len(o.tpfs) == 0 {
			return fmt.Errorf("%w: -prf needs target pixel files", errUsage)
		}

		o.prf = newPRFLibrary(*dir)
	}

	if len(o.tpfs) > 0 {
		provider, err := gaia.New(gaia.DefaultEndpoint)
		if err != nil {
			return fmt.Errorf("gaia: %w", err)
		}

		o.gaia = provider
	}

	w, err := walk(ctx, o)
	if err != nil {
		return err
	}

	return w.write(out)
}
