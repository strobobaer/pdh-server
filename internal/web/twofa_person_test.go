package web

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// roleSQLAllowed: Funktionen, die „SELECT role … FROM users WHERE id“ selbst lesen dürfen, mit Grund.
var roleSQLAllowed = map[string]string{
	"roleOf":                   "die eine Stelle",
	"adminHomeAllowedUntil":    "Grundrolle für die Stammabteilungs-Grenze (schränkt nur ein)",
	"adminHomeDeptChangeGuard": "das geänderte Konto",
	"extraUserDecide":          "das geänderte Konto (die handelnde Person kommt aus roleOf)",
	"bmResponsibles":           "Empfänger einer Nachricht",
	"loadRecipients":           "Empfänger einer Nachricht",
	"terminalInfraLookup":      "Terminal-Benutzer: nur Anlage und Rollenname des Geräts",
	"userWidgets":              "Vorgabe der Startseite je Rolle, keine Rechte",
	"seesAccountIDs":           "das angesehene Konto",
	"directoryCopyOf":          "die angesehene Kopie",
	"deactivateTarget":         "das stillgelegte Konto",
}

// loadAccountAllowed: Dateien, die ein Konto als Gegenstand laden (verwaltetes Konto, laufende Anmeldung, Kennwort).
var loadAccountAllowed = map[string]string{
	"external_users.go": "verwaltetes Konto", "handler.go": "verwaltetes Konto (Benutzer bearbeiten)",
	"nextcloud_account.go": "verwaltetes Konto", "nextcloud_sso.go": "laufende Anmeldung", "nextcloud_sync.go": "verwaltetes Konto",
	"org_units.go": "verwaltetes Konto", "passkey_login.go": "laufende Anmeldung", "passkey_page.go": "eigene Anmeldung neu ausstellen",
	"password.go": "Kennwort des Kontos", "password_policy.go": "laufende Anmeldung, Kennwort",
	"people_ribbon.go": "angesehenes Konto", "people_tree.go": "angesehenes Konto", "pki_web.go": "Inhaber eines Zertifikats",
	"session_epoch.go": "verwaltetes Konto", "sso_account.go": "verwaltetes Konto", "sso_login.go": "laufende Anmeldung",
	"sso_reauth.go": "Ersteller einer Vormerkung (Hintergrund) und Konto", "terminal_devices.go": "Terminal-Benutzer",
	"terminal_login_ui.go": "Terminal-Benutzer", "terminal_test_view.go": "Terminal-Benutzer", "trainings.go": "angesehenes Konto",
	"twofa_login.go": "laufende Anmeldung", "twofa_page.go": "eigene Anmeldung neu ausstellen, zurückgesetztes Konto",
	"user_cards.go": "Kennwort des eigenen Kontos", "user_detail.go": "angesehenes Konto", "user_mail.go": "verwaltetes Konto",
	"user_permissions.go": "verwaltetes Konto", "user_qualifications.go": "angesehenes Konto",
}

var (
	goFuncRe  = regexp.MustCompile(`(?m)^func (?:\([^)]*\) )?([A-Za-z0-9_]+)`)
	roleSQLRe = regexp.MustCompile("`SELECT [^`]*\\brole\\b[^`]*\\bFROM users(?: u)?\\s+WHERE (?:u\\.)?id(?:::text)? = \\$1[^`]*`")
)

// Personen einer Anfrage lädt nur twofa_person.go: sonst handelte jemand ohne zweiten Faktor mit allen Rechten.
func TestPersonsLoadedInOnePlace(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	usedSQL, usedFile := map[string]bool{}, map[string]bool{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src := string(b)
		funcs := goFuncRe.FindAllStringSubmatchIndex(src, -1)
		// Name und Text der Funktion um die Stelle pos
		at := func(pos int) (name, body string) {
			end := len(src)
			for i, m := range funcs {
				if m[0] > pos {
					end = m[0]
					break
				}
				name, body = src[m[2]:m[3]], src[m[0]:]
				_ = i
			}
			return name, body[:len(body)-(len(src)-end)]
		}
		if f != "twofa_person.go" {
			for _, m := range regexp.MustCompile(`\busers\.GetByID\(`).FindAllStringIndex(src, -1) {
				name, _ := at(m[0])
				t.Errorf("%s (%s): users.GetByID – loadPerson nehmen (Rechte oder Sicht dieser Person zählen) oder loadAccount (Konto als Gegenstand)", f, name)
			}
			if strings.Contains(src, "h.loadAccount(") {
				usedFile[f] = true
				if loadAccountAllowed[f] == "" {
					t.Errorf("%s: loadAccount ohne Begründung in loadAccountAllowed – für Rechte der handelnden Person loadPerson nehmen", f)
				}
			}
		}
		for _, m := range roleSQLRe.FindAllStringIndex(src, -1) {
			name, body := at(m[0])
			usedSQL[name] = true
			if roleSQLAllowed[name] == "" && !strings.Contains(body, "h.limitRole(") && !strings.Contains(body, "FOR UPDATE") && !strings.Contains(body, "FOR SHARE") {
				t.Errorf("%s (%s): Rolle direkt aus der Datenbank – roleOf nehmen", f, name)
			}
		}
	}
	for f := range loadAccountAllowed {
		if !usedFile[f] {
			t.Errorf("loadAccountAllowed: %s braucht den Eintrag nicht mehr", f)
		}
	}
	for n := range roleSQLAllowed {
		if !usedSQL[n] {
			t.Errorf("roleSQLAllowed: %s braucht den Eintrag nicht mehr", n)
		}
	}
}
