package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"testing"
	"time"
)

// Variante A (Anwender): Widerruf nicht prüfbar → nur mit höchstens 30 Tage alter Online-Prüfung desselben
// Zertifikats; ohne Sperrlisten-Angabe im Zertifikat ist die Prüfung nicht anwendbar.
func TestRevocationGate(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	const a, b = "AAAA", "BBBB"
	if err := revocationGate(dir, a, false, false, now); !errors.Is(err, errRevocationStale) || isFinal(err) {
		t.Fatalf("ohne Vermerk: %v", err)
	}
	if err := revocationGate(dir, a, false, true, now); err != nil {
		t.Fatalf("ohne Sperrlisten-Angabe: %v", err)
	}
	if err := revocationGate(dir, a, true, false, now); err != nil {
		t.Fatalf("online geprüft: %v", err)
	}
	if err := revocationGate(dir, a, false, false, now.Add(30*24*time.Hour)); err != nil {
		t.Fatalf("nach 30 Tagen: %v", err)
	}
	if err := revocationGate(dir, a, false, false, now.Add(30*24*time.Hour+time.Minute)); !errors.Is(err, errRevocationStale) {
		t.Fatalf("nach mehr als 30 Tagen: %v", err)
	}
	if err := revocationGate(dir, b, false, false, now); !errors.Is(err, errRevocationStale) {
		t.Fatalf("anderes Zertifikat: %v", err)
	}
	// Vermerk aus der Zukunft (Uhr verstellt) zählt nicht
	if err := noteRevocationChecked(dir, b, now.Add(48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := revocationGate(dir, b, false, false, now); !errors.Is(err, errRevocationStale) {
		t.Fatalf("Vermerk aus der Zukunft: %v", err)
	}
	// ohne Ordner: online geprüft darf trotzdem, sonst nie
	if err := revocationGate("", a, true, false, now); err != nil {
		t.Fatalf("online ohne Ordner: %v", err)
	}
	if err := revocationGate("", a, false, false, now); !errors.Is(err, errRevocationStale) {
		t.Fatalf("ohne Ordner: %v", err)
	}
}

func TestCertHasRevocationInfo(t *testing.T) {
	mk := func(crl, ocsp []string) []byte {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Test"},
			NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour), CRLDistributionPoints: crl, OCSPServer: ocsp}
		der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &k.PublicKey, k)
		if err != nil {
			t.Fatal(err)
		}
		return der
	}
	if certHasRevocationInfo(mk(nil, nil)) {
		t.Error("ohne Angabe als „mit“ erkannt")
	}
	if !certHasRevocationInfo(mk([]string{"http://crl.example/x.crl"}, nil)) {
		t.Error("Sperrliste nicht erkannt")
	}
	if !certHasRevocationInfo(mk(nil, []string{"http://ocsp.example"})) {
		t.Error("OCSP nicht erkannt")
	}
	if !certHasRevocationInfo([]byte("kaputt")) {
		t.Error("unlesbares Zertifikat muss als „mit Angabe“ gelten")
	}
}
