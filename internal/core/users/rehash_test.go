package users

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

// Neue Kennwort-Hashes entstehen nur über HashPassword (Kostenfaktor PasswordCost). Ein direkter Aufruf
// von bcrypt.GenerateFromPassword (außer in Tests und in rehash.go) würde die Kosten wieder verwässern.
func TestNoDirectBcryptHashing(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "vendor", ".superpowers":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") || filepath.Base(p) == "rehash.go" {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if strings.Contains(string(b), "bcrypt.GenerateFromPassword") {
			t.Errorf("%s hasht selbst – bitte users.HashPassword nutzen (Kostenfaktor %d)", p, PasswordCost)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestPasswordCostAndRehashDecision(t *testing.T) {
	h, err := HashPassword("Geheim-2026!")
	if err != nil {
		t.Fatal(err)
	}
	if c, _ := bcrypt.Cost(h); c != PasswordCost || PasswordCost != 12 {
		t.Fatalf("Kosten %d, erwartet 12", c)
	}
	if NeedsRehash(string(h)) {
		t.Error("Hash mit vollen Kosten soll nicht neu geschrieben werden")
	}
	old, _ := bcrypt.GenerateFromPassword([]byte("x"), bcrypt.MinCost)
	if !NeedsRehash(string(old)) {
		t.Error("Hash mit niedrigen Kosten soll neu geschrieben werden")
	}
	for _, s := range []string{"", "!gesperrt", "kein-hash"} {
		if NeedsRehash(s) {
			t.Errorf("%q darf nie neu geschrieben werden", s)
		}
	}
	if c, err := bcrypt.Cost([]byte(placeholderHash)); err != nil || c != PasswordCost {
		t.Errorf("Platzhalter: Kosten %d (%v), erwartet %d", c, err, PasswordCost)
	}
}
