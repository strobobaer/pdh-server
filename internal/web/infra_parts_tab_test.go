package web

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// Reiter „Ersatzteile“ am Anlagenstamm (infra_parts_tab.go, 0.82.315): die Auswahl der Anlagen für die Stücklisten und die
// Anzeige des Fragments ohne Datenbank.

func TestInfraBomScope(t *testing.T) {
	flat := []InfraNodeView{
		{ID: "g", Name: "Halle", Type: "building"},
		{ID: "l1", ParentID: "g", Name: "Linie 1", Type: "line"},
		{ID: "l2", ParentID: "g", Name: "Linie 2 (Bau)", Type: "line", Locked: true},
		{ID: "p1", ParentID: "l1", Name: "Presse", Type: "plant"},
		{ID: "g2", ParentID: "g", Name: "Anbau", Type: "building"},
		{ID: "l3", ParentID: "g2", Name: "Linie 3", Type: "line"},
		{ID: "d1", ParentID: "p1", Name: "Sensor", Type: "device"},
	}
	got := infraBomScope(flat, "g")
	want := map[string]string{"g": "", "l1": "Linie 1", "g2": "Anbau", "l3": "Linie 3"}
	if len(got) != len(want) {
		t.Fatalf("Gebäude: %v, erwartet %v", got, want)
	}
	for k, v := range want {
		if g, ok := got[k]; !ok || g != v {
			t.Errorf("Gebäude: %s = %q (%v), erwartet %q", k, g, ok, v)
		}
	}
	// Unter einer Linie nichts: nur die Anlage selbst (keine Anlagen und Geräte darunter)
	if got := infraBomScope(flat, "l1"); len(got) != 1 {
		t.Errorf("Linie: %v", got)
	}
	if got := infraBomScope(flat, "p1"); len(got) != 1 {
		t.Errorf("Anlage: %v", got)
	}
}

func TestInfraPartsFragment(t *testing.T) {
	h := &Handler{tmpl: loadTestTemplates(t)}
	render := func(d infraPartsData) string {
		w := httptest.NewRecorder()
		h.renderFragment(w, "infra-parts", d)
		return w.Body.String()
	}
	d := infraPartsData{Lang: "de", ID: "a1",
		Boms: []infraBomRow{{ID: "b1", Name: "Wartungssatz P-12", Items: 3, Free: 1, Link: true}, {ID: "b2", Name: "Riemen", Via: "Linie 1", Items: 1}},
		Parts: []infraUsedPart{
			{PartID: "p1", Number: "R-100", Name: "Riemen", Unit: "Stk", QtyText: "4", Records: 2, Last: "01.12.2026", Link: true,
				Moves: []infraPartMove{{When: "01.12.2026 10:00", Who: "A B", Qty: "2", Title: "Störung: Band", URL: "/faults/f1"}}},
			{PartID: "p2", Number: "R-200", Name: "Lager", Unit: "Stk", QtyText: "1", Records: 1, Last: "02.12.2026", Kind: "original", KindLabel: "Originalteil", By: "C D"},
		}}
	body := render(d)
	for _, want := range []string{"Wartungssatz P-12", "nicht im Lager", "/inventory/boms?bom=b1", "Linie 1", "ip-sug", "Vorschlag", "R-100", "Originalteil", "Störung: Band", "/faults/f1", "Von den Einzelbuchungen siehst du nur deine eigenen"} {
		if !strings.Contains(body, want) {
			t.Errorf("Fragment ohne %q", want)
		}
	}
	// Die Zeile mit Bestätigung ist nicht gelb, die ohne schon
	if strings.Count(body, `class="ip-sug"`) != 1 {
		t.Errorf("gelbe Vorschlagszeilen: %d, erwartet 1", strings.Count(body, `class="ip-sug"`))
	}
	// ohne Recht keine Knöpfe zum Bestätigen und zum Anhängen
	for _, bad := range []string{"parts-confirm", "Stückliste anhängen oder anlegen", "Lagerbewegungen dieser Anlage"} {
		if strings.Contains(body, bad) {
			t.Errorf("Fragment zeigt ohne Recht %q", bad)
		}
	}
	d.CanConfirm, d.CanAttach, d.Others = true, true, true
	body = render(d)
	for _, want := range []string{"/infrastructure/a1/parts-confirm", `value="alternative"`, `value="clear"`, "Stückliste anhängen oder anlegen", "/inventory/movements?anlage=a1"} {
		if !strings.Contains(body, want) {
			t.Errorf("Fragment mit Recht ohne %q", want)
		}
	}
	if strings.Contains(body, "siehst du nur deine eigenen") {
		t.Error("Hinweis auf eigene Buchungen trotz Recht für fremde")
	}
	// Leer: Hinweise statt leerer Tabellen
	body = render(infraPartsData{Lang: "de", ID: "a1"})
	for _, want := range []string{"noch keine Stückliste", "noch kein Ersatzteil gebucht"} {
		if !strings.Contains(body, want) {
			t.Errorf("leerer Reiter ohne %q", want)
		}
	}
	// Fehler: nur die Meldung
	body = render(infraPartsData{Lang: "de", ID: "a1", Err: "kaputt"})
	if !strings.Contains(body, "kaputt") || strings.Contains(body, "data-infra-boms") {
		t.Errorf("Fehlerfall: %s", body)
	}
}
