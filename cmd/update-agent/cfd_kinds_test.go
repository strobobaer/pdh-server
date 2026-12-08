package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Aufgabe 6: Programmdatei, „Zurück zur vorigen Version“ und „Tunnel neu starten“.

const cfdTimerOut = "LoadState=loaded\nActiveState=active\nUnitFileState=enabled\n"
const cfdTimerKey = "systemctl show -p LoadState -p ActiveState -p UnitFileState cloudflared-update.timer"

// cacheFile legt eine Datei im Zwischenspeicher an und liefert sie als cfdFile.
func (s *cfdSc) cacheFile(v, kind string) cfdFile {
	s.t.Helper()
	p, _ := s.a.cfdCachePath(cfdCacheName(v, "amd64", kind))
	if _, err := s.a.cfdCache(); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("inhalt "+v), 0o700); err != nil {
		s.t.Fatal(err)
	}
	h, _ := cfdHashFile(p)
	return cfdFile{Version: v, Path: p, SHA256: h, Kind: kind, Emergency: kind == "notfall"}
}

func (s *cfdSc) startKind(kind string, force bool) (cfdJob, error) {
	s.t.Helper()
	if _, err := s.a.startCfdJob(s.t.Context(), cfdStartReq{Kind: kind, By: "admin", Source: srcButton, Force: force}); err != nil {
		return cfdJob{}, err
	}
	s.a.cfdStep(s.t.Context())
	j, _ := s.a.cfdSnapshot()
	return j, nil
}

// afterUpdate: Update 2026.11.2 → 2026.12.0 ist erledigt (Current 2026.12.0, Previous 2026.11.2).
func (s *cfdSc) afterUpdate() {
	s.t.Helper()
	s.onUnit(s.key("2026.12.0", false, false), "2026.12.0", "", nil)
	s.tunnel("2026.12.0", "4", 200)
	s.start("2026.12.0", false)
	if j := s.run(30, 6*time.Second); j.Outcome != cfdOutOK {
		s.t.Fatalf("Update: %+v", j)
	}
}

func TestCfdBinaryTimerRefused(t *testing.T) {
	setup := func(t *testing.T) *cfdSc {
		s := newCfdSc(t)
		bin := filepath.Join(s.a.cfdBinDir, "cloudflared")
		if err := os.WriteFile(bin, []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
		s.f.err[cfdJobDq] = errors.New("kein Paket")
		s.f.out[bin+" --version"] = cfdVer("2026.11.2")
		s.f.out[cfdTimerKey] = cfdTimerOut
		s.a.cfdExeOf = func(int) string { return bin }
		// eine vorige Version ist bekannt, damit „zurück“ nicht schon daran scheitert
		cur, prev := s.cacheFile("2026.11.2", "bin"), s.cacheFile("2026.10.0", "bin")
		s.a.cfdStateUpdate(func(st *cfdState) { st.Current, st.Previous = cur, prev })
		return s
	}
	for _, kind := range []string{cfdKindUpdate, cfdKindRollback} {
		t.Run(kind, func(t *testing.T) {
			s := setup(t)
			req := cfdStartReq{Kind: kind, Version: "2026.12.0", By: "admin", Source: srcButton, Force: true}
			if kind == cfdKindRollback {
				req.Version = "2026.10.0" // das Ziel, das die Karte zeigt
			}
			_, err := s.a.startCfdJob(t.Context(), req)
			if err == nil || err.Error() != cfdTimerMsg || !strings.Contains(err.Error(), "systemctl disable --now cloudflared-update.timer") {
				t.Fatalf("%v", err)
			}
			if j, _ := s.a.cfdSnapshot(); j.ID != "" || s.a.lockHolder() != "" {
				t.Errorf("Auftrag angelegt: %+v", j)
			}
		})
	}
	t.Run("Neustart erlaubt", func(t *testing.T) {
		s := setup(t)
		s.tunnel("2026.10.0", "4", 200) // läuft noch das alte Programm
		if _, err := s.a.startCfdJob(t.Context(), cfdStartReq{Kind: cfdKindRestart, By: "admin", Source: srcButton, Force: true}); err != nil {
			t.Fatalf("Neustart abgelehnt: %v", err)
		}
	})
	t.Run("Paket mit Zeitgeber nicht abgelehnt", func(t *testing.T) {
		s := newCfdSc(t)
		s.f.out[cfdTimerKey] = cfdTimerOut
		s.tunnel("2026.11.2", "4", 200)
		if _, err := s.a.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0")); err != nil {
			t.Fatalf("abgelehnt: %v", err)
		}
	})
}

