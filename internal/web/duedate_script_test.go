package web

import (
	"os/exec"
	"path/filepath"
	"testing"
)

// pdh-duedate.js: 409 ohne Rückfrage, 403 und 500 erscheinen als Meldung, die Eingabe bleibt (Node).
func TestDueDateScriptRefusals(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	js := filepath.Join("..", "..", "web", "static", "ui", "pdh-duedate.js")
	if out, err := exec.Command(node, filepath.Join("testdata", "duedate_dom.js"), js).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// Raute im Zeitplan auf einen freien Tag gezogen: Die Antwort auf die Rückfrage sendet die Anfrage noch einmal,
// ein Abbruch setzt die Raute zurück (Node).
func TestDueDateScriptMilestoneDrag(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	ui := filepath.Join("..", "..", "web", "static", "ui")
	if out, err := exec.Command(node, filepath.Join("testdata", "duedate_msplan.js"),
		filepath.Join(ui, "pdh-duedate.js"), filepath.Join(ui, "pdh-milestones.js")).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
