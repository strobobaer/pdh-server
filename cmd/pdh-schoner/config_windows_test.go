//go:build windows

package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestDPAPIRoundTrip(t *testing.T) {
	p := dpapiProtector{}
	plain := []byte("pdht_GeraetegeheimnisZumTesten")
	a, err := p.Protect(plain)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(a, plain) {
		t.Error("geschütztes Ergebnis enthält den Klartext")
	}
	b, err := p.Protect(plain)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(a, b) {
		t.Error("zweimal Schützen ergibt dasselbe Ergebnis")
	}
	for _, enc := range [][]byte{a, b} {
		got, err := p.Unprotect(enc)
		if err != nil || !bytes.Equal(got, plain) {
			t.Fatalf("Entschlüsseln: %q %v", got, err)
		}
	}
	if _, err := p.Unprotect([]byte("kein DPAPI-Block")); err == nil {
		t.Error("Unsinn entschlüsselt")
	}
	if _, err := p.Protect(nil); err == nil {
		t.Error("leer geschützt")
	}
}

func TestReadPolicyNoPanic(t *testing.T) {
	_ = readPolicy() // nur lesen; ohne Richtlinie leer
}

func TestConfigDirNeverRoaming(t *testing.T) {
	t.Setenv("LOCALAPPDATA", "")
	d := configDir()
	if d == "" || strings.Contains(strings.ToLower(d), "roaming") || !strings.Contains(strings.ToLower(d), "local") {
		t.Fatalf("configDir ohne LOCALAPPDATA: %q", d)
	}
	t.Setenv("LOCALAPPDATA", `C:\Test\Local`)
	if d := configDir(); d != `C:\Test\Local\PDH\Bildschirmschoner` {
		t.Errorf("configDir mit LOCALAPPDATA: %q", d)
	}
}
