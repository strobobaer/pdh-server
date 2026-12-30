package main

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// W1: Ausschalten geht auch, während ein Zugriff aufs Netzlaufwerk hängt.
func TestDRSwitchOffWhileDriveHangs(t *testing.T) {
	g := newGapAgent(t)
	t.Setenv("PDH_MOUNT_ROOT", "/mnt/pdh")
	fakeBase(t, g.target, seg(1), g.now.Add(-time.Hour))
	hang, reached := make(chan struct{}), make(chan struct{}, 9)
	g.drSysID = func(context.Context) (string, error) { // drOwnerCheck: mitten im zweiten Teil des Takts
		reached <- struct{}{}
		<-hang
		return "", errors.New("Laufwerk hängt")
	}
	g.drApply = func(_ context.Context, c drConfig) (bool, error) { g.pg.Command = "/bin/true"; return c.Enabled, nil }
	done := make(chan struct{})
	go func() { defer close(done); g.drTick(context.Background(), g.now) }()
	<-reached

	c := g.dr.Config
	c.Enabled, c.Target = false, "/mnt/pdh/nas/PDH-Ausfallschutz/srv1"
	b, _ := json.Marshal(c)
	answer := make(chan string, 1)
	go func() {
		g.mode = "systemd"
		rec := httptest.NewRecorder()
		g.drConfigHandler(rec, httptest.NewRequest(http.MethodPost, "/v1/dr/config", strings.NewReader(string(b))))
		g.mode = "docker"
		answer <- rec.Body.String()
	}()
	select {
	case out := <-answer:
		if !strings.Contains(out, `"ok":true`) {
			t.Error(out)
		}
	case <-time.After(5 * time.Second):
		t.Error("Ausschalten wartet auf das hängende Laufwerk")
	}
	close(hang)
	<-done
	// der alte Takt kommt danach zurück und ändert am neuen Stand nichts
	st := g.drStatus()
	if st.Config.Enabled || len(st.Gaps) != 1 || st.Gaps[0].Reason != "aus" || st.Gaps[0].ResumedWAL != "" || g.pg.Command != "/bin/true" || st.Error != "" {
		t.Fatalf("%+v, archive_command %s", st, g.pg.Command)
	}
}

// Der Status wartet nicht auf ein hängendes Laufwerk und zeigt den letzten Stand.
func TestDRStatusWhileDriveHangs(t *testing.T) {
	g := newGapAgent(t)
	dir := filepath.Join(g.target, "base")
	fakeBase(t, g.target, seg(1), g.now)
	if b := g.drBasesSoon(dir); len(b) != 1 {
		t.Fatalf("%+v", b)
	}
	old := drBasesWait
	t.Cleanup(func() { drBasesWait = old })
	drBasesWait = 20 * time.Millisecond
	g.dr.basesRead = make(chan struct{}) // Lesen hängt
	if b := g.drBasesSoon(dir); len(b) != 1 {
		t.Fatalf("letzter Stand fehlt: %+v", b)
	}
	if b := g.drBasesSoon(filepath.Join(g.target, "anderer")); b != nil {
		t.Fatalf("Stand eines anderen Ordners: %+v", b)
	}
}

// W3: Schließende und ältere Grundsicherung fallen im selben Aufräumlauf weg,
// die Zeitlinie hat inzwischen gewechselt.
func TestDRClosedGapStaysHistory(t *testing.T) {
	g := newGapAgent(t)
	day := 24 * time.Hour
	start := g.now
	fakeBase(t, g.target, seg(1), start)
	fakeHalt(t, g.spool, seg(3), g.now)
	g.pg.WAL = seg(5)
	g.tick()
	fakeBase(t, g.target, seg(5), start.Add(day))
	if st := g.tick(); !st.LastBaseOK || len(st.Gaps) != 1 {
		t.Fatalf("Ausgangslage: %+v", st)
	}
	g.pg.WAL = "000000020000000000000009"
	fakeBase(t, g.target, g.pg.WAL, start.Add(10*day))
	g.now = start.Add(16 * day)
	if err := g.drPrune(g.target, 14, g.now); err != nil {
		t.Fatal(err)
	}
	if n := len(drListBases(filepath.Join(g.target, "base"))); n != 1 {
		t.Fatalf("Grundsicherungen: %d", n)
	}
	for range 3 {
		if st := g.tick(); !st.LastBaseOK || len(st.Gaps) != 0 {
			t.Fatalf("erledigte Lücke wieder offen: %+v", st)
		}
	}
	if gaps, _ := drReadGaps(drGapPath(g.target)); len(gaps) != 0 {
		t.Fatalf("Lückendatei: %+v", gaps)
	}
}

