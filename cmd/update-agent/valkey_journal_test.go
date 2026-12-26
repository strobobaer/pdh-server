package main

// Das Umstell-Skript läuft hier wirklich (bash), mit Ordnern im Testverzeichnis und nachgebauten Befehlen
// (systemctl, valkey-cli, stat, flock). Geprüft: Abbruch nach jedem Dateiaustausch und die Zeitgrenze des Rückwegs.

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

type tuneBox struct {
	t          *testing.T
	bash, dir  string
	conf, unit string
}

func newTuneBox(t *testing.T) *tuneBox {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("kein bash")
	}
	b := &tuneBox{t: t, bash: bash, dir: filepath.ToSlash(t.TempDir())}
	b.conf, b.unit = b.dir+"/conf/valkey-pdh.conf", b.dir+"/unit/valkey-pdh.service"
	for p, s := range map[string]string{
		"conf/valkey-pdh.conf":    "# PDH-verwaltet: valkey-pdh\nmaxmemory 64mb\nmaxmemory-policy allkeys-lru\n",
		"unit/valkey-pdh.service": "# PDH-verwaltet: valkey-pdh\n[Service]\nMemoryMax=128M\n",
		"meta/managed":            "PDH-verwaltet: valkey-pdh\n",
		"run/valkey.sock":         "",
		"loaded":                  "64 allkeys-lru\n",
		"meminfo":                 "MemTotal:        8388608 kB\n",
		"bin/stat":                "#!/usr/bin/env bash\necho '0 0 644'\n",
		"bin/flock":               "#!/usr/bin/env bash\nexit 0\n",
		// protokolliert; FAIL_SYNC lässt nur das gezielte Schreiben der zurückgeholten Dateien scheitern
		"bin/sync": `#!/usr/bin/env bash
echo "sync $*" >> "$BOX/log"
[[ -z "$FAIL_SYNC" || "$1" != -- ]] || { [[ "$FAIL_SYNC" != 1 && "$2" != */"$FAIL_SYNC" ]]; }
`,
		// restart lädt die Werte aus der Datei – außer der Wert FAIL_MB, den „verträgt“ der Dienst nicht
		"bin/systemctl": `#!/usr/bin/env bash
[[ "$1" == restart ]] || exit 0
mb="$(sed -n 's/^maxmemory \([0-9]*\)mb$/\1/p' "$BOX/conf/valkey-pdh.conf")"
pol="$(sed -n 's/^maxmemory-policy \(.*\)$/\1/p' "$BOX/conf/valkey-pdh.conf")"
[[ "$mb" == "$FAIL_MB" ]] || echo "$mb $pol" > "$BOX/loaded"
`,
		"bin/valkey-cli": `#!/usr/bin/env bash
[[ -z "$VK_HANG" || ! -e "$BOX/changed" ]] || sleep "$VK_HANG"
read -r mb pol < "$BOX/loaded"
printf 'maxmemory:%s\r\nmaxmemory_policy:%s\r\n' "$(( mb * 1048576 ))" "$pol"
`,
	} {
		f := filepath.Join(b.dir, p)
		if os.MkdirAll(filepath.Dir(f), 0o755) != nil || os.WriteFile(f, []byte(s), 0o755) != nil {
			t.Fatal(p)
		}
	}
	return b
}

// run führt ein Skript aus; killAt > 0 bricht den Lauf hart nach dem n-ten „mv“ ab.
func (b *tuneBox) run(script string, mb int, killAt int, env ...string) string {
	b.t.Helper()
	for old, new := range map[string]string{
		"UNIT=/etc/systemd/system/valkey-pdh.service\n": "UNIT=" + b.unit + "\n",
		"CONF=/etc/valkey-pdh\n":                        "CONF=" + b.dir + "/conf\n",
		"VAR=/var/lib/valkey-pdh\n":                     "VAR=" + b.dir + "/var\n",
		"META=/var/lib/pdh-valkey-meta\n":               "META=" + b.dir + "/meta\n",
		"RUN=/run/pdh-valkey\n":                         "RUN=" + b.dir + "/run\n",
		"/run/pdh-valkey-job.lock":                      b.dir + "/lock",
		"/proc/meminfo":                                 b.dir + "/meminfo",
		`-S "$SOCK"`:                                    `-e "$SOCK"`,
	} {
		script = strings.ReplaceAll(script, old, new)
	}
	pre := `export PATH="$(cd "$BOX/bin" && pwd):$PATH"
mvn=0
mv() { command mv "$@"; local r=$?; mvn=$((mvn+1)); if [[ "$mvn" == "$KILL_AT" ]]; then kill -9 $$; fi
    case "$*" in *"$BOX/conf/valkey-pdh.conf") : > "$BOX/changed" ;; esac; return $r; }
`
	f := filepath.Join(b.dir, "script.sh")
	if err := os.WriteFile(f, []byte(pre+script), 0o755); err != nil {
		b.t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, b.bash, f)
	cmd.WaitDelay = time.Second
	cmd.Env = append(os.Environ(), append([]string{"BOX=" + b.dir, "PDH_VALKEY_MB=" + strconv.Itoa(mb), "PDH_VALKEY_POLICY=allkeys-lfu",
		"KILL_AT=" + strconv.Itoa(killAt), "FAIL_MB=none", "VK_HANG=", "FAIL_SYNC="}, env...)...)
	cmd.Stdin = strings.NewReader("abcdefghijklmnopqrstuvwxyz123456\n")
	out, _ := cmd.CombinedOutput()
	return string(out)
}

