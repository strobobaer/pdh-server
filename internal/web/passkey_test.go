package web

import (
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Passkeys gelten nur unter eingetragenen Namen mit https (den Host-Kopf prüft TestPasskeyHostOnlySelects).
func TestPasskeyAddress(t *testing.T) {
	for base, want := range map[string]passkeyRP{
		"https://pdh.example":       {"pdh.example", "https://pdh.example"},
		"https://PDH.example:8443/": {"pdh.example", "https://pdh.example:8443"},
		"https://pdh.example:443":   {"pdh.example", "https://pdh.example"},
		"http://localhost:8090":     {"localhost", "http://localhost:8090"},
		"http://pdh.example":        {},
		"https://10.10.0.15":        {},
		"https://[fd00::1]":         {},
		"http://127.0.0.1:8090":     {},
		"":                          {},
	} {
		if got, ok := passkeyRPFrom(base); got != want || ok != (want.ID != "") {
			t.Errorf("%q: %+v %v", base, got, ok)
		}
	}
}

// Der Stand einer Frage gilt nur für Zweck, Adresse, Bindung und Person – und nur kurz.
func TestPasskeyStateBound(t *testing.T) {
	h := &Handler{jwtSecret: "test-geheimnis-test-geheimnis-123"}
	good := passkeyState{Use: passkeyUseNew, Challenge: "c", RP: "pdh.example", Bind: "s", Sub: "p", Epoch: "7"}
	raw, err := h.passkeySeal(good)
	if err != nil {
		t.Fatal(err)
	}
	if ch, err := h.passkeyOpen(raw, good); err != nil || ch != "c" {
		t.Fatalf("gültiger Stand: %q %v", ch, err)
	}
	for name, change := range map[string]func(*passkeyState){
		"Zweck":   func(s *passkeyState) { s.Use = passkeyUseLogin },
		"Adresse": func(s *passkeyState) { s.RP = "andere.example" },
		"Sitzung": func(s *passkeyState) { s.Bind = "andere" },
		"ohne":    func(s *passkeyState) { s.Bind = "" },
		"Person":  func(s *passkeyState) { s.Sub = "andere" },
		"Grenze":  func(s *passkeyState) { s.Epoch = "8" },
	} {
		s := good
		change(&s)
		if _, err := h.passkeyOpen(raw, s); err == nil {
			t.Errorf("%s: fremder Stand angenommen", name)
		}
	}
	old, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"use": good.Use, "ch": "c", "rp": good.RP, "bind": "s", "sub": "p", "ep": "7",
		"exp": time.Now().Add(-time.Minute).Unix()}).SignedString(h.passkeyKey())
	if _, err := h.passkeyOpen(old, good); err == nil {
		t.Error("abgelaufener Stand angenommen")
	}
}

// Am Spiegel gehen beide Wege des zweiten Schritts – ohne sie käme ein Administrator mit Zwei-Faktor dort nicht hinein.
func TestMirrorAllowsSecondFactor(t *testing.T) {
	for _, p := range []string{"/login/2fa", "/login/passkey", "/login/passkey/start"} {
		if !mirrorAllowedWrite(p) {
			t.Errorf("%s am Spiegel gesperrt", p)
		}
	}
	for _, p := range []string{"/zwei-faktor/passkey/einrichten", "/zwei-faktor/passkey/bestaetigen", "/zwei-faktor/einrichten"} {
		if mirrorAllowedWrite(p) {
			t.Errorf("%s am Spiegel erlaubt", p)
		}
	}
}
