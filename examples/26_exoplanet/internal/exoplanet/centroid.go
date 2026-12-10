package exoplanet

import "github.com/TuSKan/astrogo/timeseries/pixel"

// centroidSource is one source the centroid test is checked against: where
// it falls on the stamp, 0-based column and row, and the shift a dip on it
// would give, with that shift's χ² against the measured one.
type centroidSource struct {
	Name             string
	Pixel, Predicted [2]float64
	Chi2             float64
}

// centroidShift is one quarter's flux-weighted centroid test, as
// timeseries/pixel measures it, with each source named.
type centroidShift struct {
	pixel.CentroidShift

	Sources []centroidSource
}

func reportCentroid(c pixel.CentroidShift, sources []sourcePixel) *centroidShift {
	r := &centroidShift{CentroidShift: c}

	for i, s := range sources {
		r.Sources = append(r.Sources, centroidSource{Name: s.Designation, Pixel: s.Pixel, Predicted: c.Sources[i].Predicted, Chi2: c.Sources[i].Chi2})
	}

	return r
}
