package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pdh/internal/ha"
)

// switchTo: was drConfigHandler bei einem neuen Zielordner tut.
func (g *gapAgent) switchTo(target string) {
	g.dr.switchMu.Lock()
	defer g.dr.switchMu.Unlock()
	g.dr.mu.Lock()
	defer g.dr.mu.Unlock()
	g.dr.Config.Target = target
	g.dr.BaseNeeded, g.dr.BaseTry, g.dr.LastWALFile = true, time.Time{}, ""
}

// savedState: was ein alter Agent nach dem Zurücksetzen liest.
func savedState(t *testing.T) (s struct {
	BaseNeeded bool              `json:"base_needed"`
	Errors     map[string]string `json:"errors"`
	Gaps       []drGap           `json:"gaps"`
}) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(drStateDir(), "state.json"))
	if err != nil || json.Unmarshal(b, &s) != nil {
		t.Fatalf("state.json: %v", err)
	}
	return s
}

// Das bisherige Skript hält an, während es ersetzt wird, oder erst danach (sein Aufruf lief schon).
func TestDRRollbackHaltInWindow(t *testing.T) {
	for _, late := range []bool{false, true} {
		g := newGapAgent(t)
		g.repoDir = t.TempDir() // Ziel unbekannt = kennt das Anhalten nicht
		fakeBase(t, g.target, seg(1), g.now.Add(-time.Hour))
		g.drPlain = func() error {
			if !late {
				fakeHalt(t, g.spool, seg(3), g.now)
			}
			return nil
		}
		g.updateRun = func([]string) {
			if late {
				fakeHalt(t, g.spool, seg(3), g.now)
			}
			g.status.Success = true
		}
		g.runUpdateHook([]string{"--rollback", jobOldSHA})
		if s := savedState(t); !s.BaseNeeded || s.Errors["base"] == "" || len(s.Gaps) != 1 || s.Gaps[0].FirstWAL != seg(3) {
			t.Errorf("spät=%v: Lücke fehlt dem alten Agenten: %+v", late, s)
		}
		if g.halted() {
			t.Errorf("spät=%v: Vermerk liegt noch", late)
		}
	}
}

// Lässt sich die Lücke nicht speichern, bleibt der Vermerk, und nichts wird zurückgesetzt.
func TestDRRollbackKeepsMarkerUnlessSaved(t *testing.T) {
	g := newGapAgent(t)
	g.repoDir = t.TempDir()
	fakeHalt(t, g.spool, seg(3), g.now)
	g.drPlain = func() error { return nil }
	file := filepath.Join(t.TempDir(), "datei")
	drWriteFile(t, file, "x")
	t.Setenv("PDH_DR_STATE_DIR", filepath.Join(file, "geht-nicht"))
	ran := false
	g.updateRun = func([]string) { ran = true }
	g.runUpdateHook([]string{"--rollback", jobOldSHA})
	if ran || !g.halted() {
		t.Fatalf("zurückgesetzt=%v, Vermerk=%v", ran, g.halted())
	}
}

