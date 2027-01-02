package grafanadb

import (
	"os"
	"strings"
	"testing"
)

// Das PDH darf meist keine Rollen anlegen: Das Einrichtungsskript muss deshalb auch die Statistik-Rollen
// als Datenbank-Administrator anlegen, samt Nur-Lesen, Zeitgrenze und Suchpfad.
func TestInstallScriptCreatesStatRoles(t *testing.T) {
	b, err := os.ReadFile("../../../scripts/install-grafana.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	// Welche Tabellen „PDH“ liest, entscheidet nur das PDH – das Skript öffnet keine, auch nicht bis zum nächsten Start
	if strings.Contains(s, "SELECT ON ALL TABLES IN SCHEMA public TO") || strings.Contains(s, "GRANT SELECT ON TABLES TO pdh_grafana") ||
		!strings.Contains(s, "REVOKE SELECT ON ALL TABLES IN SCHEMA public FROM pdh_grafana") {
		t.Error("install-grafana.sh gibt Tabellen für „PDH“ frei")
	}
	for _, want := range []string{
		"CREATE ROLE " + StatRole + " LOGIN", "CREATE ROLE " + PersonRole + " LOGIN",
		"ALTER ROLE " + StatRole + " SET search_path = " + StatSchema,
		"ALTER ROLE " + PersonRole + " SET search_path = " + PersonSchema,
		"ALTER ROLE " + StatRole + " SET default_transaction_read_only = on",
		"ALTER ROLE " + PersonRole + " SET default_transaction_read_only = on",
		// Benutzer je Abteilung legt das PDH selbst an – nur ab PostgreSQL 16 ist CREATEROLE dafür eng genug
		"ALTER ROLE %I CREATEROLE", ">= 160000",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("install-grafana.sh ohne %q", want)
		}
	}
}
