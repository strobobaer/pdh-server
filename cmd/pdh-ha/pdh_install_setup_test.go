package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// installScript liest ein Skript des Ordners scripts mit Unix-Zeilenenden.
func installScript(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("../../scripts/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

func scriptBlock(t *testing.T, src, name string) string {
	t.Helper()
	_, rest, ok := strings.Cut(src, "# >>> "+name+"\n")
	block, _, ok2 := strings.Cut(rest, "# <<< "+name+"\n")
	if !ok || !ok2 {
		t.Fatalf("Abschnitt %q fehlt", name)
	}
	return block
}

// fakeHealth stellt /health des PDH nach und liefert den Port.
func fakeHealth(t *testing.T, status int, body string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return u.Port()
}

func bashWithCurl(t *testing.T) string {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash fehlt")
	}
	if err := exec.Command(bash, "-c", "command -v curl").Run(); err != nil {
		t.Skip("curl fehlt")
	}
	return bash
}

const (
	setupIdle   = `{"status":"setup","needdb":false,"opened":false}`
	setupOpened = `{"status":"setup","needdb":false,"opened":true}`
	setupOld    = `{"status":"setup","needdb":false}` // Stand vor 0.82.485
	setupNoDB   = `{"status":"setup","needdb":true,"opened":false}`
	setupDBOpen = `{"status":"setup","needdb":true,"opened":true}` // jemand gibt gerade die Datenbank ein
	healthOK    = `{"status":"ok","version":"0.82.485"}`
)

// Bericht von pdh-install.sh: Ein PDH im Einrichtungsassistenten läuft, alles andere mit Fehlerstatus nicht.
func TestInstallReportDuringSetup(t *testing.T) {
	bash := bashWithCurl(t)
	script, err := filepath.Abs("../../scripts/pdh-install.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"Einrichtung", 503, setupIdle, "OK wartet auf die Einrichtung im Browser (/setup)"},
		{"Einrichtung offen", 503, setupOpened, "OK wartet auf die Einrichtung im Browser (/setup)"},
		{"älterer Stand", 503, setupOld, "OK wartet auf die Einrichtung im Browser (/setup)"},
		{"ohne Datenbank", 503, setupNoDB, "laeuft nicht erreicht seine Datenbank nicht"},
		{"ohne Datenbank, offen", 503, setupDBOpen, "laeuft nicht erreicht seine Datenbank nicht"},
		{"Weiterleitung", 302, healthOK, "laeuft nicht /health meldet einen Fehler"},
		{"Fehler", 503, `{"status":"error"}`, "laeuft nicht /health meldet einen Fehler"},
		{"fertig", 200, healthOK, "OK Version 0.82.485"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, text := range map[string]string{
				"ziel/bin/pdh": "#!/bin/bash\n",
				"ziel/.env":    "PDH_SERVER_PORT=" + fakeHealth(t, c.status, c.body) + "\nPDH_DATABASE_HOST=db.example\n",
				"os-release":   "ID=ubuntu\nVERSION_ID=\"26.04\"\nPRETTY_NAME=\"Ubuntu 26.04\"\n",
				// jede Einheit gibt es und sie läuft
				"stubs/systemctl": "#!/bin/bash\ncase \"$1\" in list-unit-files) echo \"$3 enabled\" ;; esac\nexit 0\n",
				// df wartet unter Windows sonst auf nicht erreichbare Netzlaufwerke
				"stubs/df": "#!/bin/bash\necho Dateisystem\necho /dev/x 99999 1 99998 1% /\n",
				// nichts ins Internet: nur der eigene Rechner antwortet wirklich
				"stubs/curl": "#!/bin/bash\ncase \"$*\" in *127.0.0.1*) PATH=\"$ORIG_PATH\" exec curl \"$@\" ;; esac\nprintf 200\n",
			} {
				p := filepath.Join(dir, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(text), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command(bash, "-c",
				`export ORIG_PATH="$PATH" PATH="$PWD/stubs:$PATH" PDH_OS_RELEASE="$PWD/os-release"; bash "$0" --pruefen --nur pdh --ziel "$PWD/ziel"`,
				filepath.ToSlash(script))
			cmd.Dir = dir
			out, _ := cmd.CombinedOutput()
			var line string
			for _, l := range strings.Split(string(out), "\n") {
				if strings.Contains(l, " PDH-Dienst ") {
					line = strings.Join(strings.Fields(l), " ")
				}
			}
			for _, want := range strings.SplitN(c.want, " ", 2) {
				if !strings.Contains(line, want) {
					t.Errorf("Zeile %q, erwartet %q\n%s", line, c.want, out)
				}
			}
			if strings.HasPrefix(c.want, "OK") && strings.Contains(line, "laeuft nicht") {
				t.Errorf("gilt als ausgefallen: %q", line)
			}
			first := strings.Contains(string(out), "noch keiner - im Browser unter /setup anlegen")
			if inSetup := strings.Contains(c.body, `"needdb":false`); first != inSetup {
				t.Errorf("Hinweis auf den ersten Administrator: %v, erwartet %v\n%s", first, inSetup, out)
			}
			if strings.Contains(string(out), "/setup startet nicht") {
				t.Errorf("falsche Meldung „/setup startet nicht“\n%s", out)
			}
		})
	}
}

// Schluss von pdh-install.sh: ein Neustart nur, solange niemand die Einrichtungsseite offen hat.
func TestInstallRestartDuringSetup(t *testing.T) {
	bash := bashWithCurl(t)
	src := installScript(t, "pdh-install.sh")
	code := scriptBlock(t, src, "pdh-zustand") + scriptBlock(t, src, "neustart-am-schluss")
	for _, c := range []struct {
		name            string
		status          int
		body            string
		restart, marked bool
		systemctl       int // Rückgabewert von „systemctl restart pdh“
	}{
		{"niemand auf der Seite", 503, setupIdle, true, false, 0},
		{"Seite offen", 503, setupOpened, false, true, 0},
		{"Datenbank wird eingegeben", 503, setupDBOpen, false, true, 0},
		{"älterer Stand", 503, setupOld, false, true, 0},
		{"fertig eingerichtet", 200, healthOK, true, false, 0},
		// der alte Prozess antwortet weiter: der Neustart ist trotzdem nicht gelungen
		{"Neustart scheitert", 200, healthOK, true, true, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			harness := `set -uo pipefail
have() { command -v "$1" >/dev/null 2>&1; }
log() { echo "$*"; }
env_get() { sed -n "s/^$1=//p" "$2"; }
unit_exists() { return 0; }
finish_admin_tools() { echo EINBINDUNG; }
wait_for() { shift; "$@"; }
systemctl() { echo NEUSTART; return ` + strconv.Itoa(c.systemctl) + `; }
PDH_PORT=` + fakeHealth(t, c.status, c.body) + ` SECRETS=geheim PDH_ENV=pdh.env FAILED=""
echo PDH_NEUSTART_OFFEN=1 >geheim
echo PDH_N8N_INTERNAL_URL=http://127.0.0.1:5678 >pdh.env
` + code + `
finish_restart
echo "FEHLER=$FAILED SPAETER=$RESTART_LATER"
cat geheim
`
			cmd := exec.Command(bash, "-s")
			cmd.Dir = dir
			cmd.Stdin = strings.NewReader(harness)
			b, err := cmd.CombinedOutput()
			out := string(b)
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			result := "FEHLER= SPAETER=0"
			if c.systemctl != 0 {
				result = "FEHLER= pdh-neustart SPAETER=0"
			} else if c.marked {
				result = "FEHLER= SPAETER=1"
			}
			if strings.Contains(out, "NEUSTART\n") != c.restart || strings.Contains(out, "PDH_NEUSTART_OFFEN=1") != c.marked ||
				!strings.Contains(out, result) || !strings.Contains(out, "EINBINDUNG") {
				t.Errorf("erwartet Neustart=%v, vermerkt=%v:\n%s", c.restart, c.marked, out)
			}
		})
	}
}

// Solange der Assistent läuft (auch ohne Datenbank), wird der Neustart der Unterskripte nur vermerkt.
func TestInstallRunLinkingDuringSetup(t *testing.T) {
	bash := bashWithCurl(t)
	src := installScript(t, "pdh-install.sh")
	code := scriptBlock(t, src, "pdh-zustand") + scriptBlock(t, src, "unterskripte")
	for _, c := range []struct {
		status int
		body   string
		defers bool
	}{
		{503, setupIdle, true}, {503, setupOpened, true}, {503, setupNoDB, true}, {503, setupDBOpen, true},
		{200, healthOK, false}, {500, `{}`, false},
	} {
		cmd := exec.Command(bash, "-s")
		cmd.Dir = t.TempDir()
		cmd.Stdin = strings.NewReader(`have() { command -v "$1" >/dev/null 2>&1; }
mark_restart() { echo VERMERKT; }
PDH_PORT=` + fakeHealth(t, c.status, c.body) + `
` + code + `
echo 'echo "OHNE=${PDH_OHNE_NEUSTART:-0} $1"; exit 7' >unter.sh
run_linking unter.sh wert || echo "RC=$?"
`)
		b, _ := cmd.CombinedOutput()
		want := "OHNE=0 wert\nRC=7\n"
		if c.defers {
			want = "VERMERKT\nOHNE=1 wert\nRC=7\n"
		}
		if string(b) != want {
			t.Errorf("%d %s: %q, erwartet %q", c.status, c.body, b, want)
		}
	}
}

// Die Unterskripte starten das PDH selbst neu – außer pdh-install.sh übernimmt das.
func TestInstallSubscriptsHonourNoRestart(t *testing.T) {
	for _, name := range []string{"install-grafana.sh", "install-code-server.sh", "configure-pdh-admin-tools.sh"} {
		if !strings.Contains(installScript(t, name), `"${PDH_OHNE_NEUSTART:-0}"`) {
			t.Errorf("%s beachtet PDH_OHNE_NEUSTART nicht", name)
		}
	}
	src := installScript(t, "pdh-install.sh")
	for _, name := range []string{"install-grafana.sh", "install-code-server.sh"} {
		if strings.Contains(src, `bash "$TARGET/scripts/`+name) {
			t.Errorf("%s wird am Einrichtungsassistenten vorbei aufgerufen (run_linking)", name)
		}
	}
}
