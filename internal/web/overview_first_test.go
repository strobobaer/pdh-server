package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"pdh/internal/modules/extsync"
)

// Übersicht zuerst (0.82.415): Abgleich-Profile zeigen im neuen Rahmen erst die gespeicherten Werte,
// die Formulare erst nach dem Stift; der klassische Rahmen bleibt wie bisher.
func TestSyncProfileOverviewThenEdit(t *testing.T) {
	tmpl := loadTestTemplates(t)
	p := &extsync.Profile{ID: "p1", Name: "ERP", TargetType: extsync.RefTicket, SourceSchema: "dbo", SourceTable: "Meldungen", KeyColumns: []string{"Nr"}}
	render := func(tab string, frame, editing bool) string {
		return renderPage(t, tmpl, "sync_profile", SyncProfileData{BaseData: BaseData{Lang: "de", NewFrame: frame}, P: p, Tab: tab,
			CanEdit: true, CanDelete: true, Editing: editing, TargetLabel: "Ticket",
			Source: &SyncSourceView{}, Maps: &SyncMapsView{}, Ops: &SyncOpsView{}})
	}
	for _, c := range []struct{ tab, form string }{
		{"source", "/sync/p1/source-web"}, {"source", "/sync/p1/logo-web"}, {"ops", "/sync/p1/interval-web"},
	} {
		if strings.Contains(render(c.tab, true, false), c.form) {
			t.Errorf("Übersicht %s: %s bedienbar", c.tab, c.form)
		}
		for _, out := range []string{render(c.tab, true, true), render(c.tab, false, false)} {
			if !strings.Contains(out, c.form) {
				t.Errorf("%s: %s fehlt im Bearbeiten bzw. klassisch", c.tab, c.form)
			}
		}
	}
	view, edit := render("maps", true, false), render("maps", true, true)
	if !strings.Contains(view, `<fieldset class="sy-ro" disabled>`) || strings.Contains(view, "Zuordnungen speichern") || strings.Contains(view, "/sync/p1/delete-web") {
		t.Error("Übersicht Zuordnungen: Felder, Speichern oder Löschen bedienbar")
	}
	if strings.Contains(edit, `class="sy-ro" disabled`) || !strings.Contains(edit, "Zuordnungen speichern") || !strings.Contains(edit, "tab=source&edit=1") {
		t.Error("Bearbeiten Zuordnungen: Formular oder Schritt-Verweis fehlt")
	}
}

func TestSyncListNewFormOnlyOnDemand(t *testing.T) {
	tmpl := loadTestTemplates(t)
	render := func(frame, neu bool) string {
		return renderPage(t, tmpl, "sync", SyncPageData{BaseData: BaseData{Lang: "de", NewFrame: frame}, CanEdit: true, New: neu,
			Connections: []syncOption{{Value: "c", Label: "ERP"}}})
	}
	if strings.Contains(render(true, false), "/sync/new-web") {
		t.Error("Übersicht: Anlegeformular offen")
	}
	if !strings.Contains(render(true, true), "/sync/new-web") || !strings.Contains(render(false, false), "/sync/new-web") {
		t.Error("Anlegeformular fehlt")
	}
}

func TestSyncBackStaysInFormOnError(t *testing.T) {
	if got := syncBack("p1", "source", "", "x"); !strings.Contains(got, "edit=1") {
		t.Errorf("Fehler: %s", got)
	}
	for _, got := range []string{syncBack("p1", "source", "ok", ""), syncBack("p1", "ops", "", "x")} {
		if strings.Contains(got, "edit=1") {
			t.Errorf("ohne Formular-Fehler zur Übersicht: %s", got)
		}
	}
}

// Menüband des Profils: der Stift nur mit Recht; ohne ihn sind die ändernden Tasten grau.
func TestSyncBandPen(t *testing.T) {
	h, connID := syncTestHandler(t, true)
	id := syncWithSource(t, h, connID)
	band := func(query string) (map[string]ribbonItem, *stdEdit) {
		b := &BaseData{Lang: "de", NewFrame: true}
		h.attachSyncFrame(httptest.NewRequest(http.MethodGet, "/sync/"+id+query, nil), b, nil, true, id)
		out := map[string]ribbonItem{}
		pa := pageActionsByPage(b)
		for _, g := range pa.Band {
			for _, it := range g.Items {
				out[it.Key] = it
			}
		}
		return out, pa.Std
	}
	view, std := band("?tab=maps")
	if view["sync-edit"].Href != "/sync/"+id+"?tab=maps&edit=1" || view["sync-delete"].Post != "" || view["sync-delete"].Why == "" || std.Item[stdSave].Why == "" {
		t.Errorf("Übersicht: %+v / %+v", view, std.Item)
	}
	edit, std := band("?tab=maps&edit=1")
	if _, ok := edit["sync-edit"]; ok || edit["sync-delete"].Post == "" || std.Item[stdCancel].Href != "/sync/"+id+"?tab=maps" {
		t.Errorf("Bearbeiten: %+v / %+v", edit, std.Item)
	}
	h.hasPermHook = func(_ *http.Request, p string) bool { return p == permSyncView }
	if none, _ := band(""); none["sync-edit"].Href != "" {
		t.Errorf("Stift ohne Recht: %+v", none["sync-edit"])
	}
}
