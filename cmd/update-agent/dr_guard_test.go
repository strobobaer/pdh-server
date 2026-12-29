package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"pdh"
)

// guardRun führt das Skript hinter archive_command mit nachgestelltem
// Datenträger aus (df und du als kleine Ersatzprogramme).
func guardRun(t *testing.T, spool, wal, content string, totalKB, freeKB, usedKB int64) error {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash fehlt")
	}
	dir := t.TempDir()
	drWriteFile(t, filepath.Join(dir, "df"), fmt.Sprintf("#!/bin/sh\necho Filesystem 1024-blocks Used Available Capacity Mounted\necho /dev/x %d 1 %d 1%% /\n", totalKB, freeKB))
	drWriteFile(t, filepath.Join(dir, "du"), fmt.Sprintf("#!/bin/sh\necho \"%d\tx\"\n", usedKB))
	fakes := []string{"df", "du"}
	if runtime.GOOS == "windows" { // sync kann unter Git Bash keine einzelne Datei
		drWriteFile(t, filepath.Join(dir, "sync"), "#!/bin/sh\nexit 0\n")
		fakes = append(fakes, "sync")
	}
	for _, n := range fakes {
		if err := os.Chmod(filepath.Join(dir, n), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	src := filepath.Join(dir, "quelle")
	drWriteFile(t, src, content)
	script := strings.ReplaceAll(drGuardScript, drSpool, filepath.ToSlash(spool))
	cmd := exec.Command(bash, "-c", `PATH="$(cd "$1" && pwd):$PATH"; export PATH; sh -c "$2" wal "$3" "$4"`, "t",
		filepath.ToSlash(dir), script, filepath.ToSlash(src), wal)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Logf("%s: %v %s", wal, err, out)
	}
	return err
}

const gbKB = int64(1) << 20

func TestDRGuardScript(t *testing.T) {
	halted := func(spool string) bool { _, ok, _ := drReadHalt(spool); return ok }
	cases := []struct {
		name              string
		total, free, used int64
		halt              bool
	}{
		{"viel Platz", 100 * gbKB, 50 * gbKB, 20 * gbKB, false},
		{"knapp, aber kaum etwas im Zwischenspeicher", 100 * gbKB, 9 * gbKB, gbKB - 1, false},
		{"unter der Reserve", 100 * gbKB, 10*gbKB - 1, gbKB, true},
		{"genau die Reserve", 100 * gbKB, 10 * gbKB, gbKB, false},
		{"kleiner Datenträger: 5 GB", 20 * gbKB, 5*gbKB - 1, gbKB, true},
		{"großer Datenträger: 50 GB", 4000 * gbKB, 50 * gbKB, 30 * gbKB, false},
		{"Notgrenze ohne Zwischenspeicher", 100 * gbKB, gbKB - 1, 4, true},
	}
	for _, c := range cases {
		spool := filepath.Join(t.TempDir(), "spool")
		if err := guardRun(t, spool, wal1, "eins", c.total, c.free, c.used); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if halted(spool) != c.halt {
			t.Errorf("%s: angehalten=%v", c.name, !c.halt)
		}
		if _, err := os.Stat(filepath.Join(spool, wal1)); (err == nil) == c.halt {
			t.Errorf("%s: Datei im Zwischenspeicher: %v", c.name, err)
		}
		// dieselbe Rechnung wie im Agenten
		if want := c.free < drFloor>>10 || (c.used >= drSpoolMin>>10 && c.free < drReserve(c.total<<10)>>10); want != c.halt {
			t.Errorf("%s: drReserve rechnet anders als das Skript", c.name)
		}
	}
}

func TestDRGuardHaltKeepsRunning(t *testing.T) {
	spool := filepath.Join(t.TempDir(), "spool")
	low := func(wal, content string) error { return guardRun(t, spool, wal, content, 100*gbKB, gbKB/2, 0) }
	if err := low(wal1, "eins"); err != nil {
		t.Fatal(err)
	}
	h, ok, err := drReadHalt(spool)
	if err != nil || !ok || h.WAL != wal1 || h.Free != 512<<20 || time.Since(h.At) > time.Minute {
		t.Fatalf("Vermerk: %+v %v %v", h, ok, err)
	}
	if err := guardRun(t, spool, wal2, "zwei", 100*gbKB, 90*gbKB, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(spool, wal2)); err == nil {
		t.Fatal("nach dem Anhalten wieder abgelegt, ohne dass der Agent es freigab – Loch mitten in der Aufzeichnung")
	}
	if err := low("00000002.history", "h"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(spool, "00000002.history")); err != nil {
		t.Fatal("History-Datei fehlt")
	}
	if h2, _, _ := drReadHalt(spool); h2.WAL != wal1 {
		t.Fatalf("Beginn der Lücke überschrieben: %s", h2.WAL)
	}
	if err := drClearHalt(spool); err != nil {
		t.Fatal(err)
	}
	if err := guardRun(t, spool, wal2, "zwei", 100*gbKB, 90*gbKB, 0); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(spool, wal2)); string(b) != "zwei" {
		t.Fatal("läuft nach der Freigabe nicht weiter")
	}
	// zweimal dieselbe Datei (Abbruch): gleicher Inhalt ist erledigt, anderer ein Fehler
	if err := guardRun(t, spool, wal2, "zwei", 100*gbKB, 90*gbKB, 0); err != nil {
		t.Fatal("gleiche Datei abgelehnt")
	}
	if err := guardRun(t, spool, wal2, "fremd", 100*gbKB, 90*gbKB, 0); err == nil {
		t.Fatal("anderer Inhalt als erledigt gemeldet")
	}
}

