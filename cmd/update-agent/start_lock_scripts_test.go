package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"pdh/internal/ha"
)

// Notfallskripte und Startsperre: install-update-agent.sh lehnt ab; pdh-restore.sh und pdh-ha-join.sh --voll stoppen zuerst
// den Agenten und räumen Sperre und Auftrag erst am Ende ab.

// scriptPart: Ausschnitt von from bis einschließlich to, mit dem Zustandsordner des Tests.
func scriptPart(t *testing.T, s, from, to string) string {
	t.Helper()
	i := strings.Index(s, from)
	if i < 0 {
		t.Fatalf("%q fehlt", from)
	}
	k := strings.Index(s[i:], to)
	if k < 0 {
		t.Fatalf("%q fehlt nach %q", to, from)
	}
	return strings.ReplaceAll(s[i:i+k+len(to)], "/var/lib/pdh-dr/", "dr/")
}

type lockScripts struct {
	t         *testing.T
	bash, dir string
}

// newLockScripts: Ordner mit Startsperre, Auftrag, bin/pdh und nachgestelltem systemctl (Zustand in „agent“; „fest“ = lässt
// sich nicht stoppen).
func newLockScripts(t *testing.T, bash, agent string) *lockScripts {
	t.Helper()
	l := &lockScripts{t: t, bash: bash, dir: t.TempDir()}
	for _, d := range []string{"dr", "stub", "repo/bin"} {
		if err := os.MkdirAll(filepath.Join(l.dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for n, c := range map[string]string{
		"agent": agent + "\n", "dr/pdh-startsperre.json": "{}", "dr/update-job.json": "{}", "repo/bin/pdh": "alt", "log": "",
		"stub/sync": "#!/usr/bin/env bash\n", "stub/runuser": "#!/usr/bin/env bash\nshift 3\nexec \"$@\"\n",
		"stub/systemctl": "#!/usr/bin/env bash\necho \"$1\" >> log\ncase \"$1\" in\nshow) cat agent ;;\nstop) [ -e fest ] || echo inactive > agent ;;\nstart) echo active > agent ;;\nesac\n",
	} {
		if err := os.WriteFile(filepath.Join(l.dir, n), []byte(c), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return l
}

func (l *lockScripts) write(name, c string) {
	if err := os.WriteFile(filepath.Join(l.dir, name), []byte(c), 0o755); err != nil {
		l.t.Fatal(err)
	}
}

func (l *lockScripts) has(name string) bool {
	_, err := os.Stat(filepath.Join(l.dir, name))
	return err == nil
}

func (l *lockScripts) read(name string) string {
	b, _ := os.ReadFile(filepath.Join(l.dir, name))
	return strings.TrimSpace(string(b))
}

func (l *lockScripts) run(script string) (string, bool) {
	c := exec.Command(l.bash, "-c", "set -Eeuo pipefail\nexport PATH=\"$PWD/stub:$PATH\"\nwarn() { echo \"! $*\"; }\nfail() { echo \"$*\"; exit 1; }\n"+script)
	c.Dir = l.dir
	out, err := c.CombinedOutput()
	return string(out), err == nil
}

func TestInstallAgentRefusesStartLock(t *testing.T) {
	bash := newFinishEnv(t).bash
	s := strings.ReplaceAll(readRepoFile(t, "../../install-update-agent.sh"), "\r", "")
	check := scriptPart(t, s, "# Startsperre (cmd/update-agent", "\nfi\n")
	clear := scriptPart(t, s, "# Datenbank und Programm sind neu", "\nfi\n")
	order := []string{"flock -n 9", "# Startsperre (cmd/update-agent", "apt-get", "go build", `mv -f "$repo_dir/bin/$f.neu"`, "# Datenbank und Programm sind neu",
		"systemctl restart pdh-update-agent", "systemctl restart pdh\n"}
	for i, at := 0, 0; i < len(order); i++ {
		k := strings.Index(s[at:], order[i])
		if k < 0 {
			t.Fatalf("%q fehlt oder steht zu früh", order[i])
		}
		at += k
	}

	l := newLockScripts(t, bash, "inactive")
	out, ok := l.run(check + clear)
	if ok || !ha.InstallUnchanged(out) || !strings.Contains(out, "systemctl restart pdh-update-agent") || !l.has("dr/pdh-startsperre.json") || !l.has("dr/update-job.json") {
		t.Errorf("nicht abgelehnt: %v %s", ok, out)
	}
	// der Aufrufer übernimmt: bis zum Ende bleibt alles liegen
	if out, ok := l.run("PDH_STARTSPERRE_UEBERNEHMEN=1\n" + check + "[[ -e dr/pdh-startsperre.json && -e dr/update-job.json ]]\n" + clear); !ok || l.has("dr/pdh-startsperre.json") || l.has("dr/update-job.json") {
		t.Errorf("nicht abgeräumt: %s", out)
	}
	// ohne Sperre wie bisher, und ein Auftrag bleibt unangetastet
	l.write("dr/update-job.json", "{}")
	if out, ok := l.run(check + clear); !ok || !l.has("dr/update-job.json") {
		t.Errorf("ohne Sperre: %v %s", ok, out)
	}
}

func TestRescueScriptsTakeStartLock(t *testing.T) {
	bash := newFinishEnv(t).bash
	for name, order := range map[string][]string{
		"pdh-restore.sh": {"read -r -p \"Fortfahren?", "\nstop_agent\n", "apt-get install", "DB_TOUCHED=1\n", `systemctl stop "postgresql@`, "-delete", "\nsetup_agent \"$REPO\"\n"},
		"pdh-ha-join.sh": {"replica-init --confirm-host", "setup_agent /opt/pdh-server", "systemctl restart pdh-ha"},
	} {
		s := strings.ReplaceAll(readRepoFile(t, "../../scripts/"+name), "\r", "")
		body := s[strings.Index(s, "\nsetup_agent() {"):]
		if name == "pdh-ha-join.sh" {
			if i := strings.Index(body, "(( ! VOLL )) || stop_agent\n"); i < 0 || i > strings.Index(body, "apt-get") {
				t.Errorf("%s: Agent wird nicht zuerst gestoppt", name)
			}
			body = body[strings.Index(body, "full_node() {"):]
		}
		for at, i := 0, 0; i < len(order); i++ {
			k := strings.Index(body[at:], order[i])
			if k < 0 {
				t.Fatalf("%s: %q fehlt oder steht zu früh", name, order[i])
			}
			at += k
		}
		part := scriptPart(t, s, "# Startsperre des Update-Agenten", "\n  bash \"$script\"\n}\n")
		const neu, alt = "echo \"lauf $PDH_STARTSPERRE_UEBERNEHMEN\" >> log\n[[ -e dr/pdh-startsperre.json ]]\n", "echo lauf >> log\n[[ ! -e dr/pdh-startsperre.json && ! -e dr/update-job.json && ! -e repo/bin/pdh ]]\n"

		l := newLockScripts(t, bash, "active")
		l.write("fest", "")
		if out, ok := l.run(part + "stop_agent\necho weiter >> log"); ok || !strings.Contains(out, "nichts verändert") || strings.Contains(l.read("log"), "weiter") || !l.has("dr/pdh-startsperre.json") {
			t.Errorf("%s: Agent läuft noch: %v %s", name, ok, out)
		}

		// Abbruch, bevor die Datenbank angefasst ist: Der Agent läuft wieder. Danach: Er bleibt aus. Die Sperre bleibt immer.
		for touched, want := range map[string]string{"0": "active", "1": "inactive"} {
			l = newLockScripts(t, bash, "active")
			out, ok := l.run(part + "stop_agent\nDB_TOUCHED=" + touched + "\nfalse\necho weiter >> log")
			if ok || l.read("agent") != want || !l.has("dr/pdh-startsperre.json") || !l.has("dr/update-job.json") || strings.Contains(out, "noch einmal starten") != (touched == "1") {
				t.Errorf("%s: Abbruch (Datenbank %s): Agent %s: %s", name, touched, l.read("agent"), out)
			}
		}

		// Ende: Das Einrichtungsskript räumt selbst ab …
		l = newLockScripts(t, bash, "active")
		l.write("repo/install-update-agent.sh", neu)
		if out, ok := l.run(part + "stop_agent\nDB_TOUCHED=1\nsetup_agent repo\nDB_TOUCHED=0 AGENT_STOPPED=0"); !ok || !strings.Contains(l.read("log"), "lauf 1") || !l.has("repo/bin/pdh") {
			t.Errorf("%s: %v %s %s", name, ok, out, l.read("log"))
		}
		// … ein älterer Stand kennt die Sperre nicht: erst das Programm weg, dann die Sperre. Scheitert sein Bau, startet nichts.
		for _, c := range []string{alt, alt + "false\n"} {
			l = newLockScripts(t, bash, "inactive")
			l.write("repo/install-update-agent.sh", c)
			out, ok := l.run(part + "stop_agent\nDB_TOUCHED=1\nsetup_agent repo\nDB_TOUCHED=0 AGENT_STOPPED=0")
			if ok != (c == alt) || !strings.Contains(l.read("log"), "lauf") || l.has("repo/bin/pdh") || strings.Contains(l.read("log"), "start\n") {
				t.Errorf("%s: älterer Stand: %v %s %s", name, ok, out, l.read("log"))
			}
		}
	}
}