// Skript nicht ersetzbar: einmal wiederholen, dann das Zurücksetzen anhalten und melden.
func TestDRRollbackHeld(t *testing.T) {
	for _, fails := range []int{1, 9} {
		g := newGapAgent(t)
		g.repoDir = t.TempDir()
		g.sleep = func(time.Duration) {}
		fakeBase(t, g.target, seg(1), g.now.Add(-time.Hour))
		tries := 0
		g.drPlain = func() error {
			if tries++; tries <= fails {
				return errors.New("kein Platz")
			}
			return nil
		}
		ran := false
		g.updateRun = func([]string) { ran = true; g.status.Running, g.status.Success = false, true }
		if _, ok := g.startUpdateNew(jobOldSHA, "rollback"); !ok {
			t.Fatal("Lauf nicht angemeldet")
		}
		g.runUpdateHook([]string{"--rollback", jobOldSHA})
		if tries != 2 {
			t.Errorf("Versuche: %d", tries)
		}
		if g.lockHolder() != "" || g.status.Running {
			t.Errorf("Lauf nicht beendet: %q %+v", g.lockHolder(), g.status)
		}
		if fails == 1 {
			if !ran || g.drStatus().Error != "" {
				t.Errorf("zweiter Versuch gelang, trotzdem: gelaufen=%v %q", ran, g.drStatus().Error)
			}
			continue
		}
		if ran || g.status.Success || !strings.Contains(g.status.Output, "Zurücksetzen angehalten") || !strings.Contains(g.status.Output, "kein Platz") {
			t.Errorf("nicht angehalten: gelaufen=%v %+v", ran, g.status)
		}
		if s := savedState(t); !s.BaseNeeded || !strings.Contains(s.Errors["base"], "kein Platz") {
			t.Errorf("nicht gemeldet: %+v", s)
		}
		// dieser Agent bleibt und stellt den Schutz wieder her
		n := g.refreshed
		if g.tick(); g.refreshed != n+1 {
			t.Error("Schutz nicht wieder eingerichtet")
		}
	}
	// ausgeschaltet ruft Postgres das Skript nicht auf: kein Grund anzuhalten
	g := newGapAgent(t)
	g.repoDir, g.dr.Config.Enabled = t.TempDir(), false
	g.sleep = func(time.Duration) {}
	g.drPlain = func() error { return errors.New("kein Platz") }
	ran := false
	g.updateRun = func([]string) { ran = true }
	g.runUpdateHook([]string{"--rollback", jobOldSHA})
	if !ran {
		t.Error("ausgeschaltet: Zurücksetzen angehalten")
	}
}

// Einzelserver-Auftrag: Hält der letzte Schritt an, sind altes Programm und alte
// Datenbank schon zurück. PDH läuft damit wieder, und der Auftrag ist beendet.
func TestSingleJobRollbackHeld(t *testing.T) {
	for _, noted := range []bool{true, false} { // false: ein älteres Skript vermerkte nicht, was in bin/ liegt
		a, rec, clk, health := jobTestAgent(t)
		old := drSpoolDir
		drSpoolDir = t.TempDir()
		t.Cleanup(func() { drSpoolDir = old })
		health.set("0.77.8")
		a.dr.Config.Enabled, a.dr.LastBase = true, clk.now()
		a.drPlain = func() error { return errors.New("kein Platz") }
		if !noted {
			rec.on["script --program-back "+jobOldSHA] = func() { _ = os.Remove(filepath.Join(buildStageDir, ".eingesetzt")) }
			rec.on["rename"] = rec.on["script --program-back "+jobOldSHA]
		}
		if _, err := a.startSingleJob(context.Background(), "knopf", false); err != nil {
			t.Fatal(err)
		}
		runJob(t, a, clk, 40)
		all := rec.all()
		if strings.Contains(all+" |", "script --rollback "+jobOldSHA+" |") {
			t.Errorf("vermerkt=%v: alter Agent eingesetzt: %s", noted, all)
		}
		if _, after, ok := strings.Cut(all, "rename"); !ok || !strings.Contains(after, "start-pdh") || !strings.Contains(after, "psql-unlock") {
			t.Errorf("vermerkt=%v: PDH läuft nach dem Anhalten nicht wieder: %s", noted, all)
		}
		v := a.jobView()
		if v.Active || v.Locked || v.Phase != string(ha.UpFailed) || !strings.Contains(v.Result, "Zurücksetzen angehalten") || !strings.Contains(v.Result, "bisherige Programm läuft wieder") {
			t.Errorf("vermerkt=%v: Ende %+v", noted, v)
		}
		if a.lockHolder() != "" {
			t.Errorf("vermerkt=%v: Sperre bleibt bei %s", noted, a.lockHolder())
		}
	}
}

