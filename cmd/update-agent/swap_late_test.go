package main

// install_update.sh setzt das neue Programm erst unmittelbar vor dem Neustart ein: Bis dahin startet bei jedem
// Neustart das bisherige.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"pdh/internal/ha"
)

type swapEnv struct {
	*finishEnv
	repo, old, neu string
}

// newSwapEnv: installiert ist old (bin/pdh „bisher“), im Update-Zweig steht neu. Der go-Ersatz schreibt den Commit in
// das gebaute Programm; systemctl vermerkt bei „restart pdh“, welches Programm dann startet.
func newSwapEnv(t *testing.T) *swapEnv {
	t.Helper()
	e := &swapEnv{finishEnv: newFinishEnv(t)}
	e.repo = filepath.Join(e.dir, "repo")
	git := func(args ...string) {
		c := exec.Command("git", append([]string{"-C", e.repo, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "core.autocrlf=false"}, args...)...)
		if b, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, b)
		}
	}
	commit := func(name string) string {
		if err := os.WriteFile(filepath.Join(e.repo, name), []byte("1.0.0\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		git("add", "-A")
		git("commit", "-q", "-m", name)
		return e.head(t)
	}
	e.old = commit("VERSION")
	e.neu = commit("neu.txt")
	git("branch", "ziel")
	git("reset", "-q", "--hard", e.old)
	for name, c := range map[string]string{
		"go": "#!/usr/bin/env bash\necho \"go $*\" >> \"$PDH_TEST_LOG\"\n[ \"$1\" = env ] && { echo go1.27.0; exit 0; }\n" +
			"if [ -n \"${PDH_TEST_BUILD_FAIL:-}\" ] && [[ \"$*\" == *\"$PDH_TEST_BUILD_FAIL\"* ]]; then exit 1; fi\n" +
			"if [ -n \"${PDH_TEST_BUILD_WAIT:-}\" ]; then : > \"$PDH_TEST_BUILD_WAIT\"; sleep 5; fi\n" +
			"o=''; p=''; for a in \"$@\"; do [ \"$p\" = -o ] && o=\"$a\"; p=\"$a\"; done\nprintf 'gebaut: %s\\n' \"$*\" > \"$o\"; chmod +x \"$o\"\n",
		"systemctl": "#!/usr/bin/env bash\necho \"systemctl $*\" >> \"$PDH_TEST_LOG\"\n" +
			"if [ \"$*\" = 'restart pdh' ]; then echo \"startet: $(cat repo/bin/pdh)\" >> \"$PDH_TEST_LOG\"; exit \"${PDH_TEST_RESTART_RC:-0}\"; fi\n" +
			"case \"$1\" in is-enabled|is-active|cat) exit 1;; esac\nexit 0\n",
		"git": "#!/usr/bin/env bash\nPATH=\"${PATH#*:}\"\nif [[ \"$*\" == *' fetch '* ]]; then printf '%s\\t\\tbranch\\n' " + e.neu +
			" > repo/.git/FETCH_HEAD; exit 0; fi\nexec git \"$@\"\n",
	} {
		if err := os.WriteFile(filepath.Join(e.dir, "stubs", name), []byte(c), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	e.put(t, "pdh", "bisher\n")
	e.put(t, "pdh-data-client-linux-amd64", "client bisher\n")
	e.put(t, "pdh-bildschirmschoner.scr", "schoner bisher\n")
	e.env = `PDH_STAGE_DIR="$PWD/stage" PDH_HA_BIN="$PWD/gibt-es-nicht" PDH_SCHONER_RECORD="$PWD/record/s.txt" `
	return e
}

func (e *swapEnv) bin(name string) string {
	b, _ := os.ReadFile(filepath.Join(e.repo, "bin", name))
	return string(b)
}

func (e *swapEnv) stage(name string) string {
	b, _ := os.ReadFile(filepath.Join(e.dir, "stage", name))
	return string(b)
}

// call: ein Lauf mit eigenem Protokoll.
func (e *swapEnv) call(t *testing.T, args ...string) (log, out string, code int) {
	t.Helper()
	_ = os.Remove(filepath.Join(e.dir, "log"))
	return e.run(t, "0", args...)
}

func (e *swapEnv) prepare(t *testing.T) {
	t.Helper()
	if log, out, code := e.call(t, "--commit", e.neu, "--no-restart"); code != 0 {
		t.Fatalf("Vorbauen: %d %s\n%s", code, out, log)
	}
}

// leftovers: bereitgelegte Dateien, die nach Abschluss oder Verwerfen nicht liegen bleiben dürfen.
func (e *swapEnv) leftovers() (left []string) {
	for _, d := range []string{filepath.Join(e.repo, "bin"), filepath.Join(e.dir, "stage")} {
		m, _ := filepath.Glob(filepath.Join(d, "*.neu"))
		left = append(left, m...)
	}
	if e.stage(".bereit") != "" {
		left = append(left, ".bereit")
	}
	return left
}

func (e *swapEnv) isNew(name string) bool {
	return strings.Contains(e.bin(name), "gebaut: ")
}

func TestPrepareKeepsRunningProgram(t *testing.T) {
	e := newSwapEnv(t)
	e.prepare(t)
	if e.bin("pdh") != "bisher\n" || e.bin("pdh-data-client-linux-amd64") != "client bisher\n" || e.bin("pdh-bildschirmschoner.scr") != "schoner bisher\n" {
		t.Fatalf("vor dem Einsetzen getauscht: %q", e.bin("pdh"))
	}
	if !strings.Contains(e.bin("pdh.neu"), e.neu) || !strings.Contains(e.stage(".bereit"), "commit="+e.neu) {
		t.Fatalf("nicht bereitgelegt: %q %q", e.bin("pdh.neu"), e.stage(".bereit"))
	}
	if e.stage(".built-commit") != "" || e.bin(".built-commit") != "" {
		t.Error("gilt schon als eingesetzt")
	}
	if _, err := os.Stat(filepath.Join(e.dir, "record", "s.txt")); err == nil {
		t.Error("Bildschirmschoner schon festgehalten")
	}
}

func TestFinishSwapsRightBeforeRestart(t *testing.T) {
	e := newSwapEnv(t)
	e.prepare(t)
	e.env += "PDH_FINISH_COMMIT=" + e.neu + " "
	log, out, code := e.call(t, "--finish")
	if code != 0 || strings.Contains(log, "go build") {
		t.Fatalf("Abschluss: %d %s\n%s", code, out, log)
	}
	if !strings.Contains(log, "systemctl restart pdh\nstartet: gebaut: ") {
		t.Errorf("beim Neustart nicht das neue Programm:\n%s", log)
	}
	if !e.isNew("pdh") || !e.isNew("pdh-data-client-linux-amd64") || !e.isNew("pdh-bildschirmschoner.scr") {
		t.Error("nicht alles eingesetzt")
	}
	if b, _ := os.ReadFile(filepath.Join(e.dir, "record", "s.txt")); !strings.Contains(string(b), "commit="+e.neu) {
		t.Errorf("Bildschirmschoner nicht festgehalten: %q", b)
	}
	if left := e.leftovers(); len(left) != 0 {
		t.Errorf("liegen geblieben: %v", left)
	}
	if strings.TrimSpace(e.stage(".built-commit")) != e.neu || !strings.HasPrefix(e.stage(".eingesetzt"), e.neu+" ") {
		t.Errorf("Stand nicht vermerkt: %q %q", e.stage(".built-commit"), e.stage(".eingesetzt"))
	}
	if e.bin("pdh.rueckweg") != "bisher\n" || !strings.HasPrefix(e.stage(".rueckweg"), e.old+" ") {
		t.Errorf("Rückweg fehlt: %q %q", e.bin("pdh.rueckweg"), e.stage(".rueckweg"))
	}
	// wiederholbar (der Agent kann den Lauf nach einem Neustart noch einmal starten)
	if log, out, code = e.call(t, "--finish"); code != 0 || !e.isNew("pdh") {
		t.Fatalf("zweiter Abschluss: %d %s\n%s", code, out, log)
	}
	if e.bin("pdh.rueckweg") != "bisher\n" {
		t.Error("Rückweg überschrieben")
	}
}

// Abbruch im Countdown: nur verwerfen – ohne Bau (geht auch bei vollem Datenträger oder ohne Netz).
func TestUndoAfterPrepareNeedsNoBuild(t *testing.T) {
	e := newSwapEnv(t)
	e.prepare(t)
	log, out, code := e.call(t, "--rollback", e.old, "--no-restart")
	if code != 0 || strings.Contains(log, "go ") || strings.Contains(log, "systemctl") {
		t.Fatalf("Verwerfen: %d %s\n%s", code, out, log)
	}
	if e.bin("pdh") != "bisher\n" || e.head(t) != e.old || len(e.leftovers()) != 0 {
		t.Errorf("Stand: %q %s %v", e.bin("pdh"), e.head(t), e.leftovers())
	}
	// danach geht dasselbe Update noch einmal
	e.prepare(t)
	if _, out, code = e.call(t, "--finish"); code != 0 || !e.isNew("pdh") {
		t.Fatalf("erneut: %d %s", code, out)
	}
	// das neue Programm ist eingesetzt: jetzt muss wirklich gebaut werden
	log, out, code = e.call(t, "--rollback", e.old, "--no-restart")
	if code != 0 || !strings.Contains(log, "./cmd/server") || !strings.Contains(e.bin("pdh"), e.old) {
		t.Fatalf("Zurückdrehen: %d %q %s\n%s", code, e.bin("pdh"), out, log)
	}
}

// Bau unterbrochen (Stromausfall, voller Datenträger): Der Quelltext steht schon neu, das Programm ist alt. Der
// wiederholte Bau weiß trotzdem, welches Programm läuft.
func TestPrepareAgainAfterInterruptedBuild(t *testing.T) {
	e := newSwapEnv(t)
	base := e.env
	e.env += "PDH_TEST_BUILD_FAIL=./cmd/update-agent "
	if _, _, code := e.call(t, "--commit", e.neu, "--no-restart"); code == 0 {
		t.Fatal("Bau hätte scheitern müssen")
	}
	if e.bin("pdh") != "bisher\n" || len(e.leftovers()) != 0 || e.head(t) != e.neu {
		t.Fatalf("nach dem Abbruch: %q %v %s", e.bin("pdh"), e.leftovers(), e.head(t))
	}
	e.env = base
	e.prepare(t)
	log, out, code := e.call(t, "--rollback", e.old, "--no-restart")
	if code != 0 || strings.Contains(log, "go ") || e.bin("pdh") != "bisher\n" {
		t.Fatalf("Verwerfen: %d %s\n%s", code, out, log)
	}
}

// Stromausfall zwischen Einsetzen und Neustart: Der wiederholte Abschluss bringt den Rest nach.
func TestFinishResumesAfterSwap(t *testing.T) {
	e := newSwapEnv(t)
	e.prepare(t)
	if err := os.Rename(filepath.Join(e.repo, "bin", "pdh.neu"), filepath.Join(e.repo, "bin", "pdh")); err != nil {
		t.Fatal(err)
	}
	log, out, code := e.call(t, "--finish")
	if code != 0 || !e.isNew("pdh") || !e.isNew("pdh-data-client-linux-amd64") || len(e.leftovers()) != 0 {
		t.Fatalf("fortgesetzt: %d %s %v\n%s", code, out, e.leftovers(), log)
	}
}

// Bereitgelegtes Programm beschädigt oder weg: ablehnen, nichts anfassen.
func TestFinishRefusesDamagedProgram(t *testing.T) {
	for _, gone := range []bool{false, true} {
		e := newSwapEnv(t)
		e.prepare(t)
		if gone {
			_ = os.Remove(filepath.Join(e.repo, "bin", "pdh.neu"))
		} else {
			e.put(t, "pdh.neu", "halb")
		}
		log, out, code := e.call(t, "--finish")
		if code == 0 || !ha.InstallUnchanged(out) || strings.Contains(log, "systemctl") || e.bin("pdh") != "bisher\n" {
			t.Fatalf("gone=%v: %d %q %s\n%s", gone, code, e.bin("pdh"), out, log)
		}
	}
}

// Erstes Update auf diese Version: gebaut hat das alte Skript (tauscht sofort, schreibt .built-commit); ein altes
// .bereit aus einem früheren Versuch zählt nicht.
func TestFinishAfterOldScript(t *testing.T) {
	e := newSwapEnv(t)
	e.prepare(t)
	stale := e.stage(".bereit")
	if log, out, code := e.call(t, "--rollback", e.old, "--no-restart"); code != 0 {
		t.Fatalf("%d %s\n%s", code, out, log)
	}
	if b, err := exec.Command("git", "-C", e.repo, "reset", "-q", "--hard", e.neu).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, b)
	}
	for name, c := range map[string]string{".bereit": stale, ".built-commit": e.neu + "\n", "update-agent": "agent alt gebaut\n"} {
		if err := os.WriteFile(filepath.Join(e.dir, "stage", name), []byte(c), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	e.put(t, "pdh", "vom alten Skript\n")
	log, out, code := e.call(t, "--finish")
	if code != 0 || !strings.Contains(log, "startet: vom alten Skript") || len(e.leftovers()) != 0 {
		t.Fatalf("Übergang: %d %s %v\n%s", code, out, e.leftovers(), log)
	}
	if !strings.HasPrefix(e.stage(".eingesetzt"), e.neu+" ") {
		t.Errorf("Stand nicht vermerkt: %q", e.stage(".eingesetzt"))
	}
}

// Rückweg: das bisherige Programm kommt ohne Bau zurück, vor der Datenbank und ohne einen Dienst anzufassen.
func TestProgramBack(t *testing.T) {
	e := newSwapEnv(t)
	if _, out, code := e.call(t, "--program-back", e.old); code == 0 || !ha.InstallUnchanged(out) {
		t.Fatalf("ohne Rückweg: %d %s", code, out)
	}
	e.prepare(t)
	if _, out, code := e.call(t, "--finish"); code != 0 {
		t.Fatal(out)
	}
	if _, out, code := e.call(t, "--program-back", e.neu); code == 0 || !e.isNew("pdh") {
		t.Fatalf("falscher Stand: %d %s", code, out)
	}
	for i := 0; i < 2; i++ { // wiederholbar
		log, out, code := e.call(t, "--program-back", e.old)
		if code != 0 || e.bin("pdh") != "bisher\n" || strings.Contains(log, "systemctl") || strings.Contains(log, "go ") {
			t.Fatalf("Lauf %d: %d %q %s\n%s", i, code, e.bin("pdh"), out, log)
		}
	}
	if e.head(t) != e.neu || e.bin("pdh.rueckweg") != "bisher\n" {
		t.Errorf("Quelltext oder Rückweg verändert: %s %q", e.head(t), e.bin("pdh.rueckweg"))
	}
	// ein verändertes Programm wird nicht eingesetzt
	e.put(t, "pdh", "neu\n")
	_ = os.Remove(filepath.Join(e.repo, "bin", "pdh.rueckweg"))
	e.put(t, "pdh.rueckweg", "fremd\n")
	if _, _, code := e.call(t, "--program-back", e.old); code == 0 || e.bin("pdh") != "neu\n" {
		t.Fatalf("fremdes Programm eingesetzt: %d %q", code, e.bin("pdh"))
	}
}

// Ohne --no-restart (Update von Hand, Verbund): gebaut wird neben dem laufenden Programm, scheitert der Bau, bleibt es.
func TestDirectUpdateSwapsBeforeRestart(t *testing.T) {
	e := newSwapEnv(t)
	log, out, code := e.call(t, "--commit", e.neu)
	if code != 0 || !strings.Contains(log, "systemctl restart pdh\nstartet: gebaut: ") || len(e.leftovers()) != 0 {
		t.Fatalf("%d %s %v\n%s", code, out, e.leftovers(), log)
	}
}

// Zweiter Lauf gleichzeitig (Agent und Hand): abgelehnt, bevor etwas geändert ist.
func TestSecondRunRefused(t *testing.T) {
	e := newSwapEnv(t)
	if exec.Command(e.bash, "-c", "command -v flock").Run() != nil {
		t.Skip("flock fehlt")
	}
	script := `export PATH="$PWD/stubs:$PATH" PDH_TEST_LOG="$PWD/log" ` + e.env + ` PDH_AGENT_BIN="$PWD/agent-bin" PDH_UPDATE_MODE=systemd
PDH_TEST_BUILD_WAIT="$PWD/baut" bash repo/install_update.sh --commit ` + e.neu + ` --no-restart > erster 2>&1 & p=$!
for i in $(seq 100); do [ -e baut ] && break; sleep 0.1; done
bash repo/install_update.sh --rollback ` + e.old + ` --no-restart; echo "zweiter: $?"
wait $p; echo "erster: $?"`
	c := exec.Command(e.bash, "-c", script)
	c.Dir = e.dir
	b, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("%v %s", err, b)
	}
	if out := string(b); !strings.Contains(out, "zweiter: 1") || !strings.Contains(out, "erster: 0") || !ha.InstallUnchanged(out) {
		t.Fatal(out)
	}
	if e.head(t) != e.neu || !strings.Contains(e.stage(".bereit"), e.neu) {
		t.Errorf("erster Lauf gestört: %s", e.head(t))
	}
}
