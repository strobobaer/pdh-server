//go:build integration

// Anlagen im Bau – Korrekturrunde 1 von Aufgabe 6 (Projektmodus B1): Suche der rechten Seitenleiste,
// Anlagenlisten der Wartung, Rundgang-Stationen über die Schnittstelle (verschachteltes JSON) und
// Meldetexte des Easy-Modus – je am echten Handler.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'TestConstructionSidebarSearch|TestConstructionMaintLists|TestConstructionRoundStations|TestConstructionEasyTextAssign' ./internal/web/
package web

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/maintenance"
)

// W1: Suche der rechten Seitenleiste (GET /api/search) – dieselbe Sicht wie Strg+K.
func TestConstructionSidebarSearch(t *testing.T) {
	e := newB5Env(t)
	role := "b6s" + e.sfx
	x := e.user("b6sx", role, false) // sieht Anlagen überall, kein Mitglied
	e.grant(x, "infrastructure.view", "", true)
	m := e.user("b6sm", role, false) // Mitglied
	e.grant(m, "infrastructure.view", "", true)
	n := e.user("b6sn", role, false) // ganz ohne Anlagenrecht
	e.member(m)
	e.build()
	e.warm()
	h := newB6Handler(e)
	name := func(id string) string { return e.id(`SELECT name FROM infrastructure WHERE id = $1::uuid`, id) }
	halle, linie, presse := name(e.halle), name(e.linie), name(e.presse)
	search := func(uid, q string) string {
		t.Helper()
		r := withUser(httptest.NewRequest(http.MethodGet, "/api/search?q="+url.QueryEscape(q), nil), &users.User{ID: uid, Role: users.Role(role)})
		rec := httptest.NewRecorder()
		h.Search(rec, r)
		return rec.Body.String()
	}
	if b := search(x, presse); strings.Contains(b, presse) {
		t.Errorf("Nicht-Mitglied findet die Unteranlage im Bau: %s", b)
	}
	if b := search(x, linie); !strings.Contains(b, linie) || !strings.Contains(b, "Im Bau") {
		t.Errorf("Nicht-Mitglied „Linie“: erwartet ein Treffer mit „Im Bau“: %s", b)
	}
	if b := search(n, halle); strings.Contains(b, halle) {
		t.Errorf("ohne Anlagenrecht: %s", b)
	}
	if b := search(n, linie); strings.Contains(b, linie) {
		t.Errorf("ohne Anlagenrecht „Linie“: %s", b)
	}
	if b := search(m, presse); !strings.Contains(b, presse) {
		t.Errorf("Mitglied „Presse“: %s", b)
	}
	if b := search(x, halle); !strings.Contains(b, halle) {
		t.Errorf("Halle: %s", b)
	}
	// Stand nicht ladbar: keine Anlagen-Treffer (verschließend)
	hb := newB6Handler(e)
	hb.construction = &constructionCache{load: func(context.Context) (*constructionSnapshot, error) { return nil, context.DeadlineExceeded }}
	r := withUser(httptest.NewRequest(http.MethodGet, "/api/search?q="+url.QueryEscape(halle), nil), &users.User{ID: x, Role: users.Role(role)})
	rec := httptest.NewRecorder()
	hb.Search(rec, r)
	if strings.Contains(rec.Body.String(), halle) {
		t.Errorf("Stand nicht ladbar: %s", rec.Body.String())
	}
}