// binaryJob: ein Auftrag für ein loses Programm (2026.9.1 → 2026.10.0) im Schritt „einspielen“.
func (s *cfdSc) binaryJob() (bin string) {
	s.t.Helper()
	bin = filepath.Join(s.a.cfdBinDir, "cloudflared")
	if err := os.WriteFile(bin, []byte("alt"), 0o755); err != nil {
		s.t.Fatal(err)
	}
	s.f.err[cfdJobDq] = errors.New("kein Paket")
	s.f.on[bin+" --version"] = func() {
		b, _ := os.ReadFile(bin)
		v := "2026.9.1"
		if string(b) == "inhalt 2026.10.0" {
			v = "2026.10.0"
		}
		s.f.mu.Lock()
		s.f.out[bin+" --version"] = cfdVer(v)
		s.f.mu.Unlock()
	}
	s.f.out[bin+" --version"] = cfdVer("2026.9.1")
	s.a.cfdExeOf = func(int) string { return bin }
	oldF, newF := s.cacheFile("2026.9.1", "bin"), s.cacheFile("2026.10.0", "bin")
	now := s.a.now()
	j := cfdJob{ID: "cfd-x-1", Kind: cfdKindUpdate, Art: cfdArtBinary, Arch: "amd64", From: "2026.9.1", To: "2026.10.0", File: newF, Fallback: oldF,
		WasRunning: true, ConnsBefore: 4, BootID: s.a.osBootID(), Step: cfdStepInstall, StepAt: now, StartedAt: now}
	if err := s.a.cfdPut(j); err != nil {
		s.t.Fatal(err)
	}
	return bin
}

func TestCfdBinarySwap(t *testing.T) {
	t.Run("Erfolg", func(t *testing.T) {
		s := newCfdSc(t)
		bin := s.binaryJob()
		s.tunnel("2026.10.0", "4", 200)
		j := s.run(30, 6*time.Second)
		if j.Outcome != cfdOutOK || j.Result != "cloudflared 2026.9.1 → 2026.10.0, Tunnel verbunden (4 Verbindungen)" {
			t.Fatalf("%+v", j)
		}
		if b, _ := os.ReadFile(bin); string(b) != "inhalt 2026.10.0" {
			t.Errorf("Programm: %q", b)
		}
		if len(s.units()) != 0 {
			t.Errorf("Einheit für ein loses Programm: %q", s.units())
		}
	})
	t.Run("Rückfall tauscht zurück", func(t *testing.T) {
		s := newCfdSc(t)
		bin := s.binaryJob()
		s.tunnel("2026.10.0", "0", 503)
		s.f.out["journalctl -u cloudflared -n 15 --no-pager -o cat"] = "keine verbindung\n"
		s.f.on["systemctl try-restart cloudflared"] = func() {
			// nach dem Tauschen zurück läuft wieder die alte Version mit Verbindung
			if b, _ := os.ReadFile(bin); string(b) == "inhalt 2026.9.1" {
				s.tunnel("2026.9.1", "4", 200)
			}
		}
		j := s.run(80, 6*time.Second)
		if j.Outcome != cfdOutBack {
			t.Fatalf("%+v", j)
		}
		if b, _ := os.ReadFile(bin); string(b) != "inhalt 2026.9.1" {
			t.Errorf("Programm: %q", b)
		}
		if _, st := s.a.cfdSnapshot(); len(st.Failed) != 1 || st.Failed[0].Version != "2026.10.0" {
			t.Errorf("%+v", st.Failed)
		}
	})
	t.Run("Quelle außerhalb", func(t *testing.T) {
		s := newCfdSc(t)
		if err := s.a.cfdSwapBinary(cfdFile{Version: "2026.10.0", Path: filepath.Join(t.TempDir(), "cloudflared-2026.10.0-amd64.bin")}); err == nil {
			t.Error("Datei außerhalb des Zwischenspeichers angenommen")
		}
	})
}

func TestCfdRollbackKind(t *testing.T) {
	s := newCfdSc(t)
	s.afterUpdate()
	if _, st := s.a.cfdSnapshot(); st.Current.Version != "2026.12.0" || st.Previous.Version != "2026.11.2" {
		t.Fatalf("%+v", st)
	}
	rb := s.key("2026.11.2", false, false)
	s.onUnit(rb, "2026.11.2", "", nil)
	s.tunnel("2026.12.0", "4", 200)
	j, err := s.startKind(cfdKindRollback, false)
	if err != nil {
		t.Fatal(err)
	}
	if j.Step != cfdStepInstall || j.To != "2026.11.2" || j.From != "2026.12.0" || j.File.Version != "2026.11.2" || j.Fallback.Version != "2026.12.0" {
		t.Fatalf("%+v", j)
	}
	s.tunnel("2026.11.2", "4", 200)
	j = s.run(30, 6*time.Second)
	if j.Outcome != cfdOutOK || j.Result != "cloudflared zurück auf 2026.11.2, Tunnel verbunden (4 Verbindungen)" {
		t.Fatalf("%+v", j)
	}
	if u := s.units(); u[len(u)-1] != rb {
		t.Errorf("Einheiten: %q", u)
	}
	if s.called("systemctl try-restart cloudflared") != 2 {
		t.Error("try-restart je Auftrag einmal")
	}
	_, st := s.a.cfdSnapshot()
	if st.Current.Version != "2026.11.2" || st.Previous.Path != "" || st.Held {
		t.Errorf("Stand: %+v", st)
	}
	if len(st.Failed) != 1 || st.Failed[0].Version != "2026.12.0" || st.Failed[0].Reason != "Von Hand zurückgenommen" {
		t.Errorf("Failed: %+v", st.Failed)
	}
	if h := s.a.lockHolder(); h != "" {
		t.Errorf("Sperre %q", h)
	}
	// ein zweites Mal gibt es keine vorige Version mehr
	_, err = s.a.startCfdJob(t.Context(), cfdStartReq{Kind: cfdKindRollback, By: "admin", Source: srcButton, Force: true})
	if err == nil || err.Error() != "Es gibt keine passende vorige Version" {
		t.Errorf("zweites Mal: %v", err)
	}
}

