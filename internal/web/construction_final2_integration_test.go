//go:build integration

// Schlusskorrektur Projektmodus B1, zweiter Teil (W12–W15 aus final-fixes.md).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'TestConstructionFinal2' ./internal/web/
package web

import (
	"context"
	"net/url"
	"testing"

	"pdh/internal/core/users"
)

// W12: Umhängen über „Bearbeiten“ – wird das neue Übergeordnete zwischen Prüfung und Schreiben zur
// Anlage im Bau, muss die Prüfung unter der Sperre das merken (ohne Mitgliedschaft und Sonderrecht).
func TestConstructionFinal2MasterMove(t *testing.T) {
	e := newInfraParentEnv(t)
	a1 := e.infra("W12A ", "", "")
	b1 := e.infra("W12B ", "", "")
	kid := e.infra("W12K ", "", a1)
	proj := e.id(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "W12 Projekt "+e.sfx, e.user("w12cr", "viewer", false))
	role := "w12x" + e.sfx
	uid := e.user("w12u", role, false)
	e.grant(uid, "infrastructure.view", "", true)
	e.grant(uid, "infrastructure.edit", "", true)
	u := &users.User{ID: uid, Role: users.Role(role)}
	e.warm()
	infraMasterBeforeWrite = func(id string) {
		if id == kid { // „jemand anderes“ schaltet das Ziel in den Bau
			e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, proj, b1)
		}
	}
	t.Cleanup(func() {
		infraMasterBeforeWrite = nil
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, b1)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, proj)
	})
	rec := e.post(u, "/infrastructure/"+kid+"/edit", url.Values{"name": {"W12K " + e.sfx}, "type": {"plant"}, "parent_id": {b1}, "parent_from": {a1}})
	loc, _ := url.QueryUnescape(rec.Header().Get("Location"))
	if !redirectErr(rec) {
		t.Errorf("Umhängen in einen Bau ohne Mitgliedschaft wurde nicht abgelehnt: %d %s", rec.Code, loc)
	}
	if p := e.parentOf(kid); p != a1 {
		t.Errorf("Anlage ist trotzdem in den Bau umgehängt: Eltern %s, erwartet %s", p, a1)
	}
}
