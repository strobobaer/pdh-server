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
	})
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
	if _, err := leitRasterBlocks(false, many); err == nil || !strings.Contains(err.Error(), "40") {
		t.Errorf("41 Bausteine angenommen: %v", err)
	}
	reset, _ := leitRasterBlocks(true, nil)
	if len(reset) != 3 || reset[0].Type != "create" || reset[0].Span != 12 {
		t.Errorf("Werksaufbau: %+v", reset)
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
