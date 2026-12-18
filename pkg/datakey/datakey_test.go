package datakey

import (
	"errors"
	"strings"
	"testing"
)

const testKey = "0123456789abcdef0123456789abcdef-test-key"

func TestRoundTrip(t *testing.T) {
	t.Setenv(MasterEnv, testKey)
	enc, err := SealV2("pki", "geheim äöü")
	if err != nil {
		t.Fatal(err)
	}
	if !IsV2(enc) || strings.Contains(enc, "geheim") {
		t.Fatalf("Format: %q", enc)
	}
	got, err := OpenV2("pki", enc)
	if err != nil || got != "geheim äöü" {
		t.Fatalf("zurück: %q %v", got, err)
	}
	// jedes Mal ein anderer Geheimtext (zufälliger Nonce)
	enc2, _ := SealV2("pki", "geheim äöü")
	if enc == enc2 {
		t.Fatal("Nonce wiederholt sich")
	}
}

func TestDomainSeparation(t *testing.T) {
	t.Setenv(MasterEnv, testKey)
	enc, _ := SealV2("pki", "x")
	if _, err := OpenV2("vpn", enc); !errors.Is(err, ErrWrongKey) {
		t.Fatalf("anderer Zweck muss scheitern, bekam %v", err)
	}
}

func TestWrongKey(t *testing.T) {
	t.Setenv(MasterEnv, testKey)
	enc, _ := SealV2("pki", "x")
	t.Setenv(MasterEnv, "ein-ganz-anderer-hauptschluessel-0123456789")
	if _, err := OpenV2("pki", enc); !errors.Is(err, ErrWrongKey) {
		t.Fatalf("falscher Schlüssel: %v", err)
	}
}

func TestNoKey(t *testing.T) {
	t.Setenv(MasterEnv, "")
	if Available() {
		t.Fatal("ohne Schlüssel nicht verfügbar")
	}
	if _, err := SealV2("pki", "x"); !errors.Is(err, ErrNoKey) {
		t.Fatalf("Seal: %v", err)
	}
	if _, err := OpenV2("pki", "v2:AAAA"); !errors.Is(err, ErrNoKey) {
		t.Fatalf("Open: %v", err)
	}
	t.Setenv(MasterEnv, "zu-kurz")
	if Available() {
		t.Fatal("zu kurzer Schlüssel gilt nicht")
	}
	SetWriteV2(true)
	defer SetWriteV2(false)
	if WriteV2() {
		t.Fatal("ohne Schlüssel nie v2 schreiben")
	}
}

func TestTamperAndGarbage(t *testing.T) {
	t.Setenv(MasterEnv, testKey)
	enc, _ := SealV2("pki", "x")
	bad := enc[:len(enc)-4] + "AAAA"
	if _, err := OpenV2("pki", bad); err == nil {
		t.Fatal("verfälschter Text darf nicht öffnen")
	}
	if _, err := OpenV2("pki", "v2:%%%"); err == nil {
		t.Fatal("kein Base64")
	}
	if _, err := OpenV2("pki", "v2:AAAA"); err == nil {
		t.Fatal("zu kurz")
	}
	if _, err := SealV2("", "x"); err == nil {
		t.Fatal("Zweck ist Pflicht")
	}
}

func TestFingerprint(t *testing.T) {
	t.Setenv(MasterEnv, testKey)
	a := Fingerprint()
	if len(a) != 12 || strings.Contains(testKey, a) {
		t.Fatalf("Kennung: %q", a)
	}
	t.Setenv(MasterEnv, "ein-ganz-anderer-hauptschluessel-0123456789")
	if Fingerprint() == a {
		t.Fatal("andere Schlüssel, gleiche Kennung")
	}
	t.Setenv(MasterEnv, "")
	if Fingerprint() != "" {
		t.Fatal("ohne Schlüssel leer")
	}
}
