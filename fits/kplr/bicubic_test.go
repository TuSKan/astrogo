package kplr

import (
	"errors"
	"math"
	"slices"
	"testing"
)

// TestBicubicReproducesBicubics: an interpolating spline with FITPACK's
// knots holds every cubic polynomial, so on a grid of a bicubic it is that
// bicubic everywhere on the grid, between the knots and on them.
func TestBicubicReproducesBicubics(t *testing.T) {
	rows := []float64{0, .3, 1.1, 1.5, 2.6, 3, 4.2}
	cols := []float64{-2, -1.2, -.1, .4, 1.9}
	p := func(u, v float64) float64 {
		return (1 + 2*u - .5*u*u + .25*u*u*u) * (3 - v + .7*v*v - .1*v*v*v)
	}

	values := make([]float64, 0, len(rows)*len(cols))
	for _, u := range rows {
		for _, v := range cols {
			values = append(values, p(u, v))
		}
	}

	s, err := newBicubic(rows, cols, values)
	if err != nil {
		t.Fatal(err)
	}

	for u := 0.0; u <= 4.2; u += .07 {
		for v := -2.0; v <= 1.9; v += .13 {
			if got, want := s.at(u, v), p(u, v); math.Abs(got-want) > 1e-12*max(1, math.Abs(want)) {
				t.Errorf("at %.2f, %.2f: %.15g, want %.15g", u, v, got, want)
			}
		}
	}

	for _, u := range rows {
		for _, v := range cols {
			if got, want := s.at(u, v), p(u, v); math.Abs(got-want) > 1e-12*max(1, math.Abs(want)) {
				t.Errorf("at grid point %g, %g: %.15g, want %.15g", u, v, got, want)
			}
		}
	}
}

// TestBicubicMatchesFITPACK: on a surface no cubic holds, the spline is
// SciPy's RectBivariateSpline, FITPACK's regrid with smoothing 0, which
// SciPy 1.17.0 gave as below, three of the points held to the grid's edge.
// Another choice of end conditions would interpolate the same values and
// differ between them.
func TestBicubicMatchesFITPACK(t *testing.T) {
	rows := []float64{0, .3, 1.1, 1.5, 2.6, 3, 4.2}
	cols := []float64{-2, -1.2, -.1, .4, 1.9}

	values := make([]float64, 0, len(rows)*len(cols))
	for _, u := range rows {
		for _, v := range cols {
			values = append(values, math.Exp(-((u-1.3)*(u-1.3)+(v+.2)*(v+.2)))+.1*u*v)
		}
	}

	s, err := newBicubic(rows, cols, values)
	if err != nil {
		t.Fatal(err)
	}

	if want := []float64{0, 0, 0, 0, 1.1, 1.5, 2.6, 4.2, 4.2, 4.2, 4.2}; !slices.Equal(s.rows.t, want) {
		t.Errorf("row knots %v, want FITPACK's %v", s.rows.t, want)
	}

	for _, tc := range []struct{ u, v, want float64 }{
		{.7, -.5, 0.6040359767176949},
		{2.9, 1, 0.29854555045163145},
		{4, -1.9, -0.7589868970920494},
		{1.5, -.1, 0.936229424500714},
		{.15, 1.5, -0.018501975513400926},
		{-1, 0, 0.17786533947165492},
		{5, 3, 0.7980027061056124},
		{2, -3, -0.3748698521606571},
	} {
		if got := s.at(tc.u, tc.v); math.Abs(got-tc.want) > 1e-14 {
			t.Errorf("at %g, %g: %.17g, want FITPACK's %.17g", tc.u, tc.v, got, tc.want)
		}
	}
}

func TestBicubicRefusals(t *testing.T) {
	grid := []float64{0, 1, 2, 3}
	sixteen := make([]float64, 16)

	for _, tc := range []struct {
		name             string
		rows, cols, vals []float64
	}{
		{"three points", []float64{0, 1, 2}, grid, make([]float64, 12)},
		{"a repeated point", []float64{0, 1, 1, 3}, grid, sixteen},
		{"a decreasing grid", grid, []float64{3, 2, 1, 0}, sixteen},
		{"a NaN grid point", []float64{0, 1, math.NaN(), 3}, grid, sixteen},
		{"points so close a B-spline underflows", []float64{0, 1e-200, 2e-200, 1}, grid, sixteen},
		{"too few values", grid, grid, make([]float64, 15)},
		{"an infinite value", grid, grid, append(make([]float64, 15), math.Inf(1))},
	} {
		_, err := newBicubic(tc.rows, tc.cols, tc.vals)
		if !errors.Is(err, ErrInvalidProduct) {
			t.Errorf("%s: %v, want ErrInvalidProduct", tc.name, err)
		}

		t.Logf("%s: %v", tc.name, err)
	}

	b := newBand(2, 1, 1)
	*b.at(0, 1), *b.at(1, 0), *b.at(1, 1) = 1, 1, 1

	if b.factor() {
		t.Error("a zero pivot was factored")
	}
}
