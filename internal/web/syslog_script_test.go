package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// scripts/pdh-syslog-port.sh: gibt dem Dienst pdh nur das Recht für Ports unter 1024 (Syslog 514), als
// Zusatzdatei – die Dienstdatei bleibt, wie sie ist. Alle drei Einrichtungswege rufen es auf.
func TestSyslogPortScript(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash fehlt")
	}
	dir := t.TempDir()
	run := func() {
		t.Helper()
		if out, err := exec.Command(bash, "../../scripts/pdh-syslog-port.sh", filepath.ToSlash(dir)).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	file := filepath.Join(dir, "pdh.service.d", "40-pdh-syslog.conf")
	run() // ohne pdh.service (Docker, anderer Rechner): nichts anlegen
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("ohne pdh.service angelegt")
	}
	if err := os.WriteFile(filepath.Join(dir, "pdh.service"), []byte("[Service]\nUser=pdh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run()
	run() // wiederholbar
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if s := string(b); !strings.HasPrefix(s, "[Service]\n") || !strings.Contains(s, "\nAmbientCapabilities=CAP_NET_BIND_SERVICE\n") || strings.Contains(s, "\r") {
		t.Fatalf("%q", s)
	}
	for _, name := range []string{"install_update.sh", "install-update-agent.sh", "scripts/install-pdh-program.sh"} {
		b, err := os.ReadFile(filepath.Join("..", "..", name))
		if err != nil {
			t.Fatal(err)
		}
		want := "AmbientCapabilities=CAP_NET_BIND_SERVICE" // fester Inhalt, kein Skript aus dem Checkout als root
		if name == "install_update.sh" {
			want = "$scripts_dir/pdh-syslog-port.sh" // root-eigene Kopie aus dem Ziel-Commit
		}
		if !strings.Contains(string(b), want) {
			t.Errorf("%s: %q fehlt", name, want)
		}
	}
}
