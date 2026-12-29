package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Ein Server mit Kennwort-Tresor wird nicht Teil eines Verbunds: weder als erster noch als zweiter Server.
func TestVaultRefusesClusterSetup(t *testing.T) {
	old := vaultUnitFile
	defer func() { vaultUnitFile = old }()
	vaultUnitFile = filepath.Join(t.TempDir(), "pdh-tresor.service")
	if err := refuseVault(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(vaultUnitFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := store{etc: t.TempDir(), state: t.TempDir()}
	if err := setupFiles(st, setupOpts{ID: "a", Addrs: []string{"127.0.0.1:7480"}}); err == nil || !strings.Contains(err.Error(), "Kennwort-Tresor") || configured(st) {
		t.Errorf("setup: %v", err)
	}
	if err := refuseVault(); err == nil {
		t.Error("Beitritt nicht abgelehnt")
	}

}

func TestVaultRefusedByJoinScript(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash fehlt")
	}
	b, err := os.ReadFile("../../scripts/pdh-ha-join.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := strings.ReplaceAll(string(b), "\r\n", "\n")
	i := strings.Index(s, "# Der Kennwort-Tresor zieht")
	if i < 0 || i > strings.Index(s, "apt-get") {
		t.Fatal("Prüfung fehlt oder kommt zu spät")
	}
	part := s[i : i+strings.Index(s[i:], "\nfi\n")+4]
	for _, c := range []struct {
		vars   string
		refuse bool
	}{{`UPDATE="" WITNESS=0`, true}, {`UPDATE=abc WITNESS=0`, false}, {`UPDATE="" WITNESS=1`, false}, {`PDH_TRESOR_UNIT_FILE=/gibt/es/nicht UPDATE="" WITNESS=0`, false}} {
		cmd := exec.Command(bash, "-c", "set -euo pipefail\nfail() { echo \"$*\"; exit 1; }\nPDH_TRESOR_UNIT_FILE=/\n"+c.vars+"\n"+part)
		out, err := cmd.CombinedOutput()
		if c.refuse && !strings.Contains(string(out), "auch die des Tresors") {
			t.Errorf("Hinweis auf --voll fehlt: %s", out)
		}
		if (err != nil) != c.refuse || c.refuse && !strings.Contains(string(out), "Kennwort-Tresor") {
			t.Errorf("%s: %v %s", c.vars, err, out)
		}
	}
}
