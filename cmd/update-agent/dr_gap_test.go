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
	"slices"
	"strings"
	"testing"
	"time"

	"pdh"
)

func seg(n uint64) string { return drWALSegName(1, n, 0) }

// gapAgent: eingeschalteter Einzelserver mit nachgestelltem Postgres.
type gapAgent struct {
	*updateAgent
	t             *testing.T
	target, spool string
	pg            drPG
	pgErr         error
	refreshed     int
	refreshErr    error
	free          int64
	now           time.Time
}

func newGapAgent(t *testing.T) *gapAgent {
	t.Helper()
	a, target, spool := gateAgent(t)
	t.Setenv("PDH_HA_ETC", t.TempDir())
	g := &gapAgent{updateAgent: a, t: t, target: target, spool: spool, free: 80 << 30, now: time.Now().UTC().Truncate(time.Second),
		pg: drPG{Mode: "on", Command: "/bin/sh " + drGuardPath, WAL: seg(3)}}
	a.dr.Config.Enabled, a.dr.Archiving = true, true
	a.dr.LastBase, a.dr.LastFileSync = g.now, g.now
	a.dr.Running = "test" // keine echten Läufe
	a.drTLI = func(context.Context) uint32 { t, _, _ := drWALPos(g.pg.WAL, 0); return t }
	a.drProbe = func(context.Context) (drPG, error) { return g.pg, g.pgErr }
	a.drRefresh = func(context.Context, drConfig) error {
		g.refreshed++
		if g.refreshErr == nil {
			g.pg.Command = "/bin/sh " + drGuardPath
		}
		return g.refreshErr
	}
	old := drDisk
	t.Cleanup(func() { drDisk = old })
	drDisk = func(string) (int64, int64, bool) { return g.free, 100 << 30, true }
	return g
}

func (g *gapAgent) tick() drStatus {
	g.t.Helper()
	g.now = g.now.Add(time.Minute)
	g.drTick(context.Background(), g.now)
	return g.drStatus()
}

func (g *gapAgent) archive(from, to uint64) {
	g.t.Helper()
	for n := from; n <= to; n++ {
		drWriteFile(g.t, filepath.Join(g.spool, seg(n)), seg(n))
	}
}

func (g *gapAgent) halted() bool { _, ok, _ := drReadHalt(g.spool); return ok }

func (g *gapAgent) open(st drStatus) bool {
	return drOpenGaps(st.Gaps) && !st.LastBaseOK
}

