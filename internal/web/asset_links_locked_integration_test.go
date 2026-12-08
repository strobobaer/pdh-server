//go:build integration

// Verknüpfungen und Anlagen im Bau (Betriebsmittel Teil 1, Aufgabe 6): Das Schreibnetz sperrt
// Standort, „Gehört zu“ und „Versorgt“ für alle, die nicht Mitglied des Projekts sind – schon in der
// Middleware, der Handler wird nicht erreicht.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run AssetLinksLocked ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

func TestAssetLinksLocked(t *testing.T) {
	e := newB5Env(t)
	roleX := "b5l" + e.sfx
	x := e.user("b5lx", roleX, false) // Anlagen sehen und bearbeiten überall, kein Mitglied
	e.grant(x, "infrastructure.view", "", true)
	e.grant(x, "infrastructure.edit", "", true)
	m := e.user("b5lm", roleX, false) // Mitglied des Projekts
	e.grant(m, "infrastructure.view", "", true)
	e.grant(m, "infrastructure.edit", "", true)
	// Fahrzeug außerhalb des Baus (an der Halle), Druckgerät im Bau (an der Presse)
	vehicle := e.id(`INSERT INTO infrastructure (name, type, parent_id) VALUES ($1, 'vehicle'::infra_type, $2::uuid) RETURNING id::text`,
		"B5L Stapler "+e.sfx, e.halle)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM asset_links WHERE from_id = $1::uuid OR to_id = $1::uuid`, vehicle)
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = ANY($1::uuid[])`, []string{vehicle, e.halle, e.linie, e.presse})
		_, _ = e.pool.Exec(bg, `DELETE FROM infrastructure WHERE id = $1::uuid`, vehicle)
	})
	e.member(m)
	e.build()
	e.warm()

	h := &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), cpSecret, 1), jwtSecret: cpSecret}
	h.construction = &constructionCache{load: h.loadConstructionSnapshot}
	web := chi.NewRouter()
	web.Post("/infrastructure/{id}/links", h.InfraLinksWeb)
	root := h.PermissionGateMiddleware(h.ConstructionWriteGuard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uid, _ := h.requestCredentials(r)
		u, err := h.users.GetByID(r.Context(), uid)
		if err != nil || u == nil {
			http.Error(w, "nicht angemeldet", http.StatusUnauthorized)
			return
		}
		web.ServeHTTP(w, withUser(r, u))
	})))
	post := func(uid, id string, form url.Values) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/infrastructure/"+id+"/links", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(&http.Cookie{Name: "pdh_token", Value: e.token(uid)})
		rec := httptest.NewRecorder()
		root.ServeHTTP(rec, req)
		return rec
	}
	rows := func(from string) int {
		var n int
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM asset_links WHERE from_id = $1::uuid`, from).Scan(&n))
		return n
	}

	// Nicht-Mitglied: Ziel im Bau (Standort, „Gehört zu“) und Gerät im Bau – alle abgewiesen, nichts gespeichert
	for name, c := range map[string]struct {
		id   string
		form url.Values
	}{
		"Standort im Bau":  {vehicle, url.Values{"located_at": {e.presse}, "located_at_from": {""}}},
		"Gehört zu im Bau": {vehicle, url.Values{"part_of_add": {e.presse}, "located_at_from": {""}}},
		"Gerät im Bau":     {e.presse, url.Values{"located_at": {e.halle}, "located_at_from": {""}}},
	} {
		rec := post(x, c.id, c.form)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), msgConstructionLocked) {
			t.Errorf("%s: HTTP %d %q, erwartet 403 mit der Bau-Sperre", name, rec.Code, strings.TrimSpace(rec.Body.String()))
		}
	}
	if n := rows(vehicle) + rows(e.presse); n != 0 {
		t.Errorf("trotz Sperre %d Verknüpfungen gespeichert", n)
	}

	// Nicht im Bau ist erlaubt (Halle), Mitglied darf auch an den Bau
	if rec := post(x, vehicle, url.Values{"located_at": {e.halle}, "located_at_from": {""}}); rec.Code != http.StatusSeeOther || strings.Contains(rec.Header().Get("Location"), "err=") {
		t.Errorf("Nicht-Mitglied, Ziel außerhalb: HTTP %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if rec := post(m, vehicle, url.Values{"located_at": {e.presse}, "located_at_from": {e.halle}}); rec.Code != http.StatusSeeOther || strings.Contains(rec.Header().Get("Location"), "err=") {
		t.Errorf("Mitglied, Ziel im Bau: HTTP %d %s", rec.Code, rec.Header().Get("Location"))
	}
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM asset_links WHERE from_id = $1::uuid AND to_id = $2::uuid AND role = 'located_at'`, vehicle, e.presse).Scan(&n))
	if n != 1 {
		t.Errorf("Standort im Bau durch das Mitglied: %d Zeilen", n)
	}
}
