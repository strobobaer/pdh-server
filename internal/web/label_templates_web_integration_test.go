//go:build integration

// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run LabelTemplate ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

func TestLabelTemplatePages(t *testing.T) {
	e := newATEnv(t)
	dept := e.dept("Etiketten")
	none := e.user("lbl-none", "viewer", false)
	local := e.user("lbl-abt", "viewer", false)
	designer := e.user("lbl-design", "viewer", false)
	admin := e.user("lbl-admin", "viewer", false)
	e.grant(local, "labels.design", dept, true)
	e.grant(designer, "labels.design", "", true)
	e.grant(admin, "labels.design", "", true)
	e.grant(admin, "inventory.admin", "", true)
	e.warm()
	name := "Regalschild " + e.sfx
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM label_templates WHERE name LIKE '%' || $1`, e.sfx)
	})

	h := &Handler{db: e.pool, rbac: e.rb, jwtSecret: "test-geheim", tmpl: loadTestTemplates(t)}
	t.Chdir("../..") // render liest web/templates relativ zum Arbeitsordner
	rt := chi.NewRouter()
	rt.Get("/labels/designer", h.LabelTemplatesPage)
	rt.Post("/labels/designer", h.LabelTemplateCreateWeb)
	rt.Get("/labels/designer/{id}", h.LabelDesignerPage)
	rt.Post("/labels/designer/{id}/save", h.LabelTemplateSaveWeb)
	rt.Post("/labels/designer/{id}/default", h.LabelTemplateDefaultWeb)
	rt.Post("/labels/designer/{id}/delete", h.LabelTemplateDeleteWeb)
	rt.Get("/inventory/labels/designer", h.LabelDesignerLegacyWeb)
	do := func(uid, method, path, ctype, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if ctype != "" {
			req.Header.Set("Content-Type", ctype)
		}
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, withUser(req, &users.User{ID: uid, Role: users.Role("viewer")}))
		return w
	}
	const form = "application/x-www-form-urlencoded"
	create := url.Values{"kind": {"part"}, "name": {name}, "size": {"custom"}, "w": {"70,5"}, "h": {"40"}}.Encode()

	for _, uid := range []string{none, local} {
		for _, c := range [][2]string{{"GET", "/labels/designer"}, {"POST", "/labels/designer"}} {
			if w := do(uid, c[0], c[1], form, create); w.Code != http.StatusForbidden {
				t.Errorf("%s %s ohne Recht: %d", c[0], c[1], w.Code)
			}
		}
	}

	w := do(designer, "POST", "/labels/designer", form, create)
	loc := w.Header().Get("Location")
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/labels/designer/") || strings.Contains(loc, "?") {
		t.Fatalf("anlegen: %d %s", w.Code, loc)
	}
	if w := do(designer, "GET", loc, "", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "ld-canvas") ||
		!strings.Contains(w.Body.String(), name) {
		t.Errorf("Editor: %d", w.Code)
	}
	list := do(designer, "GET", "/labels/designer?art=part", "", "").Body.String()
	if !strings.Contains(list, name) || !strings.Contains(list, "70,5 × 40 mm") || strings.Contains(list, loc+"/delete") {
		t.Error("Liste: Name, Größe oder Lösch-Knopf ohne Recht")
	}
	if !strings.Contains(do(admin, "GET", "/labels/designer", "", "").Body.String(), loc+"/delete") {
		t.Error("Bereichsadministrator: Lösch-Knopf fehlt")
	}

	elements := `"elements":[{"key":"pn","x":1,"y":1,"w":40,"h":6,"size":10,"visible":true}]`
	// Ohne den Stand aus dem Editor wird nicht gespeichert.
	save := `{"name":"` + name + `","size":"","w":80,"h":50,` + elements + `}`
	if w := do(designer, "POST", loc+"/save", "application/json", save); w.Code != http.StatusConflict {
		t.Errorf("speichern ohne Stand: %d %s", w.Code, w.Body)
	}
	m := regexp.MustCompile(`let VERSION = "(\d+)"`).FindStringSubmatch(do(designer, "GET", loc, "", "").Body.String())
	if m == nil {
		t.Fatal("Editor ohne Stand")
	}
	save = `{"name":"` + name + `","size":"","w":80,"h":50,"version":"` + m[1] + `",` + elements + `}`
	if w := do(designer, "POST", loc+"/save", "application/json", save); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"version"`) {
		t.Errorf("speichern: %d %s", w.Code, w.Body)
	}
	if w := do(designer, "POST", loc+"/save", "application/json", save); w.Code != http.StatusConflict {
		t.Errorf("veralteter Stand: %d %s", w.Code, w.Body)
	}
	if w := do(designer, "POST", loc+"/save", "application/json", `{"name":"x","size":"","w":5000,"h":50,`+elements+`}`); w.Code != http.StatusBadRequest {
		t.Errorf("unmögliche Größe: %d %s", w.Code, w.Body)
	}
	if w := do(none, "POST", loc+"/save", "application/json", save); w.Code != http.StatusForbidden {
		t.Errorf("speichern ohne Recht: %d", w.Code)
	}
	if w := do(designer, "POST", loc+"/default", form, "on=1"); w.Code != http.StatusSeeOther {
		t.Errorf("Standard: %d", w.Code)
	}
	if w := do(designer, "POST", loc+"/delete", form, ""); w.Code != http.StatusForbidden {
		t.Errorf("löschen ohne Bereichsadministrator: %d", w.Code)
	}
	if w := do(admin, "POST", loc+"/delete", form, ""); w.Code != http.StatusSeeOther {
		t.Errorf("löschen: %d", w.Code)
	}
	if w := do(designer, "GET", loc, "", ""); w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "err=") {
		t.Errorf("gelöschte Vorlage: %d %s", w.Code, w.Header().Get("Location"))
	}
	if w := do(designer, "GET", "/inventory/labels/designer?size=keine", "", ""); w.Header().Get("Location") != "/labels/designer?art=part" {
		t.Errorf("alte Adresse: %d %s", w.Code, w.Header().Get("Location"))
	}
}