// Schloss eine Grundsicherung der verworfenen Zeitlinie die Lücke, gilt das nach dem Zurücksetzen nicht mehr.
func TestDRClosedByDiscardedTimeline(t *testing.T) {
	at := time.Now()
	bases := []drBaseInfo{
		{Name: "neu", Created: at, StartWAL: "000000020000000000000009"},
		{Name: "alt", Created: at.Add(-time.Hour), StartWAL: seg(1)},
	}
	g := drGap{ID: "x", ResumedWAL: "000000020000000000000008", ClosedBase: "neu", ClosedAt: at}
	if out := drCloseGaps([]drGap{g}, bases, 2); len(out) != 1 || out[0].ClosedBase != "neu" {
		t.Fatalf("%+v", out)
	}
	if out := drCloseGaps([]drGap{g}, bases, 1); len(out) != 1 || out[0].ClosedBase != "" {
		t.Fatalf("bleibt geschlossen: %+v", out)
	}
}

// Ordner base/ kurz nicht da: nichts daraus schließen, erst beim zweiten Mal melden.
func TestDRBaseDirMissing(t *testing.T) {
	g := newGapAgent(t)
	fakeBase(t, g.target, seg(1), g.now.Add(-2*time.Hour))
	fakeHalt(t, g.spool, seg(3), g.now.Add(-time.Hour))
	g.tick()
	fakeBase(t, g.target, seg(3), g.now)
	if st := g.tick(); !st.LastBaseOK || len(st.Gaps) != 1 {
		t.Fatalf("Ausgangslage: %+v", st)
	}
	base, away := filepath.Join(g.target, "base"), filepath.Join(g.target, "weg")
	if err := os.Rename(base, away); err != nil {
		t.Fatal(err)
	}
	if st := g.tick(); !st.LastBaseOK || drOpenGaps(st.Gaps) {
		t.Fatalf("erster Takt: %+v", st)
	}
	if st := g.tick(); st.LastBaseOK || !strings.Contains(st.Error, "Grundsicherungen nicht lesbar") {
		t.Fatalf("zweiter Takt: %+v", st)
	}
	if err := os.Rename(away, base); err != nil {
		t.Fatal(err)
	}
	if st := g.tick(); !st.LastBaseOK || st.Error != "" {
		t.Fatalf("wieder da: %+v", st)
	}
}

// Übrig gebliebene Datei eines früheren Servernamens: einmal übernehmen, nicht immer wieder.
func TestDRStaleGapFileTakenOver(t *testing.T) {
	g := newGapAgent(t)
	fakeBase(t, g.target, seg(1), g.now.Add(-5*time.Hour))
	other := filepath.Join(g.target, "luecken-alt.json")
	if err := drWriteGaps(other, []drGap{{ID: "x", Host: "alt", Reason: "voll", HaltedAt: g.now.Add(-50 * time.Hour)}}, ""); err != nil {
		t.Fatal(err)
	}
	at := g.now.Add(-25 * time.Hour)
	if err := os.Chtimes(other, at, at); err != nil {
		t.Fatal(err)
	}
	if st := g.tick(); !g.open(st) {
		t.Fatalf("Lücke nicht übernommen: %+v", st)
	}
	if _, err := os.Stat(other); err == nil {
		t.Fatal("Datei bleibt liegen")
	}
	if gaps, _ := drReadGaps(other + ".uebernommen"); len(gaps) != 1 {
		t.Fatal("Datei nicht aufgehoben")
	}
	for _, b := range drListBases(filepath.Join(g.target, "base")) {
		_ = os.RemoveAll(filepath.Join(g.target, "base", b.Name))
	}
	fakeBase(t, g.target, g.pg.WAL, g.now)
	g.tick()
	for range 3 {
		if st := g.tick(); !st.LastBaseOK || len(st.Gaps) != 0 {
			t.Fatalf("kommt wieder: %+v", st)
		}
	}
}

