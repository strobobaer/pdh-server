package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// pdh-image.js (0.82.127): Fotos verkleinern, Grenzen melden, Fänger für Dateifelder (Node, gespielter Browser).
func TestImageScriptBehaviour(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	js := filepath.Join("..", "..", "web", "static", "ui", "pdh-image.js")
	if out, err := exec.Command(node, filepath.Join("testdata", "image_dom.js"), js).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// Auswahl und Hochladen überlappen: eine alte Antwort leert das Feld einer neueren Auswahl nicht, die Namen für
// die Meldung bei 413 gehören zur jeweiligen Anfrage (pdh-attachments.js, pdh-upload.js).
func TestUploadRaceScript(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	ui := filepath.Join("..", "..", "web", "static", "ui")
	out, err := exec.Command(node, filepath.Join("testdata", "upload_race.js"),
		filepath.Join(ui, "pdh-image.js"), filepath.Join(ui, "pdh-attachments.js"), filepath.Join(ui, "pdh-upload.js")).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// Das Skript ist in beiden Rahmen eingebunden, die Grenzen und Texte stehen im Datenblock pdh-boot.
func TestImageScriptWired(t *testing.T) {
	shared := readStatic(t, "../../web/templates/widgets/frame_shared.gohtml")
	for _, want := range []string{`uiURL "pdh-image.js"`, `"upload" uploadBoot`,
		`(t "Datei zu groß (%s MB) – höchstens %s MB je Datei.")`, `(t "Zusammen zu groß (%s MB) – höchstens %s MB auf einmal.")`} {
		if !strings.Contains(shared, want) {
			t.Errorf("frame_shared.gohtml: %q fehlt", want)
		}
	}
	// Grenzen aus Go und Skript stimmen überein (die Vorgaben im Skript gelten nur ohne Datenblock)
	js := readStatic(t, "../../web/static/ui/pdh-image.js")
	for _, want := range []string{"boot.edge || 2560", "boot.maxFileMB || 20", "boot.maxTotalMB || 60"} {
		if !strings.Contains(js, want) {
			t.Errorf("pdh-image.js: %q fehlt", want)
		}
	}
	if uploadBoot()["maxFileMB"] != 20 || uploadBoot()["edge"] != 2560 || uploadBoot()["maxTotalMB"] != 60 {
		t.Errorf("uploadBoot: %v", uploadBoot())
	}
	// Eigenverkleinerer (1600 px) bleiben vom Fänger unberührt
	for _, rel := range []string{"easy.gohtml", "widgets/create_wizard.gohtml", "inventory_scan.gohtml"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", rel))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), "data-no-shrink") {
			t.Errorf("%s: data-no-shrink fehlt", rel)
		}
	}
}