// Während der Takt am alten Ziel hängt, wird umgestellt: Er löscht nichts, was das
// neue Ziel braucht, und trägt nichts vom alten in den Zustand ein.
func TestDROldTickAfterSwitch(t *testing.T) {
	g := newGapAgent(t)
	next := t.TempDir()
	fakeBase(t, g.target, seg(1), g.now.Add(-time.Hour))
	g.archive(1, 3)
	g.pg.WAL = seg(4)
	switched := false
	g.drSysID = func(context.Context) (string, error) {
		if !switched {
			switched = true
			g.switchTo(next)
		}
		return "1", nil
	}
	g.tick()
	if files, _ := drSpoolFiles(g.spool); len(files) != 3 || g.dr.LastWALFile != "" {
		t.Fatalf("alter Takt: %d Dateien warten noch, zuletzt %q", len(files), g.dr.LastWALFile)
	}
	g.tick()
	if e, _ := os.ReadDir(filepath.Join(next, "wal")); len(e) != 3 || g.dr.LastWALFile != seg(3) {
		t.Fatalf("neues Ziel: %d Dateien, zuletzt %q", len(e), g.dr.LastWALFile)
	}
}

// Grundsicherungen des alten Ziels schließen keine Lücke am neuen (auch nicht am Standby).
func TestDROldBasesDoNotClose(t *testing.T) {
	for _, active := range []bool{true, false} {
		g := newGapAgent(t)
		fakeBase(t, g.target, seg(9), g.now.Add(-time.Minute))
		g.dr.Gaps = []drGap{{ID: "x", Host: drHost(), Reason: "voll", FirstWAL: seg(5), HaltedAt: g.now.Add(-5 * time.Hour), ResumedWAL: seg(8), ResumedAt: g.now.Add(-time.Hour)}}
		old := drTickState{cfg: g.dr.Config, active: active, tli: 1, gaps: true}
		g.dr.Config.Target, g.dr.BaseNeeded = t.TempDir(), true
		g.drTickDrive(context.Background(), old, g.now)
		if !drOpenGaps(g.dr.Gaps) || !g.dr.BaseNeeded {
			t.Errorf("aktiv=%v: %+v", active, g.dr.Gaps)
		}
	}
}

// state.json verloren und die letzte Datei fehlt im Archiv: Der Nachweis auf dem Laufwerk zählt.
func TestDRLastWALSurvivesLostState(t *testing.T) {
	g := newGapAgent(t)
	fakeBase(t, g.target, seg(1), g.now.Add(-time.Hour))
	g.archive(1, 5)
	g.pg.WAL = seg(6)
	if st := g.tick(); !st.LastBaseOK || st.LastWALFile != seg(5) {
		t.Fatalf("Ausgangslage: %+v", st)
	}
	if err := os.Remove(filepath.Join(g.target, "wal", seg(5)+".gz")); err != nil {
		t.Fatal(err)
	}
	g.dr.LastWALFile = ""
	if st := g.tick(); !g.open(st) || st.Gaps[0].FirstWAL != seg(5) {
		t.Fatalf("fehlendes Ende nicht gemeldet: %+v", st.Gaps)
	}
	if b, _ := os.ReadFile(drGapPath(g.target)); !strings.Contains(string(b), `"letzte_wal": "`+seg(5)+`"`) {
		t.Fatalf("Nachweis überschrieben: %s", b)
	}
	// eine verspätete ältere Datei setzt ihn nicht zurück
	g.archive(2, 2)
	if g.tick(); g.dr.LastWALFile != seg(5) {
		t.Fatalf("zurückgesetzt auf %s", g.dr.LastWALFile)
	}
	// verworfene Zeitlinie: gilt nicht
	g.dr.LastWALFile = ""
	if err := drWriteGaps(drGapPath(g.target), nil, "000000020000000000000009"); err != nil {
		t.Fatal(err)
	}
	if g.tick(); g.dr.LastWALFile != "" {
		t.Fatalf("aus verworfener Zeitlinie übernommen: %s", g.dr.LastWALFile)
	}
}
