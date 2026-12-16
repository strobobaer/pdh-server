package web

import (
	"os/exec"
	"path/filepath"
	"testing"
)

// TestStaticScriptsParse: jedes eigene Skript unter web/static (und web/static/ui) ist gültiges
// JavaScript. Ein Einfügefehler in pdh-frame.js (Aufgabe 1.8) ließ das ganze Rahmen-Skript
// nicht laden, ohne dass ein Test es merkte.
func TestStaticScriptsParse(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht vorhanden")
	}
	var files []string
	for _, pat := range []string{"../../web/static/*.js", "../../web/static/ui/*.js"} {
		m, _ := filepath.Glob(pat)
		files = append(files, m...)
	}
	if len(files) == 0 {
		t.Fatal("keine Skripte gefunden")
	}
	for _, f := range files {
		if out, err := exec.Command(node, "--check", f).CombinedOutput(); err != nil {
			t.Errorf("%s: %v\n%s", filepath.Base(f), err, out)
		}
	}
}
