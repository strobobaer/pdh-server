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
		{"spare_parts", "stock_qty", true},
		{"spare_parts", "name", false},
		{"stock_movements", "qty", true},
		{"purchase_orders", "status", true},
		{"storage_nodes", "name", false},
		{"framework_contracts", "title", true},
		{"framework_contract_items", "price", true},
		{"record_history", "new_value", true},
		{"record_history", "message", true},
		{"record_history", "created_at", false},
		{"task_pending_parts", "qty", true},
		{"due_shifts", "due", true},
		{"tooling_items", "price", true},
		{"tooling_items", "name", false},
		{"tooling_events", "cost", true},
		{"tooling_events", "before", true},
		{"tooling_events", "action", false},
		{"cost_center_rates", "rate", true},
		{"project_budgets", "labor_plan", true},
		{"project_budgets", "material_plan", false},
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

// Stillstandsdauern und Durchlaufzeiten der mitgelieferten Dashboards: Produktionszeit zuerst, die Dauer nach Uhrzeit daneben.
func TestShippedDashboardsShowProductionTime(t *testing.T) {
	files, _ := filepath.Glob("../../../grafana/provisioning/dashboards*/*.json")
	panels := 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(b), "\n") {
			if !strings.Contains(line, `"rawSql"`) {
				continue
			}
			if strings.Contains(line, "resolved_at - ") {
				t.Errorf("%s: Durchlaufzeit nur nach Uhrzeit: %s", filepath.Base(f), strings.TrimSpace(line))
			}
			if !strings.Contains(line, "duration_min") {
				continue
			}
			panels++
			prod, clock := strings.Index(line, "production_min"), strings.Index(line, "duration_min")
			if prod < 0 || prod > clock {
				t.Errorf("%s: Produktionszeit fehlt oder steht nicht vorn: %s", filepath.Base(f), strings.TrimSpace(line))
			}
		}
	}
	if panels == 0 {
		t.Fatal("keine Dauerfelder gefunden")
	}
}