// W2: Anlagen-Auswahl im Filter „Erledigt“ der Wartung und Stationen im Rundgang-Editor; ?infra=
// nennt den Namen einer gesperrten Anlage nicht.
func TestConstructionMaintLists(t *testing.T) {
	e := newB5Env(t)
	role := "b6w" + e.sfx
	x := e.user("b6wx", role, false)
	m := e.user("b6wm", role, false)
	for _, u := range []string{x, m} {
		for _, p := range []string{"maintenance.view", "maintenance.edit", "infrastructure.view"} {
			e.grant(u, p, "", true)
		}
	}
	e.member(m)
	e.build()
	e.warm()
	h := newB6Handler(e)
	h.tmpl = loadTestTemplates(t)
	t.Chdir("../..") // render liest web/templates relativ zum Arbeitsordner
	h.maint = maintenance.NewService(maintenance.NewRepository(e.pool))
	name := func(id string) string { return e.id(`SELECT name FROM infrastructure WHERE id = $1::uuid`, id) }
	halle, linie, presse := name(e.halle), name(e.linie), name(e.presse)
	page := func(uid, path string, fn http.HandlerFunc) string {
		t.Helper()
		r := withUser(httptest.NewRequest(http.MethodGet, path, nil), &users.User{ID: uid, Role: users.Role(role)})
		rec := httptest.NewRecorder()
		fn(rec, r)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: HTTP %d %.300s", path, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	// Rundgang-Editor: alle Anlagen mit Pfad als JSON der Seite
	if b := page(x, "/maintenance/plans/new?round=1", h.MaintenancePlanPage); strings.Contains(b, presse) || strings.Contains(b, linie) || !strings.Contains(b, halle) {
		t.Errorf("Rundgang-Editor, Nicht-Mitglied: Presse=%v Linie=%v Halle=%v", strings.Contains(b, presse), strings.Contains(b, linie), strings.Contains(b, halle))
	}
	if b := page(m, "/maintenance/plans/new?round=1", h.MaintenancePlanPage); !strings.Contains(b, presse) {
		t.Errorf("Rundgang-Editor, Mitglied: Presse fehlt")
	}
	// Filter „Erledigt“: gewählte Anlage (?infra=) erscheint mit Pfad aus derselben Liste
	archive := func(uid, infra string) string { return page(uid, "/maintenance?view=archive&infra="+infra, h.MaintenancePage) }
	if b := archive(x, e.presse); strings.Contains(b, presse) {
		t.Errorf("Erledigt, Nicht-Mitglied: Pfad der Unteranlage im Bau sichtbar")
	}
	if b := archive(x, e.halle); !strings.Contains(b, halle) {
		t.Errorf("Erledigt, Nicht-Mitglied: Halle fehlt")
	}
	if b := archive(m, e.presse); !strings.Contains(b, presse) {
		t.Errorf("Erledigt, Mitglied: Presse fehlt")
	}
	for _, id := range []string{e.linie, e.presse} {
		if b := page(x, "/maintenance/plans/new?round=1&infra="+id, h.MaintenancePlanPage); strings.Contains(b, name(id)) {
			t.Errorf("?infra= nennt die gesperrte Anlage %s", name(id))
		}
	}
}

// A1: Rundgang-Stationen über /api/v1/maintenance/plans (checklists[].infrastructure_id, verschachtelt)
// – am Schreibnetz im Wurzel-Router wie im Betrieb.
func TestConstructionRoundStations(t *testing.T) {
	e := newB5Env(t)
	role := "b6r" + e.sfx
	x := e.user("b6rx", role, false)
	m := e.user("b6rm", role, false)
	for _, u := range []string{x, m} {
		for _, p := range []string{"maintenance.view", "maintenance.edit", "infrastructure.view"} {
			e.grant(u, p, "", true)
		}
	}
	e.member(m)
	e.build()
	e.warm()
	h := newB6Handler(e)
	svc := maintenance.NewService(maintenance.NewRepository(e.pool))
	tpl, err := svc.Repo().CreateTemplate(e.ctx, "B6 Sichtkontrolle "+e.sfx, "", e.creator)
	e.must(err)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_tasks WHERE plan_id IN (SELECT id FROM maintenance_plans WHERE name LIKE '%' || $1)`, e.sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_plans WHERE name LIKE '%' || $1`, e.sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_checklist_templates WHERE id = $1::uuid`, tpl.ID)
	})
	api := chi.NewRouter()
	api.Mount("/maintenance", maintenance.NewHandler(svc).Routes(cpSecret))
	apiScoped := h.APIDepartmentScope(http.StripPrefix("/api/v1", api))
	root := h.PermissionGateMiddleware(h.ConstructionWriteGuard(apiScoped))
	send := func(uid, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/maintenance/plans", bytes.NewReader([]byte(body)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+e.token(uid))
		rec := httptest.NewRecorder()
		root.ServeHTTP(rec, req)
		return rec
	}
	plan := func(label, station string) string {
		return `{"name":"B6 Rundgang ` + label + ` ` + e.sfx + `","infrastructure_id":"` + e.halle + `","is_round":true,"interval_unit":"week","interval_count":1,` +
			`"next_due_at":"2027-01-04","checklists":[{"template_id":"` + tpl.ID + `","infrastructure_id":"` + station + `"}]}`
	}
	stations := func(station string) int {
		var n int
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM maintenance_plan_checklists c JOIN maintenance_plans p ON p.id = c.plan_id
			WHERE p.name LIKE '%' || $1 AND c.infrastructure_id = $2::uuid`, e.sfx, station).Scan(&n))
		return n
	}
	if rec := send(x, plan("X", e.presse)); rec.Code != http.StatusForbidden || stations(e.presse) != 0 {
		t.Errorf("Nicht-Mitglied legt eine Station an die Unteranlage im Bau: HTTP %d %s, Stationen %d", rec.Code, rec.Body.String(), stations(e.presse))
	}
	if rec := send(m, plan("M", e.presse)); rec.Code != http.StatusCreated || stations(e.presse) != 1 {
		t.Errorf("Mitglied: HTTP %d %s", rec.Code, rec.Body.String())
	}
}

