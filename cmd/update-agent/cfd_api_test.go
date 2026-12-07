package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

// Aufgabe 7: Schnittstellen des Agenten.

const cfdAPITok = "api-test-token"

type cfdAPI struct {
	*cfdSc
	h http.Handler
}

func newCfdAPI(t *testing.T) *cfdAPI {
	t.Helper()
	s := newCfdSc(t)
	s.a.token = cfdAPITok
	mux := http.NewServeMux()
	s.a.cfdRoutes(mux)
	return &cfdAPI{cfdSc: s, h: mux}
}

func (c *cfdAPI) do(method, path, body string) (int, map[string]any) {
	c.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+cfdAPITok)
	rec := httptest.NewRecorder()
	c.h.ServeHTTP(rec, req)
	var m map[string]any
	if rec.Body.Len() > 0 && rec.Code != http.StatusUnauthorized {
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
			c.t.Fatalf("%s %s: keine JSON-Antwort: %q", method, path, rec.Body.String())
		}
	}
	return rec.Code, m
}

// fresh: der Zwischenspeicher des Stands ist abgelaufen.
func (c *cfdAPI) fresh() { c.clk.add(10 * time.Second) }

func (c *cfdAPI) setReleases() {
	c.a.cfdStateUpdate(func(s *cfdState) {
		s.Releases = []cfdRelease{{Version: "2026.12.0", Published: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC),
			Assets: []cfdAsset{{Name: "cloudflared-linux-amd64.deb"}}}}
	})
}

func TestCfdAPIStatus(t *testing.T) {
	t.Run("Paket mit neuerer Version", func(t *testing.T) {
		c := newCfdAPI(t)
		c.setReleases()
		code, m := c.do("GET", "/v1/cloudflared/status", "")
		if code != 200 || m["ok"] != true || m["art"] != "paket" || m["installed"] != "2026.11.2" || m["latest"] != "2026.12.0" ||
			m["newer"] != true || m["available"] != true || m["docker"] != false || m["cluster"] != false || m["running"] != "2026.11.2" {
			t.Fatalf("%d %+v", code, m)
		}
		if rels, _ := m["releases"].([]any); len(rels) != 1 {
			t.Errorf("releases: %v", m["releases"])
		}
		if m["job"] != nil || m["last_run"] != nil || m["broken"] != false {
			t.Errorf("Auftrag/Lauf: %+v", m)
		}
	})
	t.Run("Docker", func(t *testing.T) {
		c := newCfdAPI(t)
		c.a.mode = "docker"
		code, m := c.do("GET", "/v1/cloudflared/status", "")
		if code != 200 || m["docker"] != true || m["reason"] != dockerNotAvailMsg || m["available"] != false {
			t.Fatalf("%d %+v", code, m)
		}
	})
	t.Run("Verbund", func(t *testing.T) {
		c := newCfdAPI(t)
		haInstalled(t)
		haFakeSocket(t, `{"ok":true,"configured":true,"mode":"duo","self":{"id":"a","role":"aktiv"}}`)
		code, m := c.do("GET", "/v1/cloudflared/status", "")
		if code != 200 || m["cluster"] != true || m["reason"] != cfdClusterMsg || m["installed"] != "2026.11.2" || m["available"] != false {
			t.Fatalf("%d %+v", code, m)
		}
	})
	t.Run("ohne Bearer", func(t *testing.T) {
		c := newCfdAPI(t)
		for _, r := range []struct{ m, p string }{{"GET", "/v1/cloudflared/status"}, {"POST", "/v1/cloudflared/check"},
			{"POST", "/v1/cloudflared/job/start"}, {"POST", "/v1/cloudflared/rollback"}, {"POST", "/v1/cloudflared/restart"},
			{"POST", "/v1/cloudflared/job/abort"}} {
			rec := httptest.NewRecorder()
			c.h.ServeHTTP(rec, httptest.NewRequest(r.m, r.p, strings.NewReader("{}")))
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("%s %s: %d", r.m, r.p, rec.Code)
			}
		}
	})
	t.Run("festgehalten", func(t *testing.T) {
		c := newCfdAPI(t)
		c.f.mu.Lock()
		c.f.status = "hold ok installed"
		c.f.mu.Unlock()
		_, m := c.do("GET", "/v1/cloudflared/status", "")
		if m["held"] != true || m["held_by_pdh"] != false {
			t.Fatalf("von Hand: %+v", m)
		}
		c.a.cfdStateUpdate(func(s *cfdState) { s.Held = true })
		c.fresh()
		_, m = c.do("GET", "/v1/cloudflared/status", "")
		if m["held"] != true || m["held_by_pdh"] != true {
			t.Fatalf("vom PDH: %+v", m)
		}
	})
	t.Run("Programm mit Zeitgeber", func(t *testing.T) {
		c := newCfdAPI(t)
		bin := filepath.Join(c.a.cfdBinDir, "cloudflared")
		if err := os.WriteFile(bin, []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
		c.f.err[cfdJobDq] = errors.New("kein Paket")
		c.f.out[bin+" --version"] = cfdVer("2026.11.2")
		c.f.out[cfdTimerKey] = cfdTimerOut
		c.a.cfdExeOf = func(int) string { return bin }
		_, m := c.do("GET", "/v1/cloudflared/status", "")
		if m["art"] != "programm" || m["self_update"] != true || m["available"] != true || m["foreign_binary"] != false {
			t.Fatalf("%+v", m)
		}
	})
	t.Run("nicht installiert", func(t *testing.T) {
		c := newCfdAPI(t)
		c.f.err[cfdJobDq] = errors.New("nicht installiert")
		_, m := c.do("GET", "/v1/cloudflared/status", "")
		if m["art"] != "fehlt" || m["available"] != false || !strings.Contains(m["reason"].(string), "nicht installiert") {
			t.Fatalf("%+v", m)
		}
	})
	t.Run("Stand höchstens alle 5 s neu", func(t *testing.T) {
		c := newCfdAPI(t)
		c.do("GET", "/v1/cloudflared/status", "")
		c.f.mu.Lock()
		c.f.calls = nil
		c.f.mu.Unlock()
		c.do("GET", "/v1/cloudflared/status", "")
		if c.called("dpkg-query") != 0 {
			t.Error("Erkennung innerhalb von 5 s erneut gelaufen")
		}
		c.fresh()
		c.do("GET", "/v1/cloudflared/status", "")
		if c.called("dpkg-query") == 0 {
			t.Error("Erkennung nach 10 s nicht erneuert")
		}
	})
}

