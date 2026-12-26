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
)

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
	a.valkeyRun = func(_ context.Context, _ string, env map[string]string, _ io.Writer) error {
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
	_, v = tuneCall(t, a, http.MethodPost, `{"maxmemory_mb":256,"policy":"allkeys-lfu","by":"Erika\nMuster"}`)
	if !v.OK || v.MaxMB != 256 || v.Policy != "allkeys-lfu" || len(v.History) != 1 || v.History[0].By != "Erika Muster" || v.Revert == nil || v.Revert.MaxMB != 64 {
		t.Fatalf("geändert: %+v %+v", v, v.History)
	}
	_, v = tuneCall(t, a, http.MethodPost, `{"revert":true}`)
	if !v.OK || v.MaxMB != 64 || v.Policy != "allkeys-lru" || len(v.History) != 2 {
		t.Fatalf("zurück: %+v", v)
	}
}

func TestValkeyTuneRejectsBadInputWithoutRunning(t *testing.T) {
	a := tuneAgent(t)
	a.valkeyRun = func(context.Context, string, map[string]string, io.Writer) error {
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
		`{"revert":true}`,
		`kaputt`,
	} {
		if code, v := tuneCall(t, a, http.MethodPost, body); code != http.StatusBadRequest || v.OK {
			t.Errorf("%s: %d %+v", body, code, v)
		}
	}
}

func TestValkeyTuneFailureKeepsHistoryClean(t *testing.T) {
	a := tuneAgent(t)
	a.valkeyRun = func(_ context.Context, _ string, _ map[string]string, out io.Writer) error {
		_, _ = io.WriteString(out, "FEHLER: Der Dienst startet nicht. Der alte Stand ist wiederhergestellt.\n")
		return errors.New("exit status 1")
	}
	_, v := tuneCall(t, a, http.MethodPost, `{"maxmemory_mb":128,"policy":"allkeys-lru"}`)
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

func TestValkeyTuneScripts(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("kein bash")
	}
	for name, s := range map[string]string{"tune": valkeyTuneInner, "wrapper": valkeyTuneWrapper, "install": valkeyInstallInner} {
		f := filepath.Join(t.TempDir(), name+".sh")
		_ = os.WriteFile(f, []byte(s), 0o644)
		if out, err := exec.Command(bash, "-n", f).CombinedOutput(); err != nil {
			t.Errorf("%s: Syntaxfehler %v %s", name, err, out)
		}
	}
}
