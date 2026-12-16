package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Der Assistent für die Erstinstallation: Syntax, Plan je Rolle, Prüfung der
// Antwortdatei (sie wird nie ausgeführt).
func TestErstinstallationScript(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash fehlt")
	}
	abs, err := filepath.Abs("../../scripts/pdh-erstinstallation.sh")
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.ToSlash(abs)
	if out, err := exec.Command(bash, "-n", script).CombinedOutput(); err != nil {
		t.Fatalf("Syntax: %v\n%s", err, out)
	}
	plan := func(answers string) (string, error) {
		t.Helper()
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "a.conf"), []byte(answers), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(bash, script, "--antworten", "a.conf", "--nur-plan")
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	cases := []struct{ answers, want string }{
		{"rolle=einzel\nteile=nginx\npdh_domain=pdh.example\n", `--nur system\,firewall\,pdh\,nginx --zeitzone Europe/Berlin --pdh-domain pdh.example`},
		{"rolle=erster\nteile=\n", `--nur system\,firewall\,pdh --zeitzone`},
		{"rolle=zweiter\r\n", "pdh-ha-join.sh --voll"},
		{"rolle=zeuge\n", "pdh-ha-join.sh --witness"},
	}
	for _, c := range cases {
		out, err := plan(c.answers)
		if err != nil || !strings.Contains(out, c.want) {
			t.Errorf("%q: %v, erwartet %q in:\n%s", c.answers, err, c.want, out)
		}
	}

	out, err := plan("rolle=einzel\nproxy=http://u:streng-geheim@proxy:3128\n")
	if err != nil || strings.Contains(out, "streng-geheim") {
		t.Errorf("Proxy-Kennwort im Plan: %v\n%s", err, out)
	}
	for _, bad := range []string{
		"rolle=chef\n",
		"rolle=einzel\nrechnername=a b\n",
		"rolle=einzel\nteile=nginx bogus\n",
		"rolle=einzel\nnextcloud_daten=ncdata\n",
	} {
		if out, err := plan(bad); err == nil {
			t.Errorf("%q angenommen:\n%s", bad, out)
		}
	}
	if out, err := plan("rolle=einzel\nboese=$(echo AUSGEFUEHRT >&2)\n"); err != nil || strings.Contains(out, "AUSGEFUEHRT") {
		t.Errorf("Antwortdatei ausgeführt: %v\n%s", err, out)
	}
}

// Stichtag-Skript: Syntax und Ablehnung falscher Angaben, ohne Datenbank.
func TestZeitenStichtagScriptArgs(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash fehlt")
	}
	abs, err := filepath.Abs("../../scripts/pdh-zeiten-stichtag.sh")
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.ToSlash(abs)
	if out, err := exec.Command(bash, "-n", script).CombinedOutput(); err != nil {
		t.Fatalf("Syntax: %v\n%s", err, out)
	}
	for _, args := range [][]string{{}, {"10.12.2026"}, {"2026-13-40"}, {"2026-12-10", "--alles"}} {
		out, err := exec.Command(bash, append([]string{script}, args...)...).CombinedOutput()
		if err == nil || !strings.Contains(string(out), "Fehler:") {
			t.Errorf("Angaben %v nicht abgelehnt: %s", args, out)
		}
	}
}
