//go:build integration

package web

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/users"
)

// A1: Anlegen über POST /api/v1/infrastructure prüft unter der Bau-Sperre erneut. Wird das Ziel zwischen
// der ersten Prüfung und dem Schreiben zur Anlage im Bau, entsteht ohne Mitgliedschaft nichts darunter.
func TestConstructionFinal3APIWriteRecheck(t *testing.T) {
	e := newInfraParentEnv(t)
	a1 := e.infra("A1A ", "", "")
	proj := e.id(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "A1 Projekt "+e.sfx, e.user("a1cr", "viewer", false))
	role := "a1x" + e.sfx
	uid := e.user("a1u", role, false)
	e.grant(uid, "infrastructure.view", "", true)
	e.grant(uid, "infrastructure.edit", "", true)
	u := &users.User{ID: uid, Role: users.Role(role)}
	e.warm()
	target := e.infra("A1Ziel ", "", a1)
	ih := infrastructure.NewHandler(infrastructure.NewService(infrastructure.NewRepository(e.pool)))
	ih.ParentAllowed, ih.LockParent = e.h.apiInfraParent, e.h.apiInfraLock // wie GuardAPI
	t.Cleanup(func() {
		infraBeforeCreateWrite = nil
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, target)
		_, _ = e.pool.Exec(bg, `DELETE FROM infrastructure WHERE name LIKE 'A1Neu%' || $1`, e.sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, proj)
	})
	post := func(name string) *httptest.ResponseRecorder {
		body := `{"name":"` + name + e.sfx + `","type":"plant","parent_id":"` + target + `"}`
		req := withUser(httptest.NewRequest("POST", "/", strings.NewReader(body)), u)
		rec := httptest.NewRecorder()
		ih.Create(rec, req)
		return rec
	}
	infraBeforeCreateWrite = func() {
		e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, proj, target)
	}
	rec := post("A1Neu ")
	infraBeforeCreateWrite = nil
	if rec.Code != 403 {
		t.Errorf("Ziel wurde zwischen Prüfung und Schreiben zur Anlage im Bau, Antwort %d statt 403: %s", rec.Code, rec.Body.String())
	}
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM infrastructure WHERE parent_id = $1::uuid`, target).Scan(&n))
	if n != 0 {
		t.Errorf("%d Anlagen unter dem Ziel im Bau angelegt", n)
	}
	// ohne Wettlauf (Ziel nicht im Bau) geht es wie bisher
	e.exec(`UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, target)
	if rec := post("A1Neu2 "); rec.Code != 201 {
		t.Errorf("Anlegen ohne Wettlauf: %d %s", rec.Code, rec.Body.String())
	}
}
