package main

import (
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
