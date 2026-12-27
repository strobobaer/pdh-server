package web

import (
	"os"
	"strings"
	"testing"
)

// „Wartung fällig“: „heute fällig“ und „überfällig“ rechnen mit demselben Tag. Zwei getrennte Aufrufe von listToday
// könnten um Mitternacht verschiedene Tage liefern.
func TestMaintenanceWidgetOneDayBoundary(t *testing.T) {
	b, err := os.ReadFile("dashboard_widgets.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	i := strings.Index(src, "func loadStatMaintenance(")
	if i < 0 {
		t.Fatal("loadStatMaintenance fehlt")
	}
	fn := src[i:]
	if j := strings.Index(fn[1:], "\nfunc "); j >= 0 {
		fn = fn[:j+1]
	}
	if strings.Contains(fn, "sqlDayStart(") || strings.Count(fn, "listToday()") != 1 {
		t.Error("loadStatMaintenance: beide Tagesgrenzen aus demselben listToday() ableiten")
	}
}
