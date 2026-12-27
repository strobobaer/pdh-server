//go:build integration

// Etiketten-Aktionen im Design-Arbeitsplatz (0.82.460).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run "LabelActions|DesignLabelActions" ./internal/web/
package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

func labelActsRouter(e *protoEnv) func(uid, method, target string, form url.Values) *httptest.ResponseRecorder {
	rt := chi.NewRouter()
	rt.Get("/design", e.h.DesignWorkplace)
	rt.Post("/labels/designer", e.h.LabelTemplateCreateWeb)
	rt.Post("/labels/designer/{id}/rename", e.h.LabelTemplateRenameWeb)
	rt.Post("/labels/designer/{id}/default", e.h.LabelTemplateDefaultWeb)
	rt.Post("/labels/designer/{id}/clear-size", e.h.LabelTemplateClearSizeWeb)
	rt.Post("/labels/designer/{id}/delete", e.h.LabelTemplateDeleteWeb)
	return func(uid, method, target string, form url.Values) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, e.req(uid, method, target, form))
		return w
	}
}

func TestLabelActionsReturnToDesign(t *testing.T) {
	e := newProtoEnv(t)
	e.must(os.Chdir(e.cwd + "/../..")) // render liest web/templates relativ zum Arbeitsordner
	admin := e.person("lad", "", "design.view", "design.edit", "forms.labels", "inventory.admin")
	e.warm()
	t.Cleanup(func() { cleanLabelTemplates(e.pool, e.sfx) })
	do := labelActsRouter(e)
	newID := func(w *httptest.ResponseRecorder) string {
		t.Helper()
		loc := w.Header().Get("Location")
		id := strings.TrimSuffix(strings.TrimPrefix(loc, "/design/d/"), "/edit")
		if w.Code != http.StatusSeeOther || !isUUIDString(id) || loc != "/design/d/"+id+"/edit" {
			t.Fatalf("anlegen: %d %s", w.Code, loc)
		}
		return id
	}
	id := newID(do(admin, "POST", "/labels/designer", url.Values{"back": {"design"}, "kind": {"part"}, "name": {"Fach " + e.sfx}, "size": {"a4-70x37"}}))
	newID(do(admin, "POST", "/labels/designer", url.Values{"back": {"design"}, "kind": {"part"}, "from": {id}, "name": {"Kopie " + e.sfx}}))

	for _, c := range []struct {
		action, doc string
		form        url.Values
	}{
		{"rename", id, url.Values{"name": {"Neu " + e.sfx}}},
		{"default", id, url.Values{"on": {"1"}}},
		{"default", id, url.Values{"on": {"0"}}},
		{"clear-size", id, url.Values{}},
		{"delete", "", url.Values{}},
	} {
		c.form.Set("back", "design")
		w := do(admin, "POST", "/labels/designer/"+id+"/"+c.action, c.form)
		u, err := url.Parse(w.Header().Get("Location"))
		if err != nil || w.Code != http.StatusSeeOther || u.Path != "/design" || u.Host != "" || u.Query().Get("art") != "label.part" ||
			u.Query().Get("doc") != c.doc || u.Query().Get("msg") == "" {
			t.Errorf("%s: %d %s", c.action, w.Code, w.Header().Get("Location"))
		}
	}

	// Jeder andere Wert von back führt wie bisher zur Liste – nie zu einer frei gewählten Adresse.
	other := newID(do(admin, "POST", "/labels/designer", url.Values{"back": {"design"}, "kind": {"part"}, "name": {"Zwei " + e.sfx}}))
	for _, back := range []string{"https://boese.example", "//boese.example", "designx", ""} {
		w := do(admin, "POST", "/labels/designer/"+other+"/rename", url.Values{"back": {back}, "name": {"Zwei " + e.sfx}})
		if loc := w.Header().Get("Location"); !strings.HasPrefix(loc, "/labels/designer?") {
			t.Errorf("back=%q: %s", back, loc)
		}
	}
}

func TestDesignLabelActionsNeedRight(t *testing.T) {
	e := newProtoEnv(t)
	e.must(os.Chdir(e.cwd + "/../.."))
	admin := e.person("lna", "", "design.view", "design.edit", "forms.labels", "inventory.admin")
	viewer := e.person("lnv", "", "design.view", "forms.view")
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = ANY($1::uuid[])`, []string{admin, viewer})
	e.warm()
	t.Cleanup(func() { cleanLabelTemplates(e.pool, e.sfx) })
	do := labelActsRouter(e)
	w := do(admin, "POST", "/labels/designer", url.Values{"back": {"design"}, "kind": {"part"}, "name": {"Recht " + e.sfx}})
	id := strings.TrimSuffix(strings.TrimPrefix(w.Header().Get("Location"), "/design/d/"), "/edit")
	if !isUUIDString(id) {
		t.Fatalf("anlegen: %d %s", w.Code, w.Header().Get("Location"))
	}
	sel, art := "/design?art=label.part&doc="+id, "/design?art=label.part"

	page := do(admin, "GET", sel, nil).Body.String()
	for _, want := range []string{`action="/labels/designer"`, "/labels/designer/" + id + "/rename", "/labels/designer/" + id + "/default",
		"/labels/designer/" + id + "/delete", `name="back" value="design"`, "data-pdh-confirm="} {
		if !strings.Contains(page, want) {
			t.Errorf("Übersicht der Vorlage: %s fehlt", want)
		}
	}
	if page := do(admin, "GET", art, nil).Body.String(); !strings.Contains(page, `action="/labels/designer"`) || !strings.Contains(page, `name="size"`) {
		t.Error("gewählte Art ohne Vorlage: „Neue Vorlage“ fehlt")
	}
	for _, p := range []string{sel, art} {
		r := do(viewer, "GET", p, nil)
		if r.Code != http.StatusOK {
			t.Fatalf("Arbeitsplatz: %d", r.Code)
		}
		body := r.Body.String()
		if strings.Contains(body, `action="/labels/designer`) {
			t.Errorf("%s ohne forms.labels: Etiketten-Aktion sichtbar", p)
		}
	}
	for _, p := range []string{"/labels/designer", "/labels/designer/" + id + "/rename", "/labels/designer/" + id + "/delete"} {
		if r := do(viewer, "POST", p, url.Values{"back": {"design"}, "kind": {"part"}, "name": {"x"}}); r.Code != http.StatusForbidden {
			t.Errorf("POST %s ohne Recht: %d", p, r.Code)
		}
	}
}
