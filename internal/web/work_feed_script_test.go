package web

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Verhalten von pdh-feed.js (testdata/feed_dom.js) mit dem HTML der echten Vorlage: veraltete
// Antworten werden verworfen, Fehler und fremde Seiten ergeben einen Hinweis, Umschaltpunkt 1200 px.
func TestFeedScriptBehaviour(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	ask := feedTestData()
	ask.ID = "idA"
	ask.CanComplete, ask.Posted, ask.PostedText = true, "resolution", "Lichtschranke neu justiert"
	b, err := json.Marshal(map[string]string{"feed": feedRender(t, "wa-feed", feedTestData()), "ask": feedRender(t, "wa-feed", ask)})
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "fixtures.json")
	if err := os.WriteFile(f, b, 0o644); err != nil {
		t.Fatal(err)
	}
	ui := filepath.Join("..", "..", "web", "static", "ui")
	if out, err := exec.Command(node, filepath.Join("testdata", "feed_dom.js"), filepath.Join(ui, "pdh-feed.js"), f).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// Der Assistent nimmt die eingetragene Lösung als Vorbelegung des Kommentars.
func TestWizardTakesPrefilledComment(t *testing.T) {
	if w := readTemplate(t, "widgets/completion_wizard.gohtml"); !strings.Contains(w, "typeof opts.comment === 'string' ? opts.comment : ''") {
		t.Error("completion_wizard.gohtml übernimmt opts.comment nicht")
	}
}

// Der Lesebereich hängt an pdh-tree.js: Umschaltpunkt, Wirt, Neuaufbau beim Wechsel der Breite, Skript
// und Texte in beiden Rahmen.
func TestFeedReaderWiring(t *testing.T) {
	js := uiFile(t, "pdh-tree.js")
	for _, want := range []string{"pdhFeed", "wa-reader", "data-feed-host", "(min-width:1200px)", "'change'", "wa-reading"} {
		if !strings.Contains(js, want) {
			t.Errorf("pdh-tree.js ohne %q", want)
		}
	}
	frame := readTemplate(t, "frame.gohtml")
	if i, j := strings.Index(frame, `uiURL "pdh-feed.js"`), strings.Index(frame, `uiURL "pdh-tree.js"`); i < 0 || j < i {
		t.Error("frame.gohtml: pdh-feed.js muss vor pdh-tree.js eingebunden sein")
	}
	shared := readTemplate(t, "widgets/frame_shared.gohtml")
	if !strings.Contains(shared, `"Die Meldungen konnten nicht geladen werden."`) {
		t.Error("pdh-boot ohne Text für den Lesebereich")
	}
	css := uiFile(t, "worktree.css")
	if !strings.Contains(css, ".wa-reader") || !strings.Contains(css, "min-width:1200px") {
		t.Error("worktree.css ohne Lesebereich ab 1200 px")
	}
}