// Vom Anhalten bis zur neuen Grundsicherung.
func TestDRHaltLifecycle(t *testing.T) {
	g := newGapAgent(t)
	fakeBase(t, g.target, seg(1), g.now.Add(-3*time.Hour))
	g.archive(1, 2)
	saved := g.now.Add(-2 * time.Hour)
	if err := os.Chtimes(filepath.Join(g.spool, seg(2)), saved, saved); err != nil {
		t.Fatal(err)
	}
	fakeHalt(t, g.spool, seg(3), g.now.Add(-time.Hour))

	g.dr.Config.Target = filepath.ToSlash(g.target) + "/fehlt/a/b" // Laufwerk weg
	st := g.tick()
	if !st.Halted || !g.open(st) || len(st.Gaps) != 1 || !strings.Contains(st.Error, "Netzlaufwerk") || !g.halted() {
		t.Fatalf("angehalten: %+v", st)
	}
	g.dr.Config.Target = filepath.ToSlash(g.target)

	g.free = drFloor // Laufwerk da, aber zu wenig Platz
	st = g.tick()
	if !st.Halted || !strings.Contains(st.Error, "sind nur 1,0 GB frei") || !g.halted() {
		t.Fatalf("voller Datenträger: %+v", st)
	}
	if got := drGzipTime(filepath.Join(g.target, "wal", seg(2)+".gz")); !got.Equal(saved) {
		t.Fatalf("Archiv kennt die Zeit des Inhalts nicht: %s", got)
	}

	g.free, g.pg.WAL = 80<<30, seg(9)
	st = g.tick()
	if st.Halted || !g.open(st) || g.halted() || !g.dr.BaseNeeded || !g.dr.BaseTry.IsZero() || st.Gaps[0].ResumedWAL != seg(9) {
		t.Fatalf("weitergelaufen: %+v needed=%v", st, g.dr.BaseNeeded)
	}
	gaps, err := drReadGaps(drGapPath(g.target))
	if err != nil || len(gaps) != 1 || !gaps[0].ClosedAt.IsZero() || gaps[0].FirstWAL != seg(3) {
		t.Fatalf("Lückendatei: %+v %v", gaps, err)
	}

	// begann vor der Freigabe, ist aber „neuer“ nach der Uhr
	fakeBase(t, g.target, seg(8), g.now.Add(time.Hour))
	if st = g.tick(); !g.open(st) {
		t.Fatal("zu frühe Grundsicherung schließt die Lücke")
	}
	fakeBase(t, g.target, seg(9), g.now.Add(-time.Minute))
	st = g.tick()
	if !st.LastBaseOK || len(st.Gaps) != 1 || st.Gaps[0].ClosedBase == "" {
		t.Fatalf("geschlossen: %+v", st)
	}
	// die schließende Grundsicherung verschwindet: wieder offen
	name := st.Gaps[0].ClosedBase
	if err := os.Rename(filepath.Join(g.target, "base", name), filepath.Join(g.target, "weg")); err != nil {
		t.Fatal(err)
	}
	if st = g.tick(); !g.open(st) {
		t.Fatalf("Lücke bleibt geschlossen, obwohl ihre Grundsicherung fehlt: %+v", st)
	}
	if err := os.Rename(filepath.Join(g.target, "weg"), filepath.Join(g.target, "base", name)); err != nil {
		t.Fatal(err)
	}
	// ältere Grundsicherung aufgeräumt: erledigte Lücke ist Geschichte
	for _, b := range drListBases(filepath.Join(g.target, "base")) {
		if b.Name != name {
			_ = os.RemoveAll(filepath.Join(g.target, "base", b.Name))
		}
	}
	if st = g.tick(); len(st.Gaps) != 0 || !st.LastBaseOK {
		t.Fatalf("erledigte Lücke bleibt: %+v", st)
	}
}

// K1: Grundsicherung, die während der Übertragung vor der Freigabe begann.
func TestDRBaseDuringShipDoesNotClose(t *testing.T) {
	g := newGapAgent(t)
	fakeBase(t, g.target, seg(1), g.now.Add(-3*time.Hour))
	g.archive(1, 2)
	fakeHalt(t, g.spool, seg(3), g.now.Add(-time.Hour))
	g.pg.WAL = seg(12)
	fakeBase(t, g.target, seg(8), g.now.Add(10*time.Minute)) // nach der Uhr nach dem Beginn des Takts
	st := g.tick()
	if g.halted() || !g.open(st) || !g.dr.BaseNeeded {
		t.Fatalf("freigegeben=%v Lücken=%+v LastBaseOK=%v BaseNeeded=%v", !g.halted(), st.Gaps, st.LastBaseOK, g.dr.BaseNeeded)
	}
}

// K2: Einzige Grundsicherung entstand erst, während angehalten war.
func TestDROnlyBaseDuringHaltKeepsGap(t *testing.T) {
	g := newGapAgent(t)
	g.free = drFloor
	fakeHalt(t, g.spool, seg(3), g.now.Add(-time.Hour))
	g.tick()
	fakeBase(t, g.target, seg(5), g.now)
	g.tick()
	g.free, g.pg.WAL = 80<<30, seg(9)
	for range 3 {
		if st := g.tick(); !g.open(st) || !g.dr.BaseNeeded {
			t.Fatalf("Lücke verschwunden: %+v", st)
		}
	}
	if gaps, _ := drReadGaps(drGapPath(g.target)); len(gaps) != 1 {
		t.Fatalf("Lückendatei: %+v", gaps)
	}
}

