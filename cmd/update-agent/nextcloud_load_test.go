package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func ncLoadGet(a *updateAgent) ncLoadReply {
	rec := httptest.NewRecorder()
	a.ncLoadHandler(rec, httptest.NewRequest(http.MethodGet, "/v1/nextcloud/load", nil))
	var v ncLoadReply
	_ = json.Unmarshal(rec.Body.Bytes(), &v)
	return v
}

func TestNCLoadValuesAndNightlyCount(t *testing.T) {
	now := time.Date(2026, 12, 26, 14, 0, 0, 0, time.Local)
	counted := make(chan struct{}, 4)
	a := &updateAgent{mode: "systemd", ncStatePath: filepath.Join(t.TempDir(), "nc.json"), clock: func() time.Time { return now }}
	a.ncLoadRun = func(_ context.Context, script string, _ map[string]string) ([]byte, error) {
		if script == ncCountScript {
			defer func() { counted <- struct{}{} }()
			return []byte("DATAKB=2048\n"), nil
		}
		return []byte("DIR=/var/www/nextcloud\nVERSION=30.0.4.1\nLASTCRON=1798290000\nMODE=cron\nFREEKB=4096\n"), nil
	}
	v := ncLoadGet(a)
	if !v.OK || !v.Local || v.Version != "30.0.4.1" || v.LastCron != 1798290000 || v.CronMode != "cron" || v.FreeBytes != 4096*1024 || v.DataBytes != 0 {
		t.Fatalf("%+v", v)
	}
	select {
	case <-counted:
		t.Fatal("am Tag gezählt")
	case <-time.After(50 * time.Millisecond):
	}
	now = time.Date(2026, 12, 27, 2, 0, 0, 0, time.Local)
	ncLoadGet(a)
	<-counted
	for range 100 {
		if v = ncLoadGet(a); v.DataBytes != 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if v.DataBytes != 2048*1024 || v.DataAt.IsZero() || len(counted) != 0 {
		t.Fatalf("nachts gezählt: %+v (%d weitere Läufe)", v, len(counted))
	}
	// älter als 48 Stunden: nie ein alter Wert
	now = time.Date(2026, 12, 30, 14, 0, 0, 0, time.Local)
	if v = ncLoadGet(a); v.DataBytes != 0 || v.DataNote == "" {
		t.Fatalf("alter Wert: %+v", v)
	}
}

func TestNCLoadMissingErrorsDocker(t *testing.T) {
	a := &updateAgent{mode: "systemd", ncStatePath: filepath.Join(t.TempDir(), "nc.json")}
	out, fail := "MISSING\n", error(nil)
	a.ncLoadRun = func(context.Context, string, map[string]string) ([]byte, error) { return []byte(out), fail }
	if v := ncLoadGet(a); !v.OK || v.Local {
		t.Fatalf("ohne Nextcloud: %+v", v)
	}
	out = "ROOTOCC\n"
	if v := ncLoadGet(a); v.OK || v.Error == "" {
		t.Fatalf("occ gehört root: %+v", v)
	}
	out, fail = "geheim in der Ausgabe", errors.New("exit status 1")
	if v := ncLoadGet(a); v.OK || strings.Contains(v.Error, "geheim") {
		t.Fatalf("Ausgabe durchgereicht: %+v", v)
	}
	if v := ncLoadGet(&updateAgent{mode: "docker"}); v.OK {
		t.Fatalf("Docker: %+v", v)
	}
}

func TestNCLoadScripts(t *testing.T) {
	for _, s := range []string{ncLoadScript, ncCountScript} {
		if strings.Contains(s, "occ files:scan") || !strings.Contains(s, "runuser -u \"$U\"") {
			t.Fatal("occ nicht als Eigentümer")
		}
		if bash, err := exec.LookPath("bash"); err == nil {
			f := filepath.Join(t.TempDir(), "s.sh")
			_ = os.WriteFile(f, []byte(s), 0o644)
			if out, err := exec.Command(bash, "-n", f).CombinedOutput(); err != nil {
				t.Errorf("Syntaxfehler %v %s", err, out)
			}
		}
	}
	if !strings.Contains(ncCountScript, "nice -n 19") || !strings.Contains(ncCountScript, "timeout 3600") {
		t.Error("Zählung nicht schonend")
	}
	t.Setenv("PDH_NEXTCLOUD_DIR", "/x; rm -rf /")
	if ncEnvDir() != "" {
		t.Error("ungeprüftes Verzeichnis")
	}
}
