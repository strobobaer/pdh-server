package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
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
	a := &updateAgent{mode: "systemd", valkeyRun: func(context.Context, string, map[string]string, io.Writer) error {
		t.Error("Installation trotz ungültiger Eingabe gestartet")
		return nil
	}}
	for _, body := range []string{
		`{"password":"kurz","port":6380,"instance":"0123456789abcdef"}`,
		`{"password":"`+valkeyTestPass+`","port":6380}`,
		`{"password":"`+valkeyTestPass+`","port":6380,"instance":"pdh"}`,
		`{"password":"`+valkeyTestPass+`","port":6380,"instance":"0123456789abcdef*"}`,
		`{"password":"` + valkeyTestPass + `;rm","port":6380,"instance":"0123456789abcdef"}`,
		`{"password":"` + valkeyTestPass + `","port":80}`,
		`{"password":"` + valkeyTestPass + `","port":70000}`,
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
	a := &updateAgent{mode: "systemd", valkeyRun: func(_ context.Context, script string, env map[string]string, out io.Writer) error {
		gotScript, gotEnv = script, env
		_, _ = io.WriteString(out, "fertig\n")
		<-release
		return nil
	}}
	rec := httptest.NewRecorder()
	a.valkeyInstallHandler(rec, httptest.NewRequest(http.MethodPost, "/v1/valkey/install", strings.NewReader(`{"password":"`+valkeyTestPass+`","port":6380,"instance":"0123456789abcdef"}`)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("Start: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	a.valkeyInstallHandler(rec, httptest.NewRequest(http.MethodPost, "/v1/valkey/install", strings.NewReader(`{"password":"`+valkeyTestPass+`","port":6380,"instance":"0123456789abcdef"}`)))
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
	if gotEnv["PDH_VALKEY_HASH"] != hex.EncodeToString(sum[:]) || gotEnv["PDH_VALKEY_PORT"] != "6380" || gotEnv["PDH_VALKEY_INST"] != "0123456789abcdef" {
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
		"bind 127.0.0.1", `save ""`, "appendonly no", "maxmemory 64mb", "allkeys-lru", "protected-mode yes",
		"user default off", "-@all +get +set +del +ping +info", "~pdh:v1:$INST:*", "PDH-verwaltet", "/usr/bin/valkey-server", ".pdh-managed", "valkey-pdh.service", "NoNewPrivileges=true",
		"ist in den Paketquellen dieses Servers nicht vorhanden", "Es wurde nichts verändert",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("Installationsskript ohne %q", want)
		}
	}
	for _, bad := range []string{"+incr", "valkey-server.service", "command -v valkey-server", "flushall", "FLUSHALL", "+@all", "+config", "+keys", "+debug", "bind 0.0.0.0", "requirepass", "docker"} {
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
	for _, want := range []string{"PDH-verwaltet", ".pdh-managed", "gehört nicht zum PDH", "Es wurde nichts gelöscht"} {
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
