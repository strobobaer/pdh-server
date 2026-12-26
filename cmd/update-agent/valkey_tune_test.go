package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const tunePass = `"password":"abcdefghijklmnopqrstuvwxyz123456"`

// tuneAgent: Agent mit Einstellungsdateien im Testordner; 8 GB Arbeitsspeicher → höchstens 1024 MB.
func tuneAgent(t *testing.T) *updateAgent {
	t.Helper()
	dir := t.TempDir()
	a := &updateAgent{mode: "systemd", valkeyConfPath: filepath.Join(dir, "valkey-pdh.conf"), valkeyUnitPath: filepath.Join(dir, "valkey-pdh.service"),
		valkeyHistPath: filepath.Join(dir, "hist.json"), meminfoPath: filepath.Join(dir, "meminfo")}
	write := func(p, s string) {
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(a.meminfoPath, "MemTotal:        8388608 kB\nMemAvailable: 100 kB\n")
	write(a.valkeyConfPath, "# PDH-verwaltet: valkey-pdh\nmaxmemory 64mb\nmaxmemory-policy allkeys-lru\n")
	write(a.valkeyUnitPath, "# PDH-verwaltet: valkey-pdh\n[Service]\nMemoryMax=128M\n")
	// der „Host“ setzt die Werte wie das Skript um
	a.valkeyRun = func(_ context.Context, _ string, env map[string]string, _ string, _ io.Writer) error {
		write(a.valkeyConfPath, "maxmemory "+env["PDH_VALKEY_MB"]+"mb\nmaxmemory-policy "+env["PDH_VALKEY_POLICY"]+"\n")
		return nil
	}
	return a
}

func tuneCall(t *testing.T, a *updateAgent, method, body string) (int, valkeyTuning) {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, "/v1/valkey/tuning", strings.NewReader(body))
	if method == http.MethodGet {
		a.valkeyTuningHandler(rec, req)
	} else {
		a.valkeyTuneHandler(rec, req)
	}
	var v valkeyTuning
	_ = json.Unmarshal(rec.Body.Bytes(), &v)
	return rec.Code, v
}

func TestValkeyTuningReadChangeRevert(t *testing.T) {
	a := tuneAgent(t)
	_, v := tuneCall(t, a, http.MethodGet, "")
	if !v.OK || !v.Installed || v.MaxMB != 64 || v.Policy != "allkeys-lru" || v.ServiceMB != 128 || v.LimitMB != 1024 || v.MinMB != 16 || v.Revert != nil {
		t.Fatalf("Stand: %+v", v)
	}
	_, v = tuneCall(t, a, http.MethodPost, `{"maxmemory_mb":256,"policy":"allkeys-lfu","by":"Erika\nMuster",`+tunePass+`}`)
	if !v.OK || v.MaxMB != 256 || v.Policy != "allkeys-lfu" || len(v.History) != 1 || v.History[0].By != "Erika Muster" || v.Revert == nil || v.Revert.MaxMB != 64 {
		t.Fatalf("geändert: %+v %+v", v, v.History)
	}
	_, v = tuneCall(t, a, http.MethodPost, `{"revert":true,`+tunePass+`}`)
	if !v.OK || v.MaxMB != 64 || v.Policy != "allkeys-lru" || len(v.History) != 2 {
		t.Fatalf("zurück: %+v", v)
	}
}

func TestValkeyTuneRejectsBadInputWithoutRunning(t *testing.T) {
	a := tuneAgent(t)
	a.valkeyRun = func(context.Context, string, map[string]string, string, io.Writer) error {
		t.Error("Skript trotz ungültiger Eingabe gestartet")
		return nil
	}
	for _, body := range []string{
		`{"maxmemory_mb":15,"policy":"allkeys-lru"}`,
		`{"maxmemory_mb":1025,"policy":"allkeys-lru"}`,
		`{"maxmemory_mb":-1,"policy":"allkeys-lru"}`,
		`{"maxmemory_mb":64,"policy":"allkeys-lru\nrequirepass x"}`,
		`{"maxmemory_mb":64,"policy":"allkeys-random"}`,
		`{"maxmemory_mb":"64","policy":"allkeys-lru"}`,
		`{"maxmemory_mb":64,"policy":"allkeys-lru","unit":"ssh"}`,
		`{"revert":true,` + tunePass + `}`,
		`{"maxmemory_mb":64,"policy":"allkeys-lru"}`,
		`{"maxmemory_mb":64,"policy":"allkeys-lru","password":"a b;rm -rf /xxxxxxxxxxxxxxxxxxxxxxxx"}`,
		`kaputt`,
	} {
		if code, v := tuneCall(t, a, http.MethodPost, body); code != http.StatusBadRequest || v.OK {
			t.Errorf("%s: %d %+v", body, code, v)
		}
	}
}