func TestCfdAPIStatusShortRunsNoCommands(t *testing.T) {
	c := newCfdAPI(t)
	reset := func() {
		c.f.mu.Lock()
		c.f.calls = nil
		c.f.mu.Unlock()
	}
	c.a.cfdStateUpdate(func(s *cfdState) {
		s.LastRun = &cfdLastRun{ID: "x", Kind: cfdKindUpdate, Outcome: cfdOutOK, OK: true, ConsoleCmd: "sudo dpkg -i /x"}
	})
	reset()
	code, m := c.do("GET", "/v1/cloudflared/status?kurz=1", "")
	if code != 200 || len(c.callList()) != 0 || m["broken"] != false || m["console_cmd"] != "sudo dpkg -i /x" {
		t.Fatalf("ok: %d %v %+v", code, c.callList(), m)
	}
	if _, has := m["installed"]; has && m["installed"] != "" {
		t.Errorf("kurz liefert die Erkennung: %+v", m)
	}
	c.a.cfdStateUpdate(func(s *cfdState) { s.LastRun.Outcome, s.LastRun.OK = cfdOutBroken, false })
	c.tunnel("2026.11.2", "0", 503)
	reset()
	_, m = c.do("GET", "/v1/cloudflared/status?kurz=1", "")
	if m["broken"] != true {
		t.Fatalf("keine Verbindung: %+v", m)
	}
	for _, call := range c.callList() {
		if !strings.HasPrefix(call, "systemctl show") {
			t.Errorf("Befehl im Wächter: %s", call)
		}
	}
	c.tunnel("2026.11.2", "4", 200)
	_, m = c.do("GET", "/v1/cloudflared/status?kurz=1", "")
	if m["broken"] != false {
		t.Fatalf("repariert: %+v", m)
	}
	// „unklar“ zählt wie „gestört“
	c.a.cfdStateUpdate(func(s *cfdState) { s.LastRun.Outcome = cfdOutUnclear })
	c.tunnel("2026.11.2", "0", 503)
	if _, m = c.do("GET", "/v1/cloudflared/status?kurz=1", ""); m["broken"] != true {
		t.Fatalf("unklar: %+v", m)
	}
}

