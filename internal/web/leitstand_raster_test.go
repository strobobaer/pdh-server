package web

import (
	"fmt"
	"strings"
	"testing"
)

// Alte Leitstände ohne Rasterangaben werden wie die Startseite eingerastet: Size 4 = volle
// Breite, die Höhe kommt aus der Tabelle je Baustein, nichts überlappt.
func TestLayoutBoardBlocksOldBoards(t *testing.T) {
	got := layoutBoardBlocks([]BoardBlock{{ID: "a", Type: "create", Size: 4}, {ID: "b", Type: "kennzahlen", Size: 2}, {ID: "c", Type: "links", Size: 2}, {ID: "d", Type: "vorgaenge", Size: 4}})
	want := []struct{ col, row, span, height, size int }{{1, 1, 12, 1, 4}, {1, 2, 6, 1, 2}, {7, 2, 6, 1, 2}, {1, 3, 12, 4, 4}}
	for i, w := range want {
		b := got[i]
		if b.Col != w.col || b.Row != w.row || b.Span != w.span || b.Height != w.height || b.Size != w.size {
			t.Errorf("%s: %+v, erwartet %+v", b.ID, b, w)
		}
	}
}

// Die Verwaltungsseite sendet nur Reihenfolge und Breite: Lage und Höhe bleiben, solange die
// Breite gleich ist; eine neue Breite gilt (neu eingerastet, Höhe bleibt).
func TestKeepBoardRaster(t *testing.T) {
	old := []BoardBlock{{ID: "a", Type: "vorgaenge", Size: 2, Col: 7, Row: 3, Span: 6, Height: 5}, {ID: "b", Type: "hinweis", Size: 1, Col: 1, Row: 1, Span: 3, Height: 2}}
	sent := []BoardBlock{{ID: "a", Type: "vorgaenge", Size: 2}, {ID: "b", Type: "hinweis", Size: 4}, {ID: "c", Type: "links", Size: 1}}
	got := keepBoardRaster(old, sent)
	if a := got[0]; a.Col != 7 || a.Row != 3 || a.Span != 6 || a.Height != 5 {
		t.Errorf("gleiche Breite verliert die Lage: %+v", a)
	}
	if b := got[1]; b.Span != 0 || b.Col != 0 || b.Height != 2 {
		t.Errorf("neue Breite: %+v", b)
	}
	if c := got[2]; c.Span != 0 || c.Height != 0 {
		t.Errorf("neuer Baustein: %+v", c)
	}
	out := sanitizeBoardBlocks(got)
	if out[1].Span != 12 || out[1].Size != 4 {
		t.Errorf("neue Breite nicht übernommen: %+v", out[1])
	}
}

// Der Editor schickt Kacheln mit Raster; gespeichert wird die Breite aus dem Raster, höchstens
// 40 Bausteine, unbekannte fallen weg, „Zurücksetzen“ gibt den Aufbau ab Werk.
func TestLeitRasterBlocks(t *testing.T) {
	got, err := leitRasterBlocks(false, []WidgetInstance{
		{ID: "x", Type: "hinweis", Size: 4, Col: 4, Row: 2, Span: 3, Height: 2, Config: map[string]string{"text": "Hallo", "bg": "rot"}},
		{ID: "y", Type: "gibtsnicht", Size: 1},
	}, nil)
	if err != nil || len(got) != 1 {
		t.Fatalf("%v %+v", err, got)
	}
	if g := got[0]; g.Size != 1 || g.Col != 4 || g.Row != 2 || g.Span != 3 || g.Height != 2 || g.Config["text"] != "Hallo" || g.Config["bg"] != "" {
		t.Errorf("Baustein: %+v", g)
	}
	var many []WidgetInstance
	for i := 0; i <= gridMaxTiles; i++ {
		many = append(many, WidgetInstance{ID: fmt.Sprint("h", i), Type: "hinweis", Size: 1})
	}
	if _, err := leitRasterBlocks(false, many, nil); err == nil || !strings.Contains(err.Error(), "40") {
		t.Errorf("41 Bausteine angenommen: %v", err)
	}
	reset, _ := leitRasterBlocks(true, nil, nil)
	if len(reset) != 3 || reset[0].Type != "create" || reset[0].Span != 12 {
		t.Errorf("Werksaufbau: %+v", reset)
	}
}

