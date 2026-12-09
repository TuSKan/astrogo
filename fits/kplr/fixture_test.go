package kplr_test

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// hdu is one header-data unit the target pixel and PRF fixture writers
// encode: its header cards in order, then its data.
type hdu struct {
	cards [][2]string
	data  []byte
}

// writeFITS encodes the units independently of the fits package, each header
// and its data padded to a 2880-byte block.
func writeFITS(units ...hdu) []byte {
	var b bytes.Buffer

	for _, u := range units {
		for _, kv := range u.cards {
			fmt.Fprintf(&b, "%-80s", fmt.Sprintf("%-8s= %s", kv[0], kv[1]))
		}

		fmt.Fprintf(&b, "%-80s", "END")
		b.WriteString(strings.Repeat(" ", (2880-b.Len()%2880)%2880))
		b.Write(u.data)
		b.Write(make([]byte, (2880-b.Len()%2880)%2880))
	}

	return b.Bytes()
}

// bigEndian encodes values as FITS stores them.
func bigEndian(tb testing.TB, values ...any) []byte {
	tb.Helper()

	var b bytes.Buffer

	for _, v := range values {
		if err := binary.Write(&b, binary.BigEndian, v); err != nil {
			tb.Fatal(err)
		}
	}

	return b.Bytes()
}

// imageData is an image's pixels, value(i) for pixel i in storage order, as
// many as its NAXISn cards declare and of the type its BITPIX names: 32 or
// -32.
func imageData(tb testing.TB, cards [][2]string, value func(i int) float64) []byte {
	tb.Helper()

	naxis, _ := strconv.Atoi(cardValue(cards, "NAXIS"))
	n := min(naxis, 1)

	for k := 1; k <= naxis; k++ {
		extent, _ := strconv.Atoi(cardValue(cards, "NAXIS"+strconv.Itoa(k)))
		n *= extent
	}

	values := make([]any, n)

	for i := range values {
		switch cardValue(cards, "BITPIX") {
		case "32":
			values[i] = int32(value(i))
		case "-32":
			values[i] = float32(value(i))
		default:
			tb.Fatalf("BITPIX %s", cardValue(cards, "BITPIX"))
		}
	}

	return bigEndian(tb, values...)
}

func cardValue(cards [][2]string, key string) string {
	if i := slices.IndexFunc(cards, func(c [2]string) bool { return c[0] == key }); i >= 0 {
		return cards[i][1]
	}

	return ""
}

// setCard returns the cards with key's value replaced, the card appended if
// there is none, or the card removed for an empty value.
func setCard(cards [][2]string, key, value string) [][2]string {
	out := slices.Clone(cards)
	i := slices.IndexFunc(out, func(c [2]string) bool { return c[0] == key })

	switch {
	case i < 0 && value != "":
		return append(out, [2]string{key, value})
	case i >= 0 && value == "":
		return slices.Delete(out, i, i+1)
	case i >= 0:
		out[i][1] = value
	}

	return out
}

// identical reports whether two sets of images hold the same values, NaN
// matching NaN.
func identical(a, b [][]float64) bool {
	return slices.EqualFunc(a, b, same)
}

// finiteOrNaN is v, or NaN where missing marks it missing.
func finiteOrNaN(v float64, missing bool) float64 {
	if missing {
		return math.NaN()
	}

	return v
}
