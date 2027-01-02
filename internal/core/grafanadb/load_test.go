package grafanadb

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// Die Messwerte stehen für die allgemeine Datenquelle „PDH“ nicht offen.
func TestServerLoadTablesBlocked(t *testing.T) {
	for _, tb := range []string{"server_load_minute", "server_load_hour", "server_load_node", "server_load_alert", "server_load_neu"} {
		if !TableBlocked(tb) || !SensitiveColumn(tb, "value") {
			t.Errorf("%s nicht gesperrt", tb)
		}
	}
}

// install-grafana.sh legt die Rolle mit demselben abgeleiteten Kennwort an wie das PDH.
func TestInstallScriptLoadRole(t *testing.T) {
	b, err := os.ReadFile("../../../scripts/install-grafana.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := strings.ReplaceAll(string(b), "\r\n", "\n")
	for _, want := range []string{
		"CREATE ROLE " + LoadRole + " LOGIN", "ALTER ROLE " + LoadRole + " SET search_path = " + LoadSchema,
		"ALTER ROLE " + LoadRole + " SET default_transaction_read_only = on",
		"REVOKE SELECT ON ALL TABLES IN SCHEMA public FROM " + Role, // auch die Messwerte; was „PDH“ liest, vergibt das PDH
	} {
		if !strings.Contains(s, want) {
			t.Errorf("install-grafana.sh ohne %q", want)
		}
	}
	var line string
	for _, l := range strings.Split(s, "\n") {
		if strings.HasPrefix(l, "load_pw=") {
			line = l
		}
	}
	if line == "" {
		t.Fatal("Zeile load_pw= fehlt")
	}
	const pw = `geheim '\$ 123`
	if got := LoadPassword(pw); got == pw || len(got) != 64 || got == LoadPassword(pw+"x") {
		t.Fatalf("abgeleitetes Kennwort: %q", got)
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("ohne bash")
	}
	cmd := exec.Command(bash, "-c", `reader_pw="$P"; `+line+`; printf %s "$load_pw"`)
	cmd.Env = append(os.Environ(), "P="+pw, "WSLENV=P")
	out, err := cmd.Output()
	if err != nil {
		t.Skipf("bash nicht nutzbar: %v", err)
	}
	if string(out) != LoadPassword(pw) {
		t.Errorf("Skript: %s, PDH: %s", out, LoadPassword(pw))
	}
}

// Kennwörter der Datenbankbenutzer: Vor der ersten Anweisung schaltet das Skript die Protokollierung für seine Sitzung ab.
func TestInstallScriptNoPasswordInLog(t *testing.T) {
	b, err := os.ReadFile("../../../scripts/install-grafana.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	first := strings.Index(s, "SELECT format('CREATE ROLE")
	for _, want := range []string{"SET log_statement = 'none';", "SET log_min_duration_statement = -1;", "SET log_min_error_statement = 'panic';"} {
		if i := strings.Index(s, want); i < 0 || i > first {
			t.Errorf("%q fehlt vor dem ersten Kennwort", want)
		}
	}
}
