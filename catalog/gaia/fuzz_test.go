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