// K-d: Meldetext mit assign an einer Anlage im Bau – auch im Handler geprüft (nicht nur im Netz).
func TestConstructionEasyTextAssign(t *testing.T) {
	e := newB5Env(t)
	role := "b6e" + e.sfx
	x := e.user("b6ex", role, false)
	m := e.user("b6em", role, false)
	o := e.user("b6eo", role, false) // bearbeiten nur in einer anderen Abteilung
	for _, u := range []string{x, m} {
		e.grant(u, "infrastructure.edit", "", true)
	}
	e.grant(o, "infrastructure.edit", e.dept("B6 andere "), true)
	e.member(m)
	e.build()
	e.warm()
	h := newB6Handler(e)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM easy_report_texts WHERE text LIKE '%' || $1`, e.sfx)
	})
	post := func(uid, label, assign string) *httptest.ResponseRecorder {
		f := url.Values{"text": {"B6 Meldetext " + label + " " + e.sfx}, "report_type": {"fault"}, "assign": {assign}}
		req := withUser(httptest.NewRequest(http.MethodPost, "/infrastructure/easy-texts", strings.NewReader(f.Encode())), &users.User{ID: uid, Role: users.Role(role)})
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h.EasyTextCreateWeb(rec, req)
		return rec
	}
	assigned := func(infra string) int {
		var n int
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM infra_easy_texts WHERE infrastructure_id = $1::uuid`, infra).Scan(&n))
		return n
	}
	texts := func(label string) int {
		var n int
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM easy_report_texts WHERE text = $1`, "B6 Meldetext "+label+" "+e.sfx).Scan(&n))
		return n
	}
	if rec := post(x, "X", e.presse); assigned(e.presse) != 0 || texts("X") != 0 || !strings.Contains(rec.Header().Get("Location"), "err=") {
		t.Errorf("Nicht-Mitglied ordnet an die Anlage im Bau zu: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if rec := post(o, "O", e.halle); assigned(e.halle) != 0 || texts("O") != 0 {
		t.Errorf("ohne Recht in der Abteilung der Anlage: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if rec := post(m, "M", e.presse); assigned(e.presse) != 1 || strings.Contains(rec.Header().Get("Location"), "err=") {
		t.Errorf("Mitglied: %d %s", rec.Code, rec.Header().Get("Location"))
	}
}