// W1: beim Ausschalten nach dem Umstellen von Postgres abgestürzt.
func TestDRCrashWhileSwitchingOff(t *testing.T) {
	g := newGapAgent(t)
	fakeBase(t, g.target, seg(1), g.now.Add(-3*time.Hour))
	off := g.dr.Config
	off.Enabled = false
	if err := g.drSwitch(g.dr.Config, off, g.now); err != nil {
		t.Fatal(err)
	}
	g.pg.Command, g.pg.WAL = "/bin/true", seg(6)
	// Neustart des Agenten
	b := &updateAgent{mode: "docker", drSysID: drTestSysID, drTLI: g.drTLI, drProbe: g.drProbe, drRefresh: g.drRefresh}
	if err := b.drLoad(); err != nil {
		t.Fatal(err)
	}
	b.dr.Running = "test"
	g.updateAgent = b
	g.refreshErr = errors.New("Postgres nicht erreichbar")
	b.dr.guardAt = g.now // stündliche Prüfung gerade gelaufen: drConfirm muss es merken
	fakeBase(t, g.target, seg(6), g.now)
	st := g.tick()
	if !g.open(st) || st.Gaps[0].ResumedWAL != "" || !strings.Contains(st.Error, "archiviert nicht") {
		t.Fatalf("verworfen, aber gemeldet als: %+v", st)
	}
	g.refreshErr, g.pg.WAL = nil, seg(8)
	st = g.tick()
	if !strings.Contains(g.pg.Command, drGuardPath) || !g.open(st) || st.Gaps[0].ResumedWAL != seg(8) || st.Error != "" {
		t.Fatalf("nicht wiederhergestellt: %+v", st)
	}
}

// Jemand ändert archive_command von Hand, ohne dass eine Lücke bekannt war.
func TestDRForeignCommandOpensGap(t *testing.T) {
	g := newGapAgent(t)
	fakeBase(t, g.target, seg(1), g.now.Add(-time.Hour))
	if st := g.tick(); !st.LastBaseOK || len(st.Gaps) != 0 {
		t.Fatalf("Ausgangslage: %+v", st)
	}
	g.pg.Command, g.refreshErr = "cp %p /tmp", errors.New("anderswo gesetzt")
	if st := g.tick(); !g.open(st) || !strings.Contains(st.Error, "anderswo gesetzt") {
		t.Fatalf("%+v", st)
	}
}

// k1: erster Fehlversuch still, im nächsten Takt erneut.
func TestDRGuardRetriesNextTick(t *testing.T) {
	g := newGapAgent(t)
	g.refreshErr = errors.New("Postgres nicht erreichbar")
	if st := g.tick(); st.Error != "" || g.refreshed != 1 {
		t.Fatalf("erster Versuch: %q %d", st.Error, g.refreshed)
	}
	if st := g.tick(); !strings.Contains(st.Error, "nicht eingerichtet") || g.refreshed != 2 {
		t.Fatalf("zweiter Versuch: %q %d", st.Error, g.refreshed)
	}
	g.refreshErr = nil
	if st := g.tick(); st.Error != "" || g.refreshed != 3 {
		t.Fatalf("danach: %q %d", st.Error, g.refreshed)
	}
	g.tick()
	if g.refreshed != 3 {
		t.Fatal("prüft jede Minute")
	}
}

// Codex: Ohne Eintrag auf dem Laufwerk wird nicht weiter archiviert.
func TestDRPublishBeforeRelease(t *testing.T) {
	g := newGapAgent(t)
	fakeBase(t, g.target, seg(1), g.now.Add(-3*time.Hour))
	fakeHalt(t, g.spool, seg(3), g.now.Add(-time.Hour))
	block := drGapPath(g.target) + ".part" // Schreiben scheitert
	drWriteFile(t, filepath.Join(block, "x"), "")
	if st := g.tick(); !g.halted() || !st.Halted || !strings.Contains(st.Error, "nicht im Sicherungsordner vermerkt") {
		t.Fatalf("freigegeben ohne Eintrag auf dem Laufwerk: %+v", st)
	}
	if err := os.RemoveAll(block); err != nil {
		t.Fatal(err)
	}
	if st := g.tick(); g.halted() || !g.open(st) {
		t.Fatalf("%+v", st)
	}
}

// Abbruch zwischen Vermerk und Veröffentlichung, Zustand und Vermerk verloren:
// Das Loch im Archiv verrät die Lücke trotzdem.
func TestDRChainHoleFound(t *testing.T) {
	g := newGapAgent(t)
	fakeBase(t, g.target, seg(1), g.now.Add(-3*time.Hour))
	g.archive(1, 3)
	if st := g.tick(); !st.LastBaseOK || len(st.Gaps) != 0 {
		t.Fatalf("durchgehend: %+v", st)
	}
	g.archive(6, 7)
	st := g.tick()
	if !g.open(st) || st.Gaps[0].FirstWAL != seg(4) || st.Gaps[0].Reason != "loch" {
		t.Fatalf("Loch nicht bemerkt: %+v", st)
	}
	g.pg.WAL = seg(8)
	if st = g.tick(); !g.dr.BaseNeeded || st.Gaps[0].ResumedWAL != seg(8) {
		t.Fatalf("keine Grundsicherung: %+v", st)
	}
	fakeBase(t, g.target, seg(8), g.now)
	if st = g.tick(); !st.LastBaseOK {
		t.Fatalf("bleibt offen: %+v", st)
	}
}

