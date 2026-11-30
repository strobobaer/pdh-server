package web

// Anlage eines Projekts: Auswahl beim Anlegen und auf der Projektseite
// (Infra-Picker), Speichern nur der Anlage über POST /projects/{id}/infrastructure.

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestProjectCreateFormHasInfraPicker(t *testing.T) {
	tmpl := loadTestTemplates(t)
	out := renderPage(t, tmpl, "projects", ProjectsPageData{CanCreate: true})
	for _, want := range []string{`id="project-create-infra"`, `name="infrastructure_id"`, `data-infra-picker`, `payload.infrastructure_id=fd.get('infrastructure_id')`} {
		if !strings.Contains(out, want) {
			t.Errorf("Formular „Projekt erstellen“ ohne %q", want)
		}
	}
}

func TestProjectDetailInfraCard(t *testing.T) {
	tmpl := loadTestTemplates(t)
	const pid = "0190a000-0000-7000-8000-000000000001"
	const infra = "0190a000-0000-7000-8000-0000000000aa"
	p := ProjectView{ID: pid, Name: "P", InfraID: infra, InfraName: "Presse 3"}
	with := renderPage(t, tmpl, "project_detail", ProjectDetailData{Project: p, CanEdit: true})
	for _, want := range []string{
		`hx-post="/projects/` + pid + `/infrastructure"`,
		`id="project-infra-id"`,
		`value="` + infra + `" data-initial="` + infra + `"`,
		"Presse 3",
	} {
		if !strings.Contains(with, want) {
			t.Errorf("Projektseite mit projects.edit ohne %q", want)
		}
	}
	without := renderPage(t, tmpl, "project_detail", ProjectDetailData{Project: p})
	if strings.Contains(without, "/infrastructure\"") || strings.Contains(without, `id="project-infra-id"`) {
		t.Error("ohne projects.edit: Anlagen-Auswahl sichtbar")
	}
	if !strings.Contains(without, "Presse 3") {
		t.Error("ohne projects.edit: Anlage nicht angezeigt")
	}
}

// Ohne Recht oder mit ungültiger Kennung wird nichts gespeichert (keine Datenbank nötig).
func TestProjectInfraWebRejects(t *testing.T) {
	h := &Handler{} // ohne rbac: hasPermRec ist immer falsch
	r := chi.NewRouter()
	r.Post("/projects/{id}/infrastructure", h.ProjectInfraWeb)
	do := func(id, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/projects/"+id+"/infrastructure", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	if rec := do("kein-uuid", "infrastructure_id="); rec.Code != http.StatusBadRequest {
		t.Errorf("ungültige Projekt-Kennung: %d", rec.Code)
	}
	if rec := do("0190a000-0000-7000-8000-000000000001", "infrastructure_id="); rec.Code != http.StatusForbidden {
		t.Errorf("ohne projects.edit: %d", rec.Code)
	}
	// htmx tauscht 4xx nicht aus: als htmx-Anfrage kommt die Meldung mit 200,
	// der eigentliche Status steht in X-PDH-Status
	req := httptest.NewRequest(http.MethodPost, "/projects/0190a000-0000-7000-8000-000000000001/infrastructure", strings.NewReader("infrastructure_id="))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("X-PDH-Status") != "403" || !strings.Contains(rec.Body.String(), "Keine Berechtigung") {
		t.Errorf("htmx ohne Recht: %d %q %s", rec.Code, rec.Header().Get("X-PDH-Status"), rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "var(--err)") || strings.Contains(rec.Body.String(), "var(--red)") {
		t.Errorf("Meldung ohne Token --err: %s", rec.Body.String())
	}
}

// Enter im Suchfeld der Anlagen-Auswahl darf das Formular nicht absenden.
func TestProjectInfraPickerEnterDoesNotSubmit(t *testing.T) {
	tmpl := loadTestTemplates(t)
	const guard = `event.target.matches('[data-infra-filter]'))event.preventDefault()`
	create := renderPage(t, tmpl, "projects", ProjectsPageData{CanCreate: true})
	detail := renderPage(t, tmpl, "project_detail", ProjectDetailData{Project: ProjectView{ID: "0190a000-0000-7000-8000-000000000001", Name: "P"}, CanEdit: true})
	for name, out := range map[string]string{"Projekt erstellen": create, "Karte Anlage": detail} {
		if !strings.Contains(out, guard) {
			t.Errorf("%s: Enter im Suchfeld nicht abgefangen", name)
		}
	}
	if !strings.Contains(detail, `id="project-infra-result" style="font-size:var(--fs-xs);margin-bottom:var(--sp-2)"`) {
		t.Error("Karte Anlage mit festen Werten statt Tokens")
	}
}

func TestMayUseProjectAssetRejectsBadID(t *testing.T) {
	h := &Handler{assetGuardHook: func(*http.Request, string, string) bool { return true }}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/projects/", nil)
	if h.MayUseProjectAsset(req, "x; DROP TABLE") {
		t.Error("ungültige Anlagen-Kennung erlaubt")
	}
	if h.MayUseProjectAsset(req, "0190a000-0000-7000-8000-0000000000aa") {
		t.Error("ohne Benutzer erlaubt")
	}
}
