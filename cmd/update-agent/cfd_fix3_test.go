package main

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// E1: --token mit Anführungszeichen, ein " --" im Wert beendet die Schwärzung nicht.
func TestCfdRedactTokenFlagForms(t *testing.T) {
	for _, c := range []struct {
		in         string
		gone, keep []string
	}{
		{`run --token "ab\"cd --rest geheim123" --no-autoupdate`, []string{"rest", "geheim123", "ab"}, []string{"--no-autoupdate", "run --token"}},
		{`run --token 'x y z' --a`, []string{"x y", " z'"}, []string{"--a"}},
		{`run --token=abc def`, []string{"abc"}, []string{"def"}},
		{"run --token", nil, []string{"run --token"}},
		{"run --token \n--other", nil, []string{"--other"}},
		{"run --token --other", nil, []string{"--other"}},
		{`run --token "offen --rest geheim123`, []string{"geheim123", "rest"}, nil},
	} {
		got := cfdRedact(c.in)
		for _, g := range c.gone {
			if strings.Contains(got, g) {
				t.Errorf("%q -> %q enthält noch %q", c.in, got, g)
			}
		}
		for _, k := range c.keep {
			if !strings.Contains(got, k) {
				t.Errorf("%q -> %q verliert %q", c.in, got, k)
			}
		}
	}
	if got := cfdRedact("run --token --other"); strings.Contains(got, "***") {
		t.Errorf("folgendes Flag mitgeschwärzt: %q", got)
	}
}

// E2: cfdEnsureRunning wertet einen unbekannten Zustand nicht als Erfolg.
func TestCfdEnsureRunningUnknownState(t *testing.T) {
	oldW, oldP := cfdEnsureWait, cfdEnsurePoll
	cfdEnsureWait, cfdEnsurePoll = 300*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { cfdEnsureWait, cfdEnsurePoll = oldW, oldP })
	const show = "systemctl show -p LoadState -p ActiveState -p UnitFileState -p MainPID -p NRestarts cloudflared"
	// seq: Zustand je Lesen nach dem Fehlschlag des Pakets (ab dem zweiten Lesen: 1 = Fehler, 2 = startet, 3 = aktiv)
	run := func(t *testing.T, seq func(n int) string) cfdJob {
		s := newCfdSc(t)
		key := s.key("2026.12.0", false, false)
		s.onUnit(key, "", "x", errors.New("exit status 1"))
		n := 0
		armed := false
		s.f.on[key] = func() { armed = true; cfdSetSvc(s.f, "inactive") }
		s.f.on[show] = func() {
			s.f.mu.Lock()
			defer s.f.mu.Unlock()
			if !armed {
				return
			}
			n++
			delete(s.f.err, show)
			switch seq(n) {
			case "fehler":
				s.f.err[show] = errors.New("exit status 1")
			case "aktiv":
				s.f.out[show] = "LoadState=loaded\nActiveState=active\nUnitFileState=enabled\nMainPID=812\nNRestarts=0\n"
			case "startet":
				s.f.out[show] = "LoadState=loaded\nActiveState=activating\nUnitFileState=enabled\nMainPID=0\nNRestarts=0\n"
			default:
				s.f.out[show] = "LoadState=loaded\nActiveState=inactive\nUnitFileState=enabled\nMainPID=0\nNRestarts=0\n"
			}
		}
		s.f.out["systemctl start cloudflared"] = ""
		s.start("2026.12.0", false)
		return s.run(30, 6*time.Second)
	}
	broken := func(t *testing.T, j cfdJob) {
		t.Helper()
		if j.Outcome != cfdOutBroken || j.ConsoleCmd != "sudo systemctl start cloudflared" {
			t.Fatalf("erwartet gestört mit Konsolenbefehl: %+v", j)
		}
	}
	t.Run("erstes Lesen scheitert, Dienst danach aktiv", func(t *testing.T) {
		j := run(t, func(n int) string {
			if n == 1 {
				return "fehler"
			}
			return "aktiv"
		})
		if j.Outcome != cfdOutFailed || !strings.Contains(j.Result, "nichts geändert") {
			t.Fatalf("%+v", j)
		}
	})
	t.Run("erstes Lesen scheitert, startet nicht", func(t *testing.T) {
		broken(t, run(t, func(n int) string {
			if n == 1 {
				return "fehler"
			}
			return "aus"
		}))
	})
	t.Run("zweites Lesen scheitert", func(t *testing.T) {
		broken(t, run(t, func(n int) string {
			if n == 1 {
				return "aus"
			}
			return "fehler"
		}))
	})
	t.Run("bleibt activating", func(t *testing.T) {
		broken(t, run(t, func(n int) string { return "startet" }))
	})
	t.Run("activating dann aktiv", func(t *testing.T) {
		j := run(t, func(n int) string {
			if n <= 2 {
				return "startet"
			}
			return "aktiv"
		})
		if j.Outcome != cfdOutFailed || !strings.Contains(j.Result, "nichts geändert") {
			t.Fatalf("%+v", j)
		}
	})
}

