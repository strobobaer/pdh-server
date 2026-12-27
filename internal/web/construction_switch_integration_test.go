//go:build integration

// Projektmodus schalten (Projektmodus B1, Aufgabe 10): Vorschau, Einschalten, Beenden, Anlegen als
// Anlage im Bau, Herausziehen aus dem Bau – und alles verborgen, solange der Schalter
// PDH_CONSTRUCTION_PREVIEW aus ist. Die Sicht stimmt nach jedem Schalten sofort (forgetConstruction).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration ./internal/web -run TestConstructionSwitch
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

func TestConstructionSwitch(t *testing.T) {
	e := newB5Env(t)
	tmpl := loadTestTemplates(t)
	role := "b10" + e.sfx
	admin := e.user("b10ad", "admin", false)
	x := e.user("b10x", role, false) // Anlagen bearbeiten und Projekte sehen überall, kein Sonderrecht
	for _, p := range []string{"infrastructure.view", "infrastructure.edit", "projects.view", "projects.edit"} {
		e.grant(x, p, "", true)
	}
	y := e.user("b10y", role, false) // offene Störung an der Presse, nicht im Projekt
	z := e.user("b10z", role, false) // offenes Ticket an der Linie, nicht im Projekt
	m := e.user("b10m", role, false) // Mitglied ohne Sonderrecht, darf Anlagen bearbeiten
	e.grant(m, "infrastructure.view", "", true)
	e.grant(m, "infrastructure.edit", "", true)
	n := e.user("b10n", role, false) // sieht Anlagen, nie im Projekt
	e.grant(n, "infrastructure.view", "", true)
	lead := e.user("b10l", role, false) // wird Projektleitung über „Beteiligte“
	e.grant(lead, "infrastructure.view", "", true)
	for _, u := range []string{y, z} {
		e.grant(u, "infrastructure.view", "", true)
	}
	e.member(m)
	e.warm()

	fy := e.id(`INSERT INTO faults (title, infrastructure_id, created_by, assigned_to) VALUES ('B10 offen', $1::uuid, $2::uuid, $3::uuid) RETURNING id::text`, e.presse, e.creator, y)
	fd := e.id(`INSERT INTO faults (title, infrastructure_id, created_by, assigned_to, status) VALUES ('B10 erledigt', $1::uuid, $2::uuid, $3::uuid, 'resolved') RETURNING id::text`, e.presse, e.creator, z)
	tz := e.id(`INSERT INTO tickets (title, infrastructure_id, created_by, assigned_to) VALUES ('B10 Ticket', $1::uuid, $2::uuid, $3::uuid) RETURNING id::text`, e.linie, e.creator, z)
	ob := e.id(`INSERT INTO infra_obligations (infrastructure_id, kind, title) VALUES ($1::uuid, 'inspection', 'B10 Prüfung') RETURNING id::text`, e.presse)
	conn := e.id(`INSERT INTO import_export_connections (direction, kind, name, config, enabled) VALUES ('import', 'mqtt', $1, '{}', true) RETURNING id::text`, "B10 Conn "+e.sfx)
	mp := e.id(`INSERT INTO import_mappings (connection_id, source_ref, infrastructure_id, name, created_by) VALUES ($1::uuid, $2, $3::uuid, 'B10 Wert', $4::uuid) RETURNING id::text`,
		conn, "b10/"+e.sfx, e.linie, e.creator)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL, construction_by = NULL
			WHERE id = ANY($1::uuid[]) OR name LIKE '%' || $2`, []string{e.halle, e.linie, e.presse}, e.sfx)
		_, _ = e.pool.Exec(bg, `UPDATE projects SET infrastructure_id = NULL WHERE id = $1::uuid OR name LIKE '%' || $2`, e.project, e.sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM infrastructure WHERE name LIKE 'B10 Neu%' || $1`, e.sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM project_members WHERE project_id IN (SELECT id FROM projects WHERE id = $1::uuid OR name LIKE '%' || $2)`, e.project, e.sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE name LIKE 'B10 %' || $1`, e.sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = ANY($1::uuid[])`, []string{e.halle, e.linie, e.presse, e.project})
		_, _ = e.pool.Exec(bg, `DELETE FROM import_mappings WHERE id = $1::uuid`, mp)
		_, _ = e.pool.Exec(bg, `DELETE FROM import_export_connections WHERE id = $1::uuid`, conn)
		_, _ = e.pool.Exec(bg, `DELETE FROM infra_obligations WHERE id = $1::uuid`, ob)
		_, _ = e.pool.Exec(bg, `DELETE FROM faults WHERE id = ANY($1::uuid[])`, []string{fy, fd})
		_, _ = e.pool.Exec(bg, `DELETE FROM tickets WHERE id = $1::uuid`, tz)
	})

	h := newB6Handler(e)
	h.tmpl = tmpl
	h.constructionSwitch = true
	router := chi.NewRouter()
	router.Get("/infrastructure/{id}/construction/preview", h.InfraConstructionPreviewWeb)
	router.Post("/infrastructure/{id}/construction", h.InfraConstructionOnWeb)
	router.Post("/infrastructure/{id}/construction/off", h.InfraConstructionOffWeb)
	router.Post("/infrastructure/{id}/move", h.InfraMoveWeb)
	router.Post("/infrastructure", h.InfraCreate)
	router.Post("/records/{refType}/{id}/people", h.RecordPeopleWeb)
	roles := map[string]string{admin: "admin"}
	do := func(uid, method, path string, form url.Values) *httptest.ResponseRecorder {
		t.Helper()
		var body *strings.Reader
		if method == http.MethodGet {
			path += "?" + form.Encode()
			body = strings.NewReader("")
		} else {
			body = strings.NewReader(form.Encode())
		}
		rl := roles[uid]
		if rl == "" {
			rl = role
		}
		req := withUser(httptest.NewRequest(method, path, body), &users.User{ID: uid, Role: users.Role(rl)})
		if method != http.MethodGet {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	mark := func(id string) string {
		return e.id(`SELECT COALESCE(construction_project_id::text, '') FROM infrastructure WHERE id = $1::uuid`, id)
	}
	locked := func(uid, id string) bool {
		req := withUser(httptest.NewRequest(http.MethodGet, "/", nil), &users.User{ID: uid, Role: users.Role(role)})
		return h.constructionSight(req).Locked(id)
	}
	loc := func(rec *httptest.ResponseRecorder) string {
		s, _ := url.QueryUnescape(rec.Header().Get("Location"))
		return s
	}
	history := func(refType, id, like string) bool {
		var ok bool
		e.must(e.pool.QueryRow(e.ctx, `SELECT EXISTS (SELECT 1 FROM record_history WHERE ref_type = $1 AND ref_id = $2::uuid AND message LIKE $3)`, refType, id, like).Scan(&ok))
		return ok
	}
	isMember := func(uid string) bool {
		var ok bool
		e.must(e.pool.QueryRow(e.ctx, `SELECT EXISTS (SELECT 1 FROM project_members WHERE project_id = $1::uuid AND user_id = $2::uuid)`, e.project, uid).Scan(&ok))
		return ok
	}
	pf := url.Values{"project_id": {e.project}}

	// Ohne Sonderrecht: weder Vorschau noch Einschalten
	if rec := do(x, http.MethodGet, "/infrastructure/"+e.linie+"/construction/preview", pf); rec.Code != http.StatusForbidden {
		t.Errorf("X Vorschau: HTTP %d statt 403", rec.Code)
	}
	if rec := do(x, http.MethodPost, "/infrastructure/"+e.linie+"/construction", pf); rec.Code != http.StatusForbidden || mark(e.linie) != "" {
		t.Errorf("X Einschalten: HTTP %d statt 403, Kennzeichen %q", rec.Code, mark(e.linie))
	}

	// Vorschau: 2 offene Vorgänge (die erledigte Störung zählt nicht), 1 Prüfpflicht, 1 Import-Zuordnung;
	// Beteiligte außerhalb des Projekts: y und z (nicht die Person, die das Projekt angelegt hat)
	rec := do(admin, http.MethodGet, "/infrastructure/"+e.linie+"/construction/preview", pf)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, `data-open="2"`) || !strings.Contains(body, `data-obligations="1"`) || !strings.Contains(body, `data-values="1"`) {
		t.Errorf("Vorschau: HTTP %d %.600s", rec.Code, body)
	}
	if !strings.Contains(body, `value="`+y+`"`) || !strings.Contains(body, `value="`+z+`"`) || strings.Contains(body, `value="`+e.creator+`"`) || strings.Contains(body, `value="`+m+`"`) {
		t.Errorf("Vorschau: Beteiligte außerhalb des Projekts falsch: %.800s", body)
	}

	// Einschalten an der Linie mit y: Kennzeichen, Admin und y im Projekt, z nicht, Anlage des Projekts,
	// Historie an Anlage und Projekt; n sieht die Presse sofort nicht mehr
	if locked(n, e.presse) {
		t.Fatal("n: Presse vor dem Einschalten gesperrt")
	}
	rec = do(admin, http.MethodPost, "/infrastructure/"+e.linie+"/construction", url.Values{"project_id": {e.project}, "add_member": {y}})
	if !redirectOK(rec) || mark(e.linie) != e.project {
		t.Fatalf("Einschalten: HTTP %d %s, Kennzeichen %q", rec.Code, loc(rec), mark(e.linie))
	}
	if !isMember(admin) || !isMember(y) || isMember(z) {
		t.Errorf("Mitglieder: Admin %v, y %v, z %v", isMember(admin), isMember(y), isMember(z))
	}
	if got := e.id(`SELECT COALESCE(infrastructure_id::text, '') FROM projects WHERE id = $1::uuid`, e.project); got != e.linie {
		t.Errorf("Anlage des Projekts: %q statt Linie", got)
	}
	if !history("infrastructure", e.linie, "Projektmodus eingeschaltet%") || !history("project", e.project, "Projektmodus eingeschaltet%") {
		t.Error("Historie des Einschaltens fehlt an Anlage oder Projekt")
	}
	if !locked(n, e.presse) {
		t.Error("n: Presse nach dem Einschalten nicht sofort gesperrt")
	}

	// Einschalten an der Presse (unter der Linie): Meldung des Auslösers, nichts geändert
	if rec := do(admin, http.MethodPost, "/infrastructure/"+e.presse+"/construction", pf); !redirectErr(rec) || !strings.Contains(loc(rec), "Darüber oder darunter") || mark(e.presse) != "" {
		t.Errorf("Einschalten an der Presse: HTTP %d %s, Kennzeichen %q", rec.Code, loc(rec), mark(e.presse))
	}

	// Mitglied ohne Sonderrecht zieht die Presse aus dem Bau unter die Halle: abgelehnt
	if rec := do(m, http.MethodPost, "/infrastructure/"+e.presse+"/move", url.Values{"parent": {e.halle}, "from": {e.linie}}); rec.Code != http.StatusForbidden ||
		e.id(`SELECT parent_id::text FROM infrastructure WHERE id = $1::uuid`, e.presse) != e.linie {
		t.Errorf("Mitglied zieht die Presse aus dem Bau: HTTP %d %s", rec.Code, rec.Body.String())
	}

	// Einschalten an der Halle mit demselben Projekt: das Kennzeichen wandert von der Linie zur Halle
	if rec := do(admin, http.MethodPost, "/infrastructure/"+e.halle+"/construction", pf); !redirectOK(rec) || mark(e.halle) != e.project || mark(e.linie) != "" {
		t.Errorf("Einschalten an der Halle: HTTP %d %s, Halle %q, Linie %q", rec.Code, loc(rec), mark(e.halle), mark(e.linie))
	}
	if !history("infrastructure", e.linie, "Projektmodus beendet%") {
		t.Error("Linie: Historie „beendet“ fehlt nach dem Wandern zur Halle")
	}

	// Beenden: Kennzeichen weg, n sieht die Presse sofort wieder
	if !locked(n, e.presse) {
		t.Fatal("n: Presse unter der Halle im Bau nicht gesperrt")
	}
	if rec := do(x, http.MethodPost, "/infrastructure/"+e.halle+"/construction/off", nil); rec.Code != http.StatusForbidden || mark(e.halle) == "" {
		t.Errorf("X Beenden: HTTP %d statt 403", rec.Code)
	}
	if rec := do(admin, http.MethodPost, "/infrastructure/"+e.halle+"/construction/off", url.Values{"reason": {"Test"}}); !redirectOK(rec) || mark(e.halle) != "" {
		t.Errorf("Beenden: HTTP %d %s, Kennzeichen %q", rec.Code, loc(rec), mark(e.halle))
	}
	if !history("infrastructure", e.halle, "Projektmodus beendet%") || !history("project", e.project, "Projektmodus beendet%") {
		t.Error("Historie des Beendens fehlt an Anlage oder Projekt")
	}
	if locked(n, e.presse) {
		t.Error("n: Presse nach dem Beenden nicht sofort wieder sichtbar")
	}
	if rec := do(admin, http.MethodPost, "/infrastructure/"+e.halle+"/construction/off", url.Values{"reason": {"Test"}}); !redirectErr(rec) {
		t.Errorf("zweites Beenden: HTTP %d %s", rec.Code, loc(rec))
	}

	// Neues Projekt beim Einschalten: angelegt von der einschaltenden Person
	newName := "B10 Projekt neu " + e.sfx
	if rec := do(admin, http.MethodPost, "/infrastructure/"+e.linie+"/construction", url.Values{"new_project_name": {newName}}); !redirectOK(rec) {
		t.Errorf("Einschalten mit neuem Projekt: HTTP %d %s", rec.Code, loc(rec))
	}
	np := e.id(`SELECT COALESCE((SELECT id::text FROM projects WHERE name = $1), '')`, newName)
	if np == "" || mark(e.linie) != np || e.id(`SELECT created_by::text FROM projects WHERE id = $1::uuid`, np) != admin {
		t.Errorf("neues Projekt: %q, Kennzeichen %q", np, mark(e.linie))
	}
	if rec := do(admin, http.MethodPost, "/infrastructure/"+e.linie+"/construction/off", url.Values{"reason": {"Test"}}); !redirectOK(rec) {
		t.Errorf("Beenden (neues Projekt): HTTP %d %s", rec.Code, loc(rec))
	}

	// Anlegen als Anlage im Bau: mit Sonderrecht gekennzeichnet, ohne abgelehnt
	create := func(uid, name string) *httptest.ResponseRecorder {
		return do(uid, http.MethodPost, "/infrastructure", url.Values{"name": {name}, "type": {"plant"}, "parent_id": {e.halle},
			"construction": {"1"}, "construction_project_id": {e.project}})
	}
	if rec := create(admin, "B10 Neu A "+e.sfx); !redirectOK(rec) {
		t.Errorf("Anlegen im Bau: HTTP %d %s", rec.Code, loc(rec))
	} else if got := e.id(`SELECT COALESCE(construction_project_id::text, '') FROM infrastructure WHERE name = $1`, "B10 Neu A "+e.sfx); got != e.project {
		t.Errorf("Anlegen im Bau: Kennzeichen %q", got)
	}
	if rec := create(x, "B10 Neu X "+e.sfx); rec.Code != http.StatusForbidden {
		t.Errorf("X Anlegen im Bau: HTTP %d %s", rec.Code, loc(rec))
	}
	var nx int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM infrastructure WHERE name = $1`, "B10 Neu X "+e.sfx).Scan(&nx))
	if nx != 0 {
		t.Error("X Anlegen im Bau: Anlage trotzdem angelegt")
	}
	e.exec(`UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL, construction_by = NULL WHERE name = $1`, "B10 Neu A "+e.sfx)

	// „Beteiligte“: Projektleitung gesetzt → sieht den Bau; wieder entfernt → sieht ihn sofort nicht mehr
	if rec := do(admin, http.MethodPost, "/infrastructure/"+e.linie+"/construction", pf); !redirectOK(rec) {
		t.Fatalf("Einschalten (Beteiligte): HTTP %d %s", rec.Code, loc(rec))
	}
	if !locked(lead, e.presse) {
		t.Fatal("Leitung vorher: Presse nicht gesperrt")
	}
	people := func(responsible string) {
		if rec := do(admin, http.MethodPost, "/records/project/"+e.project+"/people", url.Values{"responsible_to": {responsible}, "assigned_to": {""}}); rec.Code != http.StatusOK {
			t.Fatalf("Beteiligte: HTTP %d %s", rec.Code, rec.Body.String())
		}
	}
	people(lead)
	if locked(lead, e.presse) {
		t.Error("Leitung gesetzt: Presse nicht sofort sichtbar")
	}
	people("")
	if !locked(lead, e.presse) {
		t.Error("Leitung entfernt: Presse nicht sofort gesperrt")
	}

	// Schalter aus: alle drei Wege 404, keine Karte, kein Haken; Anlegen mit Haken bleibt ohne Kennzeichen
	h.constructionSwitch = false
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/infrastructure/" + e.halle + "/construction/preview"},
		{http.MethodPost, "/infrastructure/" + e.halle + "/construction"},
		{http.MethodPost, "/infrastructure/" + e.linie + "/construction/off"},
	} {
		if rec := do(admin, c.method, c.path, pf); rec.Code != http.StatusNotFound {
			t.Errorf("Schalter aus: %s %s → HTTP %d statt 404", c.method, c.path, rec.Code)
		}
	}
	req := withUser(httptest.NewRequest(http.MethodGet, "/infrastructure/"+e.halle, nil), &users.User{ID: admin, Role: "admin"})
	if c := h.constructionCardFor(req, e.halle); c.Show {
		t.Error("Schalter aus: Karte „Projektmodus“ sichtbar")
	}
	if ok, _ := h.constructionCreateOptions(req); ok {
		t.Error("Schalter aus: Haken beim Anlegen sichtbar")
	}
	if rec := create(admin, "B10 Neu B "+e.sfx); !redirectOK(rec) {
		t.Errorf("Schalter aus, Anlegen: HTTP %d %s", rec.Code, loc(rec))
	} else if got := e.id(`SELECT COALESCE(construction_project_id::text, '') FROM infrastructure WHERE name = $1`, "B10 Neu B "+e.sfx); got != "" {
		t.Errorf("Schalter aus: angelegt mit Kennzeichen %q", got)
	}
	h.constructionSwitch = true
	if c := h.constructionCardFor(req, e.halle); !c.Show || !c.CanSwitch {
		t.Errorf("Schalter an: Karte %+v", c)
	}
}
