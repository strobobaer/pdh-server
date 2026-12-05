package users

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

// Ohne eingehängte Prüfer (main.go: GuardAPI) lehnt das Modul ab, statt offen zu sein.
func TestHandlerFailClosed(t *testing.T) {
	h := NewHandler(nil, nil) // ohne Service: jede Arbeit hinter der Prüfung würde abstürzen
	for name, f := range map[string]http.HandlerFunc{"Liste": h.List, "Konto": h.GetByID, "Anlegen": h.Register, "Deaktivieren": h.Deactivate} {
		w := httptest.NewRecorder()
		f(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"role":"admin"}`)))
		if w.Code != http.StatusForbidden {
			t.Errorf("%s ohne Prüfer: %d, erwartet 403", name, w.Code)
		}
	}
}

// Die Karte allein genügt zur Anmeldung: Ihre Nummer steht in keiner JSON-Antwort.
func TestUserJSONHidesCard(t *testing.T) {
	card := "KARTE-1"
	b, err := json.Marshal(User{RFIDUID: &card, PasswordHash: "GEHEIM"})
	if err != nil {
		t.Fatal(err)
	}
	if s := string(b); strings.Contains(s, card) || strings.Contains(s, "rfid") || strings.Contains(s, "GEHEIM") {
		t.Errorf("Antwort enthält Kartennummer oder Hash: %s", s)
	}
	var in CreateUserInput
	if err := json.Unmarshal([]byte(`{"rfid_uid":"KARTE-1"}`), &in); err != nil || in.RFIDUID == nil || *in.RFIDUID != card {
		t.Errorf("Anlegen nimmt die Kartennummer nicht mehr an: %v", err)
	}
}

func TestVerifyPassword(t *testing.T) {
	hash := func(pw string) string {
		b, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.MinCost)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for _, c := range []struct {
		name, hash, pw string
		want           bool
	}{
		{"richtig", hash("Wort-1"), "Wort-1", true},
		{"falsch", hash("Wort-1"), "Wort-2", false},
		{"Konto ohne Passwort", "", "Wort-1", false},
		{"Konto ohne Passwort, leer", "", "", false},
		{"Hash des leeren Passworts", hash(""), "", false},
		{"Platzhalter", "", "pdh-platzhalter", false},
	} {
		if got := VerifyPassword(c.hash, c.pw); got != c.want {
			t.Errorf("%s: %v, erwartet %v", c.name, got, c.want)
		}
		if got := CheckPassword(&User{PasswordHash: c.hash}, c.pw); got != c.want {
			t.Errorf("CheckPassword %s: %v, erwartet %v", c.name, got, c.want)
		}
	}
}
