package users

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Passwörter werden an genau einer Stelle verglichen (password_policy.go: VerifyPassword und die
// Wiederverwendungsprüfung). Jeder weitere bcrypt-Vergleich wäre ein Weg an der Prüfung vorbei, die
// Fehler gleich behandelt (Platzhalter-Vergleich, gleiche Dauer) – auch die Bremse gegen Raten hängt
// an dieser Stelle.
func TestNoBcryptOutsidePolicy(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("keine Dateien gefunden: %v", err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || f == "password_policy.go" {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "bcrypt.CompareHashAndPassword") {
			t.Errorf("%s vergleicht ein Passwort selbst – bitte VerifyPassword (password_policy.go) nutzen", f)
		}
	}
}
