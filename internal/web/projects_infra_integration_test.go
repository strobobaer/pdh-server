//go:build integration

// Anlage eines Projekts ändern: nur die Anlage, Recht projects.edit für die
// Abteilung des Projekts und der neuen Anlage.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestProjectInfra ./internal/web/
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
	"pdh/internal/modules/projects"
)

func TestProjectInfraWebDepartmentScope(t *testing.T) {
	e := newATEnv(t)
	deptA, deptB := e.dept("PA"), e.dept("PB")
	infraA, infraA2, infraB := e.infra("PIA ", deptA, ""), e.infra("PIA2 ", deptA, ""), e.infra("PIB ", deptB, "")
	mgr := e.user("pim", "viewer", false)
	e.grant(mgr, "projects.edit", deptA, true)
	boss := e.user("pib", "viewer", false) // projects.edit überall
	e.grant(boss, "projects.edit", "", true)
	e.warm()
	pid := e.id(`INSERT INTO projects (id, name, description, start_date, infrastructure_id, created_by, responsible_to)
		VALUES (pdh_uuid_v7(), 'PI '||$1::text, 'Beschreibung bleibt', DATE '2026-11-01', $2::uuid, $3::uuid, $3::uuid) RETURNING id::text`, e.sfx, infraA, mgr)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM record_history WHERE ref_type = 'project' AND ref_id::text = $1`, pid)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM projects WHERE id = $1::uuid`, pid)
	})

	h := &Handler{db: e.pool, rbac: e.rb, projects: projects.NewService(projects.NewRepository(e.pool))}
	r := chi.NewRouter()
	r.Post("/projects/{id}/infrastructure", h.ProjectInfraWeb)
	u := &users.User{ID: mgr, Role: users.Role("viewer")}
	uBoss := &users.User{ID: boss, Role: users.Role("viewer")}
	doAs := func(who *users.User, infra string) *httptest.ResponseRecorder {
		req := withUser(httptest.NewRequest(http.MethodPost, "/projects/"+pid+"/infrastructure",
			strings.NewReader(url.Values{"infrastructure_id": {infra}}.Encode())), who)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	do := func(infra string) *httptest.ResponseRecorder { return doAs(u, infra) }
	read := func() (infra, desc string, hasStart bool, resp string) {
		e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(infrastructure_id::text,''), COALESCE(description,''), start_date IS NOT NULL, COALESCE(responsible_to::text,'')
			FROM projects WHERE id = $1::uuid`, pid).Scan(&infra, &desc, &hasStart, &resp))
		return
	}

	// fremde Abteilung: abgelehnt, Anlage bleibt
	if rec := do(infraB); rec.Code != http.StatusForbidden {
		t.Errorf("fremde Anlage: %d %s", rec.Code, rec.Body.String())
	}
	if got, _, _, _ := read(); got != infraA {
		t.Errorf("nach Ablehnung Anlage %q, erwartet %q", got, infraA)
	}
	// eigene Abteilung: gespeichert, übrige Felder bleiben
	if rec := do(infraA2); rec.Code != http.StatusOK {
		t.Fatalf("eigene Anlage: %d %s", rec.Code, rec.Body.String())
	}
	got, desc, hasStart, resp := read()
	if got != infraA2 {
		t.Errorf("Anlage %q, erwartet %q", got, infraA2)
	}
	if desc != "Beschreibung bleibt" || !hasStart || resp != mgr {
		t.Errorf("andere Felder verändert: desc=%q start=%v verantwortlich=%q", desc, hasStart, resp)
	}
	// Historie mit Anlagenpfad statt Kennung
	var hOld, hNew string
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(old_value,''), COALESCE(new_value,'') FROM record_history
		WHERE ref_type = 'project' AND ref_id::text = $1 ORDER BY created_at DESC LIMIT 1`, pid).Scan(&hOld, &hNew))
	if !strings.HasPrefix(hOld, "PIA ") || !strings.HasPrefix(hNew, "PIA2 ") {
		t.Errorf("Historie alt=%q neu=%q, erwartet Anlagennamen", hOld, hNew)
	}
	// leeren mit abteilungsbegrenztem Recht: abgelehnt (Projekt wäre sonst für alle Abteilungen offen)
	if rec := do(""); rec.Code != http.StatusForbidden {
		t.Errorf("abteilungsbegrenzt leeren: %d %s", rec.Code, rec.Body.String())
	}
	if got, _, _, _ := read(); got != infraA2 {
		t.Errorf("nach abgelehntem Leeren Anlage %q", got)
	}
	// htmx-Anfrage: Meldung mit 200, damit htmx sie anzeigt; Status im Kopf
	{
		req := withUser(httptest.NewRequest(http.MethodPost, "/projects/"+pid+"/infrastructure",
			strings.NewReader(url.Values{"infrastructure_id": {infraB}}.Encode())), u)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Header().Get("X-PDH-Status") != "403" || !strings.Contains(rec.Body.String(), "Keine Berechtigung für diese Anlage.") {
			t.Errorf("htmx fremde Anlage: %d %q %s", rec.Code, rec.Header().Get("X-PDH-Status"), rec.Body.String())
		}
	}
	// Gruppe mit Abteilung: Projekt bleibt gebunden, leeren erlaubt
	grp := e.id(`INSERT INTO user_groups (name, department_id) VALUES ($1, $2::uuid) RETURNING id::text`, "PIG"+e.sfx, deptA)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `UPDATE projects SET assigned_group_id = NULL WHERE id = $1::uuid`, pid)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM user_groups WHERE id = $1::uuid`, grp)
	})
	e.exec(`UPDATE projects SET assigned_group_id = $2::uuid WHERE id = $1::uuid`, pid, grp)
	if rec := do(""); rec.Code != http.StatusOK {
		t.Fatalf("leeren mit Gruppe: %d %s", rec.Code, rec.Body.String())
	}
	if got, _, _, _ := read(); got != "" {
		t.Errorf("nach Leeren Anlage %q", got)
	}
	// ohne Gruppe: wer projects.edit überall hat, darf leeren
	e.exec(`UPDATE projects SET assigned_group_id = NULL, infrastructure_id = $2::uuid WHERE id = $1::uuid`, pid, infraA)
	if rec := doAs(uBoss, ""); rec.Code != http.StatusOK {
		t.Fatalf("leeren mit Recht überall: %d %s", rec.Code, rec.Body.String())
	}
	if got, _, _, _ := read(); got != "" {
		t.Errorf("nach Leeren (überall) Anlage %q", got)
	}

	// Schnittstelle (projects.Handler.AssetAllowed): Benutzer im Kontext
	if !h.MayUseProjectAsset(withUser(httptest.NewRequest(http.MethodPost, "/", nil), u), infraA) {
		t.Error("Schnittstelle: eigene Anlage abgelehnt")
	}
	if h.MayUseProjectAsset(withUser(httptest.NewRequest(http.MethodPost, "/", nil), u), infraB) {
		t.Error("Schnittstelle: fremde Anlage erlaubt")
	}
}
