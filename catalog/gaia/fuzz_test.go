package gaia

import (
	"strings"
	"testing"
)

// FuzzParseResult holds the Gaia result reader to never panicking or hanging
// on whatever the archive answers (#746). It sniffs CSV from VOTable by the
// first non-blank byte, then reads rows by column name either way — and a
// VOTable row may be shorter than its fields. Each input is read as both
// releases, since DR4's rows carry columns of their own: a reference epoch,
// an astrometry origin, an RP magnitude and a DR3 cross-match pair.
func FuzzParseResult(f *testing.F) {
	f.Add("source_id,ra,dec\n4472832130942575872,269.4485025254,4.7394200511\n")
	f.Add("  \nsource_id,ra,dec\n1,,\n")
	f.Add(`<?xml version="1.0"?><VOTABLE><RESOURCE><TABLE>` +
		`<FIELD name="source_id"/><FIELD name="ra"/><FIELD name="dec"/>` +
		`<DATA><TABLEDATA><TR><TD>1</TD><TD>10.5</TD></TR></TABLEDATA></DATA>` +
		`</TABLE></RESOURCE></VOTABLE>`)
	f.Add("source_id,ref_epoch,ra,dec,astrometry_origin,phot_rp_mean_mag,bp_rp,dr3_source_id,dr3_probable_match\n" +
		"2149893094590648960,2017.5,284.1,57.6,nss_two_body_orbit,11.4,1.2,2149893094590648960,1\n" +
		"1,1e308,10,20,,,,x,true\n")
	f.Add("")

	f.Fuzz(func(_ *testing.T, s string) {
		for _, r := range []Release{DR3, DR4} {
			_, _, _ = parseResult(strings.NewReader(s), r)
		}
	})
}

// FuzzEclipsingBinaries holds the eclipsing-binary reader to never panicking
// on whatever an archive answers: rows shorter than the header, numbers that
// do not parse or are not finite, a frequency of zero, phases without a
// reference time.
func FuzzEclipsingBinaries(f *testing.F) {
	f.Add("source_id,ra,dec,frequency,reference_time,derived_primary_ecl_phase,derived_secondary_ecl_duration\n" +
		"6535499147021417344,353.47,-42.05,2.59,2148.77,0.737,0.4\n" +
		"1,10,20,0,,NaN,1e308\n" +
		"2,10\n")
	f.Add(`<?xml version="1.0"?><VOTABLE><RESOURCE><TABLE>` +
		`<FIELD name="source_id"/><FIELD name="ra"/><FIELD name="dec"/><FIELD name="frequency"/>` +
		`<DATA><TABLEDATA><TR><TD>1</TD><TD>10.5</TD><TD>-5</TD><TD>-Inf</TD></TR></TABLEDATA></DATA>` +
		`</TABLE></RESOURCE></VOTABLE>`)
	f.Add("")

	f.Fuzz(func(_ *testing.T, s string) {
		t, err := readTable(strings.NewReader(s))
		if err != nil {
			return
		}

		for _, r := range []Release{DR3, DR4} {
			_ = binaries(t, r)
		}
	})
}

// FuzzParseEpochAstrometry holds the DR4 epoch-astrometry reader to never
// panicking or hanging on whatever ESA's DataLink service answers: a product
// whose rows are shorter than its fields, whose arrays differ in length from
// one field to the next, or whose PARAMs are missing or not numbers.
func FuzzParseEpochAstrometry(f *testing.F) {
	f.Add(minimalEpochProduct)
	f.Add(strings.Replace(minimalEpochProduct, "<TD>1</TD><TD>0.5</TD>", "<TD>1</TD>", 1))
	f.Add(strings.Replace(minimalEpochProduct, "<TD>1000000000 2000000001</TD>", "<TD>-9223372036854775808</TD>", 1))
	f.Add(strings.Replace(minimalEpochProduct, `value="-20"`, `value="x"`, 1))
	f.Add(`<VOTABLE><RESOURCE><TABLE><PARAM name="release" value="Gaia DR4"/></TABLE></RESOURCE></VOTABLE>`)
	f.Add("")

	f.Fuzz(func(_ *testing.T, s string) {
		_, _ = parseEpochAstrometry(strings.NewReader(s))
	})
}