func TestValkeyTuneFailureKeepsHistoryClean(t *testing.T) {
	a := tuneAgent(t)
	a.valkeyRun = func(_ context.Context, _ string, _ map[string]string, _ string, out io.Writer) error {
		_, _ = io.WriteString(out, "FEHLER: Der Dienst startet nicht. Der alte Stand ist wiederhergestellt.\n")
		return errors.New("exit status 1")
	}
	_, v := tuneCall(t, a, http.MethodPost, `{"maxmemory_mb":128,"policy":"allkeys-lru",`+tunePass+`}`)
	if v.OK || !strings.Contains(v.Error, "alte Stand") || len(v.History) != 0 {
		t.Fatalf("%+v", v)
	}
	if a.valkey.status().Running {
		t.Fatal("Sperre nicht freigegeben")
	}
}

func TestValkeyTuneBusyAndDocker(t *testing.T) {
	a := tuneAgent(t)
	a.valkey.running = true
	if code, _ := tuneCall(t, a, http.MethodPost, `{"maxmemory_mb":128,"policy":"allkeys-lru"}`); code != http.StatusConflict {
		t.Fatalf("parallel zur Einrichtung: %d", code)
	}
	d := &updateAgent{mode: "docker"}
	if _, v := tuneCall(t, d, http.MethodGet, ""); v.OK {
		t.Fatalf("Docker: %+v", v)
	}
}

// Kennwort nie im Skript, in Argumenten oder --setenv; Unit mit Zeitgrenzen unter denen des Aufrufers.
func TestValkeyTuneJobLimits(t *testing.T) {
	a := tuneAgent(t)
	var env map[string]string
	var script, stdin string
	a.valkeyRun = func(ctx context.Context, s string, e map[string]string, in string, _ io.Writer) error {
		script, env, stdin = s, e, in
		if d, ok := ctx.Deadline(); !ok || time.Until(d) < 60*time.Second {
			t.Error("Agent gibt vor der Unit auf")
		}
		return nil
	}
	tuneCall(t, a, http.MethodPost, `{"maxmemory_mb":128,"policy":"allkeys-lru",`+tunePass+`}`)
	// nur über die Standardeingabe: weder Umgebung noch Skript
	const pass = "abcdefghijklmnopqrstuvwxyz123456"
	if stdin != pass+"\n" {
		t.Fatalf("Standardeingabe: %q", stdin)
	}
	for k, v := range env {
		if strings.Contains(k+v, pass) || k == "PDH_VALKEY_PASS" {
			t.Fatal("Kennwort in der Umgebung", k)
		}
	}
	if strings.Contains(script, pass) || strings.Contains(script, "PDH_VALKEY_PASS") {
		t.Fatal("Kennwort im Wrapper")
	}
	for _, want := range []string{"-p RuntimeMaxSec=30", "-p TimeoutStopSec=25", "--pipe"} {
		if !strings.Contains(script, want) {
			t.Errorf("Wrapper ohne %q", want)
		}
	}
	for _, want := range []string{"flock -n 9", "info memory", `journal_begin "$OMB" "$OPOL"`, "nicht vollständig wiederherstellen"} {
		if !strings.Contains(env["PDH_VALKEY_SCRIPT"], want) {
			t.Errorf("Skript ohne %q", want)
		}
	}
}

