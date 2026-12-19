package grafanadb

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestSensitiveColumnBlocklist(t *testing.T) {
	for _, c := range []struct {
		table, col string
		want       bool
	}{
		{"import_export_connections", "config", true},
		{"import_export_connections", "name", false},
		{"connection_templates", "payload", true},
		{"app_settings", "value", true},
		{"app_settings", "key", true},
		{"faults", "title", false},
		{"users", "password_hash", true},
	} {
		if got := SensitiveColumn(c.table, c.col); got != c.want {
			t.Errorf("%s.%s: %v, erwartet %v", c.table, c.col, got, c.want)
		}
	}
}

// Die mitgelieferten Dashboards dürfen keine gesperrte Tabelle oder Spalte lesen,
// sonst liefen sie nach der Sperre ins Leere.
func TestGrafanaBlocklistKeepsShippedDashboards(t *testing.T) {
	files, _ := filepath.Glob("../../../grafana/provisioning/dashboards/*.json")
	if len(files) == 0 {
		t.Skip("keine Dashboards gefunden")
	}
	from := regexp.MustCompile(`(?i)\b(?:from|join)\s+([a-z_][a-z0-9_]*)`)
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range from.FindAllStringSubmatch(string(b), -1) {
			tbl := strings.ToLower(m[1])
			if TableBlocked(tbl) {
				t.Errorf("%s liest die gesperrte Tabelle %s", filepath.Base(f), tbl)
			}
			for k := range blockedColumns {
				if strings.HasPrefix(k, tbl+".") && strings.Contains(string(b), k[strings.Index(k, ".")+1:]+"\"") && tbl == strings.SplitN(k, ".", 2)[0] {
					t.Errorf("%s liest evtl. die gesperrte Spalte %s", filepath.Base(f), k)
				}
			}
		}
	}
}
