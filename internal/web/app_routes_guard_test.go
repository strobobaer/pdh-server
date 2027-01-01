package web

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// appOpenRoutes: Wege unter /api/app/v1 ohne Anmeldung – nur mit Begründung.
var appOpenRoutes = map[string]string{
	"Get /api/app/v1/server":        "Einstieg der App vor der Einrichtung: Name, Adressen, Versionen",
	"Get /api/app/v1/branding":      "Erscheinungsbild vor der Anmeldung",
	"Get /api/app/v1/departments":   "Abteilungsnamen zur Auswahl beim Anfragen des Zugangs",
	"Post /api/app/v1/requests":     "Zugang anfragen (noch kein Gerät), mit eigener Begrenzung",
	"Post /api/app/v1/setup":        "Einrichtungscode einlösen (noch kein Gerät), signiert mit dem neuen Schlüssel, mit Begrenzung und eigener Sperre bei Spiegel und Wartung (im Handler)",
	"Get /api/app/v1/requests/{id}": "Stand der Anfrage, signiert mit dem Schlüssel der Anfrage (im Handler)",
}

// TestAPIAppRoutesAreGuarded ist das Gegenstück zu TestAPIV1WritesAreGuarded: jeder Weg unter /api/app/v1 läuft durch die
// App-Anmeldung (Token, Signatur, Sperre), jeder schreibende zusätzlich durch den Schreibwächter (Spiegel, Wartung, Once).
func TestAPIAppRoutesAreGuarded(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "cmd", "server", "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`^\s*r\.(With\((.*)\)\.)?(Get|Post|Put|Patch|Delete|Handle|HandleFunc|Method|Route|Mount)\("(/api/app/[^"]*)"`)
	seen, used := 0, map[string]bool{}
	for _, line := range strings.Split(string(src), "\n") {
		if !strings.Contains(line, `"/api/app/`) {
			continue
		}
		m := re.FindStringSubmatch(line)
		if m == nil {
			t.Errorf("Weg in unbekannter Schreibweise: %s", strings.TrimSpace(line))
			continue
		}
		seen++
		with, method, key := m[2], m[3], m[3]+" "+m[4]
		if _, open := appOpenRoutes[key]; open {
			used[key] = true
			continue
		}
		if !strings.Contains(with, "webHandler.AppAuth") {
			t.Errorf("%s: ohne App-Anmeldung", key)
		}
		if method != "Get" && !strings.Contains(with, "webHandler.AppWrite") {
			t.Errorf("%s: schreibend ohne AppWrite", key)
		}
	}
	if seen < 20 {
		t.Errorf("nur %d Wege gefunden", seen)
	}
	for key := range appOpenRoutes {
		if !used[key] {
			t.Errorf("%s steht in der Ausnahmeliste, den Weg gibt es nicht", key)
		}
	}
}
