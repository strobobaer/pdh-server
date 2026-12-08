package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// pdh-camera.js: Kamera-Tasten nur mit Kamera, nur am Terminal (Node, gespielte Browser-Teile).
func TestCameraScriptBehaviour(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	js := filepath.Join("..", "..", "web", "static", "ui", "pdh-camera.js")
	if out, err := exec.Command(node, filepath.Join("testdata", "camera_dom.js"), js).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// Die Kamera-Tasten der Assistenten tragen die Markierung, „Bild wählen“ nicht; das Skript ist eingebunden.
func TestCameraMarkersAndInclude(t *testing.T) {
	read := func(rel string) string {
		b, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(string(b), "\r", "")
	}
	easy := read("web/templates/easy.gohtml")
	if !strings.Contains(easy, `ez-photo" data-needs-camera><i class="ti ti-camera">`) || strings.Contains(easy, `data-needs-camera><i class="ti ti-photo">`) {
		t.Error("easy.gohtml: Markierung falsch")
	}
	for _, rel := range []string{"web/templates/widgets/create_wizard.gohtml", "web/templates/widgets/completion_wizard.gohtml"} {
		if !strings.Contains(read(rel), "data-needs-camera") {
			t.Errorf("%s ohne Markierung", rel)
		}
	}
	for _, rel := range []string{"web/templates/widgets/frame_shared.gohtml", "web/templates/terminal.gohtml"} {
		if !strings.Contains(read(rel), `uiURL "pdh-camera.js"`) {
			t.Errorf("%s bindet pdh-camera.js nicht ein", rel)
		}
	}
	if !strings.Contains(read("web/templates/terminal.gohtml"), `<html lang="de" data-pdh-terminal`) {
		t.Error("terminal.gohtml ohne data-pdh-terminal")
	}
}