// F2: Bei „Zurück“ gelten zuerst die Ablehnungen des Auftrags (Verbund usw.) – auch ohne bekannte Vorgängerversion.
func TestCfdRollbackHandlerRefusalsFirst(t *testing.T) {
	c := newCfdAPI(t)
	haInstalled(t)
	haFakeSocket(t, `{"ok":true,"configured":true,"mode":"duo","self":{"id":"a","role":"aktiv"}}`)
	for _, body := range []string{`{"by":"admin"}`, `{"by":"admin","version":"2026.11.2"}`} {
		code, m := c.do("POST", "/v1/cloudflared/rollback", body)
		if code == 200 || m["error"] != cfdClusterMsg {
			t.Fatalf("%s: %d %+v", body, code, m)
		}
	}
}

// F3: C1, Rückfall-Zweig – ein Lauf „zurück“ beendet die Störung nur nach geprüftem Tunnel.
func TestCfdOutBackBrokenOnlyWithTunnelCheck(t *testing.T) {
	for _, c := range []struct {
		verified bool
		want     bool
	}{{true, false}, {false, true}} {
		s := newCfdSc(t)
		s.presetBroken()
		j := cfdJob{ID: "cfd-back", Kind: cfdKindUpdate, From: "2026.11.2", To: "2026.12.0", TunnelVerified: c.verified}
		s.a.cfdFinish(&j, cfdOutBack, "zurück")
		s.wantBroken(c.want, "Rückfall, Tunnel geprüft: "+strconv.FormatBool(c.verified))
	}
}

// F3: Eine alte Zustandsdatei (nur last_run „gestört“ oder „unklar“) gilt gleich nach dem Laden als gestört.
func TestCfdLoadCarriesBrokenRun(t *testing.T) {
	for _, outcome := range []string{cfdOutBroken, cfdOutUnclear} {
		s := newCfdSc(t)
		old := `{"last_run":{"id":"cfd-x","kind":"update","from":"2026.11.2","to":"2026.12.0","outcome":"` + outcome + `","message":"m","ok":false}}`
		if err := os.WriteFile(cfdStateFile(), []byte(old), 0o600); err != nil {
			t.Fatal(err)
		}
		s.a.cfdLoad()
		_, st := s.a.cfdSnapshot()
		if st.BrokenRun == nil || st.BrokenRun.Outcome != outcome {
			t.Errorf("%s: nach cfdLoad keine Störung: %+v", outcome, st.BrokenRun)
		}
	}
}

// F3: „Abgebrochen von“ wird über den Handler geschwärzt gespeichert (Token, Steuerzeichen).
func TestCfdAbortHandlerRedactsBy(t *testing.T) {
	c := newCfdAPI(t)
	if _, err := c.a.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0")); err != nil {
		t.Fatal(err)
	}
	body := `{"by":"Anna --tok\u0001en geheim123 \u0002eyJhIjoiYWJjZGVmZ2hpamtsbW5vcHFyc3R1dnd4"}`
	if code, m := c.do("POST", "/v1/cloudflared/job/abort", body); code != 200 {
		t.Fatalf("%d %+v", code, m)
	}
	j, _ := c.a.cfdSnapshot()
	if j.AbortedBy == "" || strings.Contains(j.AbortedBy, "geheim123") || strings.Contains(j.AbortedBy, "eyJ") || strings.ContainsAny(j.AbortedBy, "\x01\x02") {
		t.Errorf("AbortedBy: %q", j.AbortedBy)
	}
	if strings.Contains(j.Result, "geheim123") || strings.Contains(j.Result, "eyJ") {
		t.Errorf("Ergebnis: %q", j.Result)
	}
}
