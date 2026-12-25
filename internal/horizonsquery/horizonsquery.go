// Package horizonsquery writes the values of a request to JPL Horizons.
package horizonsquery

import "strings"

// Quote returns s as Horizons reads a quoted value: between apostrophes, with
// each apostrophe inside it doubled.
//
//	'Barnard's Star'   searches for "Barnard", and lists the comets of that name
//	'Barnard''s Star'  searches for "Barnard's Star"
//
// Horizons ends a value at the first single apostrophe and says nothing of the
// rest. Its manual does not mention the doubled form, which was tried live on
// 2026-12-25. A backslash before the apostrophe does not do it. Double quotes
// around the value do, but the manual asks for apostrophes.
func Quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}
