package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"pdh/internal/schoner"
)

func TestPlanInstall(t *testing.T) {
	const (
		la = `C:\Users\Anna\AppData\Local`
		pf = `C:\Program Files`
		sr = `C:\Windows`
	)
	target := la + `\Programs\PDH\` + schoner.FileName
	cases := []struct {
		name, exe, la, pf, sr string
		copySelf, it          bool
		target                string
	}{
		{"aus Downloads", `C:\Users\Anna\Downloads\pdh-bildschirmschoner.scr`, la, pf, sr, true, false, target},
		{"umbenannt aus Downloads", `C:\Users\Anna\Downloads\pdh-bildschirmschoner (1).scr`, la, pf, sr, true, false, target},
		{"aus dem Ziel selbst", target, la, pf, sr, false, false, target},
		{"Ziel in anderer Schreibweise", `\\?\c:\users\anna\appdata\local\PROGRAMS\pdh\PDH-BILDSCHIRMSCHONER.SCR`, la, pf, sr, false, false, target},
		{"Ziel mit / und ..", `c:/Users/Anna/AppData/Local/Programs/PDH/../PDH/pdh-bildschirmschoner.scr`, la, pf, sr, false, false, target},
		{"Ziel, Benutzerordner mit \\\\?\\ und Schrägstrich", target, `\\?\C:\Users\Anna\AppData\Local\`, pf, sr, false, false, target},
		{"von der IT in Program Files", `C:\Program Files\PDH\pdh-bildschirmschoner.scr`, la, pf, sr, false, true, target},
		{"Program Files in anderer Schreibweise", `\\?\c:\PROGRAM FILES\pdh\pdh-bildschirmschoner.scr`, la, `c:/program files/`, sr, false, true, target},
		{"aus System32", `C:\WINDOWS\System32\pdh-bildschirmschoner.scr`, la, pf, sr, false, true, target},
		{"Program Files (x86) ist nicht Program Files", `C:\Program Files (x86)\PDH\pdh-bildschirmschoner.scr`, la, pf, sr, true, false, target},
		{"ohne Benutzerordner", `C:\Users\Anna\Downloads\pdh-bildschirmschoner.scr`, "", pf, sr, false, false, ""},
		{"relativer Pfad", `pdh-bildschirmschoner.scr`, la, pf, sr, false, false, target},
		{"Benutzerordner relativ", `C:\x\pdh-bildschirmschoner.scr`, `AppData\Local`, pf, sr, false, false, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := planInstall(c.exe, c.la, c.pf, c.sr)
			if p.CopySelf != c.copySelf || p.ITInstall != c.it || p.Target != c.target {
				t.Fatalf("planInstall = %+v, erwartet CopySelf=%v ITInstall=%v Target=%q", p, c.copySelf, c.it, c.target)
			}
			if p.CopySelf && p.ITInstall {
				t.Fatal("CopySelf und ITInstall zugleich")
			}
		})
	}
}

func TestWinClean(t *testing.T) {
	for in, want := range map[string]string{
		`C:\a\b`:                 `C:\a\b`,
		`c:/a//b/`:               `C:\a\b`,
		`\\?\C:\a\.\b\..\c`:      `C:\a\c`,
		`\??\C:\a`:               `C:\a`,
		`\\?\UNC\srv\freigabe\x`: `\\srv\freigabe\x`,
		`\\srv\freigabe\x\`:      `\\srv\freigabe\x`,
		`C:\`:                    `C:\`,
		`C:`:                     ``,
		`C:a\b`:                  ``,
		`a\b`:                    ``,
		``:                       ``,
	} {
		if got := winClean(in); got != want {
			t.Errorf("winClean(%q) = %q, erwartet %q", in, got, want)
		}
	}
}

func TestSaverIsUs(t *testing.T) {
	cands := []string{`C:\Users\Anna\AppData\Local\Programs\PDH\pdh-bildschirmschoner.scr`, `C:\Users\Anna\AppData\Local\Programs\PDH\PDH-BI~1.SCR`}
	for sel, want := range map[string]bool{
		``: false,
		`C:\Users\Anna\AppData\Local\Programs\PDH\pdh-bildschirmschoner.scr`:     true,
		`c:\users\anna\appdata\local\programs\pdh\PDH-BI~1.SCR`:                  true,
		`C:\Windows\System32\pdh-bildschirmschoner.scr`:                          true, // von der IT abgelegt
		`C:\Windows\System32\Bubbles.scr`:                                        false,
		`C:\Users\Anna\Downloads\pdh-bildschirmschoner-alt.scr`:                  false,
		`C:\Users\Anna\AppData\Local\Programs\PDH\pdh-bildschirmschoner.scr.alt`: false,
	} {
		if got := saverIsUs(sel, cands); got != want {
			t.Errorf("saverIsUs(%q) = %v, erwartet %v", sel, got, want)
		}
	}
}

// --- Ablegen und Entfernen: nur in t.TempDir() und nur unter Windows (NTFS-Datenströme, Verknüpfungen). ---

func needWindows(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Skip("nur unter Windows")
	}
}

// fakeLocal legt einen Benutzerordner (%LOCALAPPDATA%) in t.TempDir() an.
func fakeLocal(t *testing.T) string {
	t.Helper()
	la := filepath.Join(t.TempDir(), "Local")
	if err := os.MkdirAll(la, 0o700); err != nil {
		t.Fatal(err)
	}
	return la
}

func writeFile(t *testing.T, name, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func exists(name string) bool {
	_, err := os.Lstat(name)
	return err == nil
}

// junction legt eine Verzeichnisverknüpfung (mklink /J) an; ohne Erfolg wird der Test übersprungen.
func junction(t *testing.T, link, target string) {
	t.Helper()
	out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput()
	if err != nil {
		t.Skipf("mklink /J nicht möglich: %v %s", err, out)
	}
}

func TestPlaceFile(t *testing.T) {
	needWindows(t)
	la := fakeLocal(t)
	src := filepath.Join(t.TempDir(), "Downloads", schoner.FileName)
	writeFile(t, src, "PROGRAMM-1")
	ads := true
	if err := os.WriteFile(src+":Zone.Identifier", []byte("[ZoneTransfer]\r\nZoneId=3\r\n"), 0o600); err != nil {
		ads = false
		t.Logf("kein Datenstrom anlegbar (%v) – Prüfung Zone.Identifier entfällt", err)
	}
	p := planInstall(src, la, `C:\Program Files`, `C:\Windows`)
	if !p.CopySelf {
		t.Fatalf("Plan: %+v", p)
	}
	if err := placeFile(p); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(p.Target)
	if err != nil || string(got) != "PROGRAMM-1" {
		t.Fatalf("Ziel: %q %v", got, err)
	}
	if ads {
		if _, err := os.Stat(p.Target + ":Zone.Identifier"); err == nil {
			t.Error("Zone.Identifier mitkopiert")
		}
	}
	// ein zweites Ablegen ersetzt die Datei; nichts bleibt liegen
	writeFile(t, src, "PROGRAMM-2")
	if err := placeFile(p); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(p.Target); string(got) != "PROGRAMM-2" {
		t.Fatalf("nicht ersetzt: %q", got)
	}
	for _, rest := range []string{".alt", ".kopie"} {
		if exists(p.Target + rest) {
			t.Errorf("%s bleibt liegen", rest)
		}
	}
	entries, _ := os.ReadDir(filepath.Dir(p.Target))
	if len(entries) != 1 {
		t.Errorf("im Ordner: %v", entries)
	}

	// IT-Installation und eigener Platz: nichts kopieren
	if err := placeFile(planInstall(`C:\Program Files\PDH\`+schoner.FileName, la, `C:\Program Files`, `C:\Windows`)); err == nil {
		t.Error("IT-Installation abgelegt")
	}
	if err := placeFile(planInstall(p.Target, la, `C:\Program Files`, `C:\Windows`)); err == nil {
		t.Error("aus dem Ziel selbst abgelegt")
	}
	// ein von Hand verändertes Ziel außerhalb von Programs\PDH wird abgelehnt
	bad := p
	bad.Target = filepath.Join(la, "Programs", "Anders", schoner.FileName)
	if err := placeFile(bad); err == nil || exists(bad.Target) {
		t.Errorf("fremdes Ziel angenommen: %v", err)
	}
	bad = p
	bad.Target = filepath.Join(la, "Programs", "PDH", "anders.scr")
	if err := placeFile(bad); err == nil || exists(bad.Target) {
		t.Errorf("fremder Dateiname angenommen: %v", err)
	}
}

func TestPlaceFileNoJunction(t *testing.T) {
	needWindows(t)
	la := fakeLocal(t)
	elsewhere := filepath.Join(t.TempDir(), "woanders")
	if err := os.MkdirAll(elsewhere, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(la, 0o700); err != nil {
		t.Fatal(err)
	}
	junction(t, filepath.Join(la, "Programs"), elsewhere)
	src := filepath.Join(t.TempDir(), schoner.FileName)
	writeFile(t, src, "PROGRAMM")
	p := planInstall(src, la, `C:\Program Files`, `C:\Windows`)
	if err := placeFile(p); err == nil {
		t.Fatal("über eine Verknüpfung abgelegt")
	}
	if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
		t.Fatalf("hinter der Verknüpfung geschrieben: %v", entries)
	}
}

// runningCopy startet eine Kopie des Testprogramms als laufende Datei (wie ein laufender Bildschirmschoner): sie
// lässt sich umbenennen, aber nicht löschen.
func runningCopy(t *testing.T, path string) func() {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Skip(err)
	}
	b, err := os.ReadFile(self)
	if err != nil {
		t.Skip(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(path, "-test.run=^TestHelperSleep$", "-test.count=1")
	cmd.Env = append(os.Environ(), "PDH_SCHONER_TESTHELPER=schlafen")
	if err := cmd.Start(); err != nil {
		t.Skipf("Kopie nicht startbar: %v", err)
	}
	time.Sleep(300 * time.Millisecond)
	if err := os.Remove(path); err == nil {
		t.Skip("laufende Datei ließ sich löschen – Prüfung nicht möglich")
	}
	return func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}
}

// TestHelperSleep ist nur der Inhalt der laufenden Kopie (runningCopy); allein aufgerufen tut er nichts.
func TestHelperSleep(t *testing.T) {
	if os.Getenv("PDH_SCHONER_TESTHELPER") != "schlafen" {
		return
	}
	time.Sleep(20 * time.Second)
}

func TestPlaceFileOverRunning(t *testing.T) {
	needWindows(t)
	la := fakeLocal(t)
	src := filepath.Join(t.TempDir(), schoner.FileName)
	writeFile(t, src, "NEU")
	p := planInstall(src, la, `C:\Program Files`, `C:\Windows`)
	stop := runningCopy(t, p.Target)
	defer stop()
	if err := placeFile(p); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(p.Target); string(got) != "NEU" {
		t.Fatalf("nicht ersetzt: %.20q", got)
	}
	if !exists(p.Target + ".alt") {
		t.Fatal("laufende Datei nicht zur Seite gelegt")
	}
	stop()
	// beim nächsten Start räumt das Programm die alte Datei weg
	cleanupLeftovers(p)
	if exists(p.Target + ".alt") {
		t.Error(".alt nach dem Aufräumen noch da")
	}
}

func TestUninstall(t *testing.T) {
	needWindows(t)
	la := fakeLocal(t)
	target := filepath.Join(la, "Programs", "PDH", schoner.FileName)
	cfgDir := filepath.Join(la, "PDH", "Bildschirmschoner")
	writeFile(t, target, "PROGRAMM")
	writeFile(t, filepath.Join(cfgDir, "schoner.json"), "{}")
	writeFile(t, filepath.Join(cfgDir, "WebView2", "EBWebView", "Default", "Cookies"), "x")
	writeFile(t, filepath.Join(la, "PDH", "Anderes", "bleibt.txt"), "fremd")
	writeFile(t, filepath.Join(la, "Programs", "Fremd", "app.exe"), "fremd")
	// eine Verknüpfung im eigenen Ordner zeigt auf fremde Dateien: gelöscht wird nur die Verknüpfung
	outside := filepath.Join(t.TempDir(), "fremd")
	writeFile(t, filepath.Join(outside, "wichtig.txt"), "fremd")
	junction(t, filepath.Join(cfgDir, "WebView2", "Verknuepfung"), outside)

	var loggedOut int
	still, err := uninstallWith(uninstallEnv{
		root:     la,
		exe:      filepath.Join(t.TempDir(), "Downloads", schoner.FileName),
		logout:   func() error { loggedOut++; return nil },
		selected: func() string { return target },
	})
	if err != nil {
		t.Fatal(err)
	}
	if loggedOut != 1 {
		t.Errorf("abgemeldet: %d", loggedOut)
	}
	if !still {
		t.Error("ausgewählter PDH-Schoner nicht gemeldet")
	}
	for _, gone := range []string{target, filepath.Dir(target), cfgDir} {
		if exists(gone) {
			t.Errorf("%s noch da", gone)
		}
	}
	for _, kept := range []string{filepath.Join(outside, "wichtig.txt"), filepath.Join(la, "PDH", "Anderes", "bleibt.txt"),
		filepath.Join(la, "Programs", "Fremd", "app.exe")} {
		if !exists(kept) {
			t.Errorf("%s gelöscht", kept)
		}
	}

	// Abmelden scheitert: nur gemeldet, gelöscht wird trotzdem; anderer Schoner ausgewählt
	writeFile(t, filepath.Join(cfgDir, "schoner.json"), "{}")
	still, err = uninstallWith(uninstallEnv{
		root:     la,
		logout:   func() error { return errOffline },
		selected: func() string { return `C:\Windows\System32\Bubbles.scr` },
	})
	if !errors.Is(err, errLogout) || still || exists(cfgDir) {
		t.Fatalf("still=%v err=%v cfg=%v", still, err, exists(cfgDir))
	}
	if strings.Count(err.Error(), "\n") != 0 {
		t.Errorf("außer dem Abmelden weitere Fehler: %v", err)
	}
}

func TestUninstallNoJunctionParent(t *testing.T) {
	needWindows(t)
	la := fakeLocal(t)
	outside := filepath.Join(t.TempDir(), "fremd")
	writeFile(t, filepath.Join(outside, "Bildschirmschoner", "schoner.json"), "fremd")
	writeFile(t, filepath.Join(outside, "Bildschirmschoner", "anderes.txt"), "fremd")
	if err := os.MkdirAll(la, 0o700); err != nil {
		t.Fatal(err)
	}
	junction(t, filepath.Join(la, "PDH"), outside)
	_, err := uninstallWith(uninstallEnv{root: la})
	if err == nil {
		t.Error("Verknüpfung als eigener Ordner angenommen")
	}
	for _, f := range []string{"schoner.json", "anderes.txt"} {
		if !exists(filepath.Join(outside, "Bildschirmschoner", f)) {
			t.Errorf("hinter der Verknüpfung gelöscht: %s", f)
		}
	}
}

func TestUninstallRunning(t *testing.T) {
	needWindows(t)
	la := fakeLocal(t)
	target := filepath.Join(la, "Programs", "PDH", schoner.FileName)
	stop := runningCopy(t, target)
	defer stop()
	writeFile(t, filepath.Join(la, "PDH", "Bildschirmschoner", "schoner.json"), "{}")
	if _, err := uninstallWith(uninstallEnv{root: la, exe: target}); err != nil {
		t.Fatal(err)
	}
	if exists(target) {
		t.Fatal("laufende Datei steht noch unter ihrem Namen")
	}
	if !exists(target + ".alt") {
		t.Fatal("laufende Datei nicht zur Seite gelegt")
	}
	stop()
	cleanupLeftovers(planInstall(filepath.Join(t.TempDir(), "x.scr"), la, `C:\Program Files`, `C:\Windows`))
	if exists(target + ".alt") {
		t.Error(".alt nach dem nächsten Start noch da")
	}
}

func TestRemoveTreeKeepsLinkTargets(t *testing.T) {
	needWindows(t)
	dir := filepath.Join(t.TempDir(), "eigen")
	outside := filepath.Join(t.TempDir(), "fremd")
	writeFile(t, filepath.Join(outside, "a.txt"), "x")
	writeFile(t, filepath.Join(dir, "b", "c.txt"), "x")
	junction(t, filepath.Join(dir, "b", "link"), outside)
	if err := removeTree(dir); err != nil {
		t.Fatal(err)
	}
	if exists(dir) || !exists(filepath.Join(outside, "a.txt")) {
		t.Fatal("removeTree folgte der Verknüpfung oder ließ den Ordner stehen")
	}
	if !bytes.Equal([]byte("x"), must(os.ReadFile(filepath.Join(outside, "a.txt")))) {
		t.Fatal("Inhalt hinter der Verknüpfung verändert")
	}
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}