// K2: Ein Baustein ohne Lage kommt hinter seinen Vorgänger – nie in eine Lücke weiter oben,
// auch wenn er dort hineinpasste (die Reihenfolge alter Leitstände bleibt lesbar).
func TestLayoutBoardBlocksKeepsReadingOrder(t *testing.T) {
	got := layoutBoardBlocks([]BoardBlock{
		{ID: "a", Type: "hinweis", Size: 2},   // Zeile 1, Spalten 1–6, Höhe 2
		{ID: "b", Type: "vorgaenge", Size: 4}, // passt nicht neben a → Zeile 3
		{ID: "c", Type: "links", Size: 1},     // passte rechts neben a (Zeile 1) – darf nicht nach oben
	})
	if got[1].Row != 3 || got[1].Col != 1 {
		t.Errorf("b: %+v", got[1])
	}
	if got[2].Row < got[1].Row {
		t.Errorf("c rückt über seinen Vorgänger: %+v", got[2])
	}
}

// K3: 40 Bausteine mit voller Breite und größter Höhe überlappen nicht – der Leitstand wächst
// nach unten statt über den Rand zu stapeln.
func TestLayoutBoardBlocksFullRasterNoOverlap(t *testing.T) {
	var in []BoardBlock
	for i := 0; i < maxBoardBlocks; i++ {
		in = append(in, BoardBlock{ID: fmt.Sprint("w", i), Type: "webseite", Size: 4, Height: gridMaxHeight})
	}
	got := layoutBoardBlocks(in)
	seen := map[[2]int]string{}
	for _, b := range got {
		for r := b.Row; r < b.Row+b.Height; r++ {
			for c := b.Col; c < b.Col+b.Span; c++ {
				if o, ok := seen[[2]int{r, c}]; ok {
					t.Fatalf("%s überlappt %s in Zeile %d", b.ID, o, r)
				}
				seen[[2]int{r, c}] = b.ID
			}
		}
	}
	if last := got[len(got)-1]; last.Row != (maxBoardBlocks-1)*gridMaxHeight+1 {
		t.Errorf("letzter Baustein: %+v", last)
	}
}

// W2: Ziehen zum Anordnen auf der Verwaltungsseite wirkt – ab dem ersten umgestellten Baustein
// gilt die alte Lage nicht mehr, die Bausteine davor bleiben, wo sie sind.
func TestKeepBoardRasterReorder(t *testing.T) {
	old := []BoardBlock{
		{ID: "a", Type: "create", Size: 4, Col: 1, Row: 1, Span: 12, Height: 1},
		{ID: "b", Type: "vorgaenge", Size: 4, Col: 1, Row: 2, Span: 12, Height: 4},
		{ID: "c", Type: "zeitstrahl", Size: 4, Col: 1, Row: 6, Span: 12, Height: 3},
	}
	sent := []BoardBlock{{ID: "a", Type: "create", Size: 4}, {ID: "c", Type: "zeitstrahl", Size: 4}, {ID: "b", Type: "vorgaenge", Size: 4}}
	out := sanitizeBoardBlocks(keepBoardRaster(old, sent))
	if out[0].Row != 1 {
		t.Errorf("a verschoben: %+v", out[0])
	}
	if out[1].ID != "c" || out[1].Row != 2 || out[1].Height != 3 {
		t.Errorf("c nicht nach oben gerückt: %+v", out[1])
	}
	if out[2].ID != "b" || out[2].Row != 5 {
		t.Errorf("b nicht hinter c: %+v", out[2])
	}
	// gleiche Reihenfolge: alles bleibt
	same := sanitizeBoardBlocks(keepBoardRaster(old, []BoardBlock{{ID: "a", Type: "create", Size: 4}, {ID: "b", Type: "vorgaenge", Size: 4}, {ID: "c", Type: "zeitstrahl", Size: 4}}))
	if same[2].Row != 6 || same[1].Row != 2 {
		t.Errorf("unveränderte Reihenfolge verliert die Lage: %+v", same)
	}
}