func (b *tuneBox) state() string {
	c, _ := os.ReadFile(b.conf)
	u, _ := os.ReadFile(b.unit)
	return string(c) + "|" + string(u)
}

// Nach einem harten Abbruch (Neustart des Rechners, Kill) stellt der nächste Lauf erst den alten Stand wieder her.
func TestValkeyTuneInterruptedIsRecovered(t *testing.T) {
	for _, mode := range []string{"nächster Auftrag", "Start des Agenten"} {
		kills := 0
		for at := 1; at < 10; at++ {
			b := newTuneBox(t)
			before := b.state()
			out := b.run(valkeyTuneInner, 256, at)
			if strings.Contains(out, "### fertig") {
				break
			}
			kills++
			if mode == "Start des Agenten" {
				out = b.run(valkeyRecoverInner, 0, 0)
			} else { // dieser Auftrag scheitert selbst und geht auf den Stand davor zurück
				out = b.run(valkeyTuneInner, 96, 0, "FAIL_MB=96")
			}
			if b.state() != before {
				t.Errorf("%s, Abbruch nach mv %d: Stand\n%s\n%s", mode, at, b.state(), out)
			}
			for _, f := range []string{"tune.pending", "tune.conf", "tune.unit"} {
				if _, err := os.Stat(filepath.Join(b.dir, "meta", f)); err == nil {
					t.Errorf("%s, mv %d: %s bleibt liegen", mode, at, f)
				}
			}
		}
		if kills < 2 {
			t.Fatalf("%s: nur %d Abbrüche", mode, kills)
		}
	}
}

// Antwortet der Dienst nach dem Tausch nicht, endet auch der Rückweg innerhalb der Frist (25 s bis zum Zwangsstopp).
func TestValkeyTuneRollbackStaysWithinBudget(t *testing.T) {
	b := newTuneBox(t)
	before := b.state()
	start := time.Now()
	out := b.run(valkeyTuneInner, 256, 0, "VK_HANG=30")
	if d := time.Since(start); d > 38*time.Second {
		t.Errorf("Umstellen samt Rückweg dauerte %s", d)
	}
	if b.state() != before || !strings.Contains(out, "alte Stand") {
		t.Errorf("Rückweg: %s\n%s", b.state(), out)
	}
}

// Marke und Sicherungen verschwinden erst, wenn Dateien und Verzeichnisse auf der Platte sind.
func TestValkeyTuneSyncsBeforeForgetting(t *testing.T) {
	b := newTuneBox(t)
	before := b.state()
	out := b.run(valkeyTuneInner, 256, 0, "FAIL_MB=256", "FAIL_SYNC=1")
	if b.state() != before {
		t.Fatalf("Rückweg: %s\n%s", b.state(), out)
	}
	for _, f := range []string{"tune.pending", "tune.conf", "tune.unit"} {
		if _, err := os.Stat(filepath.Join(b.dir, "meta", f)); err != nil {
			t.Errorf("%s gelöscht, obwohl das Schreiben scheiterte\n%s", f, out)
		}
	}
	// gelingt das Schreiben, sind beide Dateien und ihre Ordner dabei
	b = newTuneBox(t)
	out = b.run(valkeyTuneInner, 256, 0)
	log, _ := os.ReadFile(filepath.Join(b.dir, "log"))
	for _, want := range []string{b.conf, b.unit, b.dir + "/conf", b.dir + "/unit"} {
		if !strings.Contains(string(log), "sync -- "+want+"\n") {
			t.Errorf("nicht geschrieben: %s\n%s\n%s", want, log, out)
		}
	}
}

// Die Sperre gilt hostweit: Sie hält das Skript selbst (flock), nicht der Agent – eine weiterlaufende Unit sperrt also auch
// nach seinem Neustart. Jedes Skript nimmt sie, bevor es etwas anfasst.
func TestValkeyScriptsHoldHostLock(t *testing.T) {
	for name, s := range map[string]string{"tune": valkeyTuneInner, "recover": valkeyRecoverInner, "install": valkeyInstallInner, "remove": valkeyRemoveInner} {
		lock := strings.Index(s, "flock -n 9 || fail")
		if !strings.HasPrefix(s, valkeyHelpers) || lock < 0 || !strings.Contains(s[:lock], "exec 9>/run/pdh-valkey-job.lock") || lock > strings.Index(s, "journal_begin()") {
			t.Errorf("%s: ohne hostweite Sperre vor der Arbeit", name)
		}
	}
}

// Die Kopien verschwinden erst, wenn auch das Löschen der Marke auf der Platte ist.
func TestValkeyTuneSyncsMarkerRemovalBeforeCopies(t *testing.T) {
	b := newTuneBox(t)
	out := b.run(valkeyTuneInner, 256, 0, "FAIL_SYNC=meta")
	for _, f := range []string{"tune.conf", "tune.unit"} {
		if _, err := os.Stat(filepath.Join(b.dir, "meta", f)); err != nil {
			t.Errorf("%s vor dem Schreiben des Ordners gelöscht\n%s", f, out)
		}
	}
	if _, err := os.Stat(filepath.Join(b.dir, "meta", "tune.pending")); err == nil {
		t.Error("Marke bleibt liegen", out)
	}
}
