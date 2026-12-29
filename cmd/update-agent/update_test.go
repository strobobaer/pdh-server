package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"pdh/internal/ha"
)

func readRepoFile(t *testing.T, f string) string {
	t.Helper()
	b, err := os.ReadFile(f)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

func TestInstallScriptCommitGuard(t *testing.T) {
	s := readRepoFile(t, "../../install_update.sh")
	drBashSyntax(t, "install_update", s)
	anc := strings.Index(s, "merge-base --is-ancestor")
	merge := strings.Index(s, "merge --ff-only")
	if anc < 0 || merge < 0 || anc > merge {
		t.Fatalf("merge-base --is-ancestor (%d) muss vor merge --ff-only (%d) stehen", anc, merge)
	}
	if !strings.Contains(s, "Ziel nicht im Update-Zweig") {
		t.Error("Abbruchmeldung „Ziel nicht im Update-Zweig“ fehlt")
	}
	// Nur vorwärts: installierter Stand Vorfahre des Ziels, vor dem Zusammenführen
	if fwd := strings.Index(s, `merge-base --is-ancestor "$current" "$target"`); fwd < 0 || fwd > merge || !strings.Contains(s, "nicht neuer als der installierte Stand") {
		t.Errorf("Prüfung „Ziel neuer als installierter Stand“ fehlt bzw. steht nach merge --ff-only (%d/%d)", fwd, merge)
	}
	// Die Prüfung steht vor jeder Änderung (vor Bau und Neustart).
	if build := strings.Index(s, "go build"); build < anc {
		t.Error("Bau steht vor der Zielprüfung")
	}
	for _, flag := range []string{"--commit", "--rollback", "--no-restart", "--finish"} {
		if !strings.Contains(s, flag) {
			t.Errorf("Schalter %s fehlt", flag)
		}
	}
}

func TestInstallScriptBranch(t *testing.T) {
	s := readRepoFile(t, "../../install_update.sh")
	if !strings.Contains(s, `branch="${PDH_UPDATE_BRANCH:-main}"`) {
		t.Error("Update-Zweig nicht aus PDH_UPDATE_BRANCH")
	}
	if !strings.Contains(s, `fetch --prune origin "$branch"`) {
		t.Error("fetch nicht auf den Update-Zweig")
	}
	if strings.Contains(s, "fetch --prune origin main") {
		t.Error("fester Zweig main im fetch")
	}
}

func TestInstallScriptRollbackGuard(t *testing.T) {
	s := readRepoFile(t, "../../install_update.sh")
	cat := strings.Index(s, "cat-file -e")
	reset := strings.Index(s, "reset --hard")
	if cat < 0 || reset < 0 || cat > reset {
		t.Fatalf("cat-file -e (%d) muss vor reset --hard (%d) stehen", cat, reset)
	}
}

func TestInstallScriptNoRestartAndFinish(t *testing.T) {
	s := readRepoFile(t, "../../install_update.sh")
	if !strings.Contains(s, "--build-only") || !strings.Contains(s, "--install-built") {
		t.Error("pdh-ha wird nicht vorab gebaut / fertig eingesetzt")
	}
	h := readRepoFile(t, "../../scripts/install-pdh-ha.sh")
	drBashSyntax(t, "install-pdh-ha", h)
	for _, w := range []string{"--build-only", "--install-built", "bin/pdh-ha.neu"} {
		if !strings.Contains(h, w) {
			t.Errorf("install-pdh-ha.sh ohne %q", w)
		}
	}
}

func testUpdateAgent(t *testing.T) (*updateAgent, chan []string) {
	t.Helper()
	t.Setenv("PDH_DR_STATE_DIR", t.TempDir())
	ch := make(chan []string, 1)
	a := &updateAgent{mode: "systemd"}
	a.updateRun = func(args []string) { ch <- args }
	return a, ch
}

func postUpdate(a *updateAgent, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	a.updateHandler(rec, httptest.NewRequest(http.MethodPost, "/v1/update", strings.NewReader(body)))
	return rec
}

func TestUpdateHandlerBody(t *testing.T) {
	sha := strings.Repeat("ab", 20)
	cases := []struct {
		body string
		want string
	}{
		{``, ""},
		{`{}`, ""},
		{`{"commit":"` + sha + `"}`, "--commit " + sha},
		{`{"commit":"abc1234","no_restart":true}`, "--commit abc1234 --no-restart"},
		{`{"rollback":"` + sha + `"}`, "--rollback " + sha},
		{`{"rollback":"abc1234","no_restart":true}`, "--rollback abc1234 --no-restart"},
		{`{"finish":true}`, "--finish"},
	}
	for _, c := range cases {
		a, ch := testUpdateAgent(t)
		rec := postUpdate(a, c.body)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("%q: Status %d %s", c.body, rec.Code, rec.Body.String())
		}
		select {
		case args := <-ch:
			if got := strings.Join(args, " "); got != c.want {
				t.Errorf("%q: Argumente %q, erwartet %q", c.body, got, c.want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%q: runUpdate nicht aufgerufen", c.body)
		}
	}
	for _, bad := range []string{
		`{"commit":"xyz"}`, `{"commit":"abc12"}`, `{"commit":"ABCDEF1"}`, `{"commit":"abc1234; rm -rf /"}`,
		`{"rollback":"--hard"}`, `{"commit":"abc1234","rollback":"abc1234"}`,
		`{"finish":true,"commit":"abc1234"}`, `{"finish":true,"no_restart":true}`, `{"commit":`,
	} {
		a, ch := testUpdateAgent(t)
		if rec := postUpdate(a, bad); rec.Code != http.StatusBadRequest {
			t.Errorf("%q: Status %d, erwartet 400", bad, rec.Code)
		}
		select {
		case <-ch:
			t.Errorf("%q: Skript trotz ungültiger Eingabe gestartet", bad)
		default:
		}
	}
}

func TestUpdateHandlerRunningBeforeAnswerAndConflict(t *testing.T) {
	a, ch := testUpdateAgent(t)
	a.status = jobStatus{Success: true, Output: "alt"}
	rec := postUpdate(a, `{"commit":"abc1234"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatal(rec.Code)
	}
	a.mu.RLock()
	st := a.status
	a.mu.RUnlock()
	if !st.Running || st.Commit != "abc1234" || st.Op != "install" || st.Success || st.Output != "" || st.StartedAt.IsZero() {
		t.Fatalf("Status nach 202: %+v", st)
	}
	<-ch
	rec = postUpdate(a, `{"commit":"def5678"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("Status %d, erwartet 409", rec.Code)
	}
	var body struct{ Error, Commit, Op string }
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Error != "Update läuft bereits" || body.Commit != "abc1234" || body.Op != "install" {
		t.Fatalf("409-Rumpf: %s", rec.Body.String())
	}
}

func TestUpdateHandlerDocker(t *testing.T) {
	a := &updateAgent{mode: "docker"}
	for _, b := range []string{`{"commit":"abc1234"}`, `{"rollback":"abc1234"}`, `{"finish":true}`, `{"no_restart":true}`} {
		if rec := postUpdate(a, b); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: Docker-Modus Status %d, erwartet 400", b, rec.Code)
		}
	}
}

func TestUpdateStatusPersisted(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PDH_DR_STATE_DIR", dir)
	a := &updateAgent{mode: "systemd"}
	a.status = jobStatus{Success: true, Output: "Updated to abc.", Commit: "abc1234", StartedAt: time.Now().UTC(), FinishedAt: time.Now().UTC()}
	a.saveUpdateStatus()
	if _, err := os.Stat(filepath.Join(dir, "update-status.json")); err != nil {
		t.Fatal(err)
	}
	b := &updateAgent{mode: "systemd"}
	b.loadUpdateStatus()
	if b.status.Commit != "abc1234" || !b.status.Success || b.status.Running || b.status.Output != "Updated to abc." {
		t.Fatalf("geladen: %+v", b.status)
	}

	// Lief beim Absturz noch: nicht mehr „läuft“, nicht erfolgreich, mit Hinweis.
	a.status = jobStatus{Running: true, Commit: "abc1234", Output: "baue ...", StartedAt: time.Now().UTC()}
	a.saveUpdateStatus()
	c := &updateAgent{mode: "systemd"}
	c.loadUpdateStatus()
	if c.status.Running || c.status.Success || !strings.Contains(c.status.Output, "Agent neu gestartet") || c.status.FinishedAt.IsZero() {
		t.Fatalf("abgebrochener Lauf: %+v", c.status)
	}

	// Endzeile des Skripts vorhanden: Erfolg.
	a.status = jobStatus{Running: true, Output: "x\nUpdated to abc1234.\n"}
	a.saveUpdateStatus()
	d := &updateAgent{mode: "systemd"}
	d.loadUpdateStatus()
	if d.status.Running || !d.status.Success {
		t.Fatalf("fertiger Lauf: %+v", d.status)
	}

	// Fehlende oder kaputte Datei: leerer Status.
	_ = os.WriteFile(filepath.Join(dir, "update-status.json"), []byte("{kaputt"), 0o600)
	e := &updateAgent{mode: "systemd"}
	e.loadUpdateStatus()
	if e.status.Running || e.status.Output != "" {
		t.Fatalf("kaputte Datei: %+v", e.status)
	}
}

// --- Verhalten von install_update.sh --finish (echtes bash, Stub-Programme) ---

// findBash bevorzugt Git Bash (unter Windows liegt sonst ggf. WSL-bash im Pfad).
func findBash(t *testing.T) string {
	t.Helper()
	for _, c := range []string{`C:\Program Files\Git\bin\bash.exe`, `C:\Program Files (x86)\Git\bin\bash.exe`} {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	b, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash fehlt")
	}
	return b
}

type finishEnv struct {
	bash, dir string
	env       string // weitere Zuweisungen vor dem Aufruf (spätere gelten), z. B. PDH_SSL_DIR=…
}

func newFinishEnv(t *testing.T) *finishEnv {
	t.Helper()
	bash := findBash(t)
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git fehlt")
	}
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	for _, d := range []string{filepath.Join(repo, "scripts"), filepath.Join(repo, "bin"), filepath.Join(dir, "stubs")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	w := func(p, c string) {
		if err := os.WriteFile(p, []byte(c), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	w(filepath.Join(repo, "install_update.sh"), readRepoFile(t, "../../install_update.sh"))
	w(filepath.Join(repo, "scripts", "install-pdh-ha.sh"), "#!/usr/bin/env bash\necho \"install-pdh-ha $*\" >> \"$PDH_TEST_LOG\"\ncase \"$*\" in *--build-only*) if [ -n \"${PDH_STAGE_DIR:-}\" ]; then printf '#!/bin/sh\\n' > \"$PDH_STAGE_DIR/pdh-ha.neu\"; chmod +x \"$PDH_STAGE_DIR/pdh-ha.neu\"; fi;; esac\n")
	w(filepath.Join(repo, "scripts", "pdh-os-update"), readRepoFile(t, "../../scripts/pdh-os-update"))
	w(filepath.Join(repo, ".gitignore"), "bin/\n")
	stub := func(name, body string) { w(filepath.Join(dir, "stubs", name), "#!/usr/bin/env bash\n"+body+"\n") }
	// is-enabled/is-active (nginx): PDH_TEST_NGINX_RC steuert den Ausgang (0 = läuft); ohne: wahr erst nach enable
	stub("systemctl", `echo "systemctl $*" >> "$PDH_TEST_LOG"; case "$1" in enable) : > "$PWD/nginx-an";; is-enabled|is-active) [ -n "${PDH_TEST_NGINX_RC:-}" ] && exit "$PDH_TEST_NGINX_RC"; [ -f "$PWD/nginx-an" ]; exit $?;; esac`)
	// apt-get läuft über systemd-run: PDH_TEST_APT_RC steuert nur dessen Ausgang
	stub("systemd-run", `echo "systemd-run $*" >> "$PDH_TEST_LOG"; case "$*" in *"install -y nginx"*) [ "${PDH_TEST_APT_RC:-0}" = 0 ] && { printf "#!/bin/sh\n" > "$PWD/stubs/nginx-neu"; chmod +x "$PWD/stubs/nginx-neu"; };; esac; case "$*" in *apt-get*) exit "${PDH_TEST_APT_RC:-0}";; *pdh-os-script-*) exit "${PDH_TEST_OS_RC:-0}";; esac; exit "${PDH_TEST_SD_RC:-0}"`)
	stub("go", `echo "go $*" >> "$PDH_TEST_LOG"; exit 1`)
	stub("nginx", `exit 0`) // nur gefunden, wenn ein Test PDH_NGINX_BIN=nginx setzt
	w(filepath.Join(dir, "pdh-ha"), "#!/usr/bin/env bash\nif [ \"$1\" = status ]; then echo \"$PDH_TEST_HA_STATUS\"; fi\nexit 0\n")
	git := func(args ...string) {
		c := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "core.autocrlf=false"}, args...)...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git("init", "-q")
	git("add", "-A")
	git("commit", "-q", "-m", "x")
	git("remote", "add", "origin", "https://github.com/strobobaer/pdh-server.git")
	return &finishEnv{bash: bash, dir: dir}
}

func (e *finishEnv) head(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("git", "-C", filepath.Join(e.dir, "repo"), "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func (e *finishEnv) put(t *testing.T, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(e.dir, "repo", "bin", name), []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

// run startet install_update.sh mit den Stubs im PATH; liefert Protokoll, Ausgabe und Exitcode.
func (e *finishEnv) run(t *testing.T, sdRC string, args ...string) (log, out string, code int) {
	t.Helper()
	script := `PATH="$PWD/stubs:$PATH" PDH_TEST_LOG="$PWD/log" PDH_HA_BIN="$PWD/pdh-ha" PDH_AGENT_BIN="$PWD/agent-bin" ` +
		`PDH_SSL_DIR="$PWD/ssl-nicht-da" PDH_NGINX_BIN=pdh-test-kein-nginx ` + e.env + ` ` +
		`PDH_UPDATE_MODE=systemd PDH_TEST_SD_RC=` + sdRC + ` bash ./repo/install_update.sh "$@"`
	c := exec.Command(e.bash, append([]string{"-c", script, "x"}, args...)...)
	c.Dir = e.dir
	b, err := c.CombinedOutput()
	out = string(b)
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	lb, _ := os.ReadFile(filepath.Join(e.dir, "log"))
	return string(lb), out, code
}

func TestFinishRefusesMissingFilesBeforeRestart(t *testing.T) {
	e := newFinishEnv(t)
	log, out, code := e.run(t, "0", "--finish")
	if code == 0 || !strings.Contains(out, "bin/pdh") {
		t.Fatalf("Abschluss ohne bin/pdh: code %d, %s", code, out)
	}
	if strings.Contains(log, "systemctl") || strings.Contains(log, "systemd-run") || strings.Contains(log, "install-pdh-ha") {
		t.Fatalf("Dienst vor der Prüfung angefasst:\n%s", log)
	}
	// pdh-ha.neu fehlt (pdh-ha ist eingerichtet)
	e.put(t, "pdh", "#!/bin/sh\n")
	e.put(t, "update-agent", "#!/bin/sh\n")
	e.put(t, ".built-commit", e.head(t)+"\n")
	log, out, code = e.run(t, "0", "--finish")
	if code == 0 || !strings.Contains(out, "pdh-ha.neu") || strings.Contains(log, "systemctl") {
		t.Fatalf("Abschluss ohne pdh-ha.neu: code %d, %s\n%s", code, out, log)
	}
	// gebaut aus anderem Stand
	e.put(t, "pdh-ha.neu", "#!/bin/sh\n")
	e.put(t, ".built-commit", "0000000000000000000000000000000000000000\n")
	log, out, code = e.run(t, "0", "--finish")
	if code == 0 || !strings.Contains(out, "gebaut wurde") || strings.Contains(log, "systemctl") {
		t.Fatalf("Abschluss mit fremdem Bau: code %d, %s\n%s", code, out, log)
	}
}

// Übergang: Das erste Update läuft mit --no-restart noch durch das ALTE Skript (baut nur nach bin/ und schreibt dort
// .built-commit), --finish dann mit dem neuen (Ablage der Bauergebnisse außerhalb von bin/). Statt abzubrechen, baut
// --finish den Update-Agenten einmal aus dem Ziel-Commit in die Ablage und macht weiter.
func TestFinishBridgesBuildOfOldScript(t *testing.T) {
	e := newFinishEnv(t)
	e.env = `PDH_STAGE_DIR="$PWD/stage" `
	// go-Stub: legt die Datei hinter -o an (ein echter Bau schriebe sie)
	goStub := "#!/usr/bin/env bash\necho \"go $*\" >> \"$PDH_TEST_LOG\"\nwhile [ $# -gt 0 ]; do if [ \"$1\" = -o ]; then printf '#!/bin/sh\\n' > \"$2\"; fi; shift; done\nexit 0\n"
	if err := os.WriteFile(filepath.Join(e.dir, "stubs", "go"), []byte(goStub), 0o755); err != nil {
		t.Fatal(err)
	}
	// Zustand nach dem alten Skript: alles in bin/, nichts in der Ablage
	e.put(t, "pdh", "#!/bin/sh\n")
	e.put(t, "update-agent", "#!/bin/sh\n")
	e.put(t, "pdh-ha.neu", "#!/bin/sh\n")
	e.put(t, ".built-commit", e.head(t)+"\n")
	log, out, code := e.run(t, "0", "--finish")
	if code != 0 {
		t.Fatalf("Übergang gescheitert: code %d, %s\n%s", code, out, log)
	}
	stage := filepath.Join(e.dir, "stage")
	if b, _ := os.ReadFile(filepath.Join(stage, ".built-commit")); strings.TrimSpace(string(b)) != e.head(t) {
		t.Errorf("Ablage ohne Bau-Stand: %q", b)
	}
	for _, f := range []string{"update-agent", "pdh-ha.neu"} {
		if _, err := os.Stat(filepath.Join(stage, f)); err != nil {
			t.Errorf("%s fehlt in der Ablage: %v", f, err)
		}
	}
	if !strings.Contains(log, "go build") || !strings.Contains(log, "./cmd/update-agent") {
		t.Errorf("Update-Agent nicht gebaut:\n%s", log)
	}
	if !strings.Contains(log, "--build-only") || !strings.Contains(log, "--install-built") {
		t.Errorf("pdh-ha nicht gebaut und eingesetzt:\n%s", log)
	}
	if !strings.Contains(log, "systemctl restart pdh\n") {
		t.Errorf("pdh nicht neu gestartet:\n%s", log)
	}
	// ein Bau aus anderem Stand bleibt abgelehnt (kein Übergang)
	e2 := newFinishEnv(t)
	e2.env = `PDH_STAGE_DIR="$PWD/stage" `
	if err := os.MkdirAll(filepath.Join(e2.dir, "stage"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e2.dir, "stage", "update-agent"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e2.dir, "stage", "pdh-ha.neu"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	e2.put(t, "pdh", "#!/bin/sh\n")
	e2.put(t, ".built-commit", "0000000000000000000000000000000000000000\n")
	log, out, code = e2.run(t, "0", "--finish")
	if code == 0 || !strings.Contains(out, "gebaut wurde") || strings.Contains(log, "systemctl") {
		t.Fatalf("fremder Bau nicht abgelehnt: code %d, %s\n%s", code, out, log)
	}
}

// Der Agent gibt den Commit des vorherigen --no-restart-Laufs mit; --finish schließt nur genau diesen Stand ab.
func TestFinishChecksExpectedCommit(t *testing.T) {
	e := newFinishEnv(t)
	e.ready(t)
	e.env = `PDH_FINISH_COMMIT=` + "0000000000000000000000000000000000000000" + ` `
	log, out, code := e.run(t, "0", "--finish")
	if code == 0 || !strings.Contains(out, "erwartet wurde") || strings.Contains(log, "systemctl") {
		t.Fatalf("falscher Commit nicht abgelehnt: code %d, %s\n%s", code, out, log)
	}
	e.env = `PDH_FINISH_COMMIT=` + e.head(t)[:12] + ` `
	if log, out, code = e.run(t, "0", "--finish"); code != 0 {
		t.Fatalf("passender (gekürzter) Commit abgelehnt: code %d, %s\n%s", code, out, log)
	}
	e.env = `PDH_FINISH_COMMIT=nicht-hex `
	if _, out, code = e.run(t, "0", "--finish"); code == 0 || !strings.Contains(out, "erwartet wurde") {
		t.Fatalf("ungültiger Commit nicht abgelehnt: code %d, %s", code, out)
	}
}

func TestBuiltCommitRoundTrip(t *testing.T) {
	t.Setenv("PDH_DR_STATE_DIR", t.TempDir())
	if readBuiltCommit() != "" {
		t.Fatal("ohne Datei kein Commit")
	}
	writeBuiltCommit("nicht hex")
	if readBuiltCommit() != "" {
		t.Fatal("ungültiger Commit gespeichert")
	}
	writeBuiltCommit("abc1234def")
	if got := readBuiltCommit(); got != "abc1234def" {
		t.Fatalf("gelesen: %q", got)
	}
}

// Vor jeder Änderung prüft das Update, dass der Besitzer bin/ schreiben kann (ältere Skripte legten es als root an);
// sonst "Nichts geaendert" und Abbruch vor fetch/merge.
func TestUpdateRefusesUnwritableBinBeforeAnyChange(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("Schreibrechte lassen sich hier nicht über chmod nachstellen")
	}
	e := newFinishEnv(t)
	bin := filepath.Join(e.dir, "repo", "bin")
	if err := os.Chmod(bin, 0o555); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(bin, 0o755)
	head := e.head(t)
	log, out, code := e.run(t, "0", "--commit", head, "--no-restart")
	if code == 0 || !ha.InstallUnchanged(out) || !strings.Contains(out, "chown -R") || strings.Contains(log, "systemctl") || strings.Contains(log, "go ") {
		t.Fatalf("code %d, %s\n%s", code, out, log)
	}
	if e.head(t) != head {
		t.Fatal("HEAD hat sich geändert")
	}
	if !strings.Contains(out, "/repo/bin") || strings.Contains(out, ".env") {
		t.Errorf("chown-Hinweis nennt nicht genau das Nicht-Beschreibbare: %s", out)
	}
	// Auch die Ablehnung beim Abschluss gilt als "nichts geändert" (liegt nicht an der Version)
	if err := os.Chmod(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	_, out, code = e.run(t, "0", "--finish")
	if code == 0 || !ha.InstallUnchanged(out) {
		t.Fatalf("Ablehnung beim Abschluss nicht als unverändert markiert: code %d, %s", code, out)
	}
}

func TestFinishInstallsBuiltPdhHa(t *testing.T) {
	e := newFinishEnv(t)
	e.put(t, "pdh", "#!/bin/sh\n")
	e.put(t, "update-agent", "#!/bin/sh\n")
	e.put(t, "pdh-ha.neu", "#!/bin/sh\n")
	e.put(t, ".built-commit", e.head(t)+"\n")
	log, out, code := e.run(t, "0", "--finish")
	if code != 0 {
		t.Fatalf("code %d: %s\n%s", code, out, log)
	}
	if !strings.Contains(log, "systemctl restart pdh\n") {
		t.Errorf("pdh nicht neu gestartet:\n%s", log)
	}
	if !strings.Contains(log, "install-pdh-ha.sh") || !strings.Contains(log, "--install-built") {
		t.Errorf("pdh-ha ohne --install-built eingesetzt:\n%s", log)
	}
	if strings.Contains(log, "go ") {
		t.Errorf("Abschluss baut neu:\n%s", log)
	}
	// Fehler beim Einsetzen von pdh-ha: Abschluss schlägt fehl
	_, out, code = e.run(t, "1", "--finish")
	if code == 0 || !strings.Contains(out, "Abschluss fehlgeschlagen") {
		t.Fatalf("Fehler beim pdh-ha-Einsetzen nicht gemeldet: code %d, %s", code, out)
	}
}

// ready legt alles an, was --finish braucht.
func (e *finishEnv) ready(t *testing.T) {
	t.Helper()
	e.put(t, "pdh", "#!/bin/sh\n")
	e.put(t, "update-agent", "#!/bin/sh\n")
	e.put(t, "pdh-ha.neu", "#!/bin/sh\n")
	e.put(t, ".built-commit", e.head(t)+"\n")
}

// cert legt ein Zertifikat (Namensordner) unter dem Zertifikatsordner des Tests an.
func (e *finishEnv) cert(t *testing.T, name string) {
	t.Helper()
	d := filepath.Join(e.dir, "ssl", name)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "fullchain.pem"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

const sslEnv = `PDH_SSL_DIR="$PWD/ssl" `

// nginxNeu: nginx gibt es erst, nachdem der systemd-run-Stub die Installation "ausgeführt" hat
const nginxNeu = `PDH_NGINX_BIN="$PWD/stubs/nginx-neu" `

// Ohne Zertifikate (der Normalfall) fasst das Update nginx nie an: kein apt, kein systemctl für nginx.
func TestFinishWithoutCertsLeavesNginxAlone(t *testing.T) {
	e := newFinishEnv(t)
	e.ready(t)
	for name, env := range map[string]string{
		"Ordner fehlt":     "",
		"Ordner leer":      sslEnv,
		"nur eine Datei":   sslEnv,
		"Verbund aktiv":    `PDH_TEST_HA_STATUS='{"self":{"role":"aktiv"}}'`,
		"einzelner Server": `PDH_HA_BIN="$PWD/gibt-es-nicht"`,
	} {
		e.env = env
		if name == "Ordner leer" || name == "nur eine Datei" {
			if err := os.MkdirAll(filepath.Join(e.dir, "ssl"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if name == "nur eine Datei" {
			if err := os.WriteFile(filepath.Join(e.dir, "ssl", "readme.txt"), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		_ = os.Remove(filepath.Join(e.dir, "log"))
		log, out, code := e.run(t, "0", "--finish")
		if code != 0 {
			t.Fatalf("%s: code %d: %s\n%s", name, code, out, log)
		}
		if strings.Contains(log, "apt-get") || strings.Contains(log, "nginx") || strings.Contains(out, "nginx") {
			t.Errorf("%s: nginx angefasst:\n%s\n%s", name, log, out)
		}
	}
}

// Zertifikat da: nginx wird auf jedem Server eingerichtet und mit systemctl enable --now gestartet –
// gleich in welcher Rolle (pdh-ha steuert nginx nicht). apt update und install mit Sperr-Wartezeit.
// nginx da und läuft: nichts mehr. Eingerichtet, aber aus: einschalten. apt kaputt: Update läuft weiter.
func TestFinishWithCertsInstallsNginx(t *testing.T) {
	e := newFinishEnv(t)
	e.ready(t)
	e.cert(t, "lab.test")
	active := `PDH_TEST_HA_STATUS='{"self":{"id":"a","kind":"node","role":"aktiv","term":3},"peers":[{"role":"passiv"}]}' `
	passive := `PDH_TEST_HA_STATUS='{"self":{"id":"b","kind":"node","role":"passiv","term":3},"peers":[{"role":"aktiv"}]}' `
	for name, env := range map[string]string{
		"aktiv":            sslEnv + nginxNeu + active,
		"passiv":           sslEnv + nginxNeu + passive,
		"einzelner Server": sslEnv + nginxNeu + `PDH_HA_BIN="$PWD/gibt-es-nicht" `,
	} {
		_ = os.Remove(filepath.Join(e.dir, "log"))
		_ = os.Remove(filepath.Join(e.dir, "stubs", "nginx-neu"))
		_ = os.Remove(filepath.Join(e.dir, "nginx-an"))
		e.env = env
		log, out, code := e.run(t, "0", "--finish")
		if code != 0 || !strings.Contains(log, "apt-get -o DPkg::Lock::Timeout=120 update") ||
			!strings.Contains(log, "apt-get -o DPkg::Lock::Timeout=120 install -y nginx") ||
			!strings.Contains(log, "systemctl enable --now nginx\n") {
			t.Fatalf("%s: code %d: %s\n%s", name, code, out, log)
		}
		if strings.Index(log, "update") > strings.Index(log, "install -y nginx") {
			t.Errorf("%s: apt update muss vor der Installation laufen:\n%s", name, log)
		}
		if strings.Contains(log, "status") {
			t.Errorf("%s: die Rolle darf keine Rolle spielen:\n%s", name, log)
		}
	}

	// nginx ist da und läuft: idempotent, nichts mehr zu tun
	_ = os.Remove(filepath.Join(e.dir, "log"))
	e.env = sslEnv + active + `PDH_NGINX_BIN=nginx PDH_TEST_NGINX_RC=0 `
	log, out, code := e.run(t, "0", "--finish")
	if code != 0 || strings.Contains(log, "apt-get") || strings.Contains(log, "enable --now") {
		t.Fatalf("nginx vorhanden: code %d: %s\n%s", code, out, log)
	}

	// nginx ist da, aber nicht eingeschaltet/gestartet: ohne apt einschalten
	_ = os.Remove(filepath.Join(e.dir, "log"))
	e.env = sslEnv + passive + `PDH_NGINX_BIN=nginx PDH_TEST_NGINX_RC=3 `
	log, out, code = e.run(t, "0", "--finish")
	if code != 0 || strings.Contains(log, "apt-get") || !strings.Contains(log, "systemctl enable --now nginx\n") {
		t.Fatalf("nginx aus: code %d: %s\n%s", code, out, log)
	}

	// apt scheitert: Warnungen, kein Start, das Update ist trotzdem fertig
	_ = os.Remove(filepath.Join(e.dir, "log"))
	_ = os.Remove(filepath.Join(e.dir, "stubs", "nginx-neu"))
	_ = os.Remove(filepath.Join(e.dir, "nginx-an"))
	e.env = sslEnv + nginxNeu + active + `PDH_TEST_APT_RC=100 `
	log, out, code = e.run(t, "0", "--finish")
	if code != 0 || !strings.Contains(out, "WARNING: apt update ist fehlgeschlagen") ||
		!strings.Contains(out, "WARNING: nginx konnte nicht eingerichtet werden") || strings.Contains(log, "enable") || !strings.Contains(out, "Updated to") {
		t.Fatalf("apt kaputt: code %d: %s\n%s", code, out, log)
	}
}

func TestNoRestartBuildFailureKeepsRunningBinary(t *testing.T) {
	e := newFinishEnv(t)
	e.put(t, "pdh", "alt")
	// go-Stub scheitert: bin/pdh darf nicht angetastet sein, kein Dienst angefasst
	log, _, code := e.run(t, "0", "--no-restart")
	if code == 0 {
		t.Fatal("Bau mit fehlendem go muss scheitern")
	}
	if b, _ := os.ReadFile(filepath.Join(e.dir, "repo", "bin", "pdh")); string(b) != "alt" {
		t.Errorf("laufendes bin/pdh verändert: %q", b)
	}
	if strings.Contains(log, "systemctl") {
		t.Errorf("Dienst angefasst:\n%s", log)
	}
}

// I3: Art des Laufs aus Anfrage bzw. Schaltern.
func TestUpdateOpOfRequest(t *testing.T) {
	for _, c := range []struct {
		r    updateRequest
		want string
	}{
		{updateRequest{Commit: "abc1234"}, "install"},
		{updateRequest{Commit: "abc1234", NoRestart: true}, "install_norestart"},
		{updateRequest{Rollback: "abc1234"}, "rollback"},
		{updateRequest{Rollback: "abc1234", NoRestart: true}, "rollback_norestart"},
		{updateRequest{Finish: true}, "finish"},
		{updateRequest{}, ""},
	} {
		if got := c.r.op(); got != c.want {
			t.Errorf("%+v: %q, will %q", c.r, got, c.want)
		}
	}
	if op, c := opOfArgs([]string{"--rollback", "abc1234", "--no-restart"}); op != "rollback_norestart" || c != "abc1234" {
		t.Errorf("opOfArgs: %q %q", op, c)
	}
}

func TestInstallScriptBuildsDataClient(t *testing.T) {
	s := readRepoFile(t, "../../install_update.sh")
	for _, want := range []string{"./cmd/pdh-data-client", "GOOS=windows", "GOOS=linux", "CGO_ENABLED=0", "pdh-data-client-windows-amd64.exe.neu"} {
		if !strings.Contains(s, want) {
			t.Errorf("install_update.sh enthält %q nicht", want)
		}
	}
	build := strings.Index(s, "./cmd/pdh-data-client")
	for _, want := range []string{"WARNUNG: Der Daten-Client", "clients_ok", `|| { clients_ok=0;`} {
		if !strings.Contains(s, want) {
			t.Errorf("Fehler beim Client-Bau darf das Update nicht stoppen: %q fehlt", want)
		}
	}
	mv := strings.LastIndex(s, "swap_in") // Einsetzen: letzter Aufruf
	if build < 0 || mv < 0 || build > mv {
		t.Errorf("Bau des Daten-Clients (%d) muss vor mv pdh.neu (%d) stehen", build, mv)
	}
}

// Bildschirmschoner für Windows: eigener Schalter, nur der Bau ohne Laborschalter, vor dem Austausch von pdh,
// Umbenennen nur bei Erfolg; Dockerfile und Makefile bauen ihn ebenfalls.
func TestInstallScriptBuildsScreensaver(t *testing.T) {
	s := readRepoFile(t, "../../install_update.sh")
	for _, want := range []string{"./cmd/pdh-schoner", "-H windowsgui", "pdh-bildschirmschoner.scr.neu", "schoner_ok=1",
		`schoner_ok=0; echo "WARNUNG: Der Bildschirmschoner`, `(( schoner_ok )) || { schoner_sha="";`, `if [[ -n "$schoner_sha" && -f "$bin_dir/pdh-bildschirmschoner.scr.neu" ]]; then`,
		`schoner_tmp="$(mktemp -d /tmp/pdh-schoner-bau.XXXXXX)"`,
		`archive_target "$schoner_tmp/src"`,
		`(cd "$schoner_tmp/src" && CGO_ENABLED=0 GOOS=windows`,
		`-o "$schoner_tmp/pdh-bildschirmschoner.scr"`, `sha256sum "$schoner_tmp/pdh-bildschirmschoner.scr"`,
		`as_checkout_owner rm -f "$bin_dir/pdh-bildschirmschoner.scr.neu"`,
		`as_checkout_owner sh -c 'umask 022 && cat > "$1"' _ "$bin_dir/pdh-bildschirmschoner.scr.neu" < "$schoner_tmp/pdh-bildschirmschoner.scr"`,
		`as_checkout_owner mv -f "$bin_dir/pdh-bildschirmschoner.scr.neu" "$bin_dir/pdh-bildschirmschoner.scr"`,
		`schoner_record "$schoner_sha" "$target"`, "/var/lib/pdh-build/bildschirmschoner.txt",
		"    schoner_record_file=/var/lib/pdh-build/bildschirmschoner.txt\n",
		`install -d -m 0755 -o root -g root "$dir"`, `if [[ -L "$dir" ]]; then`} {
		if !strings.Contains(strings.ReplaceAll(s, "\r\n", "\n"), want) {
			t.Errorf("install_update.sh enthält %q nicht", want)
		}
	}
	// N1/N2: kein Schreiben als root in den Checkout und kein Bau aus dem Arbeitsordner.
	for _, bad := range []string{`cp "$schoner_tmp/pdh-bildschirmschoner.scr"`, `(cd "$repo_dir" && CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -buildvcs=false -trimpath -ldflags="-s -w -H windowsgui"`,
		`schoner_tmp="$(mktemp -d)"`, `PDH_SCHONER_RECORD:-/var/lib/pdh-build/bildschirmschoner.txt}"` + "\nschoner_record() {"} {
		if strings.Contains(strings.ReplaceAll(s, "\r\n", "\n"), bad) {
			t.Errorf("install_update.sh enthält noch %q", bad)
		}
	}
	if i := strings.Index(s, "\nas_checkout_owner() {"); i < 0 || !strings.Contains(s[i:i+strings.Index(s[i:], "\n}")],`setpriv --reuid "$repo_uid" --regid "$repo_gid" --clear-groups -- "$@"`) {
		t.Error("as_checkout_owner wechselt als root nicht per setpriv auf den Checkout-Besitzer")
	}
	if strings.Contains(s, "schonerlabor") {
		t.Error("install_update.sh baut den Laborschalter mit")
	}
	rm := strings.Index(s, `rm -f "$bin_dir/.built-commit"`)
	build := strings.Index(s, "./cmd/pdh-schoner")
	mv := strings.LastIndex(s, "swap_in") // Einsetzen: letzter Aufruf
	if rm < 0 || build < 0 || mv < 0 || rm > build || build > mv {
		t.Errorf("Reihenfolge rm (%d) < Bau (%d) < mv pdh.neu (%d) stimmt nicht", rm, build, mv)
	}
	if !strings.Contains(s[rm:build], `"$bin_dir/pdh-bildschirmschoner.scr.neu"`) {
		t.Error("das rm -f am Anfang nennt die .scr.neu nicht")
	}
	for _, f := range []string{"../../Dockerfile", "../../Makefile"} {
		c := readRepoFile(t, f)
		if !strings.Contains(c, "./cmd/pdh-schoner") || !strings.Contains(c, "-H windowsgui") || !strings.Contains(c, "pdh-bildschirmschoner.scr") ||
			strings.Contains(c, "schonerlabor") {
			t.Errorf("%s baut den Bildschirmschoner nicht richtig", f)
		}
	}
	d := readRepoFile(t, "../../Dockerfile")
	for _, want := range []string{"/out/pdh-build/pdh-bildschirmschoner.scr", "sha256sum /out/pdh-build/pdh-bildschirmschoner.scr",
		"${PDH_BUILD_COMMIT}", "/out/pdh-build/bildschirmschoner.txt", "COPY --from=build /out/pdh-build /var/lib/pdh-build\n"} {
		if !strings.Contains(strings.ReplaceAll(d, "\r\n", "\n"), want) {
			t.Errorf("Dockerfile: %q fehlt (Bildschirmschoner mit festgehaltenem Bau, root gehörend)", want)
		}
	}
	if strings.Contains(d, "--chown=10001:10001 /out/pdh-build") {
		t.Error("Dockerfile: der festgehaltene Bau darf nicht dem Dienst gehören")
	}
}

// W2: Das Update baut den Bildschirmschoner in einem eigenen Ordner, bestimmt dort den SHA-256 und hält ihn mit
// Commit und Pfad fest; die festgehaltene Prüfsumme passt zur eingesetzten Datei.
func TestInstallScriptRecordsScreensaverBuild(t *testing.T) {
	e := newFinishEnv(t)
	repo := filepath.Join(e.dir, "repo")
	if err := os.WriteFile(filepath.Join(repo, "VERSION"), []byte("0.0.1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	goStub := "#!/usr/bin/env bash\necho \"go $* @ $PWD\" >> \"$PDH_TEST_LOG\"\n" +
		"case \"$*\" in *./cmd/pdh-schoner*) [ -f cmd/pdh-schoner/aus-dem-commit ] || { echo 'kein Commit-Stand' >&2; exit 1; };; esac\n" +
		"if [ \"$1\" = env ]; then echo go1.27.0; exit 0; fi\n" +
		"o=''; p=''; for a in \"$@\"; do [ \"$p\" = -o ] && o=\"$a\"; p=\"$a\"; done\n" +
		"[ -n \"$o\" ] && printf 'MZ-%s' \"$*\" > \"$o\"\nexit 0\n"
	if err := os.WriteFile(filepath.Join(e.dir, "stubs", "go"), []byte(goStub), 0o755); err != nil {
		t.Fatal(err)
	}
	// Der Bau muss aus dem per git archive entpackten Commit kommen, nicht aus dem Arbeitsordner (N2).
	gitRun := func(args ...string) {
		c := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "core.autocrlf=false"}, args...)...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if err := os.MkdirAll(filepath.Join(repo, "cmd", "pdh-schoner"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "cmd", "pdh-schoner", "aus-dem-commit"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun("add", "-A")
	gitRun("commit", "-q", "-m", "schoner")
	// N1: liegt an Stelle der .neu ein Link auf eine fremde Datei, darf diese nicht überschrieben werden.
	victim := filepath.Join(e.dir, "fremde-datei")
	if err := os.WriteFile(victim, []byte("unberuehrt"), 0o644); err != nil {
		t.Fatal(err)
	}
	linked := os.Symlink(victim, filepath.Join(repo, "bin", "pdh-bildschirmschoner.scr.neu")) == nil
	head := e.head(t)
	e.env = `PDH_HA_BIN="$PWD/gibt-es-nicht" PDH_SCHONER_RECORD="$PWD/record/bildschirmschoner.txt"`
	log, out, code := e.run(t, "0", "--rollback", head, "--no-restart")
	if code != 0 {
		t.Fatalf("Bau: code %d\n%s\n%s", code, out, log)
	}
	scr, err := os.ReadFile(filepath.Join(repo, "bin", "pdh-bildschirmschoner.scr"))
	if err != nil {
		t.Fatalf("Bildschirmschoner nicht eingesetzt: %v\n%s", err, out)
	}
	rec, err := os.ReadFile(filepath.Join(e.dir, "record", "bildschirmschoner.txt"))
	if err != nil {
		t.Fatalf("Bau nicht festgehalten: %v\n%s", err, out)
	}
	sum := sha256.Sum256(scr)
	r := string(rec)
	if !strings.Contains(r, "sha256="+hex.EncodeToString(sum[:])+"\n") || !strings.Contains(r, "commit="+head+"\n") ||
		!strings.Contains(r, "/bin/pdh-bildschirmschoner.scr\n") {
		t.Fatalf("festgehaltener Bau stimmt nicht:\n%s", r)
	}
	built := false
	for _, line := range strings.Split(log, "\n") {
		if !strings.Contains(line, "./cmd/pdh-schoner") {
			continue
		}
		built = true
		if strings.Contains(line, "-o bin/") || !strings.Contains(line, "pdh-schoner-bau.") || !strings.HasSuffix(strings.TrimSpace(line), "/src") {
			t.Errorf("Bildschirmschoner nicht im entpackten Commit gebaut: %s", line)
		}
	}
	if !built {
		t.Errorf("Bildschirmschoner nicht gebaut:\n%s", log)
	}
	if _, err := os.Lstat(filepath.Join(repo, "bin", "pdh-bildschirmschoner.scr.neu")); err == nil {
		t.Error(".scr.neu liegt noch herum")
	}
	if fi, err := os.Lstat(filepath.Join(repo, "bin", "pdh-bildschirmschoner.scr")); err != nil || !fi.Mode().IsRegular() {
		t.Errorf("eingesetzte Datei ist keine reguläre Datei: %v", err)
	}
	if b, _ := os.ReadFile(victim); string(b) != "unberuehrt" {
		t.Errorf("Datei hinter dem Link wurde überschrieben (Link angelegt: %v): %q", linked, b)
	}
	if !linked {
		t.Log("symbolischer Link nicht anlegbar - Link-Fall hier nur über die Skriptprüfung abgedeckt")
	}
}

func TestInstallScriptSetsGoEnv(t *testing.T) {
	s := readRepoFile(t, "../../install_update.sh")
	drBashSyntax(t, "install_update", s)
	for _, want := range []string{
		"export GOPATH=/var/cache/pdh-updater/go",
		`HOME=/root`,
		`echo "GOPATH=/var/cache/pdh-updater/go"`,
		`grep -qE '^[[:space:]]*GOPATH='`,
		"Go-Pruefung fehlgeschlagen",
		"go env GOVERSION 2>&1",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("install_update.sh: %q fehlt", want)
		}
	}
	if gp, build := strings.Index(s, "export GOPATH="), strings.Index(s, "go env GOVERSION"); gp < 0 || build < 0 || gp > build {
		t.Error("GOPATH muss vor dem ersten Go-Aufruf gesetzt werden")
	}
	u := readRepoFile(t, "../../install-update-agent.sh")
	if !strings.Contains(u, "Environment=GOPATH=/var/cache/pdh-updater/go") || !strings.Contains(u, "/var/cache/pdh-updater/go\n") && !strings.Contains(u, "/var/cache/pdh-updater /var/cache/pdh-updater/go") {
		t.Error("install-update-agent.sh: GOPATH in der Unit bzw. Ordner fehlt")
	}
}

func TestUpdateEnvAddsGoPathAndHome(t *testing.T) {
	env := updateEnv([]string{"PATH=/usr/bin"}, "systemd")
	joined := "\n" + strings.Join(env, "\n") + "\n"
	for _, want := range []string{"\nPDH_UPDATE_MODE=systemd\n", "\nGOPATH=/var/cache/pdh-updater/go\n"} {
		if !strings.Contains(joined, want) {
			t.Errorf("%q fehlt in %v", want, env)
		}
	}
	if !strings.Contains(joined, "\nHOME=") {
		t.Errorf("HOME fehlt in %v", env)
	}
	env = updateEnv([]string{"HOME=/home/x", "GOPATH=/g"}, "docker")
	joined = "\n" + strings.Join(env, "\n") + "\n"
	if strings.Count(joined, "\nHOME=") != 1 || strings.Count(joined, "\nGOPATH=") != 1 || !strings.Contains(joined, "\nGOPATH=/g\n") {
		t.Errorf("vorhandene Werte dürfen nicht ergänzt werden: %v", env)
	}
}

// Ausgabe von stderr des Skripts landet in der Statusausgabe.
func TestRunUpdateCapturesStderr(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash fehlt")
	}
	dir := t.TempDir()
	script := "#!/usr/bin/env bash\necho \"Meldung auf stderr\" >&2\necho \"GOPATH=$GOPATH\"\nexit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "install_update.sh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOPATH", "")
	a := &updateAgent{repoDir: dir, mode: "systemd"}
	a.runUpdate(nil)
	if !strings.Contains(a.status.Output, "Meldung auf stderr") {
		t.Errorf("stderr fehlt: %q", a.status.Output)
	}
	if !strings.Contains(a.status.Output, "GOPATH=/var/cache/pdh-updater/go") {
		t.Errorf("GOPATH nicht weitergereicht: %q", a.status.Output)
	}
}

// Einspielschutz: Gehört der Lauf zu einem Auftrag, fragt das Skript vor jedem
// Tausch und Neustart bei pdh-ha; ohne Zusage bleibt alles, wie es ist.
func TestInstallScriptGuard(t *testing.T) {
	const stub = "#!/usr/bin/env bash\n" +
		"if [ \"$1 $2\" = 'update guard' ]; then echo \"$*\" >> \"$PDH_TEST_LOG\"; [ \"$3\" = --release ] && exit 0; n=$(grep -c '^update guard --job' \"$PDH_TEST_LOG\"); " +
		"[ \"$n\" -le \"${PDH_TEST_GUARD_OK:-0}\" ] && exit 0; echo 'die Amtszeit hat gewechselt'; exit 3; fi\nexit 0\n"
	const goStub = "#!/usr/bin/env bash\necho \"go $*\" >> \"$PDH_TEST_LOG\"\n[ \"$1\" = env ] && { echo go1.27.0; exit 0; }\n" +
		"while [ $# -gt 0 ]; do if [ \"$1\" = -o ]; then printf '#!/bin/sh\\n' > \"$2\"; fi; shift; done\nexit 0\n"
	setup := func(ok string) *finishEnv {
		e := newFinishEnv(t)
		for p, c := range map[string]string{filepath.Join(e.dir, "pdh-ha"): stub, filepath.Join(e.dir, "stubs", "go"): goStub} {
			if err := os.WriteFile(p, []byte(c), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		e.env = `PDH_UPDATE_GUARD_JOB=j1 PDH_UPDATE_GUARD_TERM=1 PDH_UPDATE_GUARD_OP=install PDH_TEST_GUARD_OK=` + ok +
			` PDH_SCHONER_RECORD="$PWD/record/s.txt" `
		return e
	}
	refused := func(out string, code int) bool { return code != 0 && ha.InstallGuarded(out) }

	// schon vor dem Bau abgelehnt
	e := setup("0")
	e.ready(t)
	log, out, code := e.run(t, "0", "--rollback", e.head(t))
	if !refused(out, code) || !ha.InstallUnchanged(out) || strings.Contains(log, "systemctl") {
		t.Fatalf("vorher: %d %s\n%s", code, out, log)
	}
	// Übernahme während des Baus: nichts einsetzen, Quelltext zurück
	e = setup("1")
	repo := filepath.Join(e.dir, "repo")
	commit := func(name string) {
		if err := os.WriteFile(filepath.Join(repo, name), []byte("1.0.0\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, a := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", name}} {
			c := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "core.autocrlf=false"}, a...)...)
			if b, err := c.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v %s", a, err, b)
			}
		}
	}
	commit("VERSION") // der Bau liest sie
	old := e.head(t)
	commit("neu.txt")
	cur := e.head(t)
	e.put(t, "pdh", "bisher\n")
	log, out, code = e.run(t, "0", "--rollback", old)
	if !refused(out, code) || !strings.Contains(log, "./cmd/server") {
		t.Fatalf("nach dem Bau: %d %s\n%s", code, out, log)
	}
	if b, _ := os.ReadFile(filepath.Join(repo, "bin", "pdh")); string(b) != "bisher\n" {
		t.Errorf("Programm trotzdem getauscht: %q", b)
	}
	if strings.Contains(log, "systemctl restart") || strings.Contains(log, "--install-built") {
		t.Errorf("Dienst angefasst:\n%s", log)
	}
	if got := e.head(t); got != cur {
		t.Errorf("Quelltext steht auf %s, will %s", got, cur)
	}
	// Übernahme nach dem Tausch der Dateien, vor dem Neustart: alter Stand zurück
	e = setup("2")
	repo = filepath.Join(e.dir, "repo")
	commit("VERSION")
	old = e.head(t)
	commit("neu.txt")
	cur = e.head(t)
	e.put(t, "pdh", "bisher\n")
	log, out, code = e.run(t, "0", "--rollback", old)
	if !refused(out, code) || !ha.InstallUnchanged(out) || strings.Contains(log, "systemctl restart") || !strings.Contains(log, "--restart") {
		t.Fatalf("vor dem Neustart (Einspielen): %d %s\n%s", code, out, log)
	}
	if b, _ := os.ReadFile(filepath.Join(repo, "bin", "pdh")); string(b) != "bisher\n" {
		t.Errorf("neues Programm liegen geblieben: %q", b)
	}
	if got := e.head(t); got != cur {
		t.Errorf("Quelltext steht auf %s, will %s", got, cur)
	}
	// dasselbe im Abschluss: vorab gebaut und getauscht, Neustart abgelehnt
	e = setup("2")
	repo = filepath.Join(e.dir, "repo")
	commit("VERSION")
	commit("neu.txt")
	cur = e.head(t)
	commit("noch-neuer.txt")
	next := e.head(t)
	if b, err := exec.Command("git", "-C", repo, "reset", "-q", "--hard", cur).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, b)
	}
	fetch := "#!/usr/bin/env bash\nif [[ \"$*\" == *' fetch '* ]]; then printf '%s\\t\\tbranch\\n' " + next + " > repo/.git/FETCH_HEAD; exit 0; fi\nPATH=\"${PATH#*:}\" exec git \"$@\"\n"
	if err := os.WriteFile(filepath.Join(e.dir, "stubs", "git"), []byte(fetch), 0o755); err != nil {
		t.Fatal(err)
	}
	e.put(t, "pdh", "bisher\n")
	// eigene Ablage, damit der Ersatz für install-pdh-ha.sh dort pdh-ha.neu ablegt
	if err := os.MkdirAll(filepath.Join(e.dir, "stage"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.env += `PDH_STAGE_DIR="$PWD/stage" `
	if log, out, code = e.run(t, "0", "--no-restart"); code != 0 {
		t.Fatalf("Vorbauen: %d %s\n%s", code, out, log)
	}
	log, out, code = e.run(t, "0", "--finish")
	if !refused(out, code) || strings.Contains(log, "systemctl restart") {
		t.Fatalf("Abschluss: %d %s\n%s", code, out, log)
	}
	if b, _ := os.ReadFile(filepath.Join(repo, "bin", "pdh")); string(b) != "bisher\n" {
		t.Errorf("Abschluss: neues Programm liegen geblieben: %q (%s)", b, out)
	}
	if got := e.head(t); got != cur {
		t.Errorf("Abschluss: Quelltext steht auf %s, will %s", got, cur)
	}
	// Abschluss: vor dem Neustart abgelehnt
	e = setup("0")
	e.ready(t)
	log, out, code = e.run(t, "0", "--finish")
	if !refused(out, code) || strings.Contains(log, "systemctl restart pdh") {
		t.Fatalf("vor dem Neustart: %d %s\n%s", code, out, log)
	}
	// vor pdh-ha abgelehnt: pdh-ha und Agent bleiben
	e = setup("1")
	e.ready(t)
	log, out, code = e.run(t, "0", "--finish")
	if !refused(out, code) || !strings.Contains(log, "systemctl restart pdh\n") || strings.Contains(log, "install-pdh-ha") || strings.Contains(log, "pdh-update-agent") {
		t.Fatalf("vor pdh-ha: %d %s\n%s", code, out, log)
	}
	// ohne Auftrag keine Nachfrage
	e = setup("0")
	e.ready(t)
	e.env = ""
	if log, out, code = e.run(t, "0", "--finish"); code != 0 || strings.Contains(log, "update guard") {
		t.Fatalf("ohne Auftrag: %d %s\n%s", code, out, log)
	}
}

func TestUpdateRequestGuardEnv(t *testing.T) {
	env, err := updateRequest{Commit: "abc1234", GuardJob: "u20261226T101500.000", GuardTerm: 7, GuardOp: "install"}.guardEnv()
	if err != nil || strings.Join(env, " ") != "PDH_UPDATE_GUARD_JOB=u20261226T101500.000 PDH_UPDATE_GUARD_OP=install PDH_UPDATE_GUARD_TERM=7" {
		t.Fatalf("%v %v", env, err)
	}
	if env, err := (updateRequest{Commit: "abc1234"}).guardEnv(); env != nil || err != nil {
		t.Fatalf("ohne Auftrag: %v %v", env, err)
	}
	if _, err := (updateRequest{GuardJob: "a b", GuardOp: "install"}).guardEnv(); err == nil {
		t.Fatal("ungültige Kennung angenommen")
	}
}

// Neustartschutz: nichts Langsames zwischen Freigabe und Neustart, gescheiterter Neustart stellt den alten Stand her.
func TestInstallScriptGuardRestart(t *testing.T) {
	const stub = "#!/usr/bin/env bash\n" +
		"if [ \"$1 $2\" = 'update guard' ]; then echo \"$*\" >> \"$PDH_TEST_LOG\"; [ \"$3\" = --release ] && exit 0; n=$(grep -c '^update guard --job' \"$PDH_TEST_LOG\"); " +
		"[ \"$n\" -le \"${PDH_TEST_GUARD_OK:-0}\" ] && exit 0; echo 'die Amtszeit hat gewechselt'; exit 3; fi\nexit 0\n"
	const goStub = "#!/usr/bin/env bash\necho \"go $*\" >> \"$PDH_TEST_LOG\"\n[ \"$1\" = env ] && { echo go1.27.0; exit 0; }\n" +
		"while [ $# -gt 0 ]; do if [ \"$1\" = -o ]; then printf '#!/bin/sh\\n' > \"$2\"; fi; shift; done\nexit 0\n"
	// der erste "restart pdh" scheitert, wenn PDH_TEST_RESTART_FAIL gesetzt ist
	const ctl = "#!/usr/bin/env bash\necho \"systemctl $*\" >> \"$PDH_TEST_LOG\"\n" +
		"if [ \"$*\" = 'restart pdh' ] && [ -n \"${PDH_TEST_RESTART_FAIL:-}\" ] && [ ! -f \"$PWD/schon\" ]; then : > \"$PWD/schon\"; exit 1; fi\n" +
		"case \"$1\" in is-enabled|is-active) exit 1;; esac\nexit 0\n"
	// setup: zwei Stände; old ist das Ziel von --rollback, cur der bisherige
	setup := func(env, haScript string) (e *finishEnv, repo, old, cur string) {
		e = newFinishEnv(t)
		repo = filepath.Join(e.dir, "repo")
		files := map[string]string{filepath.Join(e.dir, "pdh-ha"): stub, filepath.Join(e.dir, "stubs", "go"): goStub, filepath.Join(e.dir, "stubs", "systemctl"): ctl}
		if haScript != "" {
			files[filepath.Join(repo, "scripts", "install-pdh-ha.sh")] = haScript
		}
		for p, c := range files {
			if err := os.WriteFile(p, []byte(c), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		commit := func(name string) {
			if err := os.WriteFile(filepath.Join(repo, name), []byte("1.0.0\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			for _, a := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", name}} {
				c := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "core.autocrlf=false"}, a...)...)
				if b, err := c.CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v %s", a, err, b)
				}
			}
		}
		commit("VERSION")
		old = e.head(t)
		commit("neu.txt")
		cur = e.head(t)
		e.put(t, "pdh", "bisher\n")
		e.env = `PDH_UPDATE_GUARD_JOB=j1 PDH_UPDATE_GUARD_TERM=1 PDH_UPDATE_GUARD_OP=install PDH_SCHONER_RECORD="$PWD/record/s.txt" ` + env + ` `
		return e, repo, old, cur
	}
	prog := func(repo string) string {
		b, _ := os.ReadFile(filepath.Join(repo, "bin", "pdh"))
		return string(b)
	}

	// zwischen Freigabe und "restart pdh" liegt nichts; pdh-ha bekommt den Auftrag, um selbst noch einmal zu fragen
	e, _, old, _ := setup("PDH_TEST_GUARD_OK=9", "")
	log, out, code := e.run(t, "0", "--rollback", old)
	if code != 0 {
		t.Fatalf("Lauf: %d %s\n%s", code, out, log)
	}
	if !regexp.MustCompile(`update guard --job [^\n]* --restart\nsystemctl restart pdh\n`).MatchString(log) {
		t.Errorf("Schritte zwischen Freigabe und Neustart:\n%s", log)
	}
	if !regexp.MustCompile(`systemd-run [^\n]*pdh-ha-update[^\n]*PDH_UPDATE_GUARD_JOB=j1[^\n]*install-pdh-ha\.sh`).MatchString(log) {
		t.Errorf("pdh-ha ohne Auftrag eingesetzt:\n%s", log)
	}

	// Neustart scheitert: bisheriges Programm und Quelltext zurück, erneut gestartet
	e, repo, old, cur := setup("PDH_TEST_GUARD_OK=9 PDH_TEST_RESTART_FAIL=1", "")
	log, out, code = e.run(t, "0", "--rollback", old)
	if code == 0 || ha.InstallGuarded(out) || strings.Count(log, "systemctl restart pdh\n") != 2 {
		t.Fatalf("Neustart gescheitert: %d %s\n%s", code, out, log)
	}
	if prog(repo) != "bisher\n" || e.head(t) != cur {
		t.Errorf("nicht wiederhergestellt: %q %s", prog(repo), e.head(t))
	}

	// Vorab-Bau von pdh-ha gescheitert: nach der Freigabe wird nicht gebaut
	e, _, old, _ = setup("PDH_TEST_GUARD_OK=9", "#!/usr/bin/env bash\necho \"install-pdh-ha $*\" >> \"$PDH_TEST_LOG\"\ncase \"$*\" in *--build-only*) exit 1;; esac\n")
	log, out, code = e.run(t, "0", "--rollback", old)
	if code != 0 || strings.Contains(log, "pdh-ha-update") {
		t.Errorf("Bau nach der Freigabe: %d %s\n%s", code, out, log)
	}

	// gleicher Stand noch einmal: die Sicherung des wirklich laufenden Programms bleibt
	e, repo, old, cur = setup("PDH_TEST_GUARD_OK=2", "")
	e.put(t, "pdh.vorher", "echt alt\n")
	e.put(t, ".previous-commit", old+"\n")
	log, out, code = e.run(t, "0", "--rollback", cur)
	if code == 0 || prog(repo) != "echt alt\n" {
		t.Errorf("Sicherung überschrieben: %d %q %s\n%s", code, prog(repo), out, log)
	}
}

// Als root nicht ausführbar: pdh-ha fragt nach Paketen und Bau, unmittelbar vor dem Tausch, erneut.
func TestInstallPdhHaGuardOrder(t *testing.T) {
	s := readRepoFile(t, "../../scripts/install-pdh-ha.sh")
	guard := strings.Index(s, "update guard --job")
	swap := strings.Index(s, `mv -f /usr/local/bin/pdh-ha.new`)
	if guard < 0 || guard > swap || guard < strings.LastIndex(s, "apt-get") || guard < strings.LastIndex(s, `build_pdh_ha "$build_dir`) {
		t.Fatalf("Nachfrage nicht zwischen Paketen/Bau und Tausch: %d %d", guard, swap)
	}
}

// Rückfallwege des Einspielschutzes: kein Neustart ohne frische Freigabe, halbes Zurückspielen behält die Sicherung.
func TestInstallScriptGuardFallback(t *testing.T) {
	const stub = "#!/usr/bin/env bash\n" +
		"if [ \"$1 $2\" = 'update guard' ]; then echo \"$*\" >> \"$PDH_TEST_LOG\"; [ \"$3\" = --release ] && exit 0; n=$(grep -c '^update guard --job' \"$PDH_TEST_LOG\"); " +
		"[ \"$n\" -le \"${PDH_TEST_GUARD_OK:-0}\" ] && exit 0; echo 'die Amtszeit hat gewechselt'; exit 3; fi\nexit 0\n"
	const goStub = "#!/usr/bin/env bash\necho \"go $*\" >> \"$PDH_TEST_LOG\"\n[ \"$1\" = env ] && { echo go1.27.0; exit 0; }\n" +
		"while [ $# -gt 0 ]; do if [ \"$1\" = -o ]; then printf '#!/bin/sh\\n' > \"$2\"; fi; shift; done\nexit 0\n"
	const ctl = "#!/usr/bin/env bash\necho \"systemctl $*\" >> \"$PDH_TEST_LOG\"\n" +
		"if [ \"$*\" = 'restart pdh' ] && [ -n \"${PDH_TEST_RESTART_FAIL:-}\" ] && [ ! -f \"$PWD/schon\" ]; then : > \"$PWD/schon\"; exit 1; fi\n" +
		"case \"$1\" in is-enabled|is-active) exit 1;; esac\nexit 0\n"
	// scheitert bei dem in PDH_TEST_GIT_FAIL genannten Befehl, sonst das echte git
	const gitStub = "#!/usr/bin/env bash\nif [ -n \"${PDH_TEST_GIT_FAIL:-}\" ] && [[ \"$*\" == *\"$PDH_TEST_GIT_FAIL\"* ]]; then exit 1; fi\nPATH=\"${PATH#*:}\" exec git \"$@\"\n"
	setup := func(env string) (e *finishEnv, repo, old, cur string) {
		e = newFinishEnv(t)
		repo = filepath.Join(e.dir, "repo")
		commit := func(name string) {
			if err := os.WriteFile(filepath.Join(repo, name), []byte("1.0.0\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			for _, a := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", name}} {
				c := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "core.autocrlf=false"}, a...)...)
				if b, err := c.CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v %s", a, err, b)
				}
			}
		}
		for p, c := range map[string]string{filepath.Join(e.dir, "pdh-ha"): stub, filepath.Join(e.dir, "stubs", "go"): goStub,
			filepath.Join(e.dir, "stubs", "systemctl"): ctl, filepath.Join(e.dir, "stubs", "git"): gitStub} {
			if err := os.WriteFile(p, []byte(c), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		commit("VERSION")
		old = e.head(t)
		commit("neu.txt")
		cur = e.head(t)
		e.put(t, "pdh", "bisher\n")
		e.env = `PDH_UPDATE_GUARD_JOB=j1 PDH_UPDATE_GUARD_TERM=1 PDH_UPDATE_GUARD_OP=install PDH_SCHONER_RECORD="$PWD/record/s.txt" ` + env + ` `
		return e, repo, old, cur
	}
	file := func(repo, name string) string {
		b, _ := os.ReadFile(filepath.Join(repo, "bin", name))
		return string(b)
	}

	// Neustart gescheitert, danach keine Freigabe mehr: zurückspielen, aber nicht neu starten
	e, repo, old, cur := setup("PDH_TEST_GUARD_OK=3 PDH_TEST_RESTART_FAIL=1")
	log, out, code := e.run(t, "0", "--rollback", old)
	if code == 0 || strings.Count(log, "systemctl restart pdh\n") != 1 || !strings.Contains(out, "systemctl restart pdh") {
		t.Errorf("Rückfall ohne Freigabe: %d %s\n%s", code, out, log)
	}
	if file(repo, "pdh") != "bisher\n" || e.head(t) != cur {
		t.Errorf("nicht zurückgespielt: %q %s", file(repo, "pdh"), e.head(t))
	}

	// Zurückspielen scheitert halb: Sicherung bleibt, kein „nichts geändert“
	e, repo, old, cur = setup("PDH_TEST_GUARD_OK=9 PDH_TEST_RESTART_FAIL=1")
	e.env += `PDH_TEST_GIT_FAIL="reset --hard ` + cur + `" `
	log, out, code = e.run(t, "0", "--rollback", old)
	if code == 0 || strings.Contains(out, "nichts geaendert") || file(repo, "pdh.vorher") != "bisher\n" || file(repo, ".previous-commit") != cur+"\n" {
		t.Errorf("halbes Zurückspielen: %d %q %q %s\n%s", code, file(repo, "pdh.vorher"), file(repo, ".previous-commit"), out, log)
	}

	// Übernahme nach dem Neustart von pdh: Valkey nicht mehr anfassen
	e, _, old, _ = setup("PDH_TEST_GUARD_OK=3")
	log, out, code = e.run(t, "0", "--rollback", old)
	if strings.Contains(log, "restart valkey-pdh") || !strings.Contains(log, "systemctl restart pdh\n") {
		t.Errorf("Valkey nach der Übernahme: %d %s\n%s", code, out, log)
	}

	// Zurückdrehen nur gebaut: die verworfene Version ist kein „bisheriges Programm“
	e, repo, old, cur = setup("PDH_TEST_GUARD_OK=9")
	e.put(t, "pdh", "verworfen\n")
	e.put(t, "pdh.vorher", "alt\n")
	e.put(t, ".previous-commit", cur+"\n")
	log, out, code = e.run(t, "0", "--rollback", old, "--no-restart")
	if code != 0 || file(repo, "pdh.vorher") != "" || file(repo, ".previous-commit") != "" {
		t.Errorf("verworfene Version gesichert: %d %q %q %s\n%s", code, file(repo, "pdh.vorher"), file(repo, ".previous-commit"), out, log)
	}
}

// Der Abschnitt „einsetzen und neu starten“ aus install-pdh-ha.sh, ohne root ausgeführt.
func TestInstallPdhHaSwapGuard(t *testing.T) {
	bash := findBash(t)
	s := strings.ReplaceAll(readRepoFile(t, "../../scripts/install-pdh-ha.sh"), "\r\n", "\n")
	a := strings.Index(s, "# >>> einsetzen")
	b := strings.Index(s, "# <<< einsetzen")
	if a < 0 || b < a {
		t.Fatal("Abschnitt „einsetzen“ nicht markiert")
	}
	body := strings.ReplaceAll(s[a:b], "/usr/local/bin", "$PWD/ulb")
	run := func(job, guard string) (log, bin string, code int) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "ulb"), 0o755); err != nil {
			t.Fatal(err)
		}
		files := map[string]string{
			"neu": "neu\n",
			// is-active: läuft
			"seg.sh": "set -euo pipefail\nsystemctl() { echo \"systemctl $*\" >> log; }\nbuilt_bin=neu build_version=1 build_commit=x install_built=0 prebuilt=p\n" + body,
		}
		if guard != "" {
			files["ulb/pdh-ha"] = "#!/usr/bin/env bash\necho \"guard $(ls ulb | tr '\\n' ' ')\" >> log\n" + guard + "\n"
		}
		for p, c := range files {
			if err := os.WriteFile(filepath.Join(dir, p), []byte(c), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		c := exec.Command(bash, "-c", "PDH_UPDATE_GUARD_JOB="+job+" bash ./seg.sh")
		c.Dir = dir
		out, err := c.CombinedOutput()
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatal(err, string(out))
		}
		lb, _ := os.ReadFile(filepath.Join(dir, "log"))
		pb, _ := os.ReadFile(filepath.Join(dir, "ulb", "pdh-ha"))
		if _, err := os.Stat(filepath.Join(dir, "ulb", "pdh-ha.new")); err == nil {
			t.Errorf("pdh-ha.new liegen geblieben (%s)", job)
		}
		return string(lb), string(pb), code
	}
	// Freigabe erst, wenn die Kopie liegt, direkt vor dem Neustart
	log, bin, code := run("j1", "exit 0")
	if code != 0 || bin != "neu\n" || !regexp.MustCompile(`guard pdh-ha pdh-ha\.new \n(systemctl is-active[^\n]*\n)?systemctl restart pdh-ha\n`).MatchString(log) {
		t.Errorf("Freigabe: %d %q\n%s", code, bin, log)
	}
	log, bin, code = run("j1", "exit 3")
	if code != 3 || bin == "neu\n" || strings.Contains(log, "restart") {
		t.Errorf("abgelehnt: %d %q\n%s", code, bin, log)
	}
	// im Verbundauftrag ohne pdh-ha: nicht einsetzen; ohne Auftrag (Erstinstallation) schon
	if log, bin, code = run("j1", ""); code != 3 || bin != "" || strings.Contains(log, "systemctl") {
		t.Errorf("Auftrag ohne pdh-ha: %d %q\n%s", code, bin, log)
	}
	if _, bin, code = run("", ""); code != 0 || bin != "neu\n" {
		t.Errorf("Erstinstallation: %d %q", code, bin)
	}
}
