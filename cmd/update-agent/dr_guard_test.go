package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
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
	if usedKB < 0 { // echtes du
		_ = os.Remove(filepath.Join(dir, "du"))
		fakes = fakes[:1]
	}
	if runtime.GOOS == "windows" { // sync kann unter Git Bash keine einzelne Datei
		drWriteFile(t, filepath.Join(dir, "sync"), "#!/bin/sh\nexit 0\n")
		fakes = append(fakes, "sync")
		drWriteFile(t, filepath.Join(dir, "flock"), "#!/bin/sh\nexit 0\n")
		fakes = append(fakes, "flock")
	}
	for _, n := range fakes {
		if err := os.Chmod(filepath.Join(dir, n), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	src := filepath.Join(dir, "quelle")
	drWriteFile(t, src, content)
	if err := os.Chtimes(src, guardSrcTime, guardSrcTime); err != nil {
		t.Fatal(err)
	}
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

var guardSrcTime = time.Date(2026, 12, 20, 3, 4, 5, 0, time.UTC) // letzter Schreibzugriff in pg_wal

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
		{"Notgrenze mit Rückstau", 100 * gbKB, gbKB - 1, gbKB / 4, true},
		{"unter 1 GB, aber kein Rückstau: Anhalten brächte nichts", 100 * gbKB, gbKB - 1, gbKB/4 - 1, false},
		{"harte Grenze auch ohne Rückstau", 100 * gbKB, gbKB/2 - 1, 4, true},
		{"nach dem Weiterlaufen: 1,5 GB frei, nichts gestaut", 100 * gbKB, gbKB * 3 / 2, 4, false},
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
		if want := c.free < drFloorHard>>10 || (c.used >= drFloorSpool>>10 && c.free < drFloor>>10) || (c.used >= drSpoolMin>>10 && c.free < drReserve(c.total<<10)>>10); want != c.halt {
			t.Errorf("%s: drReserve rechnet anders als das Skript", c.name)
		}
	}
}

func TestDRGuardHaltKeepsRunning(t *testing.T) {
	spool := filepath.Join(t.TempDir(), "spool")
	low := func(wal, content string) error { return guardRun(t, spool, wal, content, 100*gbKB, gbKB/4, 0) }
	if err := low(wal1, "eins"); err != nil {
		t.Fatal(err)
	}
	h, ok, err := drReadHalt(spool)
	if err != nil || !ok || h.WAL != wal1 || h.Free != 256<<20 || time.Since(h.At) > time.Minute {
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
	// k2/Codex: nicht ablegbar heißt nicht erledigt, auch wenn angehalten ist
	drWriteFile(t, filepath.Join(spool, "00000003.history"), "fremder Inhalt")
	if err := low("00000003.history", "h"); err == nil {
		t.Fatal("History-Datei als erledigt gemeldet, obwohl sie nicht liegt")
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
	if fi, err := os.Stat(filepath.Join(spool, wal2)); err != nil || !fi.ModTime().Equal(guardSrcTime) {
		t.Fatalf("Zeit des Inhalts verloren: %v", fi.ModTime())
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
	root, err := drOpenSpool(spool)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if _, _, err := drOpenPlain(root, wal1); err == nil {
		t.Fatal("fremde Datei über eine Verknüpfung geöffnet")
	}
	// der Ordner selbst als Verknüpfung
	link := filepath.Join(t.TempDir(), "spool")
	if err := os.Symlink(spool, link); err != nil {
		t.Fatal(err)
	}
	if _, _, err := drReadHalt(link); err == nil {
		t.Fatal("Vermerk über einen verknüpften Zwischenspeicher gelesen")
	}
	if _, err := drSpoolFiles(link); err == nil {
		t.Fatal("verknüpfter Zwischenspeicher aufgelistet")
	}
	if err := drClearHalt(link); err == nil {
		t.Fatal("im verknüpften Zwischenspeicher gelöscht")
	}
}

// Codex: .backup und .partial lösen kein Anhalten aus.
func TestDRGuardSideFilesNoGap(t *testing.T) {
	for _, n := range []string{wal1 + ".00000028.backup", wal1 + ".partial"} {
		spool := filepath.Join(t.TempDir(), "spool")
		if err := guardRun(t, spool, n, "x", 100*gbKB, gbKB/4, 0); err != nil {
			t.Fatalf("%s blockiert die Archivierung: %v", n, err)
		}
		if _, ok, _ := drReadHalt(spool); ok {
			t.Errorf("%s: angehalten ohne fehlendes Segment", n)
		}
		if err := guardRun(t, spool, n, "x", 100*gbKB, 90*gbKB, 0); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(spool, n)); err != nil {
			t.Errorf("%s bei genug Platz nicht abgelegt", n)
		}
	}
}

// W2: Beiseitegelegte Dateien sind kein Rückstau. Mit dem echten du.
func TestDRGuardIgnoresQuarantine(t *testing.T) {
	spool := filepath.Join(t.TempDir(), "spool")
	drWriteFile(t, filepath.Join(spool, "quarantaene", wal1), strings.Repeat("x", 6<<20))
	drWriteFile(t, filepath.Join(spool, wal1), strings.Repeat("x", 2<<20))
	// unter der harten Grenze hält das Skript an und vermerkt, was es gezählt hat
	if err := guardRun(t, spool, wal2, "zwei", 100*gbKB, gbKB/4, -1); err != nil {
		t.Fatal(err)
	}
	h, ok, err := drReadHalt(spool)
	if err != nil || !ok || h.Spool < 2<<20 || h.Spool > 3<<20 {
		t.Fatalf("gezählt %d Bytes, erwartet 2 MB: %v %v", h.Spool, ok, err)
	}
}

// Die Quarantäne verschwindet nach der Aufbewahrungsfrist, sonst nichts.
func TestDRPruneQuarantine(t *testing.T) {
	a, _, spool := gateAgent(t)
	q := filepath.Join(spool, "quarantaene")
	drWriteFile(t, filepath.Join(q, wal1), "x")
	drWriteFile(t, filepath.Join(q, "fremd.txt"), "x")
	drWriteFile(t, filepath.Join(spool, wal2), "x")
	exists := func(p string) bool { _, err := os.Stat(p); return err == nil }
	now := time.Now()
	a.drPruneQuarantine(3, now.Add(13*24*time.Hour))
	if !exists(filepath.Join(q, wal1)) {
		t.Fatal("vor der Mindestfrist gelöscht")
	}
	a.drPruneQuarantine(20, now.Add(19*24*time.Hour))
	if !exists(filepath.Join(q, wal1)) {
		t.Fatal("vor der eingestellten Frist gelöscht")
	}
	a.drPruneQuarantine(14, now.Add(15*24*time.Hour))
	if exists(filepath.Join(q, wal1)) || !exists(filepath.Join(q, "fremd.txt")) || !exists(filepath.Join(spool, wal2)) {
		t.Fatal("falsche Dateien gelöscht")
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
	b, _ := json.Marshal(drBaseInfo{Created: at, Finished: at, StartWAL: wal, PGVersionNum: 180000})
	drWriteFile(t, filepath.Join(target, "base", at.UTC().Format("20060102T150405Z"), "info.json"), string(b))
}
