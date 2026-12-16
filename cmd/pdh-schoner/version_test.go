package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"pdh/internal/schoner"
)

// sourceHash: SHA-256 über alle *.go (ohne Tests), pages/* und die .syso in cmd/pdh-schoner sowie
// internal/schoner/*.go (ohne Tests), sortiert nach Pfad. Textdateien mit LF, damit Zeilenenden
// (Windows/Git) den Wert nicht ändern.
func sourceHash(t *testing.T) string {
	t.Helper()
	var files []string
	for _, pat := range []string{"*.go", "pages/*", "*.syso", "../../internal/schoner/*.go"} {
		m, err := filepath.Glob(pat)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range m {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			if st, err := os.Stat(f); err == nil && !st.IsDir() {
				files = append(files, f)
			}
		}
	}
	sort.Strings(files)
	h := sha256.New()
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(f, ".syso") {
			b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
		}
		fmt.Fprintf(h, "%s %d\n", filepath.ToSlash(strings.TrimPrefix(f, "../../")), len(b))
		h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func TestSchonerSourceVersion(t *testing.T) {
	want := fmt.Sprintf("version=%s\nsha256=%s\n", schoner.ProgramVersion, sourceHash(t))
	if os.Getenv("PDH_SCHONER_STAND_UPDATE") == "1" {
		if err := os.WriteFile("QUELLSTAND", []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	b, err := os.ReadFile("QUELLSTAND")
	if err != nil {
		t.Fatalf("QUELLSTAND fehlt: %v", err)
	}
	got := strings.ReplaceAll(string(b), "\r\n", "\n")
	if got == want {
		return
	}
	if strings.HasPrefix(got, "version="+schoner.ProgramVersion+"\n") {
		t.Fatal("Programm geändert: Version in internal/schoner/schoner.go anheben, dann " +
			"`PDH_SCHONER_STAND_UPDATE=1 go test ./cmd/pdh-schoner -run TestSchonerSourceVersion`")
	}
	t.Fatal("QUELLSTAND passt nicht zur Version: `PDH_SCHONER_STAND_UPDATE=1 go test ./cmd/pdh-schoner -run TestSchonerSourceVersion`")
}

// Die eingecheckte .syso muss genau das sein, was winres/gen.go erzeugt.
func TestSysoUpToDate(t *testing.T) {
	out := filepath.Join(t.TempDir(), "neu.syso")
	cmd := exec.Command("go", "run", "cmd/pdh-schoner/winres/gen.go", out)
	cmd.Dir = filepath.Join("..", "..")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go run winres: %v\n%s", err, b)
	}
	neu, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	alt, err := os.ReadFile("rsrc_windows_amd64.syso")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(neu, alt) {
		t.Fatal("rsrc_windows_amd64.syso veraltet: `go run cmd/pdh-schoner/winres/gen.go` im Hauptverzeichnis, dann Quellstand neu schreiben")
	}
}
