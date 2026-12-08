package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// presetBroken: ein früherer Lauf endete „gestört“.
func (s *cfdSc) presetBroken() {
	j0 := cfdJob{ID: "cfd-old", Kind: cfdKindUpdate, From: "2026.11.2", To: "2026.12.0", ConsoleCmd: "sudo systemctl restart cloudflared"}
	s.a.cfdFinish(&j0, cfdOutBroken, "Tunnel gestört")
}

func (s *cfdSc) wantBroken(want bool, what string) {
	s.t.Helper()
	_, st := s.a.cfdSnapshot()
	if got := st.brokenRecord() != nil && st.brokenRecord().Outcome == cfdOutBroken; got != want {
		s.t.Errorf("%s: Störung gemerkt = %v, erwartet %v (%+v)", what, got, want, st)
	}
}

// C1: Eine Störung endet nur, wenn ein Lauf den Tunnel wirklich geprüft hat.
func TestCfdBrokenKeptWithoutTunnelCheck(t *testing.T) {
	t.Run("Dienst war aus", func(t *testing.T) {
		s := newCfdSc(t)
		s.presetBroken()
		cfdSetSvc(s.f, "inactive")
		s.onUnit(s.key("2026.12.0", false, false), "2026.12.0", "", nil)
		s.start("2026.12.0", false)
		j := s.run(40, 6*time.Second)
		if j.Outcome != cfdOutOK {
			t.Fatalf("%+v", j)
		}
		s.wantBroken(true, "Dienst war aus")
	})
	t.Run("nur Dienst geprüft", func(t *testing.T) {
		s := newCfdSc(t)
		s.presetBroken()
		s.onUnit(s.key("2026.12.0", false, false), "2026.12.0", "", nil)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
		t.Cleanup(srv.Close)
		u, _ := url.Parse(srv.URL)
		port, _ := strconv.Atoi(u.Port())
		s.a.cfdPorts = []int{port}
		s.show(5)
		s.start("2026.12.0", true)
		j := s.run(60, 5*time.Second)
		if j.Outcome != cfdOutOK || !j.ServiceOnly {
			t.Fatalf("%+v", j)
		}
		s.wantBroken(true, "serviceOnly")
	})
	t.Run("Tunnel geprüft", func(t *testing.T) {
		s := newCfdSc(t)
		s.presetBroken()
		s.onUnit(s.key("2026.12.0", false, false), "2026.12.0", "", nil)
		s.tunnel("2026.11.2", "4", 200)
		s.late = func() { s.tunnel("2026.12.0", "4", 200) }
		s.start("2026.12.0", false)
		j := s.run(40, 6*time.Second)
		if j.Outcome != cfdOutOK || !strings.Contains(j.Result, "4 Verbindungen") {
			t.Fatalf("%+v", j)
		}
		s.wantBroken(false, "mit Tunnelprüfung")
	})
}

