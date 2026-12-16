//go:build windows

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"

	"pdh/internal/schoner"
)

// Die Tests prüfen den Widerruf nur aus dem Zwischenspeicher von Windows: keine Verbindung zu anderen Rechnern.
func offlineTrust(t *testing.T) {
	t.Helper()
	old, oldDir := revocationOnline, revocationDir
	revocationOnline = false
	dir := t.TempDir()
	revocationDir = func() string { return dir }
	t.Cleanup(func() { revocationOnline, revocationDir = old, oldDir })
}

// webView2Runtime: msedgewebview2.exe der installierten WebView2-Laufzeit (Pfad und Version aus der Registrierung,
// nur gelesen), sonst Skip.
func webView2Runtime(t *testing.T) (path, version string) {
	t.Helper()
	const client = `Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}`
	for _, k := range []struct {
		root registry.Key
		path string
	}{
		{registry.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\` + client},
		{registry.LOCAL_MACHINE, `SOFTWARE\` + client},
		{registry.CURRENT_USER, `Software\` + client},
	} {
		key, err := registry.OpenKey(k.root, k.path, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		pv, _, err1 := key.GetStringValue("pv")
		loc, _, err2 := key.GetStringValue("location")
		key.Close()
		if err1 != nil || err2 != nil || pv == "" || loc == "" {
			continue
		}
		p := filepath.Join(loc, pv, "msedgewebview2.exe")
		if _, err := os.Stat(p); err == nil {
			return p, pv
		}
	}
	t.Skip("WebView2-Laufzeit nicht gefunden")
	return "", ""
}

// unsignedBuild: eine frisch gebaute, unsignierte Programmdatei im Test-Tempordner (das Testprogramm selbst; es
// enthält wie der Bildschirmschoner die Versionsangabe aus der .syso).
func unsignedBuild(t *testing.T) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return copyTo(t, self, filepath.Join(t.TempDir(), "unsigniert.scr"))
}

func copyTo(t *testing.T, src, dst string) string {
	t.Helper()
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return dst
}

func TestSignedBy(t *testing.T) {
	offlineTrust(t)
	if _, err := signedBy(unsignedBuild(t)); !errors.Is(err, errNotSigned) {
		t.Fatalf("unsignierte Datei: %v", err)
	}
	if _, err := signedBy(filepath.Join(t.TempDir(), "fehlt.scr")); err == nil {
		t.Fatal("fehlende Datei ohne Fehler")
	}
	wv, _ := webView2Runtime(t)
	a, err := signedBy(wv)
	if err != nil {
		t.Fatalf("%s: %v", wv, err)
	}
	b, err := signedBy(wv)
	if err != nil || a != b {
		t.Fatalf("zweimal: %q %q %v", a, b, err)
	}
	if len(a) != 64 || strings.Trim(a, "0123456789ABCDEF") != "" {
		t.Fatalf("Fingerabdruck: %q", a)
	}
}

func TestVerifySameSigner(t *testing.T) {
	offlineTrust(t)
	wv, _ := webView2Runtime(t)
	dir := t.TempDir()
	own := copyTo(t, wv, filepath.Join(dir, "eigen.scr"))
	cand := copyTo(t, wv, filepath.Join(dir, "eigen.scr.neu"))
	// Variante A: ohne Online-Prüfung (hier nur Zwischenspeicher) und ohne Vermerk wird nicht eingesetzt, nicht endgültig
	if err := verifySameSigner(own, cand); !errors.Is(err, errRevocationStale) || isFinal(err) {
		t.Fatalf("ohne Online-Prüfung des Widerrufs: %v endgültig=%v", err, isFinal(err))
	}
	wt0, err := signedBy(wv)
	if err != nil {
		t.Fatal(err)
	}
	if err := noteRevocationChecked(revocationDir(), wt0, time.Now().Add(-29*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := verifySameSigner(own, cand); err != nil {
		t.Fatalf("gleicher Unterzeichner: %v", err)
	}
	unsigned := unsignedBuild(t)
	// N1: ein Befund an der eigenen Datei ist nie endgültig für die neue (kein Vermerk), einer an der neuen schon
	if err := verifySameSigner(unsigned, cand); err == nil || isFinal(err) {
		t.Errorf("eigene Datei unsigniert (Entwicklerbau): %v endgültig=%v", err, isFinal(err))
	}
	if err := verifySameSigner(filepath.Join(dir, "fehlt.scr"), cand); err == nil || isFinal(err) {
		t.Errorf("eigene Datei fehlt: %v endgültig=%v", err, isFinal(err))
	}
	if err := verifySameSigner(own, unsigned); err == nil || !isFinal(err) {
		t.Errorf("unsignierte Datei: %v endgültig=%v", err, isFinal(err))
	}
	// ein verändertes Byte mitten in der Datei bricht die Signatur
	b, err := os.ReadFile(wv)
	if err != nil {
		t.Fatal(err)
	}
	b[len(b)/3] ^= 0xFF
	bad := filepath.Join(dir, "veraendert.scr")
	if err := os.WriteFile(bad, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := verifySameSigner(own, bad); err == nil || !isFinal(err) {
		t.Errorf("veränderte Datei: %v endgültig=%v", err, isFinal(err))
	}
	// anderer Unterzeichner: eine Datei mit eingebetteter Signatur eines anderen Zertifikats (Git für Windows o. Ä.)
	wt, _ := signedBy(wv)
	for _, other := range []string{
		filepath.Join(os.Getenv("ProgramFiles"), "Git", "cmd", "git.exe"),
		filepath.Join(os.Getenv("ProgramFiles"), "Git", "bin", "bash.exe"),
		filepath.Join(os.Getenv("SystemRoot"), "System32", "notepad.exe"),
	} {
		ot, err := signedBy(other)
		if err != nil || ot == wt {
			continue
		}
		if err := verifySameSigner(own, copyTo(t, other, filepath.Join(dir, "fremd.scr"))); err == nil || !isFinal(err) {
			t.Errorf("anderer Unterzeichner (%s): %v endgültig=%v", filepath.Base(other), err, isFinal(err))
		}
		return
	}
	t.Log("keine Datei eines anderen Unterzeichners gefunden – Vergleich entfällt")
}

// Zeitlimit der Prüfung = kein Update: die .neu bleibt nicht liegen, auch wenn die Prüfung im Hintergrund noch läuft
// (sonst setzte der nächste Start eine nie fertig geprüfte Datei ein).
func TestStageTrustTimeout(t *testing.T) {
	offlineTrust(t)
	wv, _ := webView2Runtime(t)
	data, err := os.ReadFile(wv)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	target := copyTo(t, wv, filepath.Join(fakeLocal(t), "Programs", "PDH", schoner.FileName))
	old := trustTimeout
	trustTimeout = time.Nanosecond
	defer func() { trustTimeout = old }()
	// geprüft wird die neue Datei selbst: deren Prüfung läuft nach dem Zeitlimit weiter und hält sie offen
	err = stageUpdate(target, bytes.NewReader(data), hex.EncodeToString(sum[:]), int64(len(data)),
		func(p string) error { _, err := signedBy(p); return err })
	if !errors.Is(err, errTrustTimeout) {
		t.Fatalf("kein Zeitlimit: %v", err)
	}
	if exists(target+newSuffix) || exists(target+loadSuffix) {
		t.Fatalf(".neu/.laden nach Zeitlimit liegen geblieben: %v %v", exists(target+newSuffix), exists(target+loadSuffix))
	}
	time.Sleep(2 * time.Second) // Prüfungen im Hintergrund enden lassen (Tempordner aufräumbar)
}

// Die laufende eigene Datei (wie /s selbst) lässt sich für die Prüfung öffnen.
func TestCheckRunningOwnFile(t *testing.T) {
	target := filepath.Join(fakeLocal(t), "Programs", "PDH", schoner.FileName)
	stop := runningCopy(t, target)
	defer stop()
	h, err := openForCheck(target)
	if err != nil {
		t.Fatalf("laufende Datei nicht prüfbar: %v", err)
	}
	h.Close()
	if _, err := signedBy(target); !errors.Is(err, errNotSigned) {
		t.Fatalf("unsignierte laufende Datei: %v", err)
	}
}

func TestPEFileVersion(t *testing.T) {
	wv, pv := webView2Runtime(t)
	f, err := os.Open(wv)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, _ := f.Stat()
	got, err := peFileVersion(f, st.Size())
	parts := strings.Split(pv, ".")
	if err != nil || len(parts) < 3 || got != strings.Join(parts[:3], ".") {
		t.Fatalf("%q %v (pv %s)", got, err, pv)
	}
	u, err := os.Open(unsignedBuild(t))
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	st, _ = u.Stat()
	if got, err := peFileVersion(u, st.Size()); err != nil || got != schoner.ProgramVersion {
		t.Fatalf("eigener Bau: %q %v", got, err)
	}
}

// Von Ende zu Ende mit echten Signaturen (WebView2-Laufzeit als „eigene“ und als neue Datei): Laden, Prüfen,
// Bereitlegen, Tausch beim nächsten Start. Unsignierte oder fremde Dateien werden nie eingesetzt.
func TestStageAndApplySigned(t *testing.T) {
	offlineTrust(t)
	wv, pv := webView2Runtime(t)
	version := strings.Join(strings.Split(pv, ".")[:3], ".")
	data, err := os.ReadFile(wv)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	la := fakeLocal(t)
	target := copyTo(t, wv, filepath.Join(la, "Programs", "PDH", schoner.FileName))
	verify := func(p string) error { return verifyCandidate(target, p, version) }

	// unsigniert: nie bereitgelegt
	u, err := os.ReadFile(unsignedBuild(t))
	if err != nil {
		t.Fatal(err)
	}
	us := sha256.Sum256(u)
	if err := stageUpdate(target, bytes.NewReader(u), hex.EncodeToString(us[:]), int64(len(u)), verify); err == nil || exists(target+newSuffix) {
		t.Fatalf("unsigniert bereitgelegt: %v", err)
	}
	// Version passt nicht zum Angebot
	if err := stageUpdate(target, bytes.NewReader(data), hex.EncodeToString(sum[:]), int64(len(data)),
		func(p string) error { return verifyCandidate(target, p, "999.0.0") }); err == nil || exists(target+newSuffix) {
		t.Fatalf("falsche Version bereitgelegt: %v", err)
	}
	// eine von Hand unsigniert hingelegte .neu wird beim Start verworfen
	copyTo(t, unsignedBuild(t), target+newSuffix)
	if applied, err := applyStaged(target); applied || err == nil || exists(target+newSuffix) {
		t.Fatalf("unsignierte .neu: %v %v", applied, err)
	}
	// richtig: bereitlegen, beim nächsten Start tauschen (Widerruf vor 10 Tagen online geprüft – Variante A)
	wt, err := signedBy(wv)
	if err != nil {
		t.Fatal(err)
	}
	if err := noteRevocationChecked(revocationDir(), wt, time.Now().Add(-10*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := stageUpdate(target, bytes.NewReader(data), hex.EncodeToString(sum[:]), int64(len(data)), verify); err != nil {
		t.Fatal(err)
	}
	applied, err := applyStaged(target)
	if err != nil || !applied || exists(target+newSuffix) {
		t.Fatalf("%v %v", applied, err)
	}
	if got, _ := os.ReadFile(target); !bytes.Equal(got, data) {
		t.Fatal("nicht eingesetzt")
	}
	// eigene Datei unsigniert (Entwicklerbau): nie ein Update, auch nicht mit signierter .neu
	copyTo(t, unsignedBuild(t), target)
	copyTo(t, wv, target+newSuffix)
	if applied, err := applyStaged(target); applied || err == nil || exists(target+newSuffix) {
		t.Fatalf("eigene unsigniert: %v %v", applied, err)
	}
}
