package web

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func boardReaderTestPages(t *testing.T) (full, plain string) {
	t.Helper()
	tmpl := loadTestTemplates(t)
	k := workKinds["fault"]
	cards := []workCard{
		{ID: "11111111-1111-4111-8111-111111111111", Title: "Presse steht", Status: "detected", Movable: true, MoveDirect: true},
		{ID: "22222222-2222-4222-8222-222222222222", Title: "Band quietscht", Status: "detected", Movable: true, Mine: true},
		{ID: "plan:u1", Title: "Anstehend", Status: "detected"}, // keine echte Kennung
	}
	// nur der Baustein des Boards (die ganze Seite hängt am Rahmen und ist für die DOM-Attrappe zu groß)
	one := func(a workArea) string {
		var b strings.Builder
		if err := tmpl.ExecuteTemplate(&b, "wa-board", a); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	full = one(workArea{Kind: k, Tab: "board", MoveOK: true, CanMoveAll: true,
		Board: []workCol{{workStatus: k.Flow[0], Cards: cards}, {workStatus: k.Flow[1]}}})
	plain = one(workArea{Kind: k, Tab: "board",
		Board: []workCol{{workStatus: k.Flow[0], Cards: cards}, {workStatus: k.Flow[1]}}})
	return full, plain
}

// Jede Karte nennt ihre Art (data-kind) – davon lädt der Lesebereich; das Board selbst bleibt unverändert (Golden).
func TestBoardReaderMarkup(t *testing.T) {
	full, plain := boardReaderTestPages(t)
	for name, page := range map[string]string{"mit Recht": full, "ohne Recht": plain} {
		if !strings.Contains(page, `class="kvp-board wa-board"`) || !strings.Contains(page, `data-id="11111111-1111-4111-8111-111111111111" data-kind="fault"`) {
			t.Errorf("%s: Board oder Karte ohne die Merkmale für den Lesebereich", name)
		}
	}
	if strings.Contains(plain, "data-wa-board=") {
		t.Error("ohne Recht darf das Board nicht ziehbar markiert sein")
	}
}

// pdh-board.js: Wirt, Auswahl, Texte, Gestaltung und Einbindung von pdh-feed.js in beiden Rahmen.
func TestBoardReaderWiring(t *testing.T) {
	js := uiFile(t, "pdh-board.js")
	for _, want := range []string{"setupReader", "wa-board-reader", "data-feed-host", "pdhFeed", "wa-reading", "T('Vorgänge gewählt')", "T('Öffnen')", "T('Meldungen des Vorgangs')"} {
		if !strings.Contains(js, want) {
			t.Errorf("pdh-board.js ohne %q", want)
		}
	}
	shared := readTemplate(t, "widgets/frame_shared.gohtml")
	for _, k := range []string{"Vorgänge gewählt", "Öffnen", "Meldungen des Vorgangs"} {
		if !strings.Contains(shared, `"`+k+`" (t "`+k+`")`) {
			t.Errorf("pdh-boot ohne Text %q", k)
		}
	}
	frame := readTemplate(t, "frame.gohtml")
	if i := strings.Index(frame, `uiURL "pdh-feed.js"`); i < 0 || strings.Contains(frame[strings.LastIndex(frame[:i], "\n"):i], "with .SideTree") {
		t.Error("frame.gohtml: pdh-feed.js muss auch ohne Baum geladen werden (Board)")
	}
	if strings.Contains(readTemplate(t, "base.gohtml"), "pdh-feed.js") {
		t.Error("der klassische Rahmen lädt pdh-feed.js nicht")
	}
	css := uiFile(t, "pdh.css")
	if !strings.Contains(css, ".wa-board-reader") || !strings.Contains(css, ".wa-reading") {
		t.Error("pdh.css ohne Regeln des Lesebereichs am Board")
	}
}

// Verhalten gegen die Attrappe des DOM mit dem HTML der echten Vorlage.
func TestBoardReaderBehaviour(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	full, plain := boardReaderTestPages(t)
	b, err := json.Marshal(map[string]string{"full": full, "plain": plain})
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "fixtures.json")
	if err := os.WriteFile(f, b, 0o644); err != nil {
		t.Fatal(err)
	}
	ui := filepath.Join("..", "..", "web", "static", "ui")
	if out, err := exec.Command(node, filepath.Join("testdata", "board_reader_dom.js"), filepath.Join(ui, "pdh-board.js"), f).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}