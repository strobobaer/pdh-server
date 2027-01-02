//go:build linux

package main

import (
	"errors"
	"os/exec"
	"path/filepath"
	"testing"
)

// Dieselbe Sperre wie in den Installationsskripten (flock auf die Datei).
func TestLockInstallAgainstFlock(t *testing.T) {
	old := installLockFile
	t.Cleanup(func() { installLockFile = old })
	installLockFile = filepath.Join(t.TempDir(), "sperre")
	cmd := exec.Command("bash", "-c", `exec 9>"$1" && flock -n 9 && echo da && sleep 1`, "t", installLockFile)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Skip("bash fehlt")
	}
	if _, err := out.Read(make([]byte, 3)); err != nil {
		t.Skip("flock fehlt")
	}
	if _, err := lockInstallOS(); !errors.Is(err, errUpdateBusy) {
		t.Fatalf("Installation läuft: %v", err)
	}
	_ = cmd.Wait()
	unlock, err := lockInstallOS()
	if err != nil {
		t.Fatal(err)
	}
	if exec.Command("flock", "-n", installLockFile, "true").Run() == nil {
		t.Fatal("Skript kommt trotz Sperre hinein")
	}
	unlock()
	if err := exec.Command("flock", "-n", installLockFile, "true").Run(); err != nil {
		t.Fatalf("nicht freigegeben: %v", err)
	}
}
