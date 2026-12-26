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
