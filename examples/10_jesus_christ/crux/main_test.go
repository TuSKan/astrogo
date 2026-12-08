package main

import "testing"

// TestIndent: every line but an empty one gains the prefix, and a final
// newline is dropped.
func TestIndent(t *testing.T) {
	for _, tt := range []struct{ s, want string }{
		{"", ""},
		{"a", "  a"},
		{"a\n\nb", "  a\n\n  b"},
		{"a\nb\n", "  a\n  b"},
	} {
		if got := indent(tt.s, "  "); got != tt.want {
			t.Errorf("indent(%q) = %q, want %q", tt.s, got, tt.want)
		}
	}
}
