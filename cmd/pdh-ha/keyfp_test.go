package main

import (
	"os"
	"path/filepath"
	"testing"

	"pdh/pkg/datakey"
)

const keyFPTestKey = "0123456789abcdef0123456789abcdef-hatest"

func TestKeyFPFromFiles(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, ".env")
	b := filepath.Join(dir, "pdh.env")
	if got := keyFPFromFiles(a, b); got != "" {
		t.Fatalf("ohne Dateien keine Kennung: %q", got)
	}
	_ = os.WriteFile(a, []byte("PDH_X=1\nPDH_SETTINGS_KEY=\""+keyFPTestKey+"\"\n"), 0o600)
	want := datakey.FingerprintOf(keyFPTestKey)
	if want == "" || keyFPFromFiles(a, b) != want {
		t.Fatalf("Kennung aus .env: %q statt %q", keyFPFromFiles(a, b), want)
	}
	// die spätere Datei gewinnt (wie beim Dienst)
	other := "ffffffffffffffffffffffffffffffff-anderer"
	_ = os.WriteFile(b, []byte("export PDH_SETTINGS_KEY="+other+"\n"), 0o600)
	if got := keyFPFromFiles(a, b); got != datakey.FingerprintOf(other) {
		t.Fatalf("spätere Datei muss gewinnen: %q", got)
	}
	// zu kurz = keine Kennung
	_ = os.WriteFile(b, []byte("PDH_SETTINGS_KEY=kurz\n"), 0o600)
	if got := keyFPFromFiles(a, b); got != "" {
		t.Fatalf("zu kurzer Schlüssel: %q", got)
	}
	// der Schlüssel steht nie in der Kennung
	if got := datakey.FingerprintOf(keyFPTestKey); len(got) != 12 {
		t.Fatalf("Kennung: %q", got)
	}
}
