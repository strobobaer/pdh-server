//go:build integration

// Leitstände ändern und löschen nur in der eigenen Abteilung (0.90.0, Befund W1 der Prüfung):
// Zuordnung (/leitstaende/{id}), Raster und Löschen prüfen „Leitstand verwalten“ in der
// Abteilung des Leitstands; ohne Abteilung gilt er für alle – dann nur mit dem Recht überall.
// Die Kurzsitzung am Leitstand verwaltet nie etwas.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestLeitstandDeptRights ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
	"pdh/pkg/middleware"
)

func TestLeitstandDeptRights(t *testing.T) {
	e := newATEnv(t)
	h := &Handler{db: e.pool, rbac: e.rb, tmpl: loadTestTemplates(t)}
	wd, err := os.Getwd() // Seiten laden ihre Vorlagen relativ zum Projektordner
	e.must(err)
	e.must(os.Chdir("../.."))
	t.Cleanup(func() { _ = os.Chdir(wd) })
	dA, dB := e.dept("LSA"), e.dept("LSB")
	role := "lstest" + e.sfx
	board := func(slug, dept string) string {
		id := e.id(`INSERT INTO leitstaende (slug, name, active, department_id, types, blocks)
			VALUES ($1, $1, true, NULLIF($2,'')::uuid, 'fault', '[]'::jsonb) RETURNING id::text`, slug+"-"+e.sfx, dept)
		t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM leitstaende WHERE id = $1::uuid`, id) })
		return id
	}
	free, inA, inB := board("w1-frei", ""), board("w1-a", dA), board("w1-b", dB)
	uA := e.user("lsa", role, false)
	e.grant(uA, permLeitstand, dA, true)
	uAll := e.user("lso", role, false)
	e.grant(uAll, permLeitstand, "", true)
	e.warm()

	req := func(method, path, uid, body string, visit bool) *http.Request {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if strings.HasPrefix(body, "{") {
			r.Header.Set("Content-Type", "application/json")
		} else {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if visit {
			r.AddCookie(&http.Cookie{Name: boardVisitCookie, Value: "1"})
		}
		ctx := context.WithValue(r.Context(), "user", &users.User{ID: uid, Role: users.Role(role)})
		return r.WithContext(context.WithValue(ctx, middleware.UserIDKey, uid))
	}
	serve := func(pattern string, fn http.HandlerFunc, r *http.Request) *httptest.ResponseRecorder {
		rt := chi.NewRouter()
		rt.Method(r.Method, pattern, fn)
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, r)
		return w
	}
	form := func(name, slug, dept string) string {
		return url.Values{"name": {name}, "slug": {slug + "-" + e.sfx}, "type_fault": {"on"}, "blocks": {"[]"},
			"department_id": {dept}, "active": {"on"}}.Encode()
	}
	save := func(id, uid, body string, visit bool) *httptest.ResponseRecorder {
		return serve("/leitstaende/{id}", h.LeitstandSaveWeb, req(http.MethodPost, "/leitstaende/"+id, uid, body, visit))
	}
	raster := func(id, uid string, visit bool) int {
		return serve("/leitstaende/{id}/raster/widgets", h.LeitstandRasterSaveWeb,
			req(http.MethodPost, "/leitstaende/"+id+"/raster/widgets", uid, `{"widgets":[]}`, visit)).Code
	}
	del := func(id, uid string) int {
		return serve("/leitstaende/{id}/delete", h.LeitstandDeleteWeb, req(http.MethodPost, "/leitstaende/"+id+"/delete", uid, "", false)).Code
	}
	field := func(id, col string) string {
		var v string
		e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(`+col+`::text, '') FROM leitstaende WHERE id = $1::uuid`, id).Scan(&v))
		return v
	}

	// Liste: Bearbeiten (und damit Löschen) nur, wo der Handler es erlaubt
	page := func(path, uid string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		rt := chi.NewRouter()
		rt.Get("/leitstaende", h.LeitstaendePage)
		rt.Get("/leitstaende/{id}", h.LeitstaendePage)
		rt.ServeHTTP(w, req(http.MethodGet, path, uid, "", false))
		return w
	}
	list := page("/leitstaende", uA).Body.String()
	if !strings.Contains(list, `href="/leitstaende/`+inA+`"`) || strings.Contains(list, `href="/leitstaende/`+inB+`"`) ||
		strings.Contains(list, `href="/leitstaende/`+free+`"`) {
		t.Errorf("Liste: Bearbeiten nicht nach der Abteilung\n%.2000s", list)
	}
	if w := page("/leitstaende/"+inB, uA); w.Code != http.StatusSeeOther {
		t.Errorf("Bearbeiten B: %d", w.Code)
	}
	if body := page("/leitstaende/"+inA, uA).Body.String(); !strings.Contains(body, `/leitstaende/`+inA+`/delete`) {
		t.Error("Bearbeiten A ohne Löschen")
	}

	// Recht nur in A: fremde und abteilungslose Leitstände bleiben zu
	for name, id := range map[string]string{"ohne Abteilung": free, "Abteilung B": inB} {
		if w := save(id, uA, form("Geändert", "w1-x", dA), false); w.Code != http.StatusForbidden {
			t.Errorf("Zuordnung %s: %d", name, w.Code)
		}
		if c := raster(id, uA, false); c != http.StatusForbidden {
			t.Errorf("Raster %s: %d", name, c)
		}
		if c := del(id, uA); c != http.StatusForbidden {
			t.Errorf("Löschen %s: %d", name, c)
		}
	}
	if field(free, "name") != "w1-frei-"+e.sfx || field(inB, "name") != "w1-b-"+e.sfx {
		t.Error("fremder Leitstand verändert")
	}
	var def string
	if err := e.pool.QueryRow(e.ctx, `SELECT id::text FROM leitstaende WHERE is_default AND department_id IS NULL LIMIT 1`).Scan(&def); err == nil {
		if c := raster(def, uA, false); c != http.StatusForbidden {
			t.Errorf("Raster Standard-Leitstand: %d", c)
		}
	}

	// in A: speichern geht, die Abteilung lässt sich nicht nach B oder „für alle“ wechseln
	if w := save(inA, uA, form("A neu", "w1-a", dA), false); w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "notice=") {
		t.Errorf("Zuordnung A: %d %s", w.Code, w.Header().Get("Location"))
	}
	if field(inA, "name") != "A neu" {
		t.Errorf("Name A: %q", field(inA, "name"))
	}
	for _, dept := range []string{dB, ""} {
		w := save(inA, uA, form("A weg", "w1-a", dept), false)
		if w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "error=") {
			t.Errorf("Abteilung %q: %d %s", dept, w.Code, w.Header().Get("Location"))
		}
	}
	if field(inA, "department_id") != dA || field(inA, "name") != "A neu" {
		t.Errorf("Leitstand A verändert: %s %s", field(inA, "department_id"), field(inA, "name"))
	}
	if c := raster(inA, uA, false); c != http.StatusOK {
		t.Errorf("Raster A: %d", c)
	}

	// neu anlegen: ohne Abteilung nur mit dem Recht überall
	if w := save("new", uA, form("Neu frei", "w1-neu", ""), false); !strings.Contains(w.Header().Get("Location"), "error=") {
		t.Errorf("neu ohne Abteilung: %d %s", w.Code, w.Header().Get("Location"))
	}
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM leitstaende WHERE slug = $1`, "w1-neu-"+e.sfx).Scan(&n))
	if n != 0 {
		t.Error("Leitstand ohne Abteilung mit Recht nur in A angelegt")
	}

	// Kurzsitzung am Leitstand: nichts verwalten, auch nicht in der eigenen Abteilung
	if w := save(inA, uA, form("Besuch", "w1-a", dA), true); w.Code != http.StatusForbidden {
		t.Errorf("Kurzsitzung Zuordnung: %d", w.Code)
	}
	if c := raster(inA, uA, true); c != http.StatusForbidden {
		t.Errorf("Kurzsitzung Raster: %d", c)
	}

	// Recht überall: auch der Leitstand für alle
	if w := save(free, uAll, form("Frei neu", "w1-frei", ""), false); w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "notice=") {
		t.Errorf("überall, ohne Abteilung: %d %s", w.Code, w.Header().Get("Location"))
	}
	if c := raster(free, uAll, false); c != http.StatusOK {
		t.Errorf("Raster überall: %d", c)
	}
	if c := del(inB, uAll); c != http.StatusSeeOther {
		t.Errorf("Löschen überall: %d", c)
	}
}
