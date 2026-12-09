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
// Antworten werden verworfen, Fehler und fremde Seiten ergeben einen Hinweis, drei Spalten, Fenster „Neue Meldung“.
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

// Der Lesebereich hängt an pdh-tree.js: Wirt in der aufgeklappten Zeile, Skript
// und Texte in beiden Rahmen.
func TestFeedReaderWiring(t *testing.T) {
	js := uiFile(t, "pdh-tree.js")
	for _, want := range []string{"pdhFeed", "data-feed-host"} {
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
	if css := uiFile(t, "pdh-feed.css"); !strings.Contains(css, "container-type:inline-size") {
		t.Error("pdh-feed.css ohne Container für die drei Spalten")
	}
}

// Layout und Fenster in beiden Seitenköpfen mit Lesebereich (neuer Rahmen und Leitstand): drei Spalten über
// der Containerbreite, für Gäste zwei, auf dem Handy volle Breite, Stil und Skript eingebunden.
func TestFeedLayoutAndWindowInBothHosts(t *testing.T) {
	css := uiFile(t, "pdh-feed.css")
	for _, want := range []string{
		"@container (min-width:760px){.wa-cols{grid-template-columns:minmax(0,1fr) minmax(0,1.4fr) minmax(0,1fr)}",
		".wa-feed[data-wa-guest] .wa-cols{grid-template-columns:minmax(0,1fr) minmax(0,1.4fr)}",
		"@media (max-width:600px){.wa-new-dlg{max-width:none;width:calc(100vw - 2*var(--sp-2));margin:auto}}",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("pdh-feed.css ohne %q", want)
		}
	}
	for _, host := range []string{"frame.gohtml", "global_dashboard.gohtml"} {
		src := readTemplate(t, host)
		for _, want := range []string{`uiURL "pdh-feed.css"`, `uiURL "pdh-feed.js"`} {
			if !strings.Contains(src, want) {
				t.Errorf("%s ohne %s", host, want)
			}
		}
	}
	js := uiFile(t, "pdh-feed.js")
	if !strings.Contains(js, "showModal") || !strings.Contains(js, "dialog.wa-new-dlg") {
		t.Error("pdh-feed.js ohne Fenster „Neue Meldung“")
	}
}