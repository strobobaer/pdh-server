package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Passwörter werden an genau einer Stelle geprüft: checkPassword und checkCurrentPassword in
// auth_check.go (mit Bremse gegen Raten, gleicher Antwortzeit für unbekannte Konten und einem
// Protokolleintrag je Ausgang). Wer ein Konto nachschlägt oder ein Passwort selbst vergleicht, geht
// an der Bremse vorbei. Dieser Wächter findet jeden solchen Aufruf im Paket; Ausnahmen brauchen eine
// Begründung in der Liste.
func TestCredentialChecksCentral(t *testing.T) {
	patterns := []string{
		"users.VerifyPassword", // auch als Funktionswert (verify = users.VerifyPassword)
		"verifyFn",             // der Testvergleich des Handlers
		"users.CheckPassword(",
		".Authenticate(",
		".GetByIdentifier(",
		"h.users.Login(",
		".ChangePassword(",
		// Karten: Anmeldung, Override, Terminal und Leitstand gehen durch checkCard (Ort, Bremse je Absender)
		".LoginByRFID(",
		".GetByRFID(",
	}
	// Datei → Muster → Begründung
	allowed := map[string]map[string]string{
		"auth_check.go": {
			"users.VerifyPassword": "die zentrale Prüfung",
			"verifyFn":             "die zentrale Prüfung: einziger Aufrufer des Testvergleichs",
			".GetByIdentifier(":    "die zentrale Prüfung: Konto nachschlagen",
			".GetByRFID(":          "die zentrale Prüfung der Karten (checkCard): Karte nachschlagen",
		},
		"handler.go": {
			"verifyFn": "nur das Feld des Handlers für den Testvergleich (nil im Betrieb)",
		},
		"password.go": {
			".GetByIdentifier(": "„Passwort vergessen“ schlägt das Konto nur nach, um einen Link zu schicken – keine Anmeldung, kein Passwort",
			".ChangePassword(":  "Mein Konto: checkCurrentPassword (mit Bremse) läuft unmittelbar davor; ChangePassword prüft das bisherige Passwort danach selbst noch einmal",
		},
		"password_policy.go": {
			"users.CheckPassword(": "Pflichtwechsel: das neue Passwort darf nicht das bisherige sein – die Person ist über das Wechsel-Token schon geprüft angemeldet",
		},
	}
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("keine Dateien gefunden: %v", err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src := string(b)
		for _, p := range patterns {
			if !strings.Contains(src, p) {
				continue
			}
			if _, ok := allowed[f][p]; !ok {
				t.Errorf("%s ruft %s auf – Passwörter prüft nur auth_check.go (checkPassword). Oder eine Ausnahme mit Begründung in der Liste dieses Tests.", f, p)
			}
		}
	}
	// Die Liste darf nicht veralten: Jede Ausnahme muss noch gebraucht werden.
	for f, m := range allowed {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Errorf("Ausnahme für %s: Datei fehlt", f)
			continue
		}
		for p := range m {
			if !strings.Contains(string(b), p) {
				t.Errorf("Ausnahme für %s und %s wird nicht mehr gebraucht – bitte aus der Liste nehmen", f, p)
			}
		}
	}
}