// Ohne dauerhaften Vermerk wird nichts verworfen.
func TestDRGuardNoSilentDrop(t *testing.T) {
	spool := t.TempDir()
	drWriteFile(t, filepath.Join(spool, "luecke"), "keine Ablage möglich")
	if err := guardRun(t, spool, wal1, "eins", 100*gbKB, 0, 0); err == nil {
		t.Fatal("ohne Vermerk als erledigt gemeldet")
	}
}

func TestDRHaltMarkerStrict(t *testing.T) {
	spool := t.TempDir()
	if _, ok, err := drReadHalt(spool); ok || err != nil {
		t.Fatalf("ohne Vermerk: %v %v", ok, err)
	}
	drWriteFile(t, filepath.Join(spool, "luecke", "angehalten"), "wal=../../etc/passwd\nzeit=x\nfrei_kb=-5\n")
	h, ok, err := drReadHalt(spool)
	if err != nil || !ok || h.WAL != "" || h.Free != 0 {
		t.Fatalf("%+v %v %v", h, ok, err)
	}
	outside := filepath.Join(t.TempDir(), "fremd")
	drWriteFile(t, outside, "geheim")
	_ = os.Remove(filepath.Join(spool, "luecke", "angehalten"))
	if err := os.Symlink(outside, filepath.Join(spool, "luecke", "angehalten")); err != nil {
		t.Skip("keine Verknüpfungen möglich")
	}
	if _, ok, err := drReadHalt(spool); ok || err == nil {
		t.Fatal("Verknüpfung als Vermerk gelesen")
	}
	if err := os.Symlink(outside, filepath.Join(spool, wal1)); err != nil {
		t.Fatal(err)
	}
	if _, err := drOpenPlain(filepath.Join(spool, wal1)); err == nil {
		t.Fatal("fremde Datei über eine Verknüpfung geöffnet")
	}
}

// Nur WAL-Dateien verlassen den Zwischenspeicher.
func TestDRSpoolOnlyWAL(t *testing.T) {
	spool, wal := t.TempDir(), t.TempDir()
	drWriteFile(t, filepath.Join(spool, "server.key"), "geheim")
	drWriteFile(t, filepath.Join(spool, wal1), "eins")
	if n, _, err := drShipWAL(spool, wal); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	if _, err := os.Stat(filepath.Join(spool, "server.key")); err != nil {
		t.Fatal("fremde Datei gelöscht")
	}
}

func fakeHalt(t *testing.T, spool, wal string, at time.Time) {
	t.Helper()
	drWriteFile(t, filepath.Join(spool, "luecke", "angehalten"), fmt.Sprintf("wal=%s\nzeit=%d\nfrei_kb=%d\nspool_kb=1\n", wal, at.Unix(), 4*gbKB))
}

func fakeBase(t *testing.T, target, wal string, at time.Time) {
	t.Helper()
	b, _ := json.Marshal(drBaseInfo{Created: at, StartWAL: wal, PGVersionNum: 180000})
	drWriteFile(t, filepath.Join(target, "base", at.UTC().Format("20060102T150405Z"), "info.json"), string(b))
}

