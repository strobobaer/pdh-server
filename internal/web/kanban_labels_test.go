package web

import "testing"

func TestKanbanLabelSizes(t *testing.T) {
	s := kanbanLabelSize()
	if cols, rows := kanbanPerSheet(s); cols != 2 || rows != 2 {
		t.Errorf("mitgelieferte Karte: %d × %d je Bogen", cols, rows)
	}
	big, _ := labelSizeFor("", 210, 297)
	if cols, rows := kanbanPerSheet(big); cols != 1 || rows != 1 {
		t.Errorf("Karte größer als die Fläche: %d × %d", cols, rows)
	}

	l := labelLayout{Elements: []labelElement{{Key: "name", X: 10, Y: 20, W: 60, H: 30, Size: 20, Visible: true}}}
	// gleichmäßig: der engere Maßstab (Höhe 32/128) gilt für beide Richtungen
	got := fitLayout(l, s, 57, 32).Elements[0]
	if got.X != 2.5 || got.Y != 5 || got.W != 15 || got.H != 7.5 || got.Size != 5 {
		t.Errorf("verkleinert: %+v", got)
	}
	if got := fitLayout(l, s, 100, 150).Elements[0]; got != l.Elements[0] {
		t.Errorf("nie vergrößern: %+v", got)
	}
	if l.Elements[0].W != 60 {
		t.Error("Vorlage verändert")
	}
}

// Auf dem A4-Bogen wird eine Vorlage, die größer als die Druckfläche ist, verkleinert.
func TestKanbanSheetFit(t *testing.T) {
	l := labelLayout{Elements: []labelElement{{Key: "name", X: 10, Y: 20, W: 60, H: 30, Size: 20, Visible: true}}}
	big, _ := labelSizeFor("", 210, 297)
	s, got := kanbanSheetFit(big, l)
	if s.W > kanbanSheetW || s.H > kanbanSheetH || got.Elements[0].W >= 60 {
		t.Errorf("zu groß: %.1f × %.1f, %+v", s.W, s.H, got.Elements[0])
	}
	card := kanbanLabelSize()
	if s, got := kanbanSheetFit(card, l); s != card || got.Elements[0] != l.Elements[0] {
		t.Errorf("passende Größe verändert: %+v %+v", s, got.Elements[0])
	}
}

// Das Leerzeichen hinter dem Präfix bleibt, auch nach dem Speichern einer Vorlage.
func TestLabelPrefixKeepsSpace(t *testing.T) {
	l := defaultKindLayout("kanban", kanbanLabelSize())
	l.sanitizeFor("kanban", kanbanLabelSize())
	it := labelItem{Values: map[string]string{"no": "1/2"}}
	for _, e := range l.Elements {
		if e.Key == "no" && e.text(it) != "Kanban-Karte 1/2" {
			t.Errorf("Präfix: %q", e.text(it))
		}
	}
}