// Erster Takt nach dem Update: Auffrischen scheitert, die alte Einstellung archiviert aber noch.
func TestDRLegacyCommandIsNoGap(t *testing.T) {
	g := newGapAgent(t)
	fakeBase(t, g.target, seg(1), g.now.Add(-time.Hour))
	g.pg.Command = "test ! -f " + drSpool + "/%f && cp %p " + drSpool + "/%f.part && sync " + drSpool + "/%f.part && mv " + drSpool + "/%f.part " + drSpool + "/%f"
	g.refreshErr = errors.New("gerade nicht")
	if st := g.tick(); len(st.Gaps) != 0 || !st.LastBaseOK || st.Error != "" {
		t.Fatalf("unnötige Lücke: %+v", st)
	}
	g.refreshErr = nil
	if st := g.tick(); len(st.Gaps) != 0 || !strings.Contains(g.pg.Command, drGuardPath) {
		t.Fatalf("nicht umgestellt: %+v", st)
	}
}

// Antwortet Postgres dauerhaft nicht, steht es da – ein einzelner Fehler nicht.
func TestDRProbeFailureShown(t *testing.T) {
	g := newGapAgent(t)
	g.pgErr = errors.New("weg")
	if st := g.tick(); st.Error != "" {
		t.Fatalf("erster Fehler: %s", st.Error)
	}
	if st := g.tick(); !strings.Contains(st.Error, "antwortet nicht") {
		t.Fatalf("zweiter Fehler: %q", st.Error)
	}
	g.pgErr = nil
	if st := g.tick(); st.Error != "" {
		t.Fatalf("danach: %s", st.Error)
	}
}

// Das Ende des Archivs verschwindet: fällt sofort auf, nicht erst mit der nächsten Datei.
func TestDRArchiveEndMissing(t *testing.T) {
	g := newGapAgent(t)
	fakeBase(t, g.target, seg(1), g.now.Add(-time.Hour))
	g.archive(1, 3)
	if st := g.tick(); !st.LastBaseOK || len(st.Gaps) != 0 {
		t.Fatalf("Ausgangslage: %+v", st)
	}
	if v, _, _ := drReadGapFile(drGapPath(g.target)); v.LastWAL != seg(3) {
		t.Fatalf("zuletzt übertragen: %+v", v)
	}
	if err := os.Remove(filepath.Join(g.target, "wal", seg(3)+".gz")); err != nil {
		t.Fatal(err)
	}
	if st := g.tick(); !g.open(st) || st.Gaps[0].FirstWAL != seg(3) {
		t.Fatalf("%+v", st)
	}
}

// Zeitlinie am Einzelserver gewechselt (Wiederherstellung): neue Grundsicherung, damit die Kette wieder geprüft wird.
func TestDRTimelineChangeNeedsBase(t *testing.T) {
	g := newGapAgent(t)
	fakeBase(t, g.target, seg(1), g.now)
	g.tick()
	if g.dr.BaseNeeded {
		t.Fatal("ohne Grund")
	}
	g.pg.WAL = "000000020000000000000005"
	g.tick()
	if !g.dr.BaseNeeded {
		t.Fatal("keine neue Grundsicherung")
	}
}

// ── Zurücksetzen auf eine Version, die das Anhalten nicht kennt ────────────

