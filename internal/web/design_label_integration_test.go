//go:build integration

// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run DesignLabel ./internal/web/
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

func TestDesignLabelPages(t *testing.T) {
	e := newATEnv(t)
	none := e.user("dl-none", "viewer", false)
	onlyLabels := e.user("dl-lbl", "viewer", false)
	designer := e.user("dl-design", "viewer", false)
	e.grant(onlyLabels, "forms.labels", "", true)
	e.grant(designer, "forms.labels", "", true)
	e.grant(designer, permDesignEdit, "", true)
	e.grant(designer, permDesignView, "", true)
	e.warm()
	name := "Designer-Etikett " + e.sfx
	t.Cleanup(func() { cleanLabelTemplates(e.pool, e.sfx) })

	h := &Handler{db: e.pool, rbac: e.rb, jwtSecret: "test-geheim", tmpl: loadTestTemplates(t)}
	t.Chdir("../..")
	rt := chi.NewRouter()
	rt.Post("/labels/designer", h.LabelTemplateCreateWeb)
	rt.Get("/labels/designer/{id}", h.LabelDesignerPage)
	rt.Get("/design/d/{id}/edit", h.DesignEdit)
	rt.Post("/design/d/{id}/label-save", h.DesignLabelSave)
	rt.Post("/design/d/{id}/label-preview", h.DesignLabelPreview)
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
	create := url.Values{"kind": {"part"}, "name": {name}, "size": {"custom"}, "w": {"70"}, "h": {"40"}}.Encode()
	w := do(designer, "POST", "/labels/designer", form, create)
	loc := w.Header().Get("Location")
	id := strings.TrimPrefix(loc, "/labels/designer/")
	if w.Code != http.StatusSeeOther || !isUUIDString(id) {
		t.Fatalf("anlegen: %d %s", w.Code, loc)
	}
	edit := "/design/d/" + id + "/edit"

	// Weiterleitung aus dem alten Editor, Rückweg über ?alt=1
	if w := do(designer, "GET", loc, "", ""); w.Code != http.StatusSeeOther || w.Header().Get("Location") != edit {
		t.Errorf("alter Editor leitet nicht um: %d %s", w.Code, w.Header().Get("Location"))
	}
	if w := do(designer, "GET", loc+"?alt=1", "", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "ld-canvas") {
		t.Errorf("alter Editor mit alt=1: %d", w.Code)
	}
	// Ohne Recht zum Gestalten im Designer (nur forms.labels) bleibt der alte Editor.
	if w := do(onlyLabels, "GET", loc, "", ""); w.Code != http.StatusOK {
		t.Errorf("nur forms.labels: %d", w.Code)
	}

	// Zeichenfläche
	if w := do(none, "GET", edit, "", ""); w.Code == http.StatusOK {
		t.Errorf("Zeichenfläche ohne Recht: %d", w.Code)
	}
	page := do(designer, "GET", edit, "", "")
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "dl-boot") || !strings.Contains(page.Body.String(), name) {
		t.Fatalf("Zeichenfläche: %d", page.Code)
	}
	m := regexp.MustCompile(`(?s)id="dl-boot"[^>]*>.*?"version":\s*"(\d+)"`).FindStringSubmatch(page.Body.String())
	if m == nil {
		t.Fatal("Zeichenfläche ohne Stand")
	}

	elements := `"elements":[{"key":"pn","x":1,"y":1,"w":40,"h":6,"size":10,"visible":true},` +
		`{"key":"barcode","id":"b1","text":"PJJ123C","x":1,"y":10,"w":50,"h":10,"visible":true},` +
		`{"key":"line","id":"l1","x":1,"y":30,"w":60,"h":0.3,"th":0.5,"visible":true}]`
	save := `{"name":"` + name + `","size":"","w":70,"h":40,"version":"` + m[1] + `",` + elements + `}`
	if w := do(none, "POST", "/design/d/"+id+"/label-save", "application/json", save); w.Code == http.StatusOK {
		t.Errorf("speichern ohne Recht: %d", w.Code)
	}
	if w := do(onlyLabels, "POST", "/design/d/"+id+"/label-save", "application/json", save); w.Code != http.StatusForbidden && w.Code != http.StatusNotFound {
		t.Errorf("speichern nur mit forms.labels: %d", w.Code)
	}
	if w := do(designer, "POST", "/design/d/"+id+"/label-save", "application/json", `{"name":"x","size":"","w":70,"h":40,`+elements+`}`); w.Code != http.StatusConflict {
		t.Errorf("speichern ohne Stand: %d %s", w.Code, w.Body)
	}
	if w := do(designer, "POST", "/design/d/"+id+"/label-save", "application/json", save); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"version"`) {
		t.Fatalf("speichern: %d %s", w.Code, w.Body)
	}
	if w := do(designer, "POST", "/design/d/"+id+"/label-save", "application/json", save); w.Code != http.StatusConflict {
		t.Errorf("veralteter Stand: %d %s", w.Code, w.Body)
	}
	if w := do(designer, "POST", "/design/d/"+id+"/label-save", "application/json", `{"name":"x","size":"","w":5000,"h":40,"version":"1",`+elements+`}`); w.Code != http.StatusBadRequest {
		t.Errorf("unmögliche Größe: %d %s", w.Code, w.Body)
	}

	// Erweiterte Objekte überleben das Speichern und kommen wieder.
	again := do(designer, "GET", edit, "", "").Body.String()
	for _, want := range []string{`"barcode"`, `"line"`, `PJJ123C`} {
		if !strings.Contains(again, want) {
			t.Errorf("nach dem Speichern fehlt %s", want)
		}
	}

	// A4-Bogen: der Schlüssel bleibt beim Speichern und ist beim Öffnen wieder gewählt.
	ver := regexp.MustCompile(`(?s)id="dl-boot"[^>]*>.*?"version":\s*"(\d+)"`).FindStringSubmatch(again)
	if ver == nil {
		t.Fatal("Zeichenfläche ohne Stand")
	}
	sheet := `{"name":"` + name + `","size":"a4-70x37","w":70,"h":37,"version":"` + ver[1] + `",` + elements + `}`
	if w := do(designer, "POST", "/design/d/"+id+"/label-save", "application/json", sheet); w.Code != http.StatusOK {
		t.Fatalf("A4-Bogen speichern: %d %s", w.Code, w.Body)
	}
	if tpl, err := h.getLabelTemplate(t.Context(), id); err != nil || tpl.Size().Key != "a4-70x37" {
		t.Errorf("Größe nach dem Speichern: %q %v", tpl.Size().Key, err)
	}
	if p := do(designer, "GET", edit, "", "").Body.String(); !regexp.MustCompile(`"size":\s*\{[^}]*"key":\s*"a4-70x37"`).MatchString(p) {
		t.Error("beim erneuten Öffnen ist der A4-Bogen nicht gewählt")
	}

	// Vorschau
	prev := `{"size":"","w":70,"h":40,` + elements + `}`
	pw := do(designer, "POST", "/design/d/"+id+"/label-preview", "application/json", prev)
	if pw.Code != http.StatusOK || !strings.Contains(pw.Body.String(), `"zpl203"`) || !strings.Contains(pw.Body.String(), `"dymo"`) {
		t.Errorf("Vorschau: %d %.200s", pw.Code, pw.Body)
	}
	if w := do(none, "POST", "/design/d/"+id+"/label-preview", "application/json", prev); w.Code == http.StatusOK {
		t.Errorf("Vorschau ohne Recht: %d", w.Code)
	}

	// Rückfallschalter: alter Editor, Designer meldet Konflikt.
	if _, err := e.pool.Exec(t.Context(), `INSERT INTO app_settings(key,value) VALUES ($1,'1') ON CONFLICT (key) DO UPDATE SET value='1'`, settingLabelEditorFallback); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		e.pool.Exec(context.Background(), `DELETE FROM app_settings WHERE key=$1`, settingLabelEditorFallback)
	})
	if w := do(designer, "GET", loc, "", ""); w.Code != http.StatusOK {
		t.Errorf("Rückfall: alter Editor erwartet, %d", w.Code)
	}
}
