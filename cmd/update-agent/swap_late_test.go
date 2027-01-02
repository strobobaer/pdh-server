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
			"o=''; p=''; for a in \"$@\"; do [ \"$p\" = -o ] && o=\"$a\"; p=\"$a\"; done\nprintf '#! gebaut: %s\\n' \"$*\" > \"$o\"; chmod +x \"$o\"\n",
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

func (e *swapEnv) putStage(t *testing.T, name, c string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(e.dir, "stage", name), []byte(c), 0o755); err != nil {
		t.Fatal(err)
	}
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
	if !strings.Contains(log, "systemctl restart pdh\nstartet: #! gebaut: ") {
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
	if e.stage("programm.rueckweg") != "bisher\n" || !strings.HasPrefix(e.stage(".rueckweg"), e.old+" ") {
		t.Errorf("Rückweg fehlt: %q %q", e.stage("programm.rueckweg"), e.stage(".rueckweg"))
	}
	// wiederholbar (der Agent kann den Lauf nach einem Neustart noch einmal starten)
	if log, out, code = e.call(t, "--finish"); code != 0 || !e.isNew("pdh") {
		t.Fatalf("zweiter Abschluss: %d %s\n%s", code, out, log)
	}
	if e.stage("programm.rueckweg") != "bisher\n" {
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
			_ = os.Remove(filepath.Join(e.dir, "stage", "programm.neu"))
		} else {
			e.putStage(t, "programm.neu", "halb")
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
	for name, c := range map[string]string{".bereit": stale, ".built-commit": e.neu + "\n", "update-agent": "#! agent alt gebaut\n"} {
		if err := os.WriteFile(filepath.Join(e.dir, "stage", name), []byte(c), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	e.put(t, "pdh", "#! vom alten Skript\n")
	log, out, code := e.call(t, "--finish")
	if code != 0 || !strings.Contains(log, "startet: #! vom alten Skript") || len(e.leftovers()) != 0 {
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
	if e.head(t) != e.neu || e.stage("programm.rueckweg") != "bisher\n" {
		t.Errorf("Quelltext oder Rückweg verändert: %s %q", e.head(t), e.stage("programm.rueckweg"))
	}
	// ein verändertes Programm wird nicht eingesetzt
	e.put(t, "pdh", "neu\n")
	e.putStage(t, "programm.rueckweg", "fremd\n")
	if _, _, code := e.call(t, "--program-back", e.old); code == 0 || e.bin("pdh") != "neu\n" {
		t.Fatalf("fremdes Programm eingesetzt: %d %q", code, e.bin("pdh"))
	}
}

// Unter der Startsperre: zurück und wieder vor ergibt dieselben Bytes; alles andere lehnt ab und ändert nichts.
func TestProgramBackAndForth(t *testing.T) {
	e := newSwapEnv(t)
	e.prepare(t)
	if _, out, code := e.call(t, "--finish"); code != 0 {
		t.Fatal(out)
	}
	neu := e.bin("pdh")
	if err := os.WriteFile(filepath.Join(e.dir, "sperre.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.env += `PDH_START_LOCK_FILE="$PWD/sperre.json" `
	stand := func() string {
		s := e.head(t) + e.bin("pdh")
		for _, n := range []string{".bereit", ".eingesetzt", ".rueckweg", ".vorwaerts", ".built-commit", "programm.rueckweg", "programm.vorwaerts"} {
			s += "|" + e.stage(n)
		}
		return s
	}
	before := stand()
	for _, args := range [][]string{nil, {"--commit", e.neu}, {"--commit", e.neu, "--no-restart"}, {"--rollback", e.old}, {"--rollback", e.old, "--no-restart"},
		{"--finish"}, {"--program-back", "deadbeefdeadbeef"}} {
		log, out, code := e.call(t, args...)
		if code == 0 || !ha.InstallUnchanged(out) || strings.Contains(log, "systemctl restart") || stand() != before {
			t.Fatalf("%v: %d %s\n%s", args, code, out, log)
		}
	}
	for i := 0; i < 2; i++ {
		for _, step := range []struct{ commit, want string }{{e.old, "bisher\n"}, {e.neu, neu}} {
			log, out, code := e.call(t, "--program-back", step.commit)
			if code != 0 || e.bin("pdh") != step.want || strings.Contains(log, "systemctl restart") || !strings.HasPrefix(e.stage(".eingesetzt"), step.commit+" ") {
				t.Fatalf("Lauf %d auf %s: %d %q %s", i, step.commit, code, e.bin("pdh"), out)
			}
		}
	}
	// unterbrochen zwischen Umbenennen und Vermerk: Das jetzige Programm ist trotzdem bekannt (es ist aufgehoben)
	e.put(t, "pdh", "bisher\n")
	if _, out, code := e.call(t, "--program-back", e.neu); code != 0 || e.bin("pdh") != neu {
		t.Fatalf("nach Unterbrechung: %d %s", code, out)
	}
	// ein drittes Programm wird nicht verworfen
	e.put(t, "pdh", "drittes\n")
	before = stand()
	if _, out, code := e.call(t, "--program-back", e.old); code == 0 || !ha.InstallUnchanged(out) || stand() != before {
		t.Fatalf("drittes Programm: %d %s", code, out)
	}
	// verdrängtes Programm beschädigt: nicht einsetzen
	e.put(t, "pdh", "bisher\n")
	e.putStage(t, "programm.vorwaerts", "halb")
	if _, out, code := e.call(t, "--program-back", e.neu); code == 0 || !ha.InstallUnchanged(out) || e.bin("pdh") != "bisher\n" {
		t.Fatalf("beschädigt: %d %s", code, out)
	}
}

// Ohne --no-restart (Update von Hand, Verbund): gebaut wird neben dem laufenden Programm, scheitert der Bau, bleibt es.
func TestDirectUpdateSwapsBeforeRestart(t *testing.T) {
	e := newSwapEnv(t)
	log, out, code := e.call(t, "--commit", e.neu)
	if code != 0 || !strings.Contains(log, "systemctl restart pdh\nstartet: #! gebaut: ") || len(e.leftovers()) != 0 {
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

// Der Dienstbenutzer tauscht die Kopie in bin/ nach dem Bau aus: Eingesetzt wird trotzdem das gebaute Programm.
func TestFinishUsesProtectedCopy(t *testing.T) {
	e := newSwapEnv(t)
	e.prepare(t)
	built := e.stage("programm.neu")
	e.put(t, "pdh.neu", "untergeschoben\n")
	if _, out, code := e.call(t, "--finish"); code != 0 || built == "" || e.bin("pdh") != built {
		t.Fatalf("%d %q %s", code, e.bin("pdh"), out)
	}
}

// Das bisherige Programm ist schon nach dem Bau für den Rückweg aufgehoben, nicht erst in der Sperre.
func TestPrepareKeepsWayBack(t *testing.T) {
	e := newSwapEnv(t)
	e.prepare(t)
	if e.stage("programm.rueckweg") != "bisher\n" || !strings.HasPrefix(e.stage(".rueckweg"), e.old+" ") {
		t.Fatalf("%q %q", e.stage("programm.rueckweg"), e.stage(".rueckweg"))
	}
	// Fehlt die Kopie beim Einsetzen, wird sie vor dem Tausch neu angelegt.
	_ = os.Remove(filepath.Join(e.dir, "stage", "programm.rueckweg"))
	if _, out, code := e.call(t, "--finish"); code != 0 || !e.isNew("pdh") || e.stage("programm.rueckweg") != "bisher\n" {
		t.Fatalf("%d %s", code, out)
	}
}

func (e *swapEnv) withHA(t *testing.T) {
	t.Helper()
	e.env += `PDH_HA_BIN="$PWD/pdh-ha" `
	// wie das echte Skript: --install-built verbraucht pdh-ha.neu
	p := filepath.Join(e.repo, "scripts", "install-pdh-ha.sh")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(string(b)+"case \"$*\" in *--install-built*) rm -f \"$PDH_STAGE_DIR/pdh-ha.neu\";; esac\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	c := exec.Command("git", "-C", e.repo, "-c", "core.autocrlf=false", "update-index", "--assume-unchanged", "scripts/install-pdh-ha.sh")
	if b, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, b)
	}
}

// W1: abgebrochen, nachdem pdh-ha schon eingesetzt war: Der wiederholte Abschluss läuft durch.
func TestFinishAgainAfterPdhHAInstalled(t *testing.T) {
	e := newSwapEnv(t)
	e.withHA(t)
	e.prepare(t)
	ready := e.stage(".bereit")
	if ready == "" || e.stage("pdh-ha.neu") == "" {
		t.Fatal("nicht vorbereitet")
	}
	if _, out, code := e.call(t, "--finish"); code != 0 {
		t.Fatal(out)
	}
	// Stand wie nach dem Abbruch vor dem letzten Vermerk
	e.putStage(t, ".bereit", ready)
	_ = os.Remove(filepath.Join(e.dir, "stage", ".built-commit"))
	_ = os.Remove(filepath.Join(e.dir, "stage", "pdh-ha.neu"))
	log, out, code := e.call(t, "--finish")
	if code != 0 || !strings.Contains(log, "systemctl restart pdh\n") || strings.Contains(log, "--install-built") || strings.TrimSpace(e.stage(".built-commit")) != e.neu {
		t.Fatalf("%d %s\n%s", code, out, log)
	}
}

// Fehlt pdh-ha.neu, bevor etwas eingesetzt ist, bleibt es bei der Ablehnung.
func TestFinishWithoutPdhHARefused(t *testing.T) {
	e := newSwapEnv(t)
	e.withHA(t)
	e.prepare(t)
	_ = os.Remove(filepath.Join(e.dir, "stage", "pdh-ha.neu"))
	if _, out, code := e.call(t, "--finish"); code == 0 || !ha.InstallUnchanged(out) || e.bin("pdh") != "bisher\n" {
		t.Fatalf("%d %s", code, out)
	}
}

// W2: Ein Hintergrundprozess von git darf die Sperre nicht festhalten.
func TestLockNotInherited(t *testing.T) {
	e := newSwapEnv(t)
	if exec.Command(e.bash, "-c", "command -v flock").Run() != nil {
		t.Skip("flock fehlt")
	}
	p := filepath.Join(e.dir, "stubs", "git")
	b, _ := os.ReadFile(p)
	s := strings.Replace(string(b), "exec git", "[[ \"$*\" != *merge* ]] || { sleep 20 >/dev/null 2>&1 & }\nexec git", 1)
	if err := os.WriteFile(p, []byte(s), 0o755); err != nil {
		t.Fatal(err)
	}
	e.prepare(t)
	if _, out, code := e.call(t, "--rollback", e.old, "--no-restart"); code != 0 {
		t.Fatalf("%d %s", code, out)
	}
	if s := readRepoFile(t, "../../install_update.sh"); strings.Count(s, "-c gc.auto=0 -c maintenance.auto=false") != 2 {
		t.Error("Aufräumen von git nicht abgeschaltet")
	}
}

// jobOpen: Der Auftrag des Agenten ist offen; der Dienst meldet active als Zustand.
func (e *swapEnv) jobOpen(t *testing.T, active string, agentPID string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(e.dir, "job.json"), []byte("{\n  \"job\": {\n    \"Phase\": \"countdown\"\n  }\n}"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(e.dir, "stubs", "systemctl")
	b, _ := os.ReadFile(p)
	s := strings.Replace(string(b), "#!/usr/bin/env bash\n", "#!/usr/bin/env bash\ncase \"$*\" in \"show -p ActiveState --value pdh-update-agent\") echo "+active+"; exit 0;; \"show -p MainPID --value pdh-update-agent\") echo "+agentPID+"; exit 0;; esac\n", 1)
	if err := os.WriteFile(p, []byte(s), 0o755); err != nil {
		t.Fatal(err)
	}
	e.env += `PDH_JOB_FILE="$PWD/job.json" `
}

// Aufruf von Hand, während der Agent einen Auftrag führt: abgelehnt. Bei totem Agenten bleibt er möglich.
func TestManualRunDuringJob(t *testing.T) {
	for _, tc := range []struct {
		name, active, env string
		args              []string
		ok                bool
	}{
		{"von Hand", "active", "", nil, false},
		{"von Hand zurück", "active", "", []string{"--rollback", "ALT", "--no-restart"}, false},
		{"Agent tot", "failed", "", nil, true},
		{"Agent selbst", "active", "PDH_UPDATE_AGENT_PROTO=2 ", nil, true},
	} {
		e := newSwapEnv(t)
		e.jobOpen(t, tc.active, "4194303") // nie 1: So heißt in Git Bash der eigene Elternprozess
		e.env += tc.env
		args := []string{"--commit", e.neu, "--no-restart"}
		if tc.args != nil {
			args = append([]string{tc.args[0], e.old}, tc.args[2:]...)
		}
		log, out, code := e.call(t, args...)
		if (code == 0) != tc.ok || !tc.ok && (!ha.InstallUnchanged(out) || strings.Contains(log, "go build") || e.head(t) != e.old) {
			t.Errorf("%s: %d %s", tc.name, code, out)
		}
	}
}

// Ein älterer Agent ruft dieses Skript auf: Er würde nach einem Stromausfall eine überholte Kopie zurückspielen.
// Vor jeder Änderung ablehnen und sagen, was zu tun ist. Abschluss und Zurückdrehen bleiben ihm möglich.
func TestOldAgentWithNewScriptRefused(t *testing.T) {
	e := newSwapEnv(t)
	e.jobOpen(t, "active", "$(ps -o ppid= -p $(ps -o ppid= -p $PPID) 2>/dev/null || echo 0)")
	if exec.Command(e.bash, "-c", "ps -o ppid= -p $$").Run() != nil {
		t.Skip("ps kennt -o nicht")
	}
	_, out, code := e.call(t, "--commit", e.neu, "--no-restart")
	if code == 0 || !ha.InstallUnchanged(out) || !strings.Contains(out, "systemctl restart pdh-update-agent") || e.head(t) != e.old {
		t.Fatalf("%d %s", code, out)
	}
	if _, out, code = e.call(t, "--rollback", e.old, "--no-restart"); code != 0 {
		t.Fatalf("Zurückdrehen: %d %s", code, out)
	}
}

// --rollback von Hand: deutlich sagen, dass die Datenbank bleibt. Der Agent spielt sie selbst zurück, kein Hinweis.
func TestManualRollbackWarnsAboutDatabase(t *testing.T) {
	e := newSwapEnv(t)
	e.prepare(t)
	if _, out, code := e.call(t, "--finish"); code != 0 {
		t.Fatal(out)
	}
	_, out, code := e.call(t, "--rollback", e.old)
	if code != 0 || strings.Count(out, "NICHT die Datenbank") != 2 || !strings.HasSuffix(strings.TrimSpace(out), "Updated to "+e.old+".") {
		t.Fatalf("%d %s", code, out)
	}
	e.env += "PDH_UPDATE_AGENT_PROTO=2 "
	if _, out, _ = e.call(t, "--rollback", e.old); strings.Contains(out, "NICHT die Datenbank") {
		t.Error(out)
	}
}

// Wichtig 2: Bricht der Abschluss nach dem Einsetzen ab, gilt der Stand nicht als vollständig.
func TestCompleteOnlyAtEnd(t *testing.T) {
	e := newSwapEnv(t)
	e.prepare(t)
	base := e.env
	e.env += "PDH_TEST_RESTART_RC=1 "
	if _, _, code := e.call(t, "--finish"); code == 0 {
		t.Fatal("hätte scheitern müssen")
	}
	if !e.isNew("pdh") || !strings.HasPrefix(e.stage(".eingesetzt"), e.neu+" ") || e.stage(".built-commit") != "" || e.stage(".bereit") == "" {
		t.Fatalf("%q %q %q", e.stage(".eingesetzt"), e.stage(".built-commit"), e.stage(".bereit"))
	}
	e.env = base
	if _, out, code := e.call(t, "--finish"); code != 0 || strings.TrimSpace(e.stage(".built-commit")) != e.neu {
		t.Fatalf("%d %s", code, out)
	}
}

// Klein 1: abgebrochen zwischen Umbenennen und Eintrag des Bildschirmschoners.
func TestScreensaverRecordCaughtUp(t *testing.T) {
	e := newSwapEnv(t)
	e.prepare(t)
	if err := os.Rename(filepath.Join(e.repo, "bin", "pdh-bildschirmschoner.scr.neu"), filepath.Join(e.repo, "bin", "pdh-bildschirmschoner.scr")); err != nil {
		t.Fatal(err)
	}
	if _, out, code := e.call(t, "--finish"); code != 0 {
		t.Fatal(out)
	}
	if b, _ := os.ReadFile(filepath.Join(e.dir, "record", "s.txt")); !strings.Contains(string(b), "commit="+e.neu) {
		t.Errorf("nicht nachgetragen: %q", b)
	}
}

// K1: Bau nach einem Stromausfall wiederholt, das Netz fehlt noch: Der Quelltext ist schon da.
func TestRepeatedPrepareWithoutNetwork(t *testing.T) {
	e := newSwapEnv(t)
	base := e.env
	e.env += "PDH_TEST_BUILD_FAIL=./cmd/update-agent "
	if _, _, code := e.call(t, "--commit", e.neu, "--no-restart"); code == 0 {
		t.Fatal("Bau hätte scheitern müssen")
	}
	e.env = base
	p := filepath.Join(e.dir, "stubs", "git")
	b, _ := os.ReadFile(p)
	if err := os.WriteFile(p, []byte(strings.Replace(string(b), "then printf", "then exit 128; printf", 1)), 0o755); err != nil {
		t.Fatal(err)
	}
	e.prepare(t)
}

// Wichtig 5: Die Sicherung im Verbund wird vor dem Zurückspielen gegen ihre Prüfsumme geprüft.
func TestClusterRestoreChecksSum(t *testing.T) {
	for _, damaged := range []bool{false, true} {
		e := newSwapEnv(t)
		e.withHA(t)
		e.env += "PDH_UPDATE_GUARD_JOB=j1 PDH_TEST_RESTART_RC=1 "
		if damaged { // beim Neustart ist die Sicherung schon ausgetauscht
			p := filepath.Join(e.dir, "stubs", "systemctl")
			b, _ := os.ReadFile(p)
			s := strings.Replace(string(b), "then echo", "then rm -f repo/bin/pdh.vorher; echo fremd > repo/bin/pdh.vorher; echo", 1)
			if err := os.WriteFile(p, []byte(s), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		_, out, code := e.call(t, "--commit", e.neu)
		if code == 0 || strings.Contains(out, "Zurueckspielen gescheitert") != damaged || (e.bin("pdh") == "bisher\n") == damaged {
			t.Errorf("damaged=%v: %d %q %s", damaged, code, e.bin("pdh"), out)
		}
	}
}

// N1: Der Quelltext steht schon auf der Spitze des Zweigs. Ein älterer oder unbekannter Commit wird abgelehnt, nicht
// still durch die Spitze ersetzt.
func TestCommitCheckedAtBranchTip(t *testing.T) {
	for _, guard := range []bool{false, true} {
		for _, unknown := range []bool{false, true} {
			e := newSwapEnv(t)
			if guard {
				e.withHA(t)
				e.env += "PDH_UPDATE_GUARD_JOB=j1 "
			}
			if b, err := exec.Command("git", "-C", e.repo, "-c", "core.autocrlf=false", "reset", "-q", "--keep", e.neu).CombinedOutput(); err != nil {
				t.Fatalf("%v %s", err, b)
			}
			want, msg := e.old, "ist nicht neuer als der installierte Stand"
			if unknown {
				want, msg = "deadbeefdeadbeef", "Ziel nicht im Update-Zweig"
			}
			log, out, code := e.call(t, "--commit", want)
			if code == 0 || !strings.Contains(out, msg) || !ha.InstallUnchanged(out) || strings.Contains(log, "go build") ||
				strings.Contains(log, "restart pdh") || e.bin("pdh") != "bisher\n" || e.head(t) != e.neu {
				t.Errorf("guard=%v unknown=%v: %d %s\n%s", guard, unknown, code, out, log)
			}
		}
	}
}

// N2: Lässt sich das Programm nicht bereitlegen, wird vor der Freigabe zum Neustart abgebrochen.
func TestPlaceFailsBeforeRelease(t *testing.T) {
	e := newSwapEnv(t)
	e.withHA(t)
	e.env += "PDH_UPDATE_GUARD_JOB=j1 "
	e.prepare(t)
	p := filepath.Join(e.repo, "bin", "pdh.neu")
	_ = os.Remove(p)
	if err := os.MkdirAll(filepath.Join(p, "x"), 0o755); err != nil { // weder ersetzbar noch beschreibbar
		t.Fatal(err)
	}
	// pdh-ha vermerkt jede Nachfrage
	if err := os.WriteFile(filepath.Join(e.dir, "pdh-ha"), []byte("#!/usr/bin/env bash\necho \"pdh-ha $*\" >> \"$PDH_TEST_LOG\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	log, out, code := e.call(t, "--finish")
	if code == 0 || !strings.Contains(out, "es laeuft weiter das bisherige Programm") || strings.Contains(log, "--restart") ||
		strings.Contains(log, "restart pdh") || e.bin("pdh") != "bisher\n" || e.head(t) != e.old {
		t.Errorf("%d %s\n%s", code, out, log)
	}
}
