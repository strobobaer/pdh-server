package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// xorProtector ist ein Prüf-Schutz (nicht sicher), damit die Tests ohne Windows laufen.
type xorProtector struct{}

func (xorProtector) Protect(b []byte) ([]byte, error) {
	o := make([]byte, len(b))
	for i := range b {
		o[i] = b[i] ^ 0x5a
	}
	return o, nil
}
func (x xorProtector) Unprotect(b []byte) ([]byte, error) { return x.Protect(b) }

func TestConfigRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "PDH", "Bildschirmschoner")
	c := config{Server: "https://pdh.example", DeviceID: "dev-1", Name: "PC-01", MainOnly: true}
	const secret = "pdht_GeheimesGeraetegeheimnis123"
	if err := saveConfig(dir, c, secret, xorProtector{}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "schoner.json"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(secret)) || bytes.Contains(raw, []byte("GeheimesGeraetegeheimnis")) {
		t.Fatalf("Geheimnis steht im Klartext in der Datei: %s", raw)
	}
	if _, err := os.Stat(filepath.Join(dir, "schoner.json.tmp")); err == nil {
		t.Error(".tmp bleibt liegen")
	}
	got, sec, err := loadConfig(dir, xorProtector{})
	if err != nil {
		t.Fatal(err)
	}
	if sec != secret || got.Server != c.Server || got.DeviceID != c.DeviceID || got.Name != c.Name || !got.MainOnly {
		t.Fatalf("Rundreise: %+v %q", got, sec)
	}
	// Überschreiben ersetzt die Datei (atomar, auch wenn sie schon da ist)
	if err := saveConfig(dir, config{Server: "https://anders.example"}, "", xorProtector{}); err != nil {
		t.Fatal(err)
	}
	got, sec, err = loadConfig(dir, xorProtector{})
	if err != nil || sec != "" || got.Server != "https://anders.example" || got.DeviceID != "" {
		t.Fatalf("zweites Speichern: %+v %q %v", got, sec, err)
	}
}

func TestConfigBroken(t *testing.T) {
	dir := t.TempDir()
	// fehlende Datei: leer, kein Fehler
	if c, s, err := loadConfig(dir, xorProtector{}); err != nil || s != "" || c.Server != "" {
		t.Fatalf("fehlend: %+v %q %v", c, s, err)
	}
	// kaputt: leer, ohne Absturz
	for _, content := range []string{"{kaputt", "", "null", `{"secret":"!!!"}`, `{"server":"x","secret":"AAAA"}`} {
		if err := os.WriteFile(filepath.Join(dir, "schoner.json"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		c, s, _ := loadConfig(dir, failProtector{})
		if s != "" {
			t.Errorf("%q: Geheimnis %q", content, s)
		}
		if content != "null" && content != `{"server":"x","secret":"AAAA"}` && content != "" && c.Server != "" {
			t.Errorf("%q: %+v", content, c)
		}
	}
	// Entschlüsseln scheitert: leere Einstellung, Fehler, kein Geheimnis
	_ = os.WriteFile(filepath.Join(dir, "schoner.json"), []byte(`{"server":"https://pdh.example","secret":"AAAA"}`), 0o600)
	c, s, err := loadConfig(dir, failProtector{})
	if err == nil || s != "" || c.Server != "" {
		t.Fatalf("Entschlüsseln scheitert: %+v %q %v", c, s, err)
	}
	// ohne Ordner und ohne Schutz: kein Absturz
	if _, s, _ := loadConfig("", nil); s != "" {
		t.Error("ohne Ordner")
	}
	if err := saveConfig("", config{}, "x", xorProtector{}); err == nil {
		t.Error("Speichern ohne Ordner")
	}
	if err := saveConfig(dir, config{}, "x", nil); err == nil {
		t.Error("Speichern ohne Schutz muss scheitern, nie Klartext schreiben")
	}
	// Datei über dem Limit
	big := bytes.Repeat([]byte("a"), maxConfigSize+10)
	_ = os.WriteFile(filepath.Join(dir, "schoner.json"), big, 0o600)
	if c, s, err := loadConfig(dir, xorProtector{}); err == nil || s != "" || c.Server != "" {
		t.Errorf("zu groß: %v", err)
	}
}

type failProtector struct{}

func (failProtector) Protect([]byte) ([]byte, error)   { return nil, os.ErrInvalid }
func (failProtector) Unprotect([]byte) ([]byte, error) { return nil, os.ErrInvalid }
