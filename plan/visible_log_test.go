package plan

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/TuSKan/astrogo/logging"
)

// TestASearchLogsOneLine: a warning when something could not be evaluated, and
// otherwise progress, which the default logger drops. Not parallel: the logger
// is the process's.
func TestASearchLogsOneLine(t *testing.T) {
	defer logging.Set(nil)

	site := runSkySite(t)

	failed := new(skips)
	failed.add("candidate", "Vega", errLost)

	for name, c := range map[string]struct {
		dropped *skips
		want    []string
	}{
		"nothing left out": {new(skips), []string{"level=INFO", "candidates=3", "visible=2", "unverified=1", "skipped=0"}},
		"one left out":     {failed, []string{"level=WARN", "skipped=1", errLost.Error()}},
	} {
		var buf bytes.Buffer

		logging.Set(slog.New(slog.NewTextHandler(&buf, nil)))

		results := []VisibleObject{{Windows: []VisibleWindow{{Unverified: true}}}, {Windows: []VisibleWindow{{}}}}
		logSearch(t.Context(), site, 0, 3, results, c.dropped)

		line := buf.String()
		if strings.Count(line, "\n") != 1 {
			t.Errorf("%s: %d lines, want one: %s", name, strings.Count(line, "\n"), line)
		}

		for _, want := range c.want {
			if !strings.Contains(line, want) {
				t.Errorf("%s: %q is not in %s", name, want, line)
			}
		}
	}
}
