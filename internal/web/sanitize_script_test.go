package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// pdh-sanitize.js: Positivliste für Word-/Excel-Vorschau (Node, nachgebautes DOM).
func TestSanitizeScriptBehaviour(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	js := filepath.Join("..", "..", "web", "static", "ui", "pdh-sanitize.js")
	if out, err := exec.Command(node, filepath.Join("testdata", "sanitize_dom.js"), js).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// Die Vorschau setzt Fremd-HTML nie mit innerHTML ein, sondern nur über die Bereinigung.
func TestDocViewUsesSanitizer(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "widgets", "doc_view.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(string(b), "\r", "")
	for _, bad := range []string{"d.innerHTML = res.value", "d.innerHTML = X.utils.sheet_to_html"} {
		if strings.Contains(src, bad) {
			t.Errorf("doc_view.gohtml setzt Fremd-HTML ungeprüft ein: %s", bad)
		}
	}
	if strings.Count(src, "san(") < 2 || !strings.Contains(src, `uiURL "pdh-sanitize.js"`) {
		t.Error("doc_view.gohtml nutzt pdh-sanitize.js nicht für Word und Excel")
	}
}
