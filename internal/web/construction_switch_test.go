package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Projektmodus schalten (Aufgabe 10): Solange der Schalter aus ist (constructionCardFor und
// constructionCreateOptions liefern dann nichts), steht auf der Anlagenseite und der Seite
// Infrastruktur nichts davon im HTML – weder Karte noch Haken noch Adressen der neuen Wege.
func TestConstructionSwitchHiddenRender(t *testing.T) {
	const id = "0190a000-0000-7000-8000-0000000000d1"
	marks := []string{"Projektmodus", "/construction", `name="construction"`, "construction_project_id", "construction-card"}
	for _, frame := range []bool{false, true} {
		name := map[bool]string{false: "klassisch", true: "neuer Rahmen"}[frame]
		detail := func(card constructionCard) string {
			d := InfraDetailData{Node: InfraNodeView{ID: id, Name: "Linie 4"}, ConstructionCard: card}
			d.CanEditInfra = true
			d.NewFrame = frame
			d.Look = d.Brand.DefaultLook()
			return renderFrameForTest(t, "infra_detail", d)
		}
		page := func(c constructionCreateView) string {
			d := InfraPageData{Types: infraTypes, ConstructionCreate: c}
			d.CanEditInfra = true
			d.NewFrame = frame
			d.Look = d.Brand.DefaultLook()
			return renderFrameForTest(t, "infrastructure", d)
		}
		// Schalter aus: leere Karte und kein Haken
		for what, html := range map[string]string{"Anlagenseite": detail(constructionCard{}), "Infrastruktur": page(constructionCreateView{})} {
			for _, bad := range marks {
				if strings.Contains(html, bad) {
					t.Errorf("%s, %s, Schalter aus: %q steht im HTML", name, what, bad)
				}
			}
		}
		// Schalter an: Karte mit Vorschau-Knopf bzw. Haken
		on := detail(constructionCard{Show: true, CanSwitch: true, InfraID: id, Projects: []constructionProjectOption{{ID: "p1", Name: "Neubau"}}, CanCreateProject: true})
		for _, want := range []string{`id="construction-card"`, "Projektmodus", `/infrastructure/` + id + `/construction/preview`, `action="/infrastructure/` + id + `/construction"`, "Neubau", `name="new_project_name"`} {
			if !strings.Contains(on, want) {
				t.Errorf("%s, Anlagenseite, Schalter an: %q fehlt", name, want)
			}
		}
		running := detail(constructionCard{Show: true, CanSwitch: true, On: true, Handover: &handoverList{}, InfraID: id, ProjectID: "p1", Project: "Neubau", Since: "07.12.2026 10:00"})
		if !strings.Contains(running, `/infrastructure/`+id+`/construction/off`) || strings.Contains(running, "/construction/preview") {
			t.Errorf("%s, Anlage im Bau: Beenden fehlt oder Einschalten sichtbar", name)
		}
		create := page(constructionCreateView{Show: true, Projects: []constructionProjectOption{{ID: "p1", Name: "Neubau"}}})
		for _, want := range []string{`name="construction"`, `name="construction_project_id"`, "Neubau"} {
			if !strings.Contains(create, want) {
				t.Errorf("%s, Infrastruktur, Schalter an: %q fehlt", name, want)
			}
		}
	}
}

// TestConstructionForgetPath: Nach welchen schreibenden Aufrufen der Stand der Anlagen im Bau
// verworfen wird (ConstructionForgetMiddleware).
func TestConstructionForgetPath(t *testing.T) {
	const id = "0190a000-0000-7000-8000-0000000000d1"
	yes := []string{
		"/infrastructure", "/infrastructure/" + id + "/move", "/infrastructure/" + id + "/edit", "/infrastructure/" + id + "/construction",
		"/infrastructure/" + id + "/construction/off", "/api/v1/infrastructure/" + id, "/projects/" + id + "/members",
		"/api/v1/projects/" + id + "/edit", "/records/project/" + id + "/people", "/records/project/" + id + "/group",
		"/admin/groups", "/admin/groups/" + id + "/delete", "/users/" + id + "/groups", "/api/v1/users/" + id,
		"/ki-vorschlag/" + id + "/uebernehmen", // KI-Vorschlag legt Unteranlagen an (Aufgabe 10, klein 7)
	}
	for _, p := range yes {
		if !constructionForgetPath("POST", p) {
			t.Errorf("POST %s verwirft den Stand nicht", p)
		}
	}
	for _, p := range []string{"/tickets/" + id + "/edit", "/records/fault/" + id + "/people", "/projectsx", "/admin/roles"} {
		if constructionForgetPath("POST", p) {
			t.Errorf("POST %s verwirft den Stand unnötig", p)
		}
	}
	if constructionForgetPath("GET", "/infrastructure/"+id) || constructionForgetPath("HEAD", "/projects") {
		t.Error("lesende Aufrufe verwerfen den Stand")
	}
	if !constructionForgetPath("DELETE", "/infrastructure/"+id) || !constructionForgetPath("PUT", "/records/project/"+id+"/group") {
		t.Error("DELETE/PUT verwerfen den Stand nicht")
	}
}

// TestConstructionForgetOnlyOnSuccess: Eine abgelehnte oder gescheiterte Anfrage (Status 400 und
// höher) ändert nichts und verwirft den Stand nicht – sonst erzwänge jede beliebige abgewiesene
// Anfrage ein Neuladen (Aufgabe 10, klein 8).
func TestConstructionForgetOnlyOnSuccess(t *testing.T) {
	const id = "0190a000-0000-7000-8000-0000000000d1"
	for _, c := range []struct {
		status    int
		wantStale bool
	}{{http.StatusOK, true}, {http.StatusSeeOther, true}, {http.StatusForbidden, false}, {http.StatusInternalServerError, false}} {
		h := &Handler{construction: &constructionCache{}}
		mw := h.ConstructionForgetMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(c.status) }))
		mw.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/infrastructure/"+id+"/move", nil))
		h.construction.mu.Lock()
		got := h.construction.stale
		h.construction.mu.Unlock()
		if got != c.wantStale {
			t.Errorf("Status %d: Stand verworfen %v, erwartet %v", c.status, got, c.wantStale)
		}
	}
}
