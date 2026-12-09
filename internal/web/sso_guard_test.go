package web

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestSSOPasswordMethodsListed: Jeder Aufrufer der Kennwort-Prüfung (checkPassword, checkPasswordAt,
// checkPersonPassword) nennt ein Verfahren, das in ssoPasswordRules steht – oder mit „terminal-“ beginnt.
// Ein neuer Kennwort-Weg ohne Eintrag fiele bei „Nur SSO“ sonst unbemerkt unter „gesperrt“ bzw. würde
// vergessen. checkCurrentPassword gilt fest als „passwort-aendern“.
func TestSSOPasswordMethodsListed(t *testing.T) {
	call := regexp.MustCompile(`\.(?:checkPassword|checkPasswordAt|checkPersonPassword)\(([^\n]*)\)`)
	files, _ := filepath.Glob("*.go")
	found := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, _ := os.ReadFile(f)
		for _, m := range call.FindAllStringSubmatch(string(b), -1) {
			args := m[1]
			// Verfahren = letztes Zeichenketten-Argument bzw. Konstante
			var method string
			switch {
			case strings.Contains(args, `"terminal-"`), strings.Contains(args, ", method"): // Weitergabe in auth_check.go
				continue
			case strings.Contains(args, "saverUnlockMethod"):
				method = saverUnlockMethod
			default:
				q := regexp.MustCompile(`"([a-z-]+)"`).FindAllStringSubmatch(args, -1)
				if len(q) == 0 {
					t.Errorf("%s: Aufruf ohne erkennbares Verfahren: %s", f, strings.TrimSpace(m[0]))
					continue
				}
				method = q[len(q)-1][1]
			}
			found++
			if _, ok := ssoPasswordRules[method]; !ok {
				t.Errorf("%s: Verfahren %q fehlt in ssoPasswordRules (sso_only.go) – gesperrt bei „Nur SSO“ oder ausgenommen?", f, method)
			}
		}
	}
	if found < 5 {
		t.Fatalf("Suche zu eng: nur %d Aufrufe gefunden", found)
	}
}

// TestSSOTerminalMethodsExempt: das Anlagenterminal (Benutzer und Kennwort) ist bei „Nur SSO“ ausgenommen.
func TestSSOTerminalMethodsExempt(t *testing.T) {
	for _, m := range []string{"terminal-kennwort", "terminal-karte", "passwort-aendern", saverUnlockMethod} {
		if ssoMethodSubject(m) {
			t.Errorf("%s müsste bei „Nur SSO“ ausgenommen sein", m)
		}
	}
	for _, m := range []string{"passwort", "api", "wartung", "override", "neu-erfunden"} {
		if !ssoMethodSubject(m) {
			t.Errorf("%s müsste bei „Nur SSO“ gesperrt sein", m)
		}
	}
}

// TestSSONoButtonOnTerminalPages: die Anmeldeseite zeigt die SSO-Knöpfe, die Terminal-Anmeldung nicht.
func TestSSONoButtonOnTerminalPages(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join("..", "..", "web", "templates", "*terminal*.gohtml"))
	for _, f := range files {
		b, _ := os.ReadFile(f)
		if strings.Contains(string(b), "sso-buttons") || strings.Contains(string(b), "/login/sso/") {
			t.Errorf("%s: SSO-Knopf gehört nicht ans Terminal", f)
		}
	}
}
