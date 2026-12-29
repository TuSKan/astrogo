package horizonsquery

import "testing"

func TestQuote(t *testing.T) {
	t.Parallel()

	for _, c := range []struct{ value, want string }{
		{"Mars", "'Mars'"},
		{"DES=20000004;", "'DES=20000004;'"},
		{"Barnard's Star", "'Barnard''s Star'"},
		{"Kastel'", "'Kastel'''"},
		{"'", "''''"},
		{"", "''"},
	} {
		if got := Quote(c.value); got != c.want {
			t.Errorf("Quote(%q) = %s, want %s", c.value, got, c.want)
		}
	}
}