// W3: Speichern, bevor der Kachelinhalt geladen war (oder nach einem gescheiterten Abruf), lässt
// Hinweistext, Webseite und andere Leitstände unverändert; mit geladenem Inhalt gilt das Gesendete,
// auch ein geleertes Feld.
func TestLeitRasterBlocksKeepsUnloadedSettings(t *testing.T) {
	old := []BoardBlock{
		{ID: "h", Type: "hinweis", Size: 2, Config: map[string]string{"text": "Achtung Stapler", "title": "Hinweis"}},
		{ID: "w", Type: "webseite", Size: 4, Config: map[string]string{"url": "https://example.com/vis", "height": "600", "reload": "5"}},
		{ID: "l", Type: "links", Size: 1, Config: map[string]string{"boards": "halle-2"}},
	}
	notLoaded := []WidgetInstance{
		{ID: "h", Type: "hinweis", Size: 2, Config: map[string]string{"title": "Hinweis"}},
		{ID: "w", Type: "webseite", Size: 4},
		{ID: "l", Type: "links", Size: 1},
	}
	got, err := leitRasterBlocks(false, notLoaded, old)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Config["text"] != "Achtung Stapler" || got[0].Config["title"] != "Hinweis" {
		t.Errorf("Hinweis verloren: %+v", got[0].Config)
	}
	if c := got[1].Config; c["url"] != "https://example.com/vis" || c["height"] != "600" || c["reload"] != "5" {
		t.Errorf("Webseite verloren: %+v", c)
	}
	if got[2].Config["boards"] != "halle-2" {
		t.Errorf("Andere Leitstände verloren: %+v", got[2].Config)
	}
	loaded := []WidgetInstance{
		{ID: "h", Type: "hinweis", Size: 2, Config: map[string]string{leitBodyLoaded: "1"}}, // Text bewusst geleert
		{ID: "w", Type: "webseite", Size: 4, Config: map[string]string{leitBodyLoaded: "1", "url": "/planner"}},
	}
	got, _ = leitRasterBlocks(false, loaded, old)
	if got[0].Config["text"] != "" || got[0].Config[leitBodyLoaded] != "" {
		t.Errorf("geleerter Text nicht übernommen: %+v", got[0].Config)
	}
	if c := got[1].Config; c["url"] != "/planner" || c["height"] != "" {
		t.Errorf("Webseite: %+v", c)
	}
}

// Jeder Baustein bekommt Lage und Lesereihenfolge (für die eine Spalte am Handy).
func TestBoardBlockStyles(t *testing.T) {
	st := boardBlockStyles([]BoardBlock{{Col: 7, Row: 1, Span: 6, Height: 1}, {Col: 1, Row: 1, Span: 6, Height: 2}, {Col: 1, Row: 3, Span: 12, Height: 1}})
	if !strings.HasPrefix(string(st[0]), "order:2;") || !strings.HasPrefix(string(st[1]), "order:1;") || !strings.HasPrefix(string(st[2]), "order:3;") {
		t.Errorf("Reihenfolge: %v", st)
	}
	if !strings.Contains(string(st[2]), "grid-column:1 / span 12") {
		t.Errorf("Lage: %s", st[2])
	}
}

// Der Katalog des Editors kennt jeden Baustein; nur „Dokumente“ nutzt die Auswahl der Startseite.
func TestLeitRasterDefsCoverBlocks(t *testing.T) {
	for _, d := range boardBlockDefs {
		w, ok := leitRasterDef(d.Type)
		if !ok {
			t.Errorf("%s fehlt im Katalog", d.Type)
			continue
		}
		if (w.Config == "docs") != (d.Type == "dokumente") {
			t.Errorf("%s: Einstellung %q", d.Type, w.Config)
		}
	}
}
