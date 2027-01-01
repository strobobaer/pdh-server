package web

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Verhalten des Fensters „Unterbrechen“ (pdh-pause.js) und der Wartungs-Teile des Assistenten mit dem HTML der echten
// Vorlage (testdata/pause_dom.js).
func TestPauseScriptBehaviour(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	h := &Handler{tmpl: loadTestTemplates(t)}
	frag, err := h.fragment("completion-wizard", nil)
	if err != nil {
		t.Fatal(err)
	}
	html, script, ok := strings.Cut(frag, "<script>")
	if !ok {
		t.Fatal("Assistent ohne Skript")
	}
	fx := map[string]string{"wizard": regexp.MustCompile(`(?s)<style>.*?</style>`).ReplaceAllString(html, "")}
	fx["wizardJS"], _, _ = strings.Cut(script, "</script>")
	b, err := json.Marshal(fx)
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "fixtures.json")
	if err := os.WriteFile(f, b, 0o644); err != nil {
		t.Fatal(err)
	}
	ui := filepath.Join("..", "..", "web", "static", "ui")
	if out, err := exec.Command(node, filepath.Join("testdata", "pause_dom.js"), filepath.Join(ui, "pdh-pause.js"), filepath.Join(ui, "pdh-material.js"), f, filepath.Join(ui, "pdh-card-work.js")).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// Das Skript ist überall dabei, wo der Assistent steht.
func TestPauseAssets(t *testing.T) {
	for _, f := range []string{"widgets/frame_shared.gohtml", "global_dashboard.gohtml", "terminal.gohtml"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", filepath.FromSlash(f)))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), `<script src="{{uiURL "pdh-pause.js"}}"></script>`) {
			t.Errorf("%s ohne pdh-pause.js", f)
		}
	}
}

// Der Lauf für vergessene Abschnitte startet nur am führenden Server (nie am Spiegel).
func TestMaintSessionCloserOnlyActive(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "cmd", "server", "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(string(b), "\r\n", "\n")
	at := strings.Index(src, "StartMaintSessionCloser(")
	if at < 0 || strings.Count(src, "StartMaintSessionCloser(") != 1 {
		t.Fatal("StartMaintSessionCloser genau einmal starten")
	}
	from := strings.LastIndex(src[:at], "\n\tif !mirrorOn {")
	if from < 0 || strings.Contains(src[from+1:at], "\n\t}") {
		t.Fatal("StartMaintSessionCloser nur innerhalb von if !mirrorOn")
	}
}