func TestCfdRollbackKindNeedsMatchingCurrent(t *testing.T) {
	s := newCfdSc(t)
	s.afterUpdate()
	s.setVersion("2026.11.9") // von außen verändert: Current stimmt nicht mehr mit der installierten Version
	_, err := s.a.startCfdJob(t.Context(), cfdStartReq{Kind: cfdKindRollback, By: "admin", Source: srcButton, Force: true})
	if err == nil || err.Error() != "Es gibt keine passende vorige Version" {
		t.Errorf("%v", err)
	}
}

func TestCfdRollbackKindManualHoldAsks(t *testing.T) {
	s := newCfdSc(t)
	s.afterUpdate()
	s.f.mu.Lock()
	s.f.status = "hold ok installed" // von Hand festgehalten
	s.f.mu.Unlock()
	s.tunnel("2026.12.0", "4", 200)
	_, err := s.a.startCfdJob(t.Context(), cfdStartReq{Kind: cfdKindRollback, By: "admin", Source: srcButton})
	var nc *cfdNeedConfirm
	if !errors.As(err, &nc) || !strings.Contains(nc.Reason, "von Hand festgehalten") || !strings.HasSuffix(nc.Reason, "Trotzdem zurückgehen?") {
		t.Fatalf("%v", err)
	}
	if j, _ := s.a.cfdSnapshot(); j.open() {
		t.Error("Auftrag trotz Rückfrage angelegt")
	}
	rb := s.key("2026.11.2", true, false)
	s.onUnit(rb, "2026.11.2", "", nil)
	if j, err := s.startKind(cfdKindRollback, true); err != nil || !j.ManualHold {
		t.Fatalf("%v %+v", err, j)
	}
	s.tunnel("2026.11.2", "4", 200)
	if j := s.run(30, 6*time.Second); j.Outcome != cfdOutOK {
		t.Fatalf("%+v", j)
	}
	if u := s.units(); u[len(u)-1] != rb {
		t.Errorf("das Festhalten wird aufgehoben: %q", u)
	}
}

func TestCfdRollbackKindRepoHolds(t *testing.T) {
	s := newCfdSc(t)
	s.repo()
	s.afterUpdate()
	rb := s.key("2026.11.2", false, true)
	s.onUnit(rb, "2026.11.2", "", nil)
	s.tunnel("2026.12.0", "4", 200)
	if _, err := s.startKind(cfdKindRollback, false); err != nil {
		t.Fatal(err)
	}
	s.tunnel("2026.11.2", "4", 200)
	if j := s.run(30, 6*time.Second); j.Outcome != cfdOutOK {
		t.Fatalf("%+v", j)
	}
	if u := s.units(); u[len(u)-1] != rb || !strings.HasSuffix(rb, " 0 1") {
		t.Errorf("Einheiten: %q", u)
	}
	if _, st := s.a.cfdSnapshot(); !st.Held {
		t.Error("die Paketquelle hält das Paket danach fest")
	}
}

func TestCfdRollbackKindEmergencyFile(t *testing.T) {
	s := newCfdSc(t)
	s.setVersion("2026.12.0")
	cur, prev := s.cacheFile("2026.12.0", "deb"), s.cacheFile("2026.11.2", "notfall")
	s.a.cfdStateUpdate(func(st *cfdState) { st.Current, st.Previous = cur, prev })
	s.tunnel("2026.12.0", "4", 200)
	key := "unit install -m 0755 " + prev.Path + " " + s.usr
	s.onUnit(key, "2026.11.2", "", nil)
	if _, err := s.startKind(cfdKindRollback, false); err != nil {
		t.Fatal(err)
	}
	s.tunnel("2026.11.2", "4", 200)
	if j := s.run(30, 6*time.Second); j.Outcome != cfdOutOK {
		t.Fatalf("%+v", j)
	}
	u := s.units()
	if len(u) != 1 || u[0] != key {
		t.Errorf("Einheiten: %q", u)
	}
	for _, c := range s.f.calls {
		if strings.Contains(c, "dpkg -i") {
			t.Errorf("dpkg mit einer Notfallkopie: %s", c)
		}
	}
}

// restartSc: installiert 2026.12.0, der Tunnel läuft noch mit 2026.11.2.
func restartSc(t *testing.T) *cfdSc {
	s := newCfdSc(t)
	s.setVersion("2026.12.0")
	s.tunnel("2026.11.2", "4", 200)
	return s
}

