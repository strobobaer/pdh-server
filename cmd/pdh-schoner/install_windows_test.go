//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"pdh/internal/schoner"
)

// shortName liefert den 8.3-Kurznamen eines vorhandenen Pfads; erzeugt das Laufwerk keine Kurznamen, wird der Test
// übersprungen.
func shortName(t *testing.T, p string) string {
	t.Helper()
	src, err := windows.UTF16PtrFromString(p)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetShortPathName(src, &buf[0], uint32(len(buf)))
	if err != nil || n == 0 || int(n) >= len(buf) {
		t.Skipf("kein Kurzname für %s: %v", p, err)
	}
	s := windows.UTF16ToString(buf[:n])
	if strings.EqualFold(s, p) {
		t.Skipf("Laufwerk erzeugt keine 8.3-Kurznamen (%s) – echte Probe nicht möglich", p)
	}
	return s
}

// I1 am echten Dateisystem: longPath löst Kurznamen auf; Plan und Benutzerordner gelten in der Langform.
func TestPlanInstallRealShortNames(t *testing.T) {
	base := t.TempDir()
	sysDir := filepath.Join(base, "Programme der IT mit langem Namen")
	it := filepath.Join(sysDir, "PDH", schoner.FileName)
	writeFile(t, it, "IT")
	shortIT := shortName(t, it)
	got, err := longPath(shortIT)
	if err != nil || normWin(got) != normWin(it) {
		t.Fatalf("longPath(%q) = %q, %v; erwartet %q", shortIT, got, err, it)
	}

	la := fakeLocal(t)
	// IT-Installation, gestartet über den Kurzpfad
	if p := planWith(shortIT, la, []string{sysDir}, longPath); !p.ITInstall || p.CopySelf {
		t.Errorf("Kurzpfad in der IT-Installation: %+v", p)
	}
	// Systemordner nur in Kurzform bekannt
	if p := planWith(it, la, []string{shortName(t, sysDir)}, longPath); !p.ITInstall {
		t.Errorf("Systemordner in Kurzform: %+v", p)
	}
	// Datei liegt schon am Ziel, Start über den Kurzpfad: nichts abzulegen
	target := ownTarget(la)
	writeFile(t, target, "EIGEN")
	shortTarget := shortName(t, target)
	if p := planWith(shortTarget, la, []string{sysDir}, longPath); p.CopySelf || p.ITInstall || normWin(p.Target) != normWin(target) {
		t.Errorf("Ziel über Kurzpfad: %+v", p)
	}
	// Benutzerordner in Kurzform innerhalb eines Systemordners: kein Ziel
	inSys := filepath.Join(sysDir, "Benutzerordner mit langem Namen")
	if err := os.MkdirAll(inSys, 0o700); err != nil {
		t.Fatal(err)
	}
	dl := filepath.Join(base, schoner.FileName)
	writeFile(t, dl, "DL")
	if p := planWith(dl, shortName(t, inSys), []string{sysDir}, longPath); p.Target != "" || p.CopySelf {
		t.Errorf("Benutzerordner kurz im Systemordner: %+v", p)
	}
	if _, ok := allowedRoot(shortName(t, inSys), []string{sysDir}, longPath); ok {
		t.Error("allowedRoot nahm den Kurzpfad im Systemordner an")
	}
	// nicht vorhanden: nicht auflösbar, verschließend
	if _, err := longPath(filepath.Join(base, "gibt-es-nicht.scr")); err == nil {
		t.Error("longPath ohne Fehler für eine fehlende Datei")
	}
	if p := planWith(filepath.Join(base, "gibt-es-nicht.scr"), la, nil, longPath); !p.ITInstall || p.Target != "" {
		t.Errorf("fehlende laufende Datei: %+v", p)
	}
}
