package main

import "github.com/TuSKan/astrogo/timeseries/pixel"

// prfFit is a source's PRF, with a constant, fitted to a quarter's
// difference image: the PRF's amplitude, which is the source's dip in
// e⁻/s summed over the whole PRF, its error, and the fit's χ².
type prfFit struct {
	Amplitude, AmplitudeError, Chi2 float64
}

// prfSource is a neighbor's fit at its place on the stamp, corrected by the
// quarter's offset. It is absent where its PRF reaches no valid pixel.
type prfSource struct {
	Designation string
	Fit         *prfFit `json:",omitempty"`
}

// prfFree is the PRF fitted with its place free: Center on the stamp, 0-based
// column and row, FromStar its offset from the star's corrected place, and
// the fit there.
type prfFree struct {
	Center, FromStar [2]float64
	Fit              prfFit
}

// prfQuarter is a quarter's PRF fit, as timeseries/pixel fits it, from File.
// Offset corrects the stamp's WCS, in columns and rows: it moves the star,
// and the target where it is another source, to best fit the stamp's median
// image.
type prfQuarter struct {
	File    string
	Offset  [2]float64
	Sources []prfSource
	Free    *prfFree `json:",omitempty"`
}

// reportPRF is a quarter's PRF fit from file, each source named, and the free
// fit's place measured from the star's corrected place.
func reportPRF(f pixel.PRFFit, file string, sources []sourcePixel, star int) *prfQuarter {
	q := &prfQuarter{File: file, Offset: f.Offset, Sources: make([]prfSource, len(sources))}

	for i, s := range sources {
		q.Sources[i].Designation = s.Designation

		if fit := f.Sources[i]; fit != nil {
			q.Sources[i].Fit = &prfFit{Amplitude: fit.Amplitude, AmplitudeError: fit.AmplitudeSigma, Chi2: fit.Chi2}
		}
	}

	if fit := f.Free; fit != nil {
		start := [2]float64{sources[star].Pixel[0] + f.Offset[0], sources[star].Pixel[1] + f.Offset[1]}
		q.Free = &prfFree{Center: fit.Center, FromStar: [2]float64{fit.Center[0] - start[0], fit.Center[1] - start[1]},
			Fit: prfFit{Amplitude: fit.Amplitude, AmplitudeError: fit.AmplitudeSigma, Chi2: fit.Chi2}}
	}

	return q
}
