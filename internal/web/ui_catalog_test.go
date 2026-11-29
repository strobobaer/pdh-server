package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Seite „Gestaltung“ (Bausteinkatalog): nur mit system.ui_defaults, zeigt die
// Gestaltungswerte und Grundbausteine; der Menüeintrag erscheint nur mit dem Recht.
func TestUICatalogPerm(t *testing.T) {
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return false }}
	rec := httptest.NewRecorder()
	h.UICatalogPage(rec, httptest.NewRequest("GET", "/admin/gestaltung", nil))
	if rec.Code != http.StatusForbidden {
		t.Errorf("ohne Recht: HTTP %d", rec.Code)
	}

	out := renderPage(t, loadTestTemplates(t), "ui_catalog", UICatalogData{BaseData: BaseData{Page: "ui-catalog", Title: "Gestaltung"}})
	for _, want := range []string{"<h2>Farben</h2>", "<h2>Abstände</h2>", "<h2>Schrift</h2>", "<h2>Ecken und Schatten</h2>", "<h2>Bausteine</h2>",
		"var(--accent)", "--ok-soft", "var(--sp-2)", "var(--fs-xl)", "var(--r-m)", `class="btn btn-primary"`, `class="badge b-green"`, `class="rec-tabs"`} {
		if !strings.Contains(out, want) {
			t.Errorf("Gestaltung enthält %q nicht", want)
		}
	}

	if strings.Contains(out, "ZgotmplZ") {
		t.Error("Stilangabe von html/template verworfen (ZgotmplZ)")
	}

	d, ok := navDefByKey("ui-catalog")
	if !ok || d.Href != "/admin/gestaltung" || d.Page != "ui-catalog" || d.group != "admin" {
		t.Fatalf("Menüeintrag: %+v", d)
	}
	if !d.show(&BaseData{navCan: func(p string) bool { return p == permUIDefaults }}) || d.show(&BaseData{navCan: func(string) bool { return false }}) {
		t.Error("Menüeintrag hängt nicht am Recht system.ui_defaults")
	}
}

// Karte „Menü zuordnen“ (nav_assignment.go): je Bereich seine Einträge als
// Auswahl, dazu die Zeilen ohne Bereich.
func TestUICatalogMenueZuordnenRendert(t *testing.T) {
	h := &Handler{tmpl: loadTestTemplates(t)}
	d := UICatalogData{BaseData: BaseData{Lang: "de", NewFrame: true}, FirmFrame: "new"}
	d.NavAreas, d.NavOutside, d.NavAreaOptions = h.navAssignViews(&d.BaseData, defaultNavAssignment())

	if len(d.NavAreas) != len(navAreaDefs) {
		t.Fatalf("%d Bereiche, erwartet %d", len(d.NavAreas), len(navAreaDefs))
	}
	html := renderPage(t, h.tmpl, "ui_catalog", d)
	for _, want := range []string{
		"Menü zuordnen",
		`action="/admin/gestaltung/zuordnen"`,
		`name="area.start"`,
		`name="item.faults.area"`,
		`name="item.faults.pos"`,
		"Zuordnung speichern",
		`action="/admin/gestaltung/zuordnen/reset"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("%q fehlt in der Seite", want)
		}
	}
	// Jeder Menüeintrag steht genau einmal als Auswahl im Formular (geteilte
	// Einträge wie die Zeiterfassung entsprechend öfter).
	for _, def := range navDefs {
		want := 1
		if navSharedItems[def.Key] {
			want = 2
		}
		if got := strings.Count(html, `name="item.`+def.Key+`.area"`); got != want {
			t.Errorf("%s: %d Auswahlen, erwartet %d", def.Key, got, want)
		}
	}
}

// Ohne Einträge außerhalb der Bereiche entfällt der Block „Ohne Bereich“.
func TestUICatalogOhneBereichNurBeiBedarf(t *testing.T) {
	h := &Handler{tmpl: loadTestTemplates(t)}
	d := UICatalogData{BaseData: BaseData{Lang: "de", NewFrame: true}}
	d.NavAreas, d.NavOutside, d.NavAreaOptions = h.navAssignViews(&d.BaseData, navAssignment{
		Areas: []navAssignedArea{{Key: "start", Items: []string{"dashboard"}}},
	})
	if html := renderPage(t, h.tmpl, "ui_catalog", d); strings.Contains(html, "Ohne Bereich") {
		t.Error("Block „Ohne Bereich“ ohne solche Einträge")
	}
}
