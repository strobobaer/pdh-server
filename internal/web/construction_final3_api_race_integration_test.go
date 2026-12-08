//go:build integration

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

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

// lockProbe: meldet, ob beim Schreiben der Antwort die Sperre schon frei war.
type lockProbe struct {
	*httptest.ResponseRecorder
	released, early *bool
}

func (p lockProbe) WriteHeader(code int) {
	*p.early = !*p.released
	p.ResponseRecorder.WriteHeader(code)
}

// H2: Die Bau-Sperre wird nach dem Schreiben der Anlage freigegeben, nicht erst nach der Antwort.
func TestConstructionFinal4APILockReleasedBeforeResponse(t *testing.T) {
	e := newInfraParentEnv(t)
	role := "h2x" + e.sfx
	uid := e.user("h2u", role, false)
	e.grant(uid, "infrastructure.view", "", true)
	e.grant(uid, "infrastructure.edit", "", true)
	u := &users.User{ID: uid, Role: users.Role(role)}
	e.warm()
	target := e.infra("H2Ziel ", "", "")
	ih := infrastructure.NewHandler(infrastructure.NewService(infrastructure.NewRepository(e.pool)))
	var released, early bool
	ih.ParentAllowed = e.h.apiInfraParent
	ih.LockParent = func(r *http.Request, parent string) (func(), int, string) {
		rel, code, msg := e.h.apiInfraLock(r, parent)
		return func() {
			if rel != nil {
				rel()
			}
			released = true
		}, code, msg
	}
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM infrastructure WHERE name LIKE 'H2Neu%' || $1`, e.sfx)
	})
	body := `{"name":"H2Neu ` + e.sfx + `","type":"plant","parent_id":"` + target + `"}`
	req := withUser(httptest.NewRequest("POST", "/", strings.NewReader(body)), u)
	rec := httptest.NewRecorder()
	ih.Create(lockProbe{rec, &released, &early}, req)
	if rec.Code != 201 {
		t.Fatalf("Anlegen: %d %s", rec.Code, rec.Body.String())
	}
	if early {
		t.Error("die Bau-Sperre war beim Schreiben der Antwort noch nicht frei")
	}
}

// L1: Löst das Schreiben beim Anlegen über die Seite einen Panic aus, wird die Bau-Sperre trotzdem frei.
func TestConstructionFinal4bInfraCreateReleasesOnPanic(t *testing.T) {
	e := newInfraParentEnv(t)
	role := "l1x" + e.sfx
	uid := e.user("l1u", role, false)
	e.grant(uid, "infrastructure.view", "", true)
	e.grant(uid, "infrastructure.edit", "", true)
	u := &users.User{ID: uid, Role: users.Role(role)}
	e.warm()
	target := e.infra("L1Ziel ", "", "")
	infraInLockHook = func() { panic("L1 Test") } // das Schreiben löst einen Panic aus
	t.Cleanup(func() { infraInLockHook = nil })
	panicked := false
	func() {
		defer func() { panicked = recover() != nil }()
		e.post(u, "/infrastructure", url.Values{"parent_id": {target}, "name": {"L1Neu " + e.sfx}, "type": {"plant"}})
	}()
	infraInLockHook = nil
	if !panicked {
		t.Fatal("der Test hat keinen Panic ausgelöst")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	rel, err := e.h.holdConstruction(ctx)
	if err != nil {
		t.Fatalf("die Bau-Sperre blieb nach einem Panic gehalten: %v", err)
	}
	rel()
}
