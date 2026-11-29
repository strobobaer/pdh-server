package web

import (
	"encoding/json"
	"testing"
)

// belegt: alle Zellen, die eine Kachel belegt – für die Überlappungsprüfung.
func cells(inst WidgetInstance) [][2]int {
	var out [][2]int
	for r := inst.Row; r < inst.Row+inst.Height; r++ {
		for c := inst.Col; c < inst.Col+inst.Span; c++ {
			out = append(out, [2]int{r, c})
		}
	}
	return out
}

// pruefeRaster: jede Kachel im Feld, keine doppelt belegte Zelle.
func pruefeRaster(t *testing.T, list []WidgetInstance) {
	t.Helper()
	used := map[[2]int]string{}
	for _, w := range list {
		if w.Col < 1 || w.Col > gridCols || w.Row < 1 || w.Row > gridMaxRows {
			t.Errorf("%s: Lage %d/%d außerhalb des Rasters", w.ID, w.Col, w.Row)
		}
		if w.Span < 1 || w.Span > gridCols || w.Height < 1 || w.Height > gridMaxHeight {
			t.Errorf("%s: Größe %dx%d außerhalb des Rasters", w.ID, w.Span, w.Height)
		}
		if w.Col+w.Span-1 > gridCols || w.Row+w.Height-1 > gridMaxRows {
			t.Errorf("%s: ragt über den Rand (%d/%d, %dx%d)", w.ID, w.Col, w.Row, w.Span, w.Height)
		}
		for _, cell := range cells(w) {
			if other, ok := used[cell]; ok {
				t.Errorf("%s und %s überlappen bei Zeile %d, Spalte %d", w.ID, other, cell[0], cell[1])
			}
			used[cell] = w.ID
		}
	}
}

func TestLayoutWidgetsPacks(t *testing.T) {
	list := []WidgetInstance{
		{ID: "a", Type: "stat_tickets", Size: 1}, // 3 Spalten
		{ID: "b", Type: "stat_faults", Size: 1},  // 3
		{ID: "c", Type: "list_mine", Size: 2},    // 6
		{ID: "d", Type: "vg_table", Size: 4},     // 12, 4 Zeilen hoch
		{ID: "e", Type: "note", Size: 1},         // 3
	}
	out := layoutWidgets(list)
	pruefeRaster(t, out)
	if out[0].Col != 1 || out[0].Row != 1 {
		t.Errorf("erste Kachel bei %d/%d, erwartet 1/1", out[0].Col, out[0].Row)
	}
	if out[3].Span != gridCols {
		t.Errorf("Size 4 = %d Spalten, erwartet %d", out[3].Span, gridCols)
	}
	if out[3].Height != 4 {
		t.Errorf("Tabelle %d Zeilen hoch, erwartet 4", out[3].Height)
	}
	// Keine Lücke vor der letzten Kachel: sie muss irgendwo in den ersten
	// Zeilen sitzen, nicht hinter der Tabelle.
	if out[4].Row > out[3].Row+out[3].Height {
		t.Errorf("Kachel e bei Zeile %d – Lücke gelassen", out[4].Row)
	}
}

func TestLayoutWidgetsKeepsGiven(t *testing.T) {
	list := []WidgetInstance{
		{ID: "a", Type: "stat_tickets", Col: 1, Row: 1, Span: 4, Height: 2},
		{ID: "b", Type: "stat_faults", Col: 7, Row: 1, Span: 6, Height: 3},
	}
	out := layoutWidgets(list)
	if out[0].Col != 1 || out[0].Row != 1 || out[0].Span != 4 || out[0].Height != 2 {
		t.Errorf("Kachel a verschoben: %+v", out[0])
	}
	if out[1].Col != 7 || out[1].Row != 1 || out[1].Span != 6 || out[1].Height != 3 {
		t.Errorf("Kachel b verschoben: %+v", out[1])
	}
}

func TestLayoutWidgetsOverlap(t *testing.T) {
	list := []WidgetInstance{
		{ID: "a", Type: "stat_tickets", Col: 1, Row: 1, Span: 6, Height: 2},
		{ID: "b", Type: "stat_faults", Col: 1, Row: 1, Span: 6, Height: 2}, // gleicher Platz
	}
	out := layoutWidgets(list)
	pruefeRaster(t, out)
	if out[0].Col != 1 || out[0].Row != 1 {
		t.Errorf("erste Kachel verlor ihren Platz: %+v", out[0])
	}
	if out[1].Col == out[0].Col && out[1].Row == out[0].Row {
		t.Errorf("zweite Kachel blieb auf demselben Platz: %+v", out[1])
	}
}

func TestLayoutWidgetsClampsSillyValues(t *testing.T) {
	list := []WidgetInstance{
		{ID: "a", Type: "stat_tickets", Col: 99, Row: -3, Span: 99, Height: 99},
		{ID: "b", Type: "stat_faults", Col: 0, Row: 0},
	}
	out := layoutWidgets(list)
	pruefeRaster(t, out)
	if out[0].Span > gridCols || out[0].Height > gridMaxHeight {
		t.Errorf("Größe nicht begrenzt: %+v", out[0])
	}
}

func TestLayoutWidgetsEmpty(t *testing.T) {
	if out := layoutWidgets(nil); out != nil {
		t.Errorf("leere Liste verändert: %+v", out)
	}
}