// C1: Eine alte Zustandsdatei kennt nur last_run (gestört), kein broken_run – die Störung geht durch einen
// späteren Fehlschlag nicht verloren.
func TestCfdBrokenFromOldStateFile(t *testing.T) {
	s := newCfdSc(t)
	old := `{"last_run":{"id":"cfd-x","kind":"update","from":"2026.11.2","to":"2026.12.0","outcome":"gestoert","message":"Tunnel gestört","console_cmd":"sudo systemctl restart cloudflared","ok":false}}`
	if err := os.WriteFile(cfdStateFile(), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	s.a.cfdLoad()
	j := cfdJob{ID: "cfd-y", Kind: cfdKindUpdate, From: "2026.11.2", To: "2026.12.0"}
	s.a.cfdFinish(&j, cfdOutFailed, "Download fehlgeschlagen")
	s.wantBroken(true, "alte Zustandsdatei")
}

// C2: „Zurück zu …“ verlangt am Agenten die gezeigte Version.
func TestCfdRollbackHandlerNeedsVersion(t *testing.T) {
	c := newCfdAPI(t)
	// kein Ziel bekannt
	code, m := c.do("POST", "/v1/cloudflared/rollback", `{"by":"admin","version":"2026.11.2"}`)
	if code != 409 || m["error"] != cfdNoPrevHandlerMsg {
		t.Fatalf("kein Ziel: %d %+v", code, m)
	}
	code, m = c.do("POST", "/v1/cloudflared/rollback", `{"by":"admin"}`)
	if code != 409 || m["error"] != cfdNoPrevHandlerMsg {
		t.Fatalf("kein Ziel ohne Version: %d %+v", code, m)
	}
	c = newCfdAPI(t)
	c.afterUpdate()
	c.fresh()
	for _, body := range []string{`{"by":"admin"}`, `{"by":"admin","version":""}`, `{"by":"admin","version":"2026.9.9"}`} {
		code, m = c.do("POST", "/v1/cloudflared/rollback", body)
		if code != 409 || m["error"] != errCfdRbTarget.Error() {
			t.Fatalf("%s: %d %+v", body, code, m)
		}
	}
	if j, _ := c.a.cfdSnapshot(); j.open() {
		t.Fatalf("Auftrag trotz Ablehnung: %+v", j)
	}
	code, m = c.do("POST", "/v1/cloudflared/rollback", `{"by":"admin","version":"2026.11.2"}`)
	job, _ := m["job"].(map[string]any)
	if code != 200 || job["kind"] != "zurueck" {
		t.Fatalf("richtige Version: %d %+v", code, m)
	}
}

// C3: Steuerzeichen zuerst entfernen, dann schwärzen; maskierte Anführungszeichen im Wert.
func TestCfdCleanByRedactsAfterStripping(t *testing.T) {
	for _, c := range []struct {
		in   string
		gone []string // kein Rest des Werts im Ergebnis
	}{
		{"Anna --tok\x01en geheim123", []string{"geheim123"}},
		{"Anna --token\x02 geheim123", []string{"geheim123"}},
		{"Anna eyJhIjoiYWJjZGVm\x03Z2hpamts+bW5vcHFy/c3R1dnd4=", []string{"eyJ", "Z2hpamts", "YWJjZGVm"}},
		{"Anna --token \"ab\\\"cd geheim123\" x", []string{"ab", "cd", "geheim123", "\\"}},
	} {
		got := cfdCleanBy(c.in)
		for _, g := range c.gone {
			if strings.Contains(got, g) {
				t.Errorf("%q -> %q enthält noch %q", c.in, got, g)
			}
		}
		if !strings.HasPrefix(got, "Anna") {
			t.Errorf("%q -> %q: Name verloren", c.in, got)
		}
	}
	if got := cfdRedact(`run --token "ab\"cd geheim123" --no-autoupdate`); strings.Contains(got, "geheim123") || strings.Contains(got, "cd") || !strings.Contains(got, "--no-autoupdate") {
		t.Errorf("maskiertes Anführungszeichen: %q", got)
	}
}

// D2: Lief der Dienst vorher und der Neustart nach dem Fehlschlag scheitert, steht das im Ergebnis – nicht „nichts geändert“.
func TestCfdServiceRestartFailureReported(t *testing.T) {
	failUnit := func(s *cfdSc) {
		key := s.key("2026.12.0", false, false)
		s.onUnit(key, "", "x", errors.New("exit status 1"))
		s.f.on[key] = func() { cfdSetSvc(s.f, "inactive") } // das Paket hat den Dienst gestoppt, die Version blieb
	}
	t.Run("Start scheitert", func(t *testing.T) {
		s := newCfdSc(t)
		failUnit(s)
		s.f.err["systemctl start cloudflared"] = errors.New("exit status 1")
		s.start("2026.12.0", false)
		j := s.run(30, 6*time.Second)
		if j.Outcome != cfdOutBroken || strings.Contains(j.Result, "nichts geändert") || !strings.Contains(j.Result, "nicht wieder starten") {
			t.Fatalf("%+v", j)
		}
		if j.ConsoleCmd != "sudo systemctl start cloudflared" {
			t.Errorf("Konsolenbefehl %q", j.ConsoleCmd)
		}
		if n := s.called("systemctl start cloudflared"); n != 1 {
			t.Errorf("Dienst %d-mal gestartet", n)
		}
	})
	t.Run("lief vorher nicht", func(t *testing.T) {
		s := newCfdSc(t)
		cfdSetSvc(s.f, "inactive")
		failUnit(s)
		s.f.err["systemctl start cloudflared"] = errors.New("exit status 1")
		s.start("2026.12.0", false)
		j := s.run(30, 6*time.Second)
		if j.Outcome != cfdOutFailed || !strings.Contains(j.Result, "nichts geändert") {
			t.Fatalf("%+v", j)
		}
		if n := s.called("systemctl start"); n != 0 {
			t.Errorf("gestoppter Dienst gestartet (%d)", n)
		}
	})
}

// D3: Eine Rücknahme (Paketquelle) von Hand festgehaltener Version merkt kein PDH-Festhalten – das nächste Update fragt.
func TestCfdRollbackKindManualHoldNotHeld(t *testing.T) {
	s := newCfdSc(t)
	s.repo()
	s.afterUpdate()
	s.f.mu.Lock()
	s.f.status = "hold ok installed" // von Hand festgehalten
	s.f.mu.Unlock()
	s.tunnel("2026.12.0", "4", 200)
	rb := s.key("2026.11.2", true, true) // hebt das Festhalten von Hand auf, die Einheit hält danach wieder fest
	s.onUnit(rb, "2026.11.2", "", nil)
	if j, err := s.startKind(cfdKindRollback, true); err != nil || !j.ManualHold || j.Art != cfdArtRepo {
		t.Fatalf("%v %+v", err, j)
	}
	s.tunnel("2026.11.2", "4", 200)
	if j := s.run(30, 6*time.Second); j.Outcome != cfdOutOK {
		t.Fatalf("%+v", j)
	}
	if _, st := s.a.cfdSnapshot(); st.Held {
		t.Error("von Hand festgehalten, aber als PDH-Festhalten gemerkt")
	}
	_, err := s.a.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0"))
	var nc *cfdNeedConfirm
	if !errors.As(err, &nc) || !strings.Contains(nc.Reason, "von Hand festgehalten") {
		t.Fatalf("nächstes Update fragt nicht nach dem Festhalten: %v", err)
	}
}