func TestDRChainHole(t *testing.T) {
	for _, c := range []struct {
		start         string
		names         []string
		missing, last string
	}{
		{seg(1), nil, "", ""},
		{seg(1), []string{seg(1) + ".gz", seg(2) + ".gz"}, "", seg(2)},
		{seg(1), []string{seg(1) + ".gz", seg(3) + ".gz"}, seg(2), seg(1)},
		{seg(5), []string{seg(1), seg(2)}, "", ""},
		{seg(5), []string{seg(6)}, seg(5), ""},
		{seg(255), []string{seg(255), "000000010000000100000000"}, "", "000000010000000100000000"}, // Übertrag
		{seg(1), []string{seg(1), "000000020000000000000003", seg(2) + ".partial"}, "", seg(1)},    // andere Zeitlinie, Nebendatei
	} {
		if m, l := drChainHole(c.start, "", 0, c.names); m != c.missing || l != c.last {
			t.Errorf("%s %v: %q %q", c.start, c.names, m, l)
		}
	}
	// fehlt das Ende, verrät es die zuletzt übertragene Datei
	for shipped, want := range map[string]string{seg(2): "", seg(4): seg(3), "000000020000000000000009": "", "": "", "00000002.history": ""} {
		if m, _ := drChainHole(seg(1), shipped, 0, []string{seg(1), seg(2)}); m != want {
			t.Errorf("übertragen bis %q: %q", shipped, m)
		}
	}
	if m, _ := drChainHole(seg(1), seg(1), 0, nil); m != seg(1) {
		t.Errorf("leeres Archiv: %q", m)
	}
	if n := drWALSegName(1, 64, 64<<20); n != "000000010000000100000000" {
		t.Errorf("64-MB-Segmente: %s", n)
	}
}