func TestSwapWidgets(t *testing.T) {
	// gleiche Größe: die Plätze tauschen
	gleich := layoutWidgets([]WidgetInstance{
		{ID: "a", Type: "stat_tickets", Size: 1},
		{ID: "b", Type: "stat_faults", Size: 1},
	})
	posA, posB := gleich[0].Col, gleich[1].Col
	out := swapWidgets(gleich, 0, 1)
	if out[0].Col != posB || out[1].Col != posA {
		t.Errorf("Tausch blieb aus: %+v", out)
	}
	pruefeRaster(t, out)

	// unterschiedliche Größe: nichts überlappt
	gross := layoutWidgets([]WidgetInstance{
		{ID: "a", Type: "vg_table", Size: 4},     // 12 Spalten
		{ID: "b", Type: "stat_tickets", Size: 1}, // 3 Spalten
	})
	out = swapWidgets(gross, 0, 1)
	pruefeRaster(t, out)
}

func TestSwapWidgetsBounds(t *testing.T) {
	list := layoutWidgets([]WidgetInstance{{ID: "a", Type: "stat_tickets", Size: 1}})
	for _, paar := range [][2]int{{0, 0}, {-1, 0}, {0, 5}, {5, 9}} {
		if out := swapWidgets(list, paar[0], paar[1]); len(out) != 1 || out[0].ID != "a" {
			t.Errorf("Tausch %v veränderte die Liste: %+v", paar, out)
		}
	}
}

func TestSanitizeWidgetsGrid(t *testing.T) {
	in := []WidgetInstance{
		{ID: "a", Type: "stat_tickets", Size: 2, Col: -1, Row: 500, Span: 40, Height: 9},
		{ID: "b", Type: "note", Size: 9},
		{ID: "c", Type: "unbekannt"},
	}
	out, err := sanitizeWidgets(in)
	if err != nil {
		t.Fatalf("unerwarteter Fehler: %v", err)
	}
	if len(out) != 2 {
		t.Fatalf("%d Widgets, erwartet 2 (unbekannte Art fällt weg)", len(out))
	}
	pruefeRaster(t, out)
	if out[0].Span < 1 || out[0].Span > gridCols {
		t.Errorf("Breite nicht begrenzt: %d", out[0].Span)
	}
	if out[1].Size < 1 || out[1].Size > 4 {
		t.Errorf("Size nicht auf 1–4 begrenzt: %d", out[1].Size)
	}
}

func TestSanitizeWidgetsTooMany(t *testing.T) {
	in := make([]WidgetInstance, maxWidgets+1)
	for i := range in {
		in[i] = WidgetInstance{Type: "note"}
	}
	if _, err := sanitizeWidgets(in); err == nil {
		t.Errorf("%d Widgets wurden angenommen", len(in))
	}
}

// Alte Stände (nur Size, keine Lage) bleiben vollständig und werden eingerastet.
func TestWidgetsOldFormatStaysValid(t *testing.T) {
	var alt []WidgetInstance
	raw := `[{"id":"d1","type":"stat_tickets","size":1},{"id":"d2","type":"vg_table","size":4}]`
	if err := json.Unmarshal([]byte(raw), &alt); err != nil {
		t.Fatalf("alter Stand nicht lesbar: %v", err)
	}
	out := layoutWidgets(alt)
	if len(out) != 2 {
		t.Fatalf("%d Widgets, erwartet 2", len(out))
	}
	pruefeRaster(t, out)
	if out[0].ID != "d1" || out[1].ID != "d2" {
		t.Errorf("Reihenfolge verändert: %+v", out)
	}
	if out[1].Span != 12 {
		t.Errorf("Size 4 ergab %d Spalten, erwartet 12", out[1].Span)
	}
}

// Die Lage überlebt den Weg durch JSON (Speichern und Laden).
func TestWidgetsLayoutRoundTrip(t *testing.T) {
	in := []WidgetInstance{
		{ID: "a", Type: "stat_tickets", Size: 1, Col: 4, Row: 2, Span: 5, Height: 3},
	}
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("nicht speicherbar: %v", err)
	}
	var back []WidgetInstance
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatalf("nicht lesbar: %v", err)
	}
	if len(back) != 1 || back[0].Col != 4 || back[0].Row != 2 || back[0].Span != 5 || back[0].Height != 3 {
		t.Errorf("Lage ging verloren: %s", string(data))
	}
}

func TestGridStyle(t *testing.T) {
	got := gridStyle(3, 2, 6, 4)
	want := "grid-column:3 / span 6;grid-row:2 / span 4"
	if got != want {
		t.Errorf("gridStyle = %q, erwartet %q", got, want)
	}
	if s := gridStyle(0, 0, 0, 0); s != "grid-column:0 / span 0;grid-row:0 / span 0" {
		t.Errorf("Nullwerte: %q", s)
	}
}

func TestItoa(t *testing.T) {
	for _, c := range []struct {
		in   int
		want string
	}{{0, "0"}, {1, "1"}, {9, "9"}, {10, "10"}, {40, "40"}, {-5, "0"}} {
		if got := itoa(c.in); got != c.want {
			t.Errorf("itoa(%d) = %q, erwartet %q", c.in, got, c.want)
		}
	}
}
