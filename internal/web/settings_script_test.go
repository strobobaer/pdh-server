package web

import (
	"os/exec"
	"path/filepath"
	"testing"
)

// Verhalten von pdh-settings.js mit pdh-edit.js im kleinen DOM-Gerüst (testdata/settings_dom.js):
// Speichern und Verwerfen aus dem Menüband, Nachfrage beim Weggehen, Aktionsformulare ohne Schritte,
// alte Anker der Core-Einstellungen.
func TestSettingsScriptBehaviour(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	dir := filepath.Join("..", "..", "web", "static", "ui")
	out, err := exec.Command(node, filepath.Join("testdata", "settings_dom.js"),
		filepath.Join(dir, "pdh-settings.js"), filepath.Join(dir, "pdh-edit.js")).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
