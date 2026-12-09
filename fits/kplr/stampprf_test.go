package kplr_test

import (
	"errors"
	"math"
	"testing"

	"github.com/TuSKan/astrogo/fits/kplr"
	"github.com/TuSKan/astrogo/timeseries/pixel"
)

// A StampPRF is the PRF timeseries/pixel fits.
var _ pixel.PRF = (*kplr.StampPRF)(nil)

// skewedPRF is module 3's output 2 with its five images on a grid of 41 rows
// 0.25 pixel apart by 51 columns 0.2 apart, reaching 5 pixels each way. Image
// k is a Gaussian of width 0.6 + 0.1k pixel moved 0.1k pixel along the
// columns and 0.05k along the rows, so that no two images look alike and
// neither axis is symmetric.
func skewedPRF() *kplr.PRF {
	p := &kplr.PRF{Module: 3, Output: 2, Channel: 6, Rows: 41, Columns: 51, ColumnStep: .2, RowStep: .25}

	for k, at := range prfPlaces() {
		img := kplr.PRFImage{Column: at[0], Row: at[1], Values: make([]float64, 41*51)}
		s := .6 + .1*float64(k)

		for i := range 41 {
			for j := range 51 {
				u, v := (float64(i)-20)*.25-.05*float64(k), (float64(j)-25)*.2-.1*float64(k)
				img.Values[i*51+j] = math.Exp(-(u*u + v*v) / (2 * s * s))
			}
		}

		p.Images = append(p.Images, img)
	}

	return p
}

// stampOn is a stamp of the given size whose first pixel is at the given CCD
// column and row of module 3's output 2.
func stampOn(column, row, columns, rows int) *kplr.TargetPixels {
	return &kplr.TargetPixels{Module: 3, Output: 2, Channel: 6, CCDColumn: column, CCDRow: row, Columns: columns, Rows: rows}
}

// TestForStampBlendsTheImages: the PRF for a stamp is the five images, each
// over its distance from the stamp's center, at least 10⁻⁶ pixel, scaled to
// integrate to 1, and a source's template at whole pixels from it is that
// blend at the grid points there, rows along RowStep and columns along
// ColumnStep.
func TestForStampBlendsTheImages(t *testing.T) {
	p := skewedPRF()

	for _, tc := range []struct {
		name      string
		ccd, size [2]int
		fifth     [2]float64
	}{
		{"a stamp near the first corner", [2]int{257, 340}, [2]int{5, 4}, prfPlaces()[4]},
		{"a stamp near the fifth image", [2]int{546, 509}, [2]int{7, 5}, prfPlaces()[4]},
		{"a stamp centered on the fifth image", [2]int{546, 509}, [2]int{7, 5}, [2]float64{549.5, 511.5}},
	} {
		p.Images[4].Column, p.Images[4].Row = tc.fifth[0], tc.fifth[1]

		s, err := p.ForStamp(stampOn(tc.ccd[0], tc.ccd[1], tc.size[0], tc.size[1]))
		if err != nil {
			t.Fatal(err)
		}

		column, row := float64(tc.ccd[0])+float64(tc.size[0])/2, float64(tc.ccd[1])+float64(tc.size[1])/2
		blend := make([]float64, 41*51)

		var total float64

		for _, img := range p.Images {
			w := 1 / max(math.Hypot(column-img.Column, row-img.Row), 1e-6)
			for i, v := range img.Values {
				blend[i] += w * v
			}
		}

		for _, v := range blend {
			total += v * .2 * .25
		}

		template := s.Template([2]float64{2, 1})
		if len(template) != tc.size[0]*tc.size[1] {
			t.Fatalf("%s: %d values for %d pixels", tc.name, len(template), tc.size[0]*tc.size[1])
		}

		for r := range tc.size[1] {
			for col := range tc.size[0] {
				want := blend[(20+4*(r-1))*51+25+5*(col-2)] / total
				if got := template[r*tc.size[0]+col]; math.Abs(got-want) > 1e-12*want {
					t.Errorf("%s: pixel %d, %d is %.15g, want %.15g", tc.name, r, col, got, want)
				}
			}
		}
	}
}

// TestStampPRFExtent: the extent is the images' grid, columns first, and
// beyond it a pixel's value is the one at the grid's edge.
func TestStampPRFExtent(t *testing.T) {
	p := skewedPRF()
	p.RowStep = .2

	s, err := p.ForStamp(stampOn(257, 340, 7, 5))
	if err != nil {
		t.Fatal(err)
	}

	if lo, hi := s.Extent(); lo != [2]float64{-5, -4} || hi != [2]float64{5, 4} {
		t.Errorf("extent %v to %v, want ±5 columns and ±4 rows", lo, hi)
	}

	// A source 8 columns before the stamp lies 8 to 14 columns from its
	// pixels, each held to the edge 5 columns away.
	beyond := s.Template([2]float64{-8, 1.3})

	for c := range 7 {
		edge := s.Template([2]float64{float64(c) - 5, 1.3})
		for r := range 5 {
			if beyond[r*7+c] != edge[r*7+c] {
				t.Errorf("pixel %d, %d beyond the grid: %v, want the edge's %v", r, c, beyond[r*7+c], edge[r*7+c])
			}
		}
	}
}

// TestForStampRefuses: each case is refused for its own reason, logged here.
func TestForStampRefuses(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*kplr.PRF, *kplr.TargetPixels)
	}{
		{"a stamp of no rows", func(_ *kplr.PRF, tp *kplr.TargetPixels) { tp.Rows = 0 }},
		{"another module", func(p *kplr.PRF, _ *kplr.TargetPixels) { p.Module = 4 }},
		{"another output", func(_ *kplr.PRF, tp *kplr.TargetPixels) { tp.Output = 3 }},
		{"another channel", func(p *kplr.PRF, _ *kplr.TargetPixels) { p.Channel = 7 }},
		{"a zero column step", func(p *kplr.PRF, _ *kplr.TargetPixels) { p.ColumnStep = 0 }},
		{"a NaN row step", func(p *kplr.PRF, _ *kplr.TargetPixels) { p.RowStep = math.NaN() }},
		{"an infinite row step", func(p *kplr.PRF, _ *kplr.TargetPixels) { p.RowStep = math.Inf(1) }},
		{"a short image", func(p *kplr.PRF, _ *kplr.TargetPixels) { p.Images[2].Values = p.Images[2].Values[1:] }},
		{"an image at a NaN column", func(p *kplr.PRF, _ *kplr.TargetPixels) { p.Images[3].Column = math.NaN() }},
		{"a NaN sample", func(p *kplr.PRF, _ *kplr.TargetPixels) { p.Images[1].Values[7] = math.NaN() }},
		{"images of zeros", func(p *kplr.PRF, _ *kplr.TargetPixels) {
			for k := range p.Images {
				p.Images[k].Values = make([]float64, len(p.Images[k].Values))
			}
		}},
		{"three rows", func(p *kplr.PRF, _ *kplr.TargetPixels) {
			p.Rows = 3
			for k := range p.Images {
				p.Images[k].Values = p.Images[k].Values[:3*51]
			}
		}},
	} {
		p, tp := skewedPRF(), stampOn(257, 340, 7, 5)
		tc.change(p, tp)

		_, err := p.ForStamp(tp)
		if !errors.Is(err, kplr.ErrInvalidProduct) {
			t.Errorf("%s: %v, want ErrInvalidProduct", tc.name, err)
		}

		t.Logf("%s: %v", tc.name, err)
	}
}
