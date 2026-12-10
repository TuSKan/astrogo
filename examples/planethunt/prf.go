package main

import (
	"fmt"
	"path/filepath"

	"github.com/TuSKan/astrogo/fits/kplr"
)

// prfName is the file in which the Kepler Science Office released the pixel
// response function of a module's output in 2011.
func prfName(module, output int) string {
	return fmt.Sprintf("kplr%02d.%d_2011265_prf.fits", module, output)
}

// readPRF reads a PRF file from dir, gzipped or not.
func readPRF(dir, name string) (*kplr.PRF, error) {
	file, _, err := readFITS(filepath.Join(dir, name))
	if err != nil {
		return nil, err
	}

	p, err := kplr.ReadPRF(file)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}

	return p, nil
}

// prfLibrary reads the PRF files in a directory, each once.
type prfLibrary struct {
	dir   string
	files map[string]*kplr.PRF
}

func newPRFLibrary(dir string) *prfLibrary {
	return &prfLibrary{dir: dir, files: map[string]*kplr.PRF{}}
}

// forStamp is the PRF for a target pixel file's stamp, blended by fits/kplr
// from the file of its module and output, and that file's name.
func (l *prfLibrary) forStamp(tp targetPixels) (*kplr.StampPRF, string, error) {
	name := prfName(tp.Module, tp.Output)

	p, ok := l.files[name]
	if !ok {
		var err error
		if p, err = readPRF(l.dir, name); err != nil {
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