// Zwei schreibende Server, unlesbare und beschädigte Dateien.
func TestDRGapFilesPerServer(t *testing.T) {
	g := newGapAgent(t)
	fakeBase(t, g.target, seg(1), g.now.Add(-5*time.Hour))
	other := filepath.Join(g.target, "luecken-anderer.json")
	at := g.now.Add(-3 * time.Hour)
	if err := drWriteGaps(other, []drGap{{ID: "x", Host: "anderer", Reason: "voll", HaltedAt: at, ResumedWAL: seg(2)}}, ""); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(other)
	st := g.tick()
	if !g.open(st) || st.Halted || st.Gaps[0].ID != "x" || st.Gaps[0].ResumedWAL != seg(3) || !g.dr.BaseNeeded {
		t.Fatalf("Lücke des anderen nicht übernommen: %+v", st)
	}
	if after, _ := os.ReadFile(other); string(after) != string(before) {
		t.Fatal("Datei des anderen Servers verändert")
	}
	// verworfene Zeitlinie schließt nicht
	fakeBase(t, g.target, "000000020000000000000009", g.now)
	if st = g.tick(); !g.open(st) {
		t.Fatal("fremde Zeitlinie schließt die Lücke")
	}
	// Lesefehler: nichts ändern, nicht in Ordnung
	own, _ := os.ReadFile(drGapPath(g.target))
	dir := filepath.Join(g.target, "luecken-dritter.json")
	if err := os.Mkdir(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	fakeHalt(t, g.spool, seg(4), g.now)
	st = g.tick()
	if now, _ := os.ReadFile(drGapPath(g.target)); string(now) != string(own) || !strings.Contains(st.Error, "nicht lesbar") || st.LastBaseOK || !g.halted() {
		t.Fatalf("Lesefehler übergangen: %+v", st)
	}
	_ = os.Remove(dir)
	// beschädigt: aufgehoben, Lücke offen
	drWriteFile(t, other, `{"luecken": [`)
	st = g.tick()
	aside, _ := filepath.Glob(other + ".unlesbar-*")
	if len(aside) != 1 || !slices.ContainsFunc(st.Gaps, func(x drGap) bool { return x.Reason == "loch" && x.ClosedAt.IsZero() }) {
		t.Fatalf("beschädigte Datei: %v %+v", aside, st.Gaps)
	}
	if b, _ := os.ReadFile(aside[0]); string(b) != `{"luecken": [` {
		t.Fatal("Inhalt nicht aufgehoben")
	}
}

// Wechsel der Zeitlinie, während die Lücke offen ist: neu ansetzen.
func TestDRTimelineChangeRestartsProof(t *testing.T) {
	g := newGapAgent(t)
	fakeBase(t, g.target, seg(1), g.now.Add(-5*time.Hour))
	fakeHalt(t, g.spool, seg(3), g.now)
	g.tick()
	g.pg.WAL = "000000020000000000000005"
	fakeBase(t, g.target, seg(20), g.now) // alter Zweig
	if st := g.tick(); !g.open(st) || st.Gaps[0].ResumedWAL != g.pg.WAL {
		t.Fatalf("%+v", st)
	}
	fakeBase(t, g.target, "000000020000000000000005", g.now.Add(time.Minute))
	if st := g.tick(); !st.LastBaseOK {
		t.Fatalf("%+v", st)
	}
}

// Passiver Server archiviert nicht: Vermerk sofort frei, auch ohne Laufwerk.
func TestDRHaltReleasedOnStandby(t *testing.T) {
	a, target, spool := gateAgent(t)
	a.dr.Config.Enabled = true
	a.dr.Config.Target = filepath.Join(target, "fehlt")
	fakeHalt(t, spool, wal3, time.Now().Add(-time.Hour))
	haFakeSocket(t, `{"ok":true,"configured":true,"self":{"id":"b","role":"passiv","pg":"standby"}}`)
	a.drTick(context.Background(), time.Now())
	if _, ok, _ := drReadHalt(spool); ok || a.drStatus().Halted {
		t.Fatal("Vermerk bleibt am passiven Server")
	}
	if g := a.drStatus().Gaps; len(g) != 1 || !drOpenGaps(g) || g[0].ResumedWAL != "" {
		t.Fatalf("Lücke fehlt: %+v", g)
	}
}

// Der Vermerk zählt sofort, nicht erst nach dem nächsten Takt.
func TestDRStatusReadsMarker(t *testing.T) {
	spool := t.TempDir()
	st := drStatus{Config: drConfig{Enabled: true}, LastBaseOK: true}
	if drStatusMarker(&st, spool); st.Halted || !st.LastBaseOK {
		t.Fatalf("ohne Vermerk: %+v", st)
	}
	fakeHalt(t, spool, seg(3), time.Now())
	if drStatusMarker(&st, spool); !st.Halted || st.LastBaseOK {
		t.Fatalf("mit Vermerk: %+v", st)
	}
}

// Aus- und Einschalten unterbricht die Aufzeichnung; ein Fehler dabei lässt die Lücke offen.
func TestDRSwitchLeavesGap(t *testing.T) {
	g := newGapAgent(t)
	a := g.updateAgent
	t.Setenv("PDH_MOUNT_ROOT", "/mnt/pdh")
	fakeBase(t, g.target, seg(1), g.now.Add(-time.Hour))
	post := func(enabled, fail bool) string {
		a.mode = "systemd"
		defer func() { a.mode = "docker" }()
		a.drApply = func(_ context.Context, c drConfig) (bool, error) {
			if len(a.dr.Gaps) == 0 {
				t.Error("umgeschaltet, bevor die Lücke vermerkt war")
			}
			if a.dr.switchMu.TryLock() {
				t.Error("umgeschaltet ohne Sperre")
			}
			if !a.dr.Config.Enabled {
				t.Error("Absicht nicht gespeichert: nach einem Abbruch archivierte niemand unbemerkt")
			}
			if fail {
				return false, errors.New("geht nicht")
			}
			return c.Enabled, nil
		}
		c := drDefaults()
		c.Enabled, c.Target = enabled, "/mnt/pdh/nas/PDH-Ausfallschutz/srv1"
		b, _ := json.Marshal(c)
		rec := httptest.NewRecorder()
		a.drConfigHandler(rec, httptest.NewRequest(http.MethodPost, "/v1/dr/config", strings.NewReader(string(b))))
		a.dr.Config.Target = g.target
		return rec.Body.String()
	}
	if out := post(false, true); !strings.Contains(out, "geht nicht") || !a.dr.Config.Enabled || !g.open(g.drStatus()) {
		t.Fatalf("Fehler beim Ausschalten: %s %+v", out, a.drStatus())
	}
	if st := g.tick(); st.Gaps[0].ResumedWAL == "" || st.Error != "" {
		t.Fatalf("archiviert weiter: %+v", st)
	}
	post(false, false)
	st := a.drStatus()
	if st.Config.Enabled || len(st.Gaps) != 1 || st.Gaps[0].Reason != "aus" || st.Gaps[0].ResumedWAL != "" || st.LastBaseOK {
		t.Fatalf("ausgeschaltet: %+v", st)
	}
	if out := post(true, true); !strings.Contains(out, "geht nicht") || a.dr.Config.Enabled {
		t.Fatalf("Fehler beim Einschalten: %s", out)
	}
	post(true, false)
	g.pg.WAL = seg(7)
	if st = g.tick(); !g.open(st) || st.Gaps[0].ResumedWAL != seg(7) || !a.dr.BaseNeeded {
		t.Fatalf("eingeschaltet: %+v", st)
	}
}

// Während einer Umstellung ruht der Takt.
func TestDRTickSkipsWhileSwitching(t *testing.T) {
	g := newGapAgent(t)
	g.dr.switchMu.Lock()
	g.tick()
	if g.refreshed != 0 {
		t.Fatal("Auffrischen neben dem Umschalten")
	}
	g.dr.switchMu.Unlock()
	g.tick()
	if g.refreshed != 1 {
		t.Fatal("Sperre bleibt hängen")
	}
	g.tick()
}

// pdh-restore.sh: Auswahl der Grundsicherung und Grenze aus dem Archiv.
func TestRestorePicksAroundGap(t *testing.T) {
	py := ""
	for _, n := range []string{"python3", "python"} {
		if p, err := exec.LookPath(n); err == nil && exec.Command(p, "-c", "").Run() == nil {
			py = p
			break
		}
	}
	if py == "" {
		t.Skip("python fehlt")
	}
	s := strings.ReplaceAll(pdh.RestoreScript, "\r", "")
	_, s, _ = strings.Cut(s, "<<'PY'\n")
	s, _, _ = strings.Cut(s, "\nPY\n")
	at := func(h, m int) time.Time { return time.Date(2026, 12, 20, h, m, 0, 0, time.Local) }
	name := func(h int) string { return at(h, 0).UTC().Format("20060102T150405Z") }
	dir := ""
	pick := func(tm, base string) string {
		cmd := exec.Command(py, "-X", "utf8", "-c", s, filepath.Join(dir, "base"), tm, base)
		out, _ := cmd.CombinedOutput()
		return string(out)
	}
	// Archiv: 1..3 (Inhalt bis 06:00, kopiert viel später), dann fehlt 4..6, weiter ab 7
	setup := func(t *testing.T, content bool) {
		dir = t.TempDir()
		fakeBase(t, dir, seg(1), at(2, 0))
		fakeBase(t, dir, seg(7), at(12, 0))
		spool := t.TempDir()
		for n, h := range map[uint64]int{1: 3, 2: 4, 3: 6, 7: 13, 8: 14} {
			p := filepath.Join(spool, seg(n))
			drWriteFile(t, p, seg(n))
			mt := at(h, 0)
			if !content {
				mt = time.Unix(0, 0) // wie ältere Versionen: keine Zeit im gzip-Kopf
			}
			_ = os.Chtimes(p, mt, mt)
		}
		if err := os.Mkdir(filepath.Join(dir, "wal"), 0o750); err != nil {
			t.Fatal(err)
		}
		if _, _, err := drShipWAL(spool, filepath.Join(dir, "wal")); err != nil {
			t.Fatal(err)
		}
	}
	check := func(t *testing.T, tm, base, want string) {
		t.Helper()
		if out := pick(tm, base); !strings.HasPrefix(out, want) {
			t.Errorf("--time %q --base %q: %s", tm, base, out)
		}
	}
	missing := "ERR In dieser Zeit fehlt die Aufzeichnung"
	gapFile := func(content string) { drWriteFile(t, filepath.Join(dir, "luecken-srv1.json"), content) }

	t.Run("Loch ohne Lückendatei", func(t *testing.T) {
		setup(t, true)
		check(t, "2026-12-20 05:59:00", "", "OK "+name(2))
		check(t, "2026-12-20 08:00:00", "", missing+" (2026-12-20 06:00:00 bis 2026-12-20 12:00:00). Letzter Stand davor: --base "+name(2)+" ohne --time.")
		check(t, "2026-12-20 13:00:00", "", "OK "+name(12))
		check(t, "2026-12-20 13:00:00", name(2), missing)
		check(t, "", "", "OK "+name(12))
		check(t, "", name(2), "! Lücke in der Aufzeichnung")
	})
	t.Run("offene Lücke am Ende", func(t *testing.T) {
		setup(t, true)
		gapFile(`{"luecken":[{"id":"x","halted_at":"2026-12-20T15:00:00Z"}]}`)
		check(t, "2026-12-20 13:30:00", "", "OK "+name(12))
		check(t, "2026-12-20 14:30:00", "", missing+" (2026-12-20 14:00:00 bis zur nächsten Grundsicherung (noch keine))")
		if out := pick("", ""); !strings.Contains(out, "! Lücke") || !strings.Contains(out, "OK "+name(12)) {
			t.Errorf("neuester Stand: %s", out)
		}
	})
	t.Run("geschlossene Lücke", func(t *testing.T) {
		setup(t, true)
		gapFile(`{"luecken":[{"id":"x","halted_at":"2026-12-20T07:00:00Z","resumed_wal":"` + seg(7) + `","closed_base":"` + name(12) + `"}]}`)
		check(t, "2026-12-20 14:30:00", "", "OK "+name(12)) // ob es reicht, sagt Postgres
		check(t, "", "", "OK "+name(12))
	})
	t.Run("Lückendatei beschädigt", func(t *testing.T) {
		setup(t, true)
		gapFile(`{"luecken": [`)
		if out := pick("2026-12-20 14:30:00", ""); !strings.Contains(out, "nicht lesbar") || !strings.Contains(out, missing) {
			t.Errorf("Zeitpunkt trotz beschädigter Datei: %s", out)
		}
		if out := pick("2026-12-20 13:30:00", ""); !strings.Contains(out, "OK "+name(12)) {
			t.Errorf("nachweislich vorhandener Stand abgelehnt: %s", out)
		}
	})
	t.Run("Ende des Archivs fehlt", func(t *testing.T) {
		setup(t, true)
		file := func(last string) { gapFile(`{"luecken":[],"letzte_wal":"` + last + `"}`) }
		older := "! Das Ende des Archivs fehlt: Übertragen war es bis " + seg(10) + ", vorhanden ist es nur bis " + seg(8)
		file(seg(8))
		check(t, "", "", "OK "+name(12))
		file(seg(10))
		if out := pick("", ""); !strings.Contains(out, older) || !strings.Contains(out, "älter") || !strings.Contains(out, "OK "+name(12)) {
			t.Errorf("neuester Stand ohne Hinweis: %s", out)
		}
		check(t, "2026-12-20 14:30:00", "", missing)
		check(t, "2026-12-20 13:30:00", "", "OK "+name(12))  // davor ist alles da
		check(t, "", name(2), "! Lücke in der Aufzeichnung") // hier endet die Kette schon früher
		file("000000020000000000000003")
		check(t, "", "", "OK "+name(12)) // nach einem Wechsel der Zeitlinie weiter vorn
	})
	t.Run("Archiv ohne Zeitangabe", func(t *testing.T) {
		setup(t, false)
		check(t, "2026-12-20 05:00:00", "", missing) // Grenze unbekannt: nicht schätzen
		check(t, "2026-12-20 08:00:00", "", missing)
	})
	t.Run("Sekundenbruchteile", func(t *testing.T) {
		setup(t, true)
		b, _ := json.Marshal(drBaseInfo{Created: at(12, 0).Add(100 * time.Millisecond), Finished: at(12, 0).Add(700*time.Millisecond + 123456789), StartWAL: seg(7), PGVersionNum: 180000})
		drWriteFile(t, filepath.Join(dir, "base", name(12), "info.json"), string(b))
		check(t, "2026-12-20 12:00:00.5", "", missing) // die zweite ist da noch nicht stimmig
		check(t, "2026-12-20 12:00:01", "", "OK "+name(12))
	})
}
