package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

const valkeyTestPass = "abcdefghijklmnopqrstuvwxyz012345"

func TestValkeyDockerRefused(t *testing.T) {
	a := &updateAgent{mode: "docker"}
	for _, r := range []*http.Request{
		httptest.NewRequest(http.MethodPost, "/v1/valkey/install", strings.NewReader(`{}`)),
		httptest.NewRequest(http.MethodPost, "/v1/valkey/remove", strings.NewReader(`{}`)),
		httptest.NewRequest(http.MethodGet, "/v1/valkey/install", nil),
	} {
		rec := httptest.NewRecorder()
		switch {
		case r.Method == http.MethodGet:
			a.valkeyStatusHandler(rec, r)
		case strings.HasSuffix(r.URL.Path, "/remove"):
			a.valkeyRemoveHandler(rec, r)
		default:
			a.valkeyInstallHandler(rec, r)
		}
		var res map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &res)
		if res["ok"] != false || res["error"] != valkeyUnsupportedMsg {
			t.Fatalf("%s %s im Docker-Modus: %s", r.Method, r.URL.Path, rec.Body.String())
		}
	}
}

func TestValkeyInstallRejectsBadInput(t *testing.T) {
	a := &updateAgent{mode: "systemd", valkeyRun: func(context.Context, string, map[string]string, string, io.Writer) error {
		t.Error("Installation trotz ungültiger Eingabe gestartet")
		return nil
	}}
	for _, body := range []string{
		`{"password":"kurz","instance":"0123456789abcdef"}`,
		`{"password":"` + valkeyTestPass + `"}`,
		`{"password":"` + valkeyTestPass + `","instance":"pdh"}`,
		`{"password":"` + valkeyTestPass + `","instance":"0123456789abcdef*"}`,
		`{"password":"` + valkeyTestPass + `;rm","instance":"0123456789abcdef"}`,
		`kaputt`,
	} {
		rec := httptest.NewRecorder()
		a.valkeyInstallHandler(rec, httptest.NewRequest(http.MethodPost, "/v1/valkey/install", strings.NewReader(body)))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: Status %d %s", body, rec.Code, rec.Body.String())
		}
	}
}