func TestDRRollbackToOldAgent(t *testing.T) {
	repo := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	git("commit", "-q", "--allow-empty", "-m", "alt")
	oldSHA := git("rev-parse", "HEAD")
	drWriteFile(t, filepath.Join(repo, filepath.FromSlash(drGuardMarker)), "package main")
	git("add", ".")
	git("commit", "-q", "-m", "neu")
	newSHA := git("rev-parse", "HEAD")

	g := newGapAgent(t)
	g.repoDir = repo
	fakeBase(t, g.target, seg(1), g.now.Add(-3*time.Hour))
	fakeHalt(t, g.spool, seg(3), g.now) // hielt an, der Takt hat es noch nicht gesehen
	plain := 0
	g.drPlain = func() error { plain++; return nil }

	runs := 0
	success := false
	var seen func()
	g.updateRun = func([]string) {
		runs++
		if seen != nil {
			seen()
		}
		g.mu.Lock()
		g.status.Running, g.status.Success = false, success
		g.mu.Unlock()
	}
	// nur gebaut oder ein Ziel, das den Schutz kennt: nichts anfassen
	g.runUpdateHook([]string{"--rollback", oldSHA, "--no-restart"})
	g.runUpdateHook([]string{"--rollback", newSHA})
	if plain != 0 || !g.halted() || runs != 2 {
		t.Fatalf("ohne Grund aufgehoben (%d, %d)", plain, runs)
	}

	seen = func() {
		if plain != 1 || g.halted() {
			t.Fatal("alter Agent startet, während noch angehalten ist oder werden kann")
		}
		// was der alte Agent davon liest
		var old struct {
			Config     drConfig          `json:"config"`
			LastBase   time.Time         `json:"last_base"`
			BaseTry    time.Time         `json:"base_try"`
			BaseNeeded bool              `json:"base_needed"`
			Errors     map[string]string `json:"errors"`
		}
		b, err := os.ReadFile(filepath.Join(drStateDir(), "state.json"))
		if err != nil || json.Unmarshal(b, &old) != nil {
			t.Fatal(err)
		}
		if !old.BaseNeeded || !old.BaseTry.IsZero() || old.Errors["base"] == "" || !old.Config.Enabled {
			t.Fatalf("die Lücke meldet dort niemand: %+v", old)
		}
		// Takt und Umschalten richten den Schutz währenddessen nicht wieder ein
		n := g.refreshed
		g.tick()
		if g.refreshed != n {
			t.Fatal("Schutz während des Zurücksetzens wieder eingerichtet")
		}
	}
	g.runUpdateHook([]string{"--rollback", oldSHA})
	if runs != 3 {
		t.Fatal("Zurücksetzen lief nicht")
	}
	// gescheitert: dieser Agent bleibt und richtet den Schutz gleich wieder ein
	n := g.refreshed
	if st := g.tick(); g.refreshed != n+1 || !g.open(st) {
		t.Fatalf("Schutz fehlt nach einem gescheiterten Zurücksetzen: %d %+v", g.refreshed-n, st)
	}
	// ohne Lücke: umstellen, aber nichts melden
	g2 := newGapAgent(t)
	g2.repoDir, g2.drPlain, success, seen = repo, g.drPlain, true, nil
	g2.updateRun = func([]string) { g2.status.Success = true }
	g2.runUpdateHook([]string{"--rollback", oldSHA})
	if plain != 2 || g2.dr.BaseNeeded || g2.drStatus().Error != "" || !g2.drRollingBack() {
		t.Fatalf("ohne Lücke: %d %+v", plain, g2.drStatus())
	}
}

// Das Skript für ältere Agenten legt immer ab, auch bei vollem Datenträger und liegen gebliebenem Vermerk.
func TestDRPlainScriptNeverDrops(t *testing.T) {
	spool := filepath.Join(t.TempDir(), "spool")
	fakeHalt(t, spool, seg(1), time.Now())
	old := drGuardScript
	t.Cleanup(func() { drGuardScript = old })
	drGuardScript = drGuardPlain
	for _, n := range []string{wal1, wal2, wal2 + ".00000028.backup", "00000002.history"} {
		if err := guardRun(t, spool, n, n, 100*gbKB, 10, 50*gbKB); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(filepath.Join(spool, n)); string(b) != n {
			t.Fatalf("%s verworfen", n)
		}
	}
	if strings.Contains(drGuardPlain, "angehalten ab") || !strings.Contains(old, "angehalten ab") {
		t.Fatal("Skripte vertauscht")
	}
}

// ── Normalbetrieb im Zeitraffer ────────────────────────────────────────────