func TestCfdRestartKind(t *testing.T) {
	t.Run("Erfolg", func(t *testing.T) {
		s := restartSc(t)
		_, err := s.a.startCfdJob(t.Context(), cfdStartReq{Kind: cfdKindRestart, By: "admin", Source: srcButton})
		var nc *cfdNeedConfirm
		if !errors.As(err, &nc) || !strings.Contains(nc.Reason, "Klappt es nicht, spielt das PDH 2026.11.2 wieder ein") ||
			strings.Contains(nc.Reason, "hält das Paket fest") || !strings.HasSuffix(nc.Reason, "Trotzdem neu starten?") {
			t.Fatalf("Rückfrage: %v", err)
		}
		cfdNothingCreated(t, s.a)
		s.onRestart("2026.12.0", "4", 200)
		j, err := s.startKind(cfdKindRestart, true)
		if err != nil {
			t.Fatal(err)
		}
		if j.Step != cfdStepRestart || j.From != "2026.11.2" || j.To != "2026.12.0" || j.File.Path != "" || j.Fallback.Version != "2026.11.2" {
			t.Fatalf("nach „laden“: %+v", j)
		}
		j = s.run(30, 6*time.Second)
		if j.Outcome != cfdOutOK || j.Result != "Tunnel neu gestartet: läuft jetzt mit 2026.12.0 (4 Verbindungen)" {
			t.Fatalf("%+v", j)
		}
		if len(s.units()) != 0 {
			t.Errorf("Einspiel-Einheit beim Neustart: %q", s.units())
		}
		if s.called("systemctl try-restart cloudflared") != 1 {
			t.Error("try-restart genau einmal")
		}
	})
	t.Run("keine Verbindung: Rückfall", func(t *testing.T) {
		s := restartSc(t)
		rb := s.key("2026.11.2", false, false)
		s.onUnit(rb, "2026.11.2", "", nil)
		s.f.on[rb] = func() { s.setVersion("2026.11.2"); s.tunnel("2026.11.2", "4", 200) }
		s.f.out["journalctl -u cloudflared -n 15 --no-pager -o cat"] = "keine verbindung\n"
		s.onRestart("2026.12.0", "0", 503)
		if _, err := s.startKind(cfdKindRestart, true); err != nil {
			t.Fatal(err)
		}
		j := s.run(80, 6*time.Second)
		if j.Outcome != cfdOutBack || !strings.HasPrefix(j.Result, "2026.12.0 gescheitert: Tunnel ohne Verbindung nach 2 min – zurück auf 2026.11.2") {
			t.Fatalf("%+v", j)
		}
		_, st := s.a.cfdSnapshot()
		if len(st.Failed) != 1 || st.Failed[0].Version != "2026.12.0" || st.Held {
			t.Errorf("%+v", st)
		}
		if u := s.units(); len(u) != 1 || u[0] != rb {
			t.Errorf("Einheiten: %q", u)
		}
	})
	t.Run("läuft noch mit der alten Version", func(t *testing.T) {
		s := restartSc(t) // der Tunnel meldet nach dem Neustart weiter 2026.11.2
		rb := s.key("2026.11.2", false, false)
		s.onUnit(rb, "2026.11.2", "", nil)
		if _, err := s.startKind(cfdKindRestart, true); err != nil {
			t.Fatal(err)
		}
		j := s.run(80, 6*time.Second)
		if j.Outcome != cfdOutBack || !strings.Contains(j.Result, "läuft noch mit 2026.11.2") {
			t.Fatalf("%+v", j)
		}
	})
	t.Run("Paketquelle hält fest", func(t *testing.T) {
		s := restartSc(t)
		s.repo()
		_, err := s.a.startCfdJob(t.Context(), cfdStartReq{Kind: cfdKindRestart, By: "admin", Source: srcButton})
		var nc *cfdNeedConfirm
		if !errors.As(err, &nc) || !strings.Contains(nc.Reason, "Klappt es nicht, spielt das PDH 2026.11.2 wieder ein und hält das Paket fest") {
			t.Fatalf("Rückfrage: %v", err)
		}
		rb := s.key("2026.11.2", false, true)
		s.onUnit(rb, "2026.11.2", "", nil)
		s.onRestart("2026.12.0", "0", 503)
		s.f.out["journalctl -u cloudflared -n 15 --no-pager -o cat"] = ""
		prev := s.f.on[rb]
		s.f.on[rb] = func() {
			if prev != nil {
				prev()
			}
			s.tunnel("2026.11.2", "4", 200)
		}
		if _, err := s.startKind(cfdKindRestart, true); err != nil {
			t.Fatal(err)
		}
		j := s.run(80, 6*time.Second)
		if j.Outcome != cfdOutBack {
			t.Fatalf("%+v", j)
		}
		if u := s.units(); len(u) != 1 || u[0] != rb {
			t.Errorf("Einheiten: %q", u)
		}
		if _, st := s.a.cfdSnapshot(); !st.Held {
			t.Error("Held muss stehen")
		}
	})
	t.Run("GitHub kennt die Version nicht: laufendes Programm", func(t *testing.T) {
		s := restartSc(t)
		s.gh.gone["2026.11.2"] = true
		if err := os.MkdirAll(filepath.Join(s.a.cfdProcRoot, "812"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(s.a.cfdProcRoot, "812", "exe"), []byte("laufendes Programm"), 0o755); err != nil {
			t.Fatal(err)
		}
		nf, _ := s.a.cfdCachePath(cfdCacheName("2026.11.2", "amd64", "notfall"))
		s.f.out[nf+" --version"] = cfdVer("2026.11.2")
		j, err := s.startKind(cfdKindRestart, true)
		if err != nil {
			t.Fatal(err)
		}
		if j.NoFallback || !j.Fallback.Emergency || !j.Fallback.ok() || j.Step != cfdStepRestart {
			t.Fatalf("%+v", j)
		}
	})
	t.Run("ohne Rückweg: Rückfrage, mit force gestört", func(t *testing.T) {
		s := restartSc(t)
		s.gh.gone["2026.11.2"] = true // und es gibt kein lesbares laufendes Programm
		_, err := s.a.startCfdJob(t.Context(), cfdStartReq{Kind: cfdKindRestart, By: "admin", Source: srcButton})
		var nc *cfdNeedConfirm
		if !errors.As(err, &nc) || !strings.Contains(nc.Reason, "Ohne Rückweg: Klappt es nicht, bleibt der Tunnel gestört") {
			t.Fatalf("Rückfrage: %v", err)
		}
		cfdNothingCreated(t, s.a)
		s.onRestart("2026.12.0", "0", 503)
		s.f.out["journalctl -u cloudflared -n 15 --no-pager -o cat"] = ""
		j, err := s.startKind(cfdKindRestart, true)
		if err != nil {
			t.Fatal(err)
		}
		if !j.NoFallback || j.Fallback.Path != "" || j.Step != cfdStepRestart {
			t.Fatalf("%+v", j)
		}
		j = s.run(80, 6*time.Second)
		if j.Outcome != cfdOutBroken || j.ConsoleCmd != "sudo systemctl restart cloudflared" || !strings.Contains(j.Result, "ohne Rückweg") {
			t.Fatalf("%+v", j)
		}
		if len(s.units()) != 0 {
			t.Errorf("Einspiel-Einheit ohne Rückweg: %q", s.units())
		}
		if _, st := s.a.cfdSnapshot(); len(st.Failed) != 1 || st.Failed[0].Version != "2026.12.0" {
			t.Errorf("%+v", st.Failed)
		}
		if h := s.a.lockHolder(); h != "" {
			t.Errorf("Sperre %q", h)
		}
	})
	t.Run("laufend gleich installiert", func(t *testing.T) {
		s := newCfdSc(t)
		s.tunnel("2026.11.2", "4", 200)
		_, err := s.a.startCfdJob(t.Context(), cfdStartReq{Kind: cfdKindRestart, By: "admin", Source: srcButton, Force: true})
		if err == nil || err.Error() != "cloudflared läuft schon mit der installierten Version" {
			t.Errorf("%v", err)
		}
		cfdNothingCreated(t, s.a)
	})
	t.Run("Dienst gestoppt", func(t *testing.T) {
		s := restartSc(t)
		cfdSetSvc(s.f, "inactive")
		_, err := s.a.startCfdJob(t.Context(), cfdStartReq{Kind: cfdKindRestart, By: "admin", Source: srcButton, Force: true})
		if err == nil || !strings.Contains(err.Error(), "läuft nicht") {
			t.Errorf("%v", err)
		}
		cfdNothingCreated(t, s.a)
	})
}

func TestCfdRestartKindKeepsState(t *testing.T) {
	s := restartSc(t)
	cur, prev := s.cacheFile("2026.11.2", "deb"), s.cacheFile("2026.10.0", "deb")
	s.a.cfdStateUpdate(func(st *cfdState) { st.Current, st.Previous = cur, prev })
	s.onRestart("2026.12.0", "4", 200)
	if _, err := s.startKind(cfdKindRestart, true); err != nil {
		t.Fatal(err)
	}
	if j := s.run(30, 6*time.Second); j.Outcome != cfdOutOK {
		t.Fatalf("%+v", j)
	}
	_, st := s.a.cfdSnapshot()
	if st.Current != cur || st.Previous != prev || len(st.Failed) != 0 {
		t.Errorf("Stand verändert: %+v", st)
	}
	if _, err := os.Stat(prev.Path); err != nil {
		t.Errorf("Datei der vorigen Version gelöscht: %v", err)
	}
}

func TestCfdNeverChangesArt(t *testing.T) {
	// Art Programm: nie dpkg oder apt-mark
	s := newCfdSc(t)
	s.binaryJob()
	s.tunnel("2026.10.0", "4", 200)
	if j := s.run(30, 6*time.Second); j.Outcome != cfdOutOK {
		t.Fatalf("%+v", j)
	}
	for _, c := range s.f.calls {
		if strings.HasPrefix(c, "unit ") || strings.HasPrefix(c, "apt-mark") || strings.Contains(c, "dpkg -i") {
			t.Errorf("Art Programm rührt die Paketverwaltung an: %s", c)
		}
	}
	// Art Paket: nie ein Schreiben in das Verzeichnis des losen Programms
	p := newCfdSc(t)
	p.afterUpdate()
	p.onUnit(p.key("2026.11.2", false, false), "2026.11.2", "", nil)
	p.tunnel("2026.12.0", "4", 200)
	if _, err := p.startKind(cfdKindRollback, false); err != nil {
		t.Fatal(err)
	}
	p.tunnel("2026.11.2", "4", 200)
	if j := p.run(30, 6*time.Second); j.Outcome != cfdOutOK {
		t.Fatalf("%+v", j)
	}
	if es, _ := os.ReadDir(p.a.cfdBinDir); len(es) != 0 {
		t.Errorf("Schreiben in das Programmverzeichnis: %v", es)
	}
}

// onRestart: nach „try-restart“ meldet der Tunnel die Version v – aber nur, solange noch 2026.12.0 installiert
// ist (nach dem Rückfall gilt die alte Version).
func (s *cfdSc) onRestart(v, conns string, status int) {
	s.f.mu.Lock()
	s.f.on["systemctl try-restart cloudflared"] = func() {
		s.f.mu.Lock()
		cur := s.f.version
		s.f.mu.Unlock()
		if cur == v {
			s.tunnel(v, conns, status)
		}
	}
	s.f.mu.Unlock()
}

// Prüfung Aufgabe 6, W1: ist der Tunnel-Stand nicht lesbar, kommt die laufende Version aus dem Programm des Dienstes.
func TestCfdRestartRunningFromProcess(t *testing.T) {
	exe := func(s *cfdSc) string { return filepath.Join(s.a.cfdProcRootPath(), "812", "exe") }
	t.Run("aus dem laufenden Programm", func(t *testing.T) {
		s := restartSc(t)
		s.a.cfdPorts = []int{cfdClosedPort(t)} // Tunnel-Stand nicht lesbar
		s.f.out[exe(s)+" --version"] = cfdVer("2026.11.2")
		_, err := s.a.startCfdJob(t.Context(), cfdStartReq{Kind: cfdKindRestart, By: "admin", Source: srcButton})
		var nc *cfdNeedConfirm
		if !errors.As(err, &nc) || !strings.Contains(nc.Reason, "Klappt es nicht, spielt das PDH 2026.11.2 wieder ein") {
			t.Fatalf("%v", err)
		}
	})
	t.Run("nicht lesbar: ehrliche Meldung", func(t *testing.T) {
		s := restartSc(t)
		s.a.cfdPorts = []int{cfdClosedPort(t)}
		_, err := s.a.startCfdJob(t.Context(), cfdStartReq{Kind: cfdKindRestart, By: "admin", Source: srcButton, Force: true})
		if err == nil || err.Error() != cfdRunUnknownMsg || !strings.Contains(err.Error(), "sudo systemctl restart cloudflared") {
			t.Fatalf("%v", err)
		}
		cfdNothingCreated(t, s.a)
	})
	t.Run("gleich der installierten: läuft schon", func(t *testing.T) {
		s := restartSc(t)
		s.a.cfdPorts = []int{cfdClosedPort(t)}
		s.f.out[exe(s)+" --version"] = cfdVer("2026.12.0")
		_, err := s.a.startCfdJob(t.Context(), cfdStartReq{Kind: cfdKindRestart, By: "admin", Source: srcButton, Force: true})
		if err == nil || err.Error() != "cloudflared läuft schon mit der installierten Version" {
			t.Fatalf("%v", err)
		}
	})
}

// Prüfung Aufgabe 6, W2: ein Neustart-Auftrag im Schritt „neustart“, dem die Sperre fehlt, hat noch nichts getan.
func TestCfdRestartLockLostBeforeRestartFailsQuietly(t *testing.T) {
	s := restartSc(t)
	if _, err := s.startKind(cfdKindRestart, true); err != nil {
		t.Fatal(err)
	}
	s.clk.add(10 * time.Minute)
	s.a.cfd.mu.Lock()
	rel := s.a.cfd.release
	s.a.cfd.release = nil
	s.a.cfd.mu.Unlock()
	rel()
	hold, busy := s.a.lockTryExclusive(lockESPHome)
	if busy != "" {
		t.Fatal(busy)
	}
	defer hold()
	s.a.cfdStep(t.Context())
	s.clk.add(6 * time.Minute)
	s.a.cfdStep(t.Context())
	j, st := s.a.cfdSnapshot()
	if j.Outcome != cfdOutFailed || len(st.Failed) != 0 || j.ConsoleCmd != "" {
		t.Fatalf("%+v %+v", j, st.Failed)
	}
	if s.called("systemctl try-restart") != 0 {
		t.Error("try-restart ohne Sperre")
	}
}

// Prüfung Aufgabe 6, K1: ändert sich die installierte Version zwischen Start und Neustart, wird nicht neu gestartet.
func TestCfdRestartInstalledVersionChanged(t *testing.T) {
	s := restartSc(t)
	if _, err := s.startKind(cfdKindRestart, true); err != nil {
		t.Fatal(err)
	}
	s.setVersion("2026.12.5") // z. B. von unattended-upgrades
	j := s.run(10, 6*time.Second)
	_, st := s.a.cfdSnapshot()
	if j.Outcome != cfdOutFailed || !strings.Contains(j.Result, "Version hat sich geändert") || len(st.Failed) != 0 {
		t.Fatalf("%+v %+v", j, st.Failed)
	}
	if s.called("systemctl try-restart") != 0 || len(s.units()) != 0 {
		t.Error("Neustart oder Rückfall trotz geänderter Version")
	}
	if s.a.lockHolder() != "" {
		t.Error("Sperre gehalten")
	}
}

// Prüfung Aufgabe 6, K2: nach dem Neustart zählt eine nicht belegte Version nicht als Erfolg (sicherer: wie Misserfolg,
// weil „läuft jetzt mit X“ sonst unbelegt wäre).
func TestCfdRestartUnreadableVersionIsNotSuccess(t *testing.T) {
	exe := func(s *cfdSc) string { return filepath.Join(s.a.cfdProcRootPath(), "812", "exe") }
	t.Run("Tunnel nennt keine Version, Programm auch nicht: Rückfall", func(t *testing.T) {
		s := restartSc(t)
		rb := s.key("2026.11.2", false, false)
		s.onUnit(rb, "2026.11.2", "", nil)
		s.f.on[rb] = func() { s.setVersion("2026.11.2"); s.tunnel("2026.11.2", "4", 200) }
		s.f.out["journalctl -u cloudflared -n 15 --no-pager -o cat"] = ""
		s.onRestart("2026.12.0", "4", 200)
		s.f.on["systemctl try-restart cloudflared"] = func() { s.tunnel("", "4", 200) }
		if _, err := s.startKind(cfdKindRestart, true); err != nil {
			t.Fatal(err)
		}
		j := s.run(80, 6*time.Second)
		if j.Outcome != cfdOutBack || strings.Contains(j.Result, "läuft jetzt mit") {
			t.Fatalf("%+v", j)
		}
	})
	t.Run("Tunnel nennt keine Version, das Programm belegt sie: Erfolg", func(t *testing.T) {
		s := restartSc(t)
		s.f.on["systemctl try-restart cloudflared"] = func() {
			s.tunnel("", "4", 200)
			s.f.mu.Lock()
			s.f.out[exe(s)+" --version"] = cfdVer("2026.12.0")
			s.f.mu.Unlock()
		}
		if _, err := s.startKind(cfdKindRestart, true); err != nil {
			t.Fatal(err)
		}
		j := s.run(30, 6*time.Second)
		if j.Outcome != cfdOutOK || j.Result != "Tunnel neu gestartet: läuft jetzt mit 2026.12.0 (4 Verbindungen)" {
			t.Fatalf("%+v", j)
		}
	})
}

// Prüfung Aufgabe 6, K3: findet „laden“ doch einen Rückweg, wird NoFallback zurückgenommen und der Rückfall genutzt.
func TestCfdRestartNoFallbackClearedWhenWayBackFound(t *testing.T) {
	s := restartSc(t)
	s.gh.gone["2026.11.2"] = true // beim Start kein Rückweg
	_, err := s.a.startCfdJob(t.Context(), cfdStartReq{Kind: cfdKindRestart, By: "admin", Source: srcButton, Force: true})
	if err != nil {
		t.Fatal(err)
	}
	if j, _ := s.a.cfdSnapshot(); !j.NoFallback {
		t.Fatalf("NoFallback nicht gesetzt: %+v", j)
	}
	s.gh.mu.Lock()
	delete(s.gh.gone, "2026.11.2") // GitHub antwortet jetzt
	s.gh.mu.Unlock()
	s.a.cfdStep(t.Context())
	j, _ := s.a.cfdSnapshot()
	if j.NoFallback || !j.Fallback.ok() || j.Step != cfdStepRestart {
		t.Fatalf("%+v", j)
	}
	rb := s.key("2026.11.2", false, false)
	s.onUnit(rb, "2026.11.2", "", nil)
	s.f.on[rb] = func() { s.setVersion("2026.11.2"); s.tunnel("2026.11.2", "4", 200) }
	s.f.out["journalctl -u cloudflared -n 15 --no-pager -o cat"] = ""
	s.onRestart("2026.12.0", "0", 503)
	j = s.run(80, 6*time.Second)
	if j.Outcome != cfdOutBack {
		t.Fatalf("%+v", j)
	}
}

// ... und mit force und vorhandenem Rückweg bleibt NoFallback von Anfang an aus.
func TestCfdRestartForceWithWayBackKeepsFallback(t *testing.T) {
	s := restartSc(t)
	j, err := s.startKind(cfdKindRestart, true)
	if err != nil {
		t.Fatal(err)
	}
	if j.NoFallback || !j.Fallback.ok() {
		t.Fatalf("%+v", j)
	}
}

// Prüfung Aufgabe 6, K4: die Rückfrage bei festgehaltenem Paket nennt die richtige Aktion.
func TestCfdManualHoldTextMatchesKind(t *testing.T) {
	for kind, want := range map[string]string{cfdKindUpdate: "Für das Update", cfdKindRollback: "Für die Rücknahme", cfdKindRestart: "für den Rückfall"} {
		t.Run(kind, func(t *testing.T) {
			s := newCfdSc(t)
			s.afterUpdate() // Current 2026.12.0, Previous 2026.11.2
			s.f.mu.Lock()
			s.f.status = "hold ok installed"
			s.f.mu.Unlock()
			s.tunnel("2026.12.0", "4", 200)
			req := cfdStartReq{Kind: kind, By: "admin", Source: srcButton}
			switch kind {
			case cfdKindUpdate:
				s.setVersion("2026.11.2")
				s.f.mu.Lock()
				s.f.status = "hold ok installed"
				s.f.mu.Unlock()
				req.Version = "2026.12.0"
				s.a.cfdStateUpdate(func(st *cfdState) { st.Failed = nil })
			case cfdKindRestart:
				s.tunnel("2026.11.2", "4", 200)
			}
			_, err := s.a.startCfdJob(t.Context(), req)
			var nc *cfdNeedConfirm
			if !errors.As(err, &nc) || !strings.Contains(nc.Reason, "von Hand festgehalten") || !strings.Contains(nc.Reason, want) {
				t.Fatalf("%v", err)
			}
		})
	}
}

// Vorgabe Prüfung Aufgabe 6, Befund 4: ein gescheitertes „zurueck“ fällt auf Current zurück.
func TestCfdRollbackKindFailureFallsBack(t *testing.T) {
	s := newCfdSc(t)
	s.afterUpdate()
	rb := s.key("2026.11.2", false, false)
	s.onUnit(rb, "2026.11.2", "", nil)
	s.f.on[rb] = func() { s.setVersion("2026.11.2") }
	back := s.key("2026.12.0", false, false)
	s.onUnit(back, "2026.12.0", "", nil)
	s.f.out["journalctl -u cloudflared -n 15 --no-pager -o cat"] = ""
	s.tunnel("2026.12.0", "4", 200)
	if _, err := s.startKind(cfdKindRollback, false); err != nil {
		t.Fatal(err)
	}
	s.tunnel("2026.11.2", "0", 503) // die vorige Version bekommt keine Verbindung
	s.f.on[back] = func() { s.setVersion("2026.12.0"); s.tunnel("2026.12.0", "4", 200) }
	j := s.run(100, 6*time.Second)
	if j.Outcome != cfdOutBack || !strings.Contains(j.Result, "zurück auf 2026.12.0") {
		t.Fatalf("%+v", j)
	}
	_, st := s.a.cfdSnapshot()
	if st.Current.Version != "2026.12.0" || st.Previous.Version != "2026.11.2" {
		t.Errorf("Zustand: %+v / %+v", st.Current, st.Previous)
	}
	if u := s.units(); u[len(u)-1] != back {
		t.Errorf("Einheiten: %q", u)
	}
}

// Prüfung Aufgabe 6: kann die installierte Version im Neustartschritt nicht gelesen werden, sagt die Meldung das
// (und nicht „hat sich geändert“).
func TestCfdRestartDetectErrorHonestMessage(t *testing.T) {
	s := restartSc(t)
	if _, err := s.startKind(cfdKindRestart, true); err != nil {
		t.Fatal(err)
	}
	s.f.mu.Lock()
	s.f.err[s.usr+" --version"] = errors.New("exit status 1")
	s.f.mu.Unlock()
	j := s.run(10, 6*time.Second)
	if j.Outcome != cfdOutFailed || !strings.Contains(j.Result, "ließ sich nicht lesen") || strings.Contains(j.Result, "hat sich geändert") {
		t.Fatalf("%+v", j)
	}
	if s.called("systemctl try-restart") != 0 {
		t.Error("Neustart trotz unlesbarer Version")
	}
}

// W3: Programmdatei – scheitert auch der Rückweg, endet der Auftrag gestört mit Konsolenbefehl (kein „ok“, kein „zurück“).
func TestCfdBinaryRollbackFailsIsBroken(t *testing.T) {
	cases := map[string]func(s *cfdSc, bin string){
		"Rückweg-Datei kaputt": func(s *cfdSc, bin string) {
			p, _ := s.a.cfdCachePath(cfdCacheName("2026.9.1", "amd64", "bin"))
			_ = os.WriteFile(p, []byte("kaputt"), 0o700)
		},
		"Rückweg meldet andere Version": func(s *cfdSc, bin string) {
			s.f.on[bin+" --version"] = func() {
				s.f.mu.Lock()
				s.f.out[bin+" --version"] = cfdVer("2026.10.0")
				s.f.mu.Unlock()
			}
		},
	}
	for name, setup := range cases {
		s := newCfdSc(t)
		bin := s.binaryJob()
		s.tunnel("2026.10.0", "0", 503)
		setup(s, bin)
		j := s.run(80, 6*time.Second)
		if j.Outcome != cfdOutBroken || j.ConsoleCmd == "" {
			t.Errorf("%s: %+v", name, j)
		}
	}
}

// K3: „Zurück zu …“ gilt nur für die Version, die die Karte gezeigt hat.
func TestCfdRollbackBoundToVersion(t *testing.T) {
	s := newCfdSc(t)
	s.afterUpdate()
	s.tunnel("2026.12.0", "4", 200)
	_, err := s.a.startCfdJob(t.Context(), cfdStartReq{Kind: cfdKindRollback, Version: "2026.9.9", By: "admin", Source: srcButton})
	if !errors.Is(err, errCfdRbTarget) || err.Error() != "Rückfallziel hat sich geändert – Karte neu laden" {
		t.Fatalf("andere Version: %v", err)
	}
	if j, _ := s.a.cfdSnapshot(); j.open() {
		t.Errorf("Auftrag trotz falscher Version: %+v", j)
	}
	if _, err := s.a.startCfdJob(t.Context(), cfdStartReq{Kind: cfdKindRollback, Version: "2026.11.2", By: "admin", Source: srcButton}); err != nil {
		t.Fatalf("passende Version: %v", err)
	}
}