func TestCfdBrokenNow(t *testing.T) {
	good := cfdTunnel{Known: true, Ready: true, Connections: 1}
	on := cfdService{Active: true}
	cases := []struct {
		name string
		lr   *cfdLastRun
		svc  cfdService
		tn   cfdTunnel
		want bool
	}{
		{"kein Lauf", nil, on, good, false},
		{"ok", &cfdLastRun{Outcome: cfdOutOK}, cfdService{}, cfdTunnel{}, false},
		{"zurück", &cfdLastRun{Outcome: cfdOutBack}, cfdService{}, cfdTunnel{}, false},
		{"gestört, wieder gut", &cfdLastRun{Outcome: cfdOutBroken}, on, good, false},
		{"gestört, Dienst aus", &cfdLastRun{Outcome: cfdOutBroken}, cfdService{}, good, true},
		{"gestört, nicht bereit", &cfdLastRun{Outcome: cfdOutBroken}, on, cfdTunnel{Known: true, Connections: 4}, true},
		{"unklar, keine Verbindung", &cfdLastRun{Outcome: cfdOutUnclear}, on, cfdTunnel{Known: true, Ready: true}, true},
		{"gestört, Tunnel nicht lesbar, Dienst aktiv", &cfdLastRun{Outcome: cfdOutBroken}, on, cfdTunnel{}, false},
		{"gestört, Tunnel nicht eindeutig, Dienst aktiv", &cfdLastRun{Outcome: cfdOutBroken}, on, cfdTunnel{Ambiguous: true}, false},
		{"gestört, Tunnel nicht lesbar, Dienst aus", &cfdLastRun{Outcome: cfdOutBroken}, cfdService{}, cfdTunnel{}, true},
	}
	for _, c := range cases {
		if got := cfdBrokenNow(c.lr, c.svc, c.tn); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestCfdAPIStartCodes(t *testing.T) {
	c := newCfdAPI(t)
	code, m := c.do("POST", "/v1/cloudflared/job/start", `{"version":"2026.12.0","by":"admin"}`)
	job, _ := m["job"].(map[string]any)
	if code != 200 || m["ok"] != true || job["kind"] != "update" || job["step"] != "laden" || job["to"] != "2026.12.0" ||
		job["step_text"] != "Lade und prüfe die Datei" || job["abortable"] != true {
		t.Fatalf("Start: %d %+v", code, m)
	}
	// zweiter Start: läuft schon
	code, m = c.do("POST", "/v1/cloudflared/job/start", `{"version":"2026.12.0","by":"admin"}`)
	if code != 400 || m["ok"] != false || m["error"] != cfdRunningMsg {
		t.Fatalf("zweiter Start: %d %+v", code, m)
	}
	// Abbruch im Schritt „laden“
	code, m = c.do("POST", "/v1/cloudflared/job/abort", `{"by":"admin"}`)
	if job, _ = m["job"].(map[string]any); code != 200 || m["ok"] != true || job["abortable"] != false {
		t.Fatalf("Abbruch: %d %+v", code, m)
	}
	c.a.cfdStep(t.Context())
	if code, m = c.do("POST", "/v1/cloudflared/job/abort", `{"by":"admin"}`); code != 400 || m["ok"] != false {
		t.Fatalf("Abbruch ohne Auftrag: %d %+v", code, m)
	}

	t.Run("keine Verbindung: Rückfrage, dann force", func(t *testing.T) {
		c := newCfdAPI(t)
		c.tunnel("2026.11.2", "0", 503)
		code, m := c.do("POST", "/v1/cloudflared/job/start", `{"version":"2026.12.0","by":"admin"}`)
		if code != 409 || m["confirm"] != true || m["ok"] != false || !strings.Contains(m["error"].(string), "Trotzdem aktualisieren?") {
			t.Fatalf("%d %+v", code, m)
		}
		cfdNothingCreated(t, c.a)
		code, m = c.do("POST", "/v1/cloudflared/job/start", `{"version":"2026.12.0","by":"admin","force":true}`)
		if code != 200 || m["ok"] != true {
			t.Fatalf("force: %d %+v", code, m)
		}
	})
	t.Run("Sperre gehalten", func(t *testing.T) {
		c := newCfdAPI(t)
		release, busy := c.a.lockTryExclusive(lockOS)
		if busy != "" {
			t.Fatal(busy)
		}
		defer release()
		code, m := c.do("POST", "/v1/cloudflared/job/start", `{"version":"2026.12.0","by":"admin"}`)
		if code != 423 || m["ok"] != false || m["error"] != lockBusyMsg(lockOS) {
			t.Fatalf("%d %+v", code, m)
		}
	})
	t.Run("ungültig", func(t *testing.T) {
		c := newCfdAPI(t)
		for _, body := range []string{`{"version":"morgen"}`, `{"version":""}`, `{"version":"2026.11.2"}`, `{kaputt`} {
			if code, m := c.do("POST", "/v1/cloudflared/job/start", body); code != 400 || m["ok"] != false || m["error"] == "" {
				t.Errorf("%s: %d %+v", body, code, m)
			}
		}
		cfdNothingCreated(t, c.a)
	})
	t.Run("Zurück ohne vorige Version", func(t *testing.T) {
		c := newCfdAPI(t)
		code, m := c.do("POST", "/v1/cloudflared/rollback", `{"by":"admin"}`)
		if code != 409 || m["error"] != cfdNoPrevHandlerMsg {
			t.Fatalf("%d %+v", code, m)
		}
	})
	t.Run("Zurück nach einem Update", func(t *testing.T) {
		c := newCfdAPI(t)
		c.afterUpdate()
		c.fresh()
		_, m := c.do("GET", "/v1/cloudflared/status", "")
		if m["previous"] != "2026.11.2" || m["previous_emergency"] != false {
			t.Fatalf("previous: %+v", m)
		}
		code, m := c.do("POST", "/v1/cloudflared/rollback", `{"by":"admin","version":"2026.11.2"}`)
		job, _ := m["job"].(map[string]any)
		if code != 200 || job["kind"] != "zurueck" || job["to"] != "2026.11.2" {
			t.Fatalf("%d %+v", code, m)
		}
	})
	t.Run("Neustart", func(t *testing.T) {
		c := &cfdAPI{cfdSc: restartSc(t)}
		c.a.token = cfdAPITok
		mux := http.NewServeMux()
		c.a.cfdRoutes(mux)
		c.h = mux
		code, m := c.do("POST", "/v1/cloudflared/restart", `{"by":"admin"}`)
		if code != 409 || m["confirm"] != true {
			t.Fatalf("Rückfrage: %d %+v", code, m)
		}
		code, m = c.do("POST", "/v1/cloudflared/restart", `{"by":"admin","force":true}`)
		job, _ := m["job"].(map[string]any)
		if code != 200 || job["kind"] != "neustart" || job["from"] != "2026.11.2" || job["to"] != "2026.12.0" {
			t.Fatalf("%d %+v", code, m)
		}
	})
}

func TestCfdAPICheck(t *testing.T) {
	c := newCfdAPI(t)
	c.gh.listStatus = 503
	code, m := c.do("POST", "/v1/cloudflared/check", "")
	if code != 502 || m["ok"] != false || m["error"] != errCfdGitHub.Error() {
		t.Fatalf("GitHub 503: %d %+v", code, m)
	}
	c.clk.add(10 * time.Second)
	c.gh.mu.Lock()
	c.gh.listStatus = 0
	calls := c.gh.listCalls
	c.gh.mu.Unlock()
	code, m = c.do("POST", "/v1/cloudflared/check", "")
	if code != 200 || !strings.HasPrefix(m["hint"].(string), cfdJustChecked) || m["check_err"] != errCfdGitHub.Error() {
		t.Fatalf("nach 10 s: %d %+v", code, m)
	}
	if c.gh.listCalls != calls {
		t.Error("GitHub innerhalb von 60 s erneut gefragt")
	}
	c.clk.add(61 * time.Second)
	code, m = c.do("POST", "/v1/cloudflared/check", "")
	if rels, _ := m["releases"].([]any); code != 200 || m["hint"] != nil || m["check_err"] != "" || len(rels) != 2 || m["latest"] != "2026.12.0" ||
		m["newer"] != true || m["checked_at"] == "0001-01-01T00:00:00Z" {
		t.Fatalf("nach 61 s: %d %+v", code, m)
	}
	// ein Fehler lässt die alte Liste stehen
	c.gh.mu.Lock()
	c.gh.listStatus = 503
	c.gh.mu.Unlock()
	c.clk.add(61 * time.Second)
	if code, m = c.do("POST", "/v1/cloudflared/check", ""); code != 502 {
		t.Fatalf("%d %+v", code, m)
	}
	c.fresh()
	_, m = c.do("GET", "/v1/cloudflared/status", "")
	if rels, _ := m["releases"].([]any); len(rels) != 2 || m["check_err"] != errCfdGitHub.Error() {
		t.Fatalf("alte Liste: %+v", m)
	}
	t.Run("Docker", func(t *testing.T) {
		d := newCfdAPI(t)
		d.a.mode = "docker"
		code, m := d.do("POST", "/v1/cloudflared/check", "")
		if code != 409 || m["error"] != dockerNotAvailMsg {
			t.Fatalf("%d %+v", code, m)
		}
	})
	t.Run("im Verbund erlaubt", func(t *testing.T) {
		d := newCfdAPI(t)
		haInstalled(t)
		haFakeSocket(t, `{"ok":true,"configured":true,"mode":"duo","self":{"id":"a","role":"aktiv"}}`)
		code, m := d.do("POST", "/v1/cloudflared/check", "")
		if code != 200 || m["cluster"] != true || len(m["releases"].([]any)) != 2 {
			t.Fatalf("%d %+v", code, m)
		}
	})
}

func TestCfdStatusJSONNames(t *testing.T) {
	tr := true
	st := cfdStatusResp{OK: true, Available: true, Cluster: true, Docker: true, Reason: "r", Art: "paket", ArtText: "t", Installed: "2026.11.2",
		Running: "2026.11.2", Held: true, HeldByPDH: true, SelfUpdate: true, NoAutoupdate: &tr, ForeignBinary: true,
		Service: cfdService{Loaded: true}, Tunnel: cfdTunnel{Known: true, NoAutoupdate: &tr},
		Releases: []cfdReleaseView{{Version: "2026.12.0", Published: time.Now()}}, Latest: "2026.12.0", LatestAt: time.Now(), Newer: true,
		CheckedAt: time.Now(), CheckErr: "e", Previous: "2026.11.0", PreviousEmergency: true,
		Failed: []cfdFailed{{Version: "2026.12.0", Reason: "x", At: time.Now()}},
		Job:    &cfdJobView{ID: "a", StartedAt: time.Now(), StepAt: time.Now()}, LastRun: &cfdLastRun{ID: "a", At: time.Now()},
		Broken: true, ConsoleCmd: "c"}
	b, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(b, &top); err != nil {
		t.Fatal(err)
	}
	keys := func(m map[string]json.RawMessage) []string {
		var k []string
		for n := range m {
			k = append(k, n)
		}
		sort.Strings(k)
		return k
	}
	same := func(what string, got map[string]json.RawMessage, want string) {
		t.Helper()
		w := strings.Split(want, ", ")
		sort.Strings(w)
		if g := keys(got); !reflect.DeepEqual(g, w) {
			t.Errorf("%s: %v, erwartet %v", what, g, w)
		}
	}
	sub := func(name string) map[string]json.RawMessage {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(top[name], &m); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return m
	}
	first := func(name string) map[string]json.RawMessage {
		var l []map[string]json.RawMessage
		if err := json.Unmarshal(top[name], &l); err != nil || len(l) != 1 {
			t.Fatalf("%s: %v %s", name, err, top[name])
		}
		return l[0]
	}
	same("Stand", top, "ok, available, cluster, docker, reason, art, art_text, installed, running, held, held_by_pdh, self_update, no_autoupdate, foreign_binary, service, tunnel, releases, latest, latest_at, newer, checked_at, check_err, previous, previous_emergency, failed, job, last_run, broken, console_cmd")
	same("service", sub("service"), "loaded, active, activating, failed, enabled, main_pid, n_restarts, update_timer")
	same("tunnel", sub("tunnel"), "known, ambiguous, ready, port, connections, running, no_autoupdate")
	same("releases", first("releases"), "version, published")
	same("job", sub("job"), "id, kind, step, step_text, from, to, abortable, started_at, step_at")
	same("failed", first("failed"), "version, reason, at")
	same("last_run", sub("last_run"), "id, kind, from, to, outcome, message, journal, console_cmd, at, ok")
}

// Die Start-Routen verlängern die Schreibfrist des Servers (60 s in main.go), weil GitHub (20 s) und die Sondierung
// des Tunnels zusammen länger dauern können: ein Server mit kurzer Frist trennt die Verbindung nicht.
func TestCfdAPIStartExtendsWriteDeadline(t *testing.T) {
	c := newCfdAPI(t)
	c.f.on["dpkg --print-architecture"] = func() { time.Sleep(400 * time.Millisecond) }
	srv := httptest.NewUnstartedServer(c.h)
	srv.Config.WriteTimeout = 150 * time.Millisecond
	srv.Start()
	defer srv.Close()
	req, _ := http.NewRequest("POST", srv.URL+"/v1/cloudflared/job/start", strings.NewReader(`{"version":"2026.12.0","by":"admin"}`))
	req.Header.Set("Authorization", "Bearer "+cfdAPITok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Verbindung getrennt: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
	if cfdHandlerCtx <= 2*cfdAPITimeout+cfdVerifyBinTimeout || cfdHandlerWrite <= cfdHandlerCtx {
		t.Errorf("Fristen zu kurz: %v %v", cfdHandlerCtx, cfdHandlerWrite)
	}
	src, _ := os.ReadFile("main.go")
	if !strings.Contains(string(src), "agent.cfdRoutes(mux)") {
		t.Error("main.go trägt die Routen nicht ein")
	}
}

// Kein Tunnel-Token in Antworten, Zustandsdateien, Protokoll und Journal – auch nicht nach einem Rückfall und „gestört“.
func TestCfdNoSecretsAnywhere(t *testing.T) {
	const tok = "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.SECRETSECRETSECRETSECRET"
	var logBuf bytes.Buffer
	log.SetOutput(&logBuf)
	defer log.SetOutput(os.Stderr)

	check := func(what string, b []byte) {
		t.Helper()
		if bytes.Contains(b, []byte("SECRETSECRET")) || bytes.Contains(b, []byte("eyJhbGci")) {
			t.Errorf("%s enthält das Token: %s", what, b)
		}
	}
	// verify: gleich nach dem Lauf, solange PDH_DR_STATE_DIR noch zu diesem Agenten gehört
	verify := func(x *cfdAPI) {
		t.Helper()
		x.fresh()
		for _, p := range []string{"/v1/cloudflared/status", "/v1/cloudflared/status?kurz=1"} {
			req := httptest.NewRequest("GET", p, nil)
			req.Header.Set("Authorization", "Bearer "+cfdAPITok)
			rec := httptest.NewRecorder()
			x.h.ServeHTTP(rec, req)
			check("Status "+p, rec.Body.Bytes())
		}
		for _, f := range []string{cfdJobFile(), cfdStateFile()} {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Errorf("%s: %v", f, err)
			}
			check(f, b)
		}
		_, st := x.a.cfdSnapshot()
		if st.LastRun == nil {
			t.Error("kein letzter Lauf")
		} else {
			check("LastRun", []byte(st.LastRun.Journal+st.LastRun.Message+st.LastRun.ConsoleCmd))
		}
	}
	// Lauf 1: Rückfall mit Token in Befehlszeile und Journal
	c := newCfdAPI(t)
	cmdDir := filepath.Join(c.a.cfdProcRoot, "812")
	if err := os.MkdirAll(cmdDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cmdDir, "cmdline"), []byte("cloudflared\x00tunnel\x00--no-autoupdate\x00run\x00--token\x00"+tok+"\x00"), 0o644); err != nil {
		t.Fatal(err)
	}
	c.f.out["journalctl -u cloudflared -n 15 --no-pager -o cat"] = "tunnel run --token " + tok + "\ntoken=" + tok + "\nverbindung fehlt\n"
	c.onUnit(c.key("2026.12.0", false, false), "2026.12.0", "", nil)
	c.late = func() { c.tunnel("2026.12.0", "0", 503) }
	c.onUnit(c.key("2026.11.2", false, false), "2026.11.2", "", nil)
	c.f.on[c.key("2026.11.2", false, false)] = func() {
		c.setVersion("2026.11.2")
		_, port := cfdTunnelServer(t, 200, "4", "2026.11.2")
		c.a.cfdPorts = []int{port}
	}
	c.start("2026.12.0", false)
	if j := c.run(60, 6*time.Second); j.Outcome != cfdOutBack {
		t.Fatalf("Lauf 1: %+v", j)
	}
	if _, st := c.a.cfdSnapshot(); st.LastRun == nil || !strings.Contains(st.LastRun.Journal, "verbindung fehlt") || !strings.Contains(st.LastRun.Journal, "***") {
		t.Fatalf("Journal ohne Schwärzung: %+v", st.LastRun)
	}
	verify(c)
	// Lauf 2: ohne Rückweg gestört, Zugang an der Konsole
	d := newCfdAPI(t)
	d.f.out["journalctl -u cloudflared -n 15 --no-pager -o cat"] = "token: " + tok + "\n"
	d.onUnit(d.key("2026.12.0", false, false), "2026.12.0", "x", errors.New("exit status 1"))
	d.onUnit(d.key("2026.11.2", false, false), "", "x --token "+tok, errors.New("exit status 1"))
	d.tunnel("2026.11.2", "2", 200)
	d.start("2026.12.0", false)
	if j := d.run(80, 20*time.Second); j.Outcome != cfdOutBroken {
		t.Fatalf("Lauf 2: %+v", j)
	}
	verify(d)
	check("Protokoll", logBuf.Bytes())
}

// Prüfung Aufgabe 6, Kleinpunkt: die Meldung nennt den Konsolenbefehl.
func TestCfdRunUnknownMsgNamesConsoleCmd(t *testing.T) {
	if !strings.Contains(cfdRunUnknownMsg, "sudo systemctl restart cloudflared") {
		t.Error(cfdRunUnknownMsg)
	}
}

// Korrektur 1, W1: nach dem Ende eines Auftrags zeigt der Stand sofort die Wirklichkeit (kein Rest aus dem
// Zwischenspeicher mitten im Auftrag).
func TestCfdAPIStatusFreshAfterJobEnds(t *testing.T) {
	c := newCfdAPI(t)
	c.onUnit(c.key("2026.12.0", false, false), "2026.12.0", "", nil)
	c.tunnel("2026.12.0", "2", 200)
	c.start("2026.12.0", false)
	for i := 0; i < 600; i++ {
		if c.a.cfdStep(t.Context()) {
			break
		}
		c.do("GET", "/v1/cloudflared/status", "") // füllt den Zwischenspeicher mitten im Auftrag
		c.clk.add(time.Second)
	}
	if j, _ := c.a.cfdSnapshot(); j.Outcome != cfdOutOK {
		t.Fatalf("Auftrag: %+v", j)
	}
	c.tunnel("2026.12.0", "4", 200) // inzwischen vier Verbindungen
	_, m := c.do("GET", "/v1/cloudflared/status", "")
	if tn, _ := m["tunnel"].(map[string]any); m["job"] != nil || tn["connections"] != float64(4) {
		t.Fatalf("veralteter Stand nach dem Ende: %+v", m)
	}
}

// Korrektur 1, W2: scheitert systemctl selbst, wird „gestört“ nicht neu bewertet (letzter Wert, ohne Vorwert false).
func TestCfdAPIBrokenKeepsLastOnServiceError(t *testing.T) {
	const showKey = "systemctl show -p LoadState -p ActiveState -p UnitFileState -p MainPID -p NRestarts cloudflared"
	for _, kurz := range []string{"?kurz=1", ""} {
		c := newCfdAPI(t)
		c.a.cfdStateUpdate(func(s *cfdState) { s.LastRun = &cfdLastRun{ID: "x", Kind: cfdKindUpdate, Outcome: cfdOutBroken} })
		c.f.mu.Lock()
		c.f.err[showKey] = errors.New("Zeitlimit")
		c.f.mu.Unlock()
		if _, m := c.do("GET", "/v1/cloudflared/status"+kurz, ""); m["broken"] != false {
			t.Fatalf("%q ohne Vorwert: %+v", kurz, m)
		}
		c.f.mu.Lock()
		delete(c.f.err, showKey)
		c.f.mu.Unlock()
		c.tunnel("2026.11.2", "0", 503)
		c.fresh()
		if _, m := c.do("GET", "/v1/cloudflared/status"+kurz, ""); m["broken"] != true {
			t.Fatalf("%q ohne Verbindung: %+v", kurz, m)
		}
		c.f.mu.Lock()
		c.f.err[showKey] = errors.New("Zeitlimit")
		c.f.mu.Unlock()
		c.fresh()
		if _, m := c.do("GET", "/v1/cloudflared/status"+kurz, ""); m["broken"] != true {
			t.Fatalf("%q letzter Wert: %+v", kurz, m)
		}
	}
}

// Korrektur 1, K-a: eine abgebrochene Anfrage legt keinen Auftrag mit unvollständiger Vorprüfung an.
func TestCfdStartCancelledContextCreatesNothing(t *testing.T) {
	c := newCfdAPI(t)
	c.tunnel("2026.11.2", "0", 503)
	c.setReleases() // keine GitHub-Abfrage nötig: nur die Fakes laufen
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := c.a.startCfdJob(ctx, cfdStartReq{Kind: cfdKindUpdate, Version: "2026.12.0", By: "admin", Source: srcButton, Force: true})
	if err == nil {
		t.Fatal("Auftrag trotz abgebrochener Anfrage angelegt")
	}
	cfdNothingCreated(t, c.a)
}

// Korrektur 1, K-c: der Abbruch nennt den Grund auch maschinenlesbar.
func TestCfdAPIAbortReason(t *testing.T) {
	c := newCfdAPI(t)
	code, m := c.do("POST", "/v1/cloudflared/job/abort", `{"by":"admin"}`)
	if code != 400 || m["reason"] != "kein_auftrag" || m["error"] == "" {
		t.Fatalf("ohne Auftrag: %d %+v", code, m)
	}
	c.start("2026.12.0", false) // Schritt „einspielen“: Abbruch zu spät
	code, m = c.do("POST", "/v1/cloudflared/job/abort", `{"by":"admin"}`)
	if code != 400 || m["reason"] != "zu_spaet" || m["error"] != cfdAbortLate {
		t.Fatalf("zu spät: %d %+v", code, m)
	}
}

// Korrektur 1, K-b: nach einem Fehler ist schon nach 15 s eine neue Abfrage erlaubt, ein abgebrochener Abruf
// sperrt gar nicht und hinterlässt keinen Fehler; der Hinweis verschleiert einen Fehler nicht.
func TestCfdAPICheckRetryAfterFailure(t *testing.T) {
	c := newCfdAPI(t)
	listCalls := func() int { c.gh.mu.Lock(); defer c.gh.mu.Unlock(); return c.gh.listCalls }
	c.gh.mu.Lock()
	c.gh.listStatus = 503
	c.gh.mu.Unlock()
	c.do("POST", "/v1/cloudflared/check", "")
	c.clk.add(10 * time.Second)
	n := listCalls()
	_, m := c.do("POST", "/v1/cloudflared/check", "")
	if listCalls() != n || !strings.Contains(m["hint"].(string), cfdJustChecked) || !strings.Contains(m["hint"].(string), "fehlgeschlagen") {
		t.Fatalf("nach 10 s: %d Abfragen, %+v", listCalls()-n, m["hint"])
	}
	c.clk.add(6 * time.Second) // 16 s nach dem Fehler
	c.do("POST", "/v1/cloudflared/check", "")
	if listCalls() != n+1 {
		t.Fatalf("nach 16 s nicht neu gefragt: %d", listCalls()-n)
	}

	// vom Client abgebrochen: kein Fehler im Stand, keine Sperre
	d := newCfdAPI(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := d.a.cfdCheck(ctx); err == nil {
		t.Fatal("abgebrochener Abruf ohne Fehler")
	}
	if _, st := d.a.cfdSnapshot(); st.CheckErr != "" {
		t.Errorf("check_err nach Abbruch: %q", st.CheckErr)
	}
	code, m := d.do("POST", "/v1/cloudflared/check", "")
	if code != 200 || m["hint"] != nil || len(m["releases"].([]any)) != 2 {
		t.Fatalf("nach Abbruch: %d %+v", code, m)
	}
}

// callList: Kopie der Aufrufe der Attrappe, unter deren Sperre gelesen (Korrektur 1, K-d).
func (c *cfdAPI) callList() []string {
	c.f.mu.Lock()
	defer c.f.mu.Unlock()
	return append([]string(nil), c.f.calls...)
}

func TestCfdBrokenEvalSvcErrAfterGoodRun(t *testing.T) {
	c := newCfdAPI(t)
	c.a.cfd.lastBroken.Store(true) // Vorwert aus einem früheren, gestörten Lauf
	// der letzte Lauf war ok, systemctl hängt: nie „gestört“
	for _, lr := range []*cfdLastRun{nil, {Outcome: cfdOutOK}, {Outcome: cfdOutBack}} {
		c.a.cfd.lastBroken.Store(true)
		if c.a.cfdBrokenEval(lr, cfdService{}, true, cfdTunnel{}) {
			t.Errorf("Lauf %+v: Broken trotz gutem Lauf", lr)
		}
		if c.a.cfd.lastBroken.Load() {
			t.Errorf("Lauf %+v: Vorwert nicht zurückgesetzt", lr)
		}
	}
	// gestörter Lauf und Hänger: letzter Wert bleibt
	c.a.cfd.lastBroken.Store(true)
	if !c.a.cfdBrokenEval(&cfdLastRun{Outcome: cfdOutBroken}, cfdService{}, true, cfdTunnel{}) {
		t.Error("gestörter Lauf, Hänger: Vorwert true muss bleiben")
	}
}

// K5: Eine Störung bleibt, bis der Tunnel wieder geprüft in Ordnung ist – ein späterer Abbruch oder Downloadfehler
// beendet die Warnung nicht.
func TestCfdAPIBrokenSurvivesLaterFailedRun(t *testing.T) {
	c := newCfdAPI(t)
	c.tunnel("2026.11.2", "0", 503)
	j1 := cfdJob{ID: "cfd-a", Kind: cfdKindUpdate, From: "2026.11.2", To: "2026.12.0", ConsoleCmd: "sudo systemctl restart cloudflared"}
	c.a.cfdFinish(&j1, cfdOutBroken, "Tunnel gestört")
	_, m := c.do("GET", "/v1/cloudflared/status?kurz=1", "")
	if m["broken"] != true {
		t.Fatalf("nach der Störung: %+v", m)
	}
	for _, out := range []string{cfdOutFailed, cfdOutAborted} {
		j2 := cfdJob{ID: "cfd-b-" + out, Kind: cfdKindUpdate, From: "2026.11.2", To: "2026.12.0"}
		c.a.cfdFinish(&j2, out, "Download fehlgeschlagen")
		for _, kurz := range []string{"?kurz=1", ""} {
			c.fresh()
			_, m = c.do("GET", "/v1/cloudflared/status"+kurz, "")
			if m["broken"] != true || m["console_cmd"] != "sudo systemctl restart cloudflared" {
				t.Fatalf("%s %q: Warnung verschwunden: %+v", out, kurz, m)
			}
		}
	}
	// ein Lauf, der den Tunnel geprüft hat, beendet die Störung
	j3 := cfdJob{ID: "cfd-c", Kind: cfdKindUpdate, From: "2026.11.2", To: "2026.12.0", TunnelVerified: true}
	c.tunnel("2026.11.2", "4", 200)
	c.a.cfdFinish(&j3, cfdOutOK, "ok")
	c.tunnel("2026.11.2", "0", 503)
	c.fresh()
	if _, m = c.do("GET", "/v1/cloudflared/status?kurz=1", ""); m["broken"] != false {
		t.Fatalf("nach einem geprüften Lauf: %+v", m)
	}
}
