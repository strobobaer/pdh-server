//go:build linux

package main

import (
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Codex: Solange ein Archivaufruf läuft, hebt der Agent das Anhalten nicht auf –
// sonst meldete der Aufruf danach noch „erledigt“, ohne abgelegt zu haben.
func TestDRClearHaltWaitsForScript(t *testing.T) {
	old := drLockWait
	t.Cleanup(func() { drLockWait = old })
	drLockWait = 300 * time.Millisecond
	spool := t.TempDir()
	fakeHalt(t, spool, seg(3), time.Now())
	// dieselben Zeilen wie im Skript
	lines := []string{`exec 9<"$spool" || exit 1`, `flock -w 60 9 || exit 1`}
	for _, l := range lines {
		if !strings.Contains(drGuardScript, l) {
			t.Fatalf("Skript ohne %q", l)
		}
	}
	cmd := exec.Command("sh", "-c", "spool=$1; "+strings.Join(lines, "; ")+"; echo da; sleep 1", "t", spool)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err := out.Read(make([]byte, 3)); err != nil {
		t.Skip("flock fehlt")
	}
	if err := drClearHalt(spool); err == nil {
		t.Fatal("aufgehoben, während ein Archivaufruf läuft")
	}
	if _, ok, _ := drReadHalt(spool); !ok {
		t.Fatal("Vermerk weg")
	}
	_ = cmd.Wait()
	if err := drClearHalt(spool); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := drReadHalt(spool); ok {
		t.Fatal("Vermerk bleibt")
	}
}
