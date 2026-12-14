package web

import (
	"os"
	"regexp"
	"testing"
)

// TestNoFixedTypeConsumption: Verbrauchsabfragen rechnen zeilenweise mit qty_before − qty_after
// (stock_consumption.go) und kennen keine feste Arten-Liste wie CASE WHEN type IN ('in','unreserve').
func TestNoFixedTypeConsumption(t *testing.T) {
	bad := regexp.MustCompile(`(?s)CASE\s+WHEN\s+\w*\.?type(::text)?\s+IN\s*\(\s*'in'\s*,\s*'unreserve'|THEN\s+-\s*\w*\.?qty\s+ELSE\s+\w*\.?qty\s+END|WHEN\s+\w*\.?type\s*=\s*'out'\s+THEN\s+\w*\.?qty\s+ELSE\s+-\w*\.?qty`)
	for _, f := range []string{
		"parts.go", "maintenance_protocol.go", "record_links.go", "infra_history.go",
		"copilot_suggest.go", "stock_movements_list.go",
		"../modules/faults/actions.go", "../modules/tickets/resolve.go",
		"../modules/tasks/resolve.go", "../modules/maintenance/repo_tasks.go",
	} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if loc := bad.FindIndex(b); loc != nil {
			t.Errorf("%s: feste Arten-Liste in einer Verbrauchsabfrage bei Byte %d – stock_consumption.go nutzen", f, loc[0])
		}
	}
}
