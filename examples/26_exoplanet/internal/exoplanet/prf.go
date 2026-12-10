package exoplanet

import (
	"context"
	"fmt"

	"github.com/TuSKan/astrogo/fits/kplr"
	"github.com/TuSKan/astrogo/remote"
)

// prfName is the file in which the Kepler Science Office released the pixel
// response function of a module's output in 2011.
func prfName(module, output int) string {
	return fmt.Sprintf("kplr%02d.%d_2011265_prf.fits", module, output)
}

// readPRF fetches and reads a PRF file.
func readPRF(ctx context.Context, name string) (*kplr.PRF, error) {
	file, _, err := fetchFITS(ctx, remote.KeplerPRF, name)
	if err != nil {
		return nil, err
	}

	p, err := kplr.ReadPRF(file)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}

	return p, nil
}

// prfLibrary reads each PRF file once.
type prfLibrary struct {
	files map[string]*kplr.PRF
}

func newPRFLibrary() *prfLibrary {
	return &prfLibrary{files: map[string]*kplr.PRF{}}
}

// forStamp is the PRF for a target pixel file's stamp, blended by fits/kplr
// from the file of its module and output, and that file's name.
func (l *prfLibrary) forStamp(ctx context.Context, tp targetPixels) (*kplr.StampPRF, string, error) {
	name := prfName(tp.Module, tp.Output)

	p, ok := l.files[name]
	if !ok {
		var err error
		if p, err = readPRF(ctx, name); err != nil {
			return nil, name, err
		}

		l.files[name] = p
	}

	s, err := p.ForStamp(tp.product)
	if err != nil {
		return nil, name, fmt.Errorf("%s: %w", name, err)
	}

	return s, name, nil
}