func TestValkeyInstallRunsAndNeverSendsPasswordToHost(t *testing.T) {
	release := make(chan struct{})
	var gotScript string
	var gotEnv map[string]string
	a := &updateAgent{mode: "systemd", valkeyRun: func(_ context.Context, script string, env map[string]string, _ string, out io.Writer) error {
		gotScript, gotEnv = script, env
		_, _ = io.WriteString(out, "fertig\n")
		<-release
		return nil
	}}
	rec := httptest.NewRecorder()
	a.valkeyInstallHandler(rec, httptest.NewRequest(http.MethodPost, "/v1/valkey/install", strings.NewReader(`{"password":"`+valkeyTestPass+`","instance":"0123456789abcdef"}`)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("Start: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	a.valkeyInstallHandler(rec, httptest.NewRequest(http.MethodPost, "/v1/valkey/install", strings.NewReader(`{"password":"`+valkeyTestPass+`","instance":"0123456789abcdef"}`)))
	if rec.Code != http.StatusConflict {
		t.Fatalf("zweiter Start: %d %s", rec.Code, rec.Body.String())
	}
	close(release)
	var st haInstallStatus
	for i := 0; i < 200; i++ {
		rec = httptest.NewRecorder()
		a.valkeyStatusHandler(rec, httptest.NewRequest(http.MethodGet, "/v1/valkey/install", nil))
		_ = json.Unmarshal(rec.Body.Bytes(), &st)
		if st.Done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !st.Done || st.Running || st.Error != "" || !strings.Contains(st.Log, "fertig") {
		t.Fatalf("Status: %+v", st)
	}
	sum := sha256.Sum256([]byte(valkeyTestPass))
	if gotEnv["PDH_VALKEY_HASH"] != hex.EncodeToString(sum[:]) || gotEnv["PDH_VALKEY_INST"] != "0123456789abcdef" {
		t.Fatalf("Umgebung: %v", gotEnv)
	}
	for k, v := range gotEnv {
		if strings.Contains(v, valkeyTestPass) {
			t.Fatalf("Kennwort im Klartext in %s", k)
		}
	}
	if strings.Contains(gotScript, valkeyTestPass) || strings.Contains(gotEnv["PDH_VALKEY_SCRIPT"], valkeyTestPass) {
		t.Fatal("Kennwort im Skript")
	}
	for _, want := range []string{"systemd-run --wait --pipe --collect --quiet", "--setenv=PDH_VALKEY_HASH", `"$PDH_VALKEY_SCRIPT"`} {
		if !strings.Contains(gotScript, want) {
			t.Fatalf("Skript ohne %q", want)
		}
	}
}

func TestValkeyInstallScriptSafety(t *testing.T) {
	s := valkeyInstallInner
	// Muss: nur lokal, ohne Speichern, begrenzt, ACL ohne gefährliche Befehle, eigener Dienst, klare Meldung ohne Paket
	for _, want := range []string{
		"port 0", "put_file", "mktemp", "owner_ok \"$META\"", "root_ok \"$CONF\"", "user_uid=", "group_gid=", "übernimmt systemd dieses Verzeichnis", "SOCK=/run/pdh-valkey/valkey.sock", "unixsocket $SOCK", "unixsocketperm 660", "RuntimeDirectory=pdh-valkey", "usermod -aG pdh-valkey pdh", "/var/lib/pdh-valkey-meta", `save ""`, "appendonly no", "MB=64", "POL=allkeys-lru", `MEM="$MB"mb`, `MEMMAX="$MAX"M`, "maxmemory $MEM", "maxmemory-policy $POL", "MemoryMax=$MEMMAX", "flock -n 9", "journal_recover", "protected-mode yes",
		"user default off", "-@all +get +set +del +ping +info", "~pdh:v1:$INST:*", "PDH-verwaltet", "/usr/bin/valkey-server", "valkey-pdh.service", "NoNewPrivileges=true",
		"ist in den Paketquellen dieses Servers nicht vorhanden", "Es wurde nichts verändert",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("Installationsskript ohne %q", want)
		}
	}
	for _, bad := range []string{"+incr", "valkey-server.service", "command -v valkey-server", "flushall", "FLUSHALL", "+@all", "+config", "+keys", "+debug", "bind 0.0.0.0", "bind 127.0.0.1", "MARK=", "requirepass", "docker"} {
		if strings.Contains(s, bad) {
			t.Errorf("Installationsskript enthält %q", bad)
		}
	}
	// Das Kennwort selbst darf nie im Skript stehen, nur der Hash
	if strings.Contains(s, "PDH_VALKEY_PASSWORD") {
		t.Error("Skript liest das Kennwort")
	}
}

// Das Skript muss als Bash gültig sein (Syntaxprüfung ohne Ausführung); in Git Bash/Linux vorhanden.
// Entfernen löscht nur Dateien mit PDH-Marke und rührt den Paketdienst nie an.
func TestValkeyRemoveScriptOnlyOwnMarkedFiles(t *testing.T) {
	s := valkeyRemoveInner
	for _, want := range []string{"PDH-verwaltet", "/var/lib/pdh-valkey-meta", "gehört nicht zum PDH", "Es wurde nichts gelöscht", "ist ein Link", "user_uid", "group_gid", "owner_ok", "failed=1", "Der Besitznachweis bleibt erhalten"} {
		if !strings.Contains(s, want) {
			t.Errorf("Entfernen ohne %q", want)
		}
	}
	for _, bad := range []string{"rm -rf", "valkey-server.service", "apt-get remove", "apt remove"} {
		if strings.Contains(s, bad) {
			t.Errorf("Entfernen enthält %q", bad)
		}
	}
}

func TestValkeyScriptsSyntax(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash fehlt")
	}
	for name, s := range map[string]string{"install": valkeyInstallInner, "remove": valkeyRemoveInner, "wrapper": valkeyScriptWrapper} {
		cmd := exec.Command(bash, "-n") // liest das Skript von der Standardeingabe (kein Pfad: Windows-bash/WSL)
		cmd.Stdin = strings.NewReader(strings.ReplaceAll(s, "\r\n", "\n"))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s: Syntaxfehler: %v\n%s", name, err, out)
		}
	}
}

// Die Prüffunktionen für den Besitznachweis: nur root:root, nicht für Gruppe/Andere schreibbar, kein Link.
func TestValkeyOwnerChecks(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash fehlt")
	}
	fn, _, _ := strings.Cut(valkeyHelpers, "UNIT=")
	fn = strings.ReplaceAll(fn, "\r\n", "\n")
	dir := t.TempDir()
	file := dir + "/datei"
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		stat, fn string
		ok       bool
	}{
		{"0 0 755", "owner_ok", true},
		{"0 0 644", "owner_ok", true},
		{"1000 0 755", "owner_ok", false},
		{"0 1000 755", "owner_ok", false},
		{"0 0 775", "owner_ok", false},
		{"0 0 757", "owner_ok", false},
		{"0 33 750", "root_ok", true},
		{"0 33 770", "root_ok", false},
		{"1000 33 750", "root_ok", false},
	} {
		script := fn + "stat() { echo \"" + c.stat + "\"; }\n" + c.fn + " " + file + "\n"
		cmd := exec.Command(bash, "-s")
		cmd.Stdin = strings.NewReader(script)
		err := cmd.Run()
		if (err == nil) != c.ok {
			t.Errorf("%s bei %q: erwartet ok=%v, Fehler=%v", c.fn, c.stat, c.ok, err)
		}
	}
	// Links werden immer abgelehnt
	link := dir + "/link"
	if os.Symlink(file, link) == nil {
		cmd := exec.Command(bash, "-s")
		cmd.Stdin = strings.NewReader(fn + "stat() { echo \"0 0 755\"; }\nowner_ok " + link + "\n")
		if err := cmd.Run(); err == nil {
			t.Error("ein Link darf nie als Besitznachweis gelten")
		}
	}
}