// 12 Tage, Takt alle 20 Minuten, nachts Grundsicherung und Aufräumen (7 Tage):
// Die Karte bleibt grün, nichts hält an, keine Lücke. Einmal mit einer echten
// Lücke am zweiten und einem Wechsel der Zeitlinie am fünften Tag.
func TestDRNormalOperation(t *testing.T) {
	for _, withGap := range []bool{false, true} {
		g := newGapAgent(t)
		rnd := rand.New(rand.NewSource(7))
		g.now = time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local)
		start := g.now
		g.dr.LastBase = time.Time{}
		tli, n := uint32(1), uint64(250) // mit Übertrag bei 256
		name := func(i uint64) string { return drWALSegName(tli, i, 0) }
		write := func(at time.Time) {
			p := filepath.Join(g.spool, name(n))
			drWriteFile(t, p, name(n))
			_ = os.Chtimes(p, at, at)
			n++
		}
		bases, green := 0, 0
		base := func() {
			fakeBase(t, g.target, name(n), g.now)
			write(g.now)
			g.dr.LastBase, g.dr.BaseNeeded = g.now, false
			bases++
			if err := g.drPrune(g.target, 7, g.now); err != nil {
				t.Fatal(err)
			}
		}
		quietUntil := start.Add(time.Hour)
		for i := range 12 * 72 {
			for range rnd.Intn(4) {
				write(g.now)
			}
			if withGap && i == 2*72 {
				fakeHalt(t, g.spool, name(n), g.now)
				n += 3
				quietUntil = g.now.Add(90 * time.Minute)
			}
			if withGap && i == 5*72+10 {
				tli = 2
				quietUntil = g.now.Add(90 * time.Minute)
			}
			g.pg.WAL = name(n)
			g.now = g.now.Add(20*time.Minute + time.Duration(rnd.Intn(4000)-2000)*time.Millisecond)
			g.drTick(context.Background(), g.now)
			st := g.drStatus()
			if g.now.After(quietUntil) {
				if !st.LastBaseOK || st.Halted || st.Error != "" || drOpenGaps(st.Gaps) || (!withGap && len(st.Gaps) > 0) {
					t.Fatalf("Lücke=%v, Tag %.1f nicht grün: %+v", withGap, g.now.Sub(start).Hours()/24, st)
				}
				green++
			}
			if g.dr.BaseNeeded || drBaseDue(g.dr.LastBase, 2, g.now) {
				base()
			}
		}
		want := 12 // die erste sofort, dann jede Nacht außer der ersten, die schon eine hat
		if withGap {
			want += 2 // nach der Lücke und nach dem Wechsel
		}
		if bases < want || bases > want+1 || green < 830 {
			t.Errorf("Lücke=%v: %d Grundsicherungen (erwartet %d), %d grüne Takte", withGap, bases, want, green)
		}
		if gaps := g.drStatus().Gaps; len(gaps) != 0 {
			t.Errorf("Lücke=%v: erledigte Lücken bleiben: %+v", withGap, gaps)
		}
	}
}

// Eine fremde Lückendatei wird nur in der gelesenen Fassung übernommen.
func TestDRTakeGapFileOnlyAsRead(t *testing.T) {
	dir := t.TempDir()
	p, to := filepath.Join(dir, "luecken-b.json"), filepath.Join(dir, "luecken-b.json.uebernommen")
	drWriteFile(t, p, "neu")
	if err := drTakeGapFile(p, to, []byte("alt")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "neu" {
		t.Fatal("neuere Fassung ausgeblendet")
	}
	// Besitzer schreibt genau vor dem Umbenennen: Die neue Fassung kommt zurück
	old := drDirSync
	t.Cleanup(func() { drDirSync = old })
	drWriteFile(t, p, "alt")
	drDirSync = func(*os.File) error {
		if b, _ := os.ReadFile(to); string(b) == "alt" {
			drWriteFile(t, to, "neu")
		}
		return nil
	}
	if err := drTakeGapFile(p, to, []byte("alt")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "neu" {
		t.Fatal("neuere Fassung nicht zurückgeholt")
	}
	drDirSync = old
	if err := drTakeGapFile(p, to, []byte("neu")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("nicht übernommen")
	}
}

// Ordner nicht dauerhaft geschrieben: Die Quelle bleibt. „Nicht unterstützt“ ist kein Fehler.
func TestDRDirSyncError(t *testing.T) {
	old := drDirSync
	t.Cleanup(func() { drDirSync = old })
	wal := t.TempDir()
	spool := t.TempDir()
	drWriteFile(t, filepath.Join(spool, seg(1)), "eins")
	drDirSync = func(*os.File) error { return syscall.EIO }
	for range 2 { // auch wenn die Datei am Ziel schon liegt
		if n, _, err := drShipWAL(spool, wal); err == nil || n != 0 || !errors.Is(err, syscall.EIO) {
			t.Fatalf("%d %v", n, err)
		}
		if _, err := os.Stat(filepath.Join(spool, seg(1))); err != nil {
			t.Fatal("Quelle gelöscht")
		}
	}
	for _, e := range []error{syscall.EINVAL, syscall.ENOSYS, errors.ErrUnsupported} {
		drDirSync = func(*os.File) error { return &os.PathError{Op: "sync", Path: wal, Err: e} }
		if err := drSyncDir(wal); err != nil {
			t.Errorf("%v: %v", e, err)
		}
	}
	if n, _, err := drShipWAL(spool, wal); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
}