// Vom Anhalten bis zur neuen Grundsicherung: erst sie macht den Stand wieder gut.
func TestDRHaltLifecycle(t *testing.T) {
	a, target, spool := gateAgent(t)
	ctx := context.Background()
	t.Setenv("PDH_HA_ETC", t.TempDir()) // Einzelserver
	a.dr.Config.WALMaxMinutes = 5
	a.dr.Config.Enabled = true
	a.dr.Archiving = true
	now := time.Now().UTC().Truncate(time.Second)
	a.dr.LastBase, a.dr.LastFileSync = now, now
	a.dr.Running = "test" // keine echten Läufe
	fakeBase(t, target, wal1, now.Add(-3*time.Hour))
	drWriteFile(t, filepath.Join(spool, wal2), "zwei")
	saved := now.Add(-2 * time.Hour)
	if err := os.Chtimes(filepath.Join(spool, wal2), saved, saved); err != nil {
		t.Fatal(err)
	}
	fakeHalt(t, spool, wal3, now.Add(-time.Hour))

	// Laufwerk weg
	a.dr.Config.Target = filepath.ToSlash(target) + "/fehlt/a/b"
	a.drTick(ctx, now)
	st := a.drStatus()
	if !st.Halted || st.LastBaseOK || !strings.Contains(st.Error, "Archivierung angehalten seit") || len(st.Gaps) != 1 {
		t.Fatalf("angehalten: %+v", st)
	}
	if g := st.Gaps[0]; g.FirstWAL != wal3 || !g.SavedUntil.Equal(saved) {
		t.Fatalf("Lücke: %+v", g)
	}
	if _, ok, _ := drReadHalt(spool); !ok {
		t.Fatal("Vermerk ohne Laufwerk entfernt")
	}

	// Laufwerk da, aber der Datenträger ist noch voll
	oldDisk := drDisk
	t.Cleanup(func() { drDisk = oldDisk })
	drDisk = func(string) (int64, int64, bool) { return drFloor, 100 << 30, true }
	a.dr.Config.Target = filepath.ToSlash(target)
	a.drTick(ctx, now)
	if st := a.drStatus(); !st.Halted || !strings.Contains(st.Error, "sind nur 1,0 GB frei") {
		t.Fatalf("voller Datenträger: %+v", st)
	}
	if _, err := os.Stat(filepath.Join(target, "wal", wal2+".gz")); err != nil {
		t.Fatal("abgelegte Dateien nicht übertragen")
	}

	drDisk = func(string) (int64, int64, bool) { return 80 << 30, 100 << 30, true }
	resumed := now.Add(time.Minute)
	a.drTick(ctx, resumed)
	st = a.drStatus()
	if st.Halted || st.LastBaseOK || strings.Contains(st.Error, "angehalten") || !a.dr.BaseNeeded || !a.dr.BaseTry.IsZero() {
		t.Fatalf("weitergelaufen: %+v needed=%v", st, a.dr.BaseNeeded)
	}
	if _, ok, _ := drReadHalt(spool); ok {
		t.Fatal("Vermerk bleibt")
	}
	gaps, err := drReadGaps(filepath.Join(target, drGapFile))
	if err != nil || len(gaps) != 1 || !gaps[0].ClosedAt.IsZero() || !gaps[0].ResumedAt.Equal(resumed) {
		t.Fatalf("luecken.json: %+v %v", gaps, err)
	}

	// eine vor dem Weiterlaufen begonnene Grundsicherung schließt nichts
	fakeBase(t, target, wal3, resumed.Add(-time.Second))
	a.drTick(ctx, resumed.Add(time.Minute))
	if a.drStatus().LastBaseOK {
		t.Fatal("zu frühe Grundsicherung schließt die Lücke")
	}
	closed := resumed.Add(2 * time.Minute)
	fakeBase(t, target, "000000010000000000000009", closed)
	a.drTick(ctx, resumed.Add(3*time.Minute))
	st = a.drStatus()
	if !st.LastBaseOK || len(st.Gaps) != 1 || !st.Gaps[0].ClosedAt.Equal(closed) {
		t.Fatalf("geschlossen: %+v", st)
	}
	// ältere Grundsicherungen entfernt: Lücke ist Geschichte
	for _, at := range []time.Time{now.Add(-3 * time.Hour)} {
		_ = os.RemoveAll(filepath.Join(target, "base", at.Format("20060102T150405Z")))
	}
	a.drTick(ctx, resumed.Add(4*time.Minute))
	if n := len(a.drStatus().Gaps); n != 0 {
		t.Fatalf("erledigte Lücke bleibt: %d", n)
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
	if g := a.drStatus().Gaps; len(g) != 1 || g[0].ResumedAt.IsZero() {
		t.Fatalf("Lücke fehlt: %+v", g)
	}
}

// Der aktive Server übernimmt die Lücke des anderen und verlangt die Grundsicherung.
func TestDRGapFromOtherNode(t *testing.T) {
	a, target, _ := gateAgent(t)
	a.dr.Config.Enabled = true
	now := time.Now().UTC().Truncate(time.Second)
	fakeBase(t, target, wal1, now.Add(-5*time.Hour))
	if err := drWriteGaps(filepath.Join(target, drGapFile), []drGap{{ID: "x", Host: "anderer", Reason: "voll", SavedUntil: now.Add(-3 * time.Hour), HaltedAt: now.Add(-3 * time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	a.drSyncGaps(target, 1, true, now)
	if st := a.drStatus(); len(st.Gaps) != 1 || st.Halted || st.LastBaseOK || !a.dr.BaseNeeded {
		t.Fatalf("%+v", st)
	}
	fakeBase(t, target, "000000020000000000000009", now.Add(time.Minute)) // verworfene Zeitlinie
	a.drSyncGaps(target, 1, true, now.Add(2*time.Minute))
	if !a.drStatus().Gaps[0].ClosedAt.IsZero() {
		t.Fatal("verworfene Zeitlinie schließt die Lücke")
	}
	a.drSyncGaps(target, 2, true, now.Add(2*time.Minute))
	if a.drStatus().Gaps[0].ClosedAt.IsZero() {
		t.Fatal("Lücke bleibt offen")
	}
}

// Aus- und Einschalten unterbricht die Aufzeichnung ebenso.
func TestDRSwitchLeavesGap(t *testing.T) {
	a, _, spool := gateAgent(t)
	t.Setenv("PDH_MOUNT_ROOT", "/mnt/pdh")
	a.mode = "systemd"
	a.dr.Config.Enabled = true
	a.dr.LastBase = time.Now().Add(-time.Hour)
	fakeHalt(t, spool, wal3, time.Now())
	post := func(enabled bool, fail bool) string {
		a.drApply = func(_ context.Context, c drConfig) (bool, error) {
			if len(a.dr.Gaps) == 0 {
				t.Error("umgeschaltet, bevor die Lücke vermerkt war")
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
		return rec.Body.String()
	}
	if out := post(false, true); !strings.Contains(out, "geht nicht") || len(a.dr.Gaps) != 0 {
		t.Fatalf("Fehler lässt Lücke zurück: %s %v", out, a.dr.Gaps)
	}
	post(false, false)
	st := a.drStatus()
	if st.Config.Enabled || len(st.Gaps) != 1 || st.Gaps[0].Reason != "aus" || st.LastBaseOK {
		t.Fatalf("ausgeschaltet: %+v", st)
	}
	post(true, false)
	a.mode = "docker"
	_ = drClearHalt(spool) // der Handler sucht unter /proc/1/root
	now := time.Now()
	a.drNoteHalt(now)
	if g := a.drStatus().Gaps; len(g) != 1 || g[0].ResumedAt.IsZero() || g[0].ClosedAt.After(time.Time{}) {
		t.Fatalf("eingeschaltet: %+v", g)
	}
}

// pdh-restore.sh: ein Zeitpunkt in der Lücke wird abgelehnt.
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
	dir := t.TempDir()
	day := func(h int) time.Time { return time.Date(2026, 12, 20, h, 0, 0, 0, time.Local) }
	fakeBase(t, dir, wal1, day(2))
	fakeBase(t, dir, wal3, day(12))
	pick := func(tm, base string) string {
		cmd := exec.Command(py, "-X", "utf8", "-c", s, filepath.Join(dir, "base"), tm, base)
		out, _ := cmd.CombinedOutput()
		return string(out)
	}
	b2, b12 := day(2).UTC().Format("20060102T150405Z"), day(12).UTC().Format("20060102T150405Z")
	gap := drGap{ID: "x", Reason: "voll", SavedUntil: day(6), HaltedAt: day(7), ResumedAt: day(11), ClosedAt: day(12)}
	write := func(g drGap) {
		if err := drWriteGaps(filepath.Join(dir, drGapFile), []drGap{g}); err != nil {
			t.Fatal(err)
		}
	}
	write(gap)
	for _, c := range []struct{ tm, base, want string }{
		{"2026-12-20 05:00:00", "", "OK " + b2},
		{"2026-12-20 08:00:00", "", "ERR In dieser Zeit fehlt die Aufzeichnung (2026-12-20 06:00:00 bis 2026-12-20 12:00:00). Letzter Stand davor: --base " + b2 + " ohne --time."},
		{"2026-12-20 13:00:00", "", "OK " + b12},
		{"2026-12-20 13:00:00", b2, "ERR In dieser Zeit"},
		{"", "", "OK " + b12},
		{"", b2, "! Lücke in der Aufzeichnung"},
	} {
		if out := pick(c.tm, c.base); !strings.HasPrefix(out, c.want) {
			t.Errorf("--time %q --base %q: %s", c.tm, c.base, out)
		}
	}
	gap.ClosedAt = time.Time{}
	write(gap)
	if out := pick("2026-12-20 13:00:00", ""); !strings.HasPrefix(out, "ERR In dieser Zeit") {
		t.Errorf("offene Lücke: %s", out)
	}
	if out := pick("", ""); !strings.Contains(out, "! Lücke") || !strings.Contains(out, "OK "+b12) {
		t.Errorf("offene Lücke, neuester Stand: %s", out)
	}
}