// Ein alter Stand außerhalb der heutigen Grenzen wird nicht angeboten.
func TestValkeyTuneRevertOutsideLimits(t *testing.T) {
	a := tuneAgent(t)
	tuneCall(t, a, http.MethodPost, `{"maxmemory_mb":512,"policy":"allkeys-lru",`+tunePass+`}`)
	tuneCall(t, a, http.MethodPost, `{"maxmemory_mb":64,"policy":"allkeys-lru",`+tunePass+`}`)
	// weniger Arbeitsspeicher als früher: höchstens 256 MB
	if err := os.WriteFile(a.meminfoPath, []byte("MemTotal: 2097152 kB\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, v := tuneCall(t, a, http.MethodGet, "")
	if v.Revert != nil || v.RevertBlocked == nil || v.RevertBlocked.MaxMB != 512 {
		t.Fatalf("%+v %+v", v.Revert, v.RevertBlocked)
	}
	if code, _ := tuneCall(t, a, http.MethodPost, `{"revert":true,`+tunePass+`}`); code != http.StatusBadRequest {
		t.Fatal(code)
	}
}

func TestValkeyRecoverOnlyWhenPending(t *testing.T) {
	a := tuneAgent(t)
	a.valkeyPendingPath = filepath.Join(t.TempDir(), "tune.pending")
	var got string
	a.valkeyRun = func(_ context.Context, _ string, env map[string]string, _ string, _ io.Writer) error {
		got = env["PDH_VALKEY_SCRIPT"]
		return nil
	}
	if a.valkeyRecover(); got != "" {
		t.Fatal("ohne Marke gestartet")
	}
	if err := os.WriteFile(a.valkeyPendingPath, []byte("64 allkeys-lru\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if a.valkeyRecover(); got != valkeyRecoverInner || a.valkey.status().Running {
		t.Fatal("nicht zurückgenommen oder Sperre offen")
	}
}

func TestValkeyTuneScripts(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("kein bash")
	}
	for name, s := range map[string]string{"tune": valkeyTuneInner, "wrapper": valkeyTuneWrapper, "install": valkeyInstallInner, "remove": valkeyRemoveInner, "recover": valkeyRecoverInner} {
		f := filepath.Join(t.TempDir(), name+".sh")
		_ = os.WriteFile(f, []byte(s), 0o644)
		if out, err := exec.Command(bash, "-n", f).CombinedOutput(); err != nil {
			t.Errorf("%s: Syntaxfehler %v %s", name, err, out)
		}
	}
}

// Liegt ein unterbrochenes Umstellen, wird es zuerst zurückgenommen und sonst nichts geändert: Verlauf und
// „Zurücksetzen“ dürfen nie auf dem halben Stand aufbauen.
func TestValkeyTuneRecoversBeforeReading(t *testing.T) {
	a := tuneAgent(t)
	a.valkeyPendingPath = filepath.Join(t.TempDir(), "tune.pending")
	half := "maxmemory 102mb\nmaxmemory-policy allkeys-lfu\n"
	if os.WriteFile(a.valkeyPendingPath, []byte("64 allkeys-lru\n"), 0o600) != nil || os.WriteFile(a.valkeyConfPath, []byte(half), 0o600) != nil {
		t.Fatal("Vorbereitung")
	}
	var scripts []string
	var stdin string
	a.valkeyRun = func(_ context.Context, _ string, env map[string]string, in string, _ io.Writer) error {
		scripts, stdin = append(scripts, env["PDH_VALKEY_SCRIPT"]), in
		_ = os.Remove(a.valkeyPendingPath)
		return os.WriteFile(a.valkeyConfPath, []byte("maxmemory 64mb\nmaxmemory-policy allkeys-lru\n"), 0o600)
	}
	_, v := tuneCall(t, a, http.MethodPost, `{"maxmemory_mb":96,"policy":"allkeys-lru",`+tunePass+`}`)
	if v.OK || !strings.Contains(v.Error, "zurückgenommen") || v.MaxMB != 64 || len(v.History) != 0 {
		t.Fatalf("%+v %+v", v, v.History)
	}
	if len(scripts) != 1 || scripts[0] != valkeyRecoverInner || stdin == "" || a.valkey.status().Running {
		t.Fatalf("%d Läufe, stdin %q", len(scripts), stdin)
	}
}
