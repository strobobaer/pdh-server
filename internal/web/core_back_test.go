package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Aufgabe 6 (Baum und Detail Paket 3a): nach dem Speichern bleibt der Abschnitt der
// Core-Einstellungen offen.

func backReq(abschnitt string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/core/settings/push", strings.NewReader(url.Values{"abschnitt": {abschnitt}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r
}

func TestCoreSettingsBackKeepsSection(t *testing.T) {
	cases := []struct{ name, form, target, want string }{
		{"bekannt, Anker", "push", "/core/settings?notice=Gespeichert#push", "/core/settings?abschnitt=push&notice=Gespeichert#push"},
		{"bekannt, ohne Parameter", "updates", "/core/settings", "/core/settings?abschnitt=updates"},
		{"bekannt, nur Anker", "abmelden", "/core/settings#autologout", "/core/settings?abschnitt=abmelden#autologout"},
		{"Vorgabe des Handlers gewinnt", "push", "/core/settings?abschnitt=updates&notice=x", "/core/settings?abschnitt=updates&notice=x"},
		{"unbekannt", "gibtsnicht", "/core/settings?notice=x#push", "/core/settings?notice=x#push"},
		{"leer", "", "/core/settings?notice=x", "/core/settings?notice=x"},
		{"offener Redirect", "//evil.example", "/core/settings?notice=x", "/core/settings?notice=x"},
		{"Pfadtrick", "../x", "/core/settings?notice=x", "/core/settings?notice=x"},
		{"anderes Ziel", "push", "/core/settings/grafana?notice=x", "/core/settings/grafana?notice=x"},
		{"fremdes Ziel", "push", "/tickets?notice=x", "/tickets?notice=x"},
		{"Präfix ohne Grenze", "push", "/core/settingsx?notice=x", "/core/settingsx?notice=x"},
	}
	for _, c := range cases {
		if got := coreSettingsBack(backReq(c.form), c.target); got != c.want {
			t.Errorf("%s: coreSettingsBack(%q, %q) = %q, erwartet %q", c.name, c.form, c.target, got, c.want)
		}
	}
	// Abschnitt aus der Adresse (GET) zählt ebenso, sofern bekannt
	g := httptest.NewRequest(http.MethodGet, "/x?abschnitt=nextcloud", nil)
	if got := coreSettingsBack(g, "/core/settings?notice=a+b"); got != "/core/settings?abschnitt=nextcloud&notice=a+b" {
		t.Errorf("GET: %q", got)
	}
	// jeder Schlüssel aus coreSectionKeys wird übernommen
	for _, k := range coreSectionKeys {
		if got := coreSettingsBack(backReq(k), "/core/settings?notice=x"); got != "/core/settings?abschnitt="+k+"&notice=x" {
			t.Errorf("Schlüssel %s: %q", k, got)
		}
	}
}

// Quelltext-Wächter: keine Weiterleitung auf /core/settings, die den Abschnitt nicht trägt.
func TestCoreRedirectsKeepSection(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("keine Quelldateien: %v", err)
	}
	bare := regexp.MustCompile(`Redirect\(w, r, "/core/settings[?#"]`)
	wrapped := regexp.MustCompile(`Redirect\(w, r, coreSettingsBack\(r, `)
	found := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(b), "\n") {
			if bare.MatchString(line) {
				t.Errorf("%s:%d: Weiterleitung auf /core/settings ohne coreSettingsBack(r, …): %s", f, i+1, strings.TrimSpace(line))
			}
			if wrapped.MatchString(line) {
				found++
			}
		}
	}
	if found < 30 {
		t.Errorf("nur %d Weiterleitungen über coreSettingsBack gefunden", found)
	}
	// die zentralen Wege tragen den Abschnitt: Aktualisierung, Betriebssystem, Abmelden
	for f, want := range map[string]string{
		"maint_window.go": "abschnitt=updates",
		"os_updates.go":   "abschnitt=betriebssystem",
		"handler.go":      "abschnitt=abmelden",
		"maint_lock.go":   "abschnitt=betriebssystem",
	} {
		b, _ := os.ReadFile(f)
		if !strings.Contains(string(b), want) {
			t.Errorf("%s ohne %s", f, want)
		}
	}
}

// pdh-tree.js hängt den Abschnitt an POST-Formulare der Einstellungsseiten.
func TestTreeScriptSectionField(t *testing.T) {
	js := uiFile(t, "pdh-tree.js")
	for _, want := range []string{"name = 'abschnitt'", "kind === 'settings'", "'submit'"} {
		if !strings.Contains(js, want) {
			t.Errorf("pdh-tree.js ohne %q", want)
		}
	}
	i := strings.Index(js, "name = 'abschnitt'")
	if i < 0 {
		return
	}
	// die Bedingung für die Einstellungsbäume steht vor dem Feld (nur dort wirkt es)
	if j := strings.LastIndex(js[:i], "kind === 'settings'"); j < 0 || i-j > 800 {
		t.Error("Zusatz für abschnitt ist nicht auf data-wt-kind=settings beschränkt")
	}
}
