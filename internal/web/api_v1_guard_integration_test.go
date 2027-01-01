//go:build integration

// Schnittstelle /api/v1: schreibende Wege, die bis 0.82.106 kein oder ein zu weites Recht prüften.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run APIV1 ./internal/web/
package web

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"pdh/internal/core/users"
)

// upload: eine Textdatei an einen Datensatz hängen, wie pdh-attachments.js.
func (e *apiEnv) upload(refType, refID, uid, role string) *httptest.ResponseRecorder {
	e.t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	f, err := mw.CreateFormFile("files", "notiz.txt")
	e.must(err)
	_, err = f.Write([]byte("Prüfung der Schnittstelle"))
	e.must(err)
	e.must(mw.Close())
	r := httptest.NewRequest("POST", "/api/v1/attachments/"+refType+"/"+refID, &b)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r.Header.Set("Authorization", "Bearer "+e.token(uid, role))
	w := httptest.NewRecorder()
	e.root.ServeHTTP(w, r)
	return w
}

func (e *apiEnv) want(what string, w *httptest.ResponseRecorder, code int) {
	e.t.Helper()
	if w.Code != code {
		e.t.Errorf("%s: %d, erwartet %d: %s", what, w.Code, code, w.Body.String())
	}
}

func TestAPIV1CostCenters(t *testing.T) {
	e := newAPIEnv(t)
	tech := e.user("apitech", e.roleTech, false)
	boss := e.user("apikst", e.roleTech, false)
	e.grant(boss, permCostCenters, "", true)
	e.warm()
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM cost_centers WHERE created_by = ANY($1::uuid[])`, []string{tech, boss})
	})
	no := "K" + e.sfx
	if len(no) > 18 {
		no = no[:18]
	}
	// Anlegen verlangt seit 0.82.110 das Recht costcenters.manage (die Auswahl zeigt „Neu“ nur damit)
	e.want("Techniker legt an", e.call("POST", "/costcenters", tech, e.roleTech, `{"number":"`+no+`","name":"Alt"}`), http.StatusForbidden)
	e.want("Techniker legt an (mit Schrägstrich)", e.call("POST", "/costcenters/", tech, e.roleTech, `{"number":"`+no+`","name":"Alt"}`), http.StatusForbidden)
	if n := e.id(`SELECT count(*)::text FROM cost_centers WHERE number = $1`, no); n != "0" {
		t.Fatalf("Techniker hat trotz 403 eine Kostenstelle angelegt: %s", n)
	}
	e.want("mit Recht anlegen", e.call("POST", "/costcenters/", boss, e.roleTech, `{"number":"`+no+`","name":"Alt"}`), http.StatusCreated)
	id := e.id(`SELECT id::text FROM cost_centers WHERE number = $1`, no)
	e.want("Techniker ändert", e.call("POST", "/costcenters/"+id, tech, e.roleTech, `{"number":"`+no+`","name":"Neu"}`), http.StatusForbidden)
	e.want("Techniker deaktiviert", e.call("DELETE", "/costcenters/"+id, tech, e.roleTech, ""), http.StatusForbidden)
	if got := e.id(`SELECT name || '/' || active FROM cost_centers WHERE id = $1::uuid`, id); got != "Alt/true" {
		t.Errorf("Kostenstelle ist jetzt %s", got)
	}
	e.want("mit Recht ändern", e.call("POST", "/costcenters/"+id, boss, e.roleTech, `{"number":"`+no+`","name":"Neu"}`), http.StatusOK)
}

// Ersatzrecht: „Rollen verwalten“ genügt wie in der Anzeige (CanCostCenters) und den Stammdaten (gateAltPerms).
func TestAPIV1CostCentersAltPerm(t *testing.T) {
	e := newAPIEnv(t)
	roles := e.user("apiroles", e.roleTech, false)
	e.grant(roles, "system.manage_roles", "", true)
	e.warm()
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM cost_centers WHERE created_by = $1::uuid`, roles)
	})
	no := "R" + e.sfx
	if len(no) > 18 {
		no = no[:18]
	}
	e.want("Rollen verwalten legt an", e.call("POST", "/costcenters", roles, e.roleTech, `{"number":"`+no+`","name":"Ersatz"}`), http.StatusCreated)
}

func TestAPIV1InfrastructureDepartment(t *testing.T) {
	e := newAPIEnv(t)
	mine, other := e.dept("apimein"), e.dept("apifremd")
	aMine, aOther := e.infra("apimein", mine, ""), e.infra("apifremd", other, "")
	u := e.user("apiinfra", e.roleTech, false)
	e.grant(u, "infrastructure.edit", mine, true)
	tech := e.user("apitech", e.roleTech, false)
	e.warm()
	add := func(uid, parent, name string) *httptest.ResponseRecorder {
		e.t.Cleanup(func() {
			_, _ = e.pool.Exec(context.Background(), `DELETE FROM infrastructure WHERE name = $1`, name+e.sfx)
		})
		return e.call("POST", "/infrastructure", uid, e.roleTech, `{"parent_id":`+parent+`,"name":"`+name+e.sfx+`","type":"plant"}`)
	}
	e.want("ohne Recht anlegen", add(tech, `"`+aMine+`"`, "apin1"), http.StatusForbidden)
	e.want("unter fremder Abteilung anlegen", add(u, `"`+aOther+`"`, "apin2"), http.StatusForbidden)
	e.want("ganz oben anlegen", add(u, `null`, "apin3"), http.StatusForbidden)
	e.want("ganz oben mit leerer Kennung", add(u, `""`, "apin4"), http.StatusForbidden)
	e.want("in der eigenen Abteilung anlegen", add(u, `"`+aMine+`"`, "apin5"), http.StatusCreated)
	upd := `{"name":"geaendert` + e.sfx + `"}`
	e.want("fremde Anlage ändern", e.call("POST", "/infrastructure/"+aOther, u, e.roleTech, upd), http.StatusForbidden)
	e.want("eigene Anlage ändern", e.call("POST", "/infrastructure/"+aMine, u, e.roleTech, upd), http.StatusOK)
	if got := e.id(`SELECT name FROM infrastructure WHERE id = $1::uuid`, aOther); got != "apifremd"+e.sfx {
		t.Errorf("fremde Anlage heißt jetzt %s", got)
	}
}

func TestAPIV1MaintenancePlanDepartment(t *testing.T) {
	e := newAPIEnv(t)
	mine, other := e.dept("apimein"), e.dept("apifremd")
	u := e.user("apiplan", e.roleTech, false)
	e.grant(u, "maintenance.edit", mine, true)
	e.warm()
	plan := func(name, dept string) string {
		id := e.id(`INSERT INTO maintenance_plans (name, infrastructure_id, created_by) VALUES ($1, $2::uuid, $3::uuid) RETURNING id::text`, name+e.sfx, e.infra(name, dept, ""), u)
		e.t.Cleanup(func() {
			_, _ = e.pool.Exec(context.Background(), `DELETE FROM maintenance_plans WHERE id = $1::uuid`, id)
		})
		return id
	}
	pMine, pOther := plan("apiplana", mine), plan("apiplanb", other)
	e.want("fremder Plan", e.call("POST", "/maintenance/plans/"+pOther+"/active", u, e.roleTech, `{"active":false}`), http.StatusForbidden)
	e.want("eigener Plan", e.call("POST", "/maintenance/plans/"+pMine+"/active", u, e.roleTech, `{"active":false}`), http.StatusOK)
	if got := e.id(`SELECT active::text FROM maintenance_plans WHERE id = $1::uuid`, pOther); got != "true" {
		t.Error("fremder Plan wurde abgeschaltet")
	}
}

func TestAPIV1TimeDeleteDepartment(t *testing.T) {
	e := newAPIEnv(t)
	mine, other := e.dept("apimein"), e.dept("apifremd")
	worker := e.user("apiwerker", e.roleTech, false)
	u := e.user("apizeit", e.roleTech, false)
	e.grant(u, "timetracking.view_all", mine, true)
	tech := e.user("apitech", e.roleTech, false)
	e.warm()
	slot := 0 // je Buchung eigene zwei Stunden: Zeiten derselben Person dürfen sich nicht überschneiden (Zeit 1)
	entry := func(uid, dept, name string) string {
		slot++
		return e.id(`INSERT INTO time_entries (user_id, ref_type, ref_id, infrastructure_id, target_kind, started_at, ended_at, duration_min)
			SELECT $1::uuid, 'production', i, i, 'plant', NOW() - $3::int * interval '2 hours', NOW() - $3::int * interval '2 hours' + interval '1 hour', 60 FROM (SELECT $2::uuid) x(i) RETURNING id::text`,
			uid, e.infra(name, dept, ""), slot)
	}
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM time_entries WHERE user_id = ANY($1::uuid[])`, []string{worker, u, tech})
	})
	left := func(id string) bool {
		return e.id(`SELECT count(*)::text FROM time_entries WHERE id = $1::uuid`, id) == "1"
	}
	foreign, near, own := entry(worker, other, "apiz1"), entry(worker, mine, "apiz2"), entry(tech, other, "apiz3")
	// die eigene ohne weiteres Recht nur im laufenden Monat – auch am Monatsersten früh
	e.exec(`UPDATE time_entries SET started_at = $2, ended_at = $3, duration_min = 1 WHERE id = $1::uuid`, own, monthSlot(0), monthSlot(1))
	for _, c := range []struct {
		what, id, uid string
		gone          bool
	}{
		{"fremde Buchung ohne Recht", near, tech, false},
		{"fremde Buchung, andere Abteilung", foreign, u, false},
		{"fremde Buchung, eigene Abteilung", near, u, true},
		{"eigene Buchung", own, tech, true},
	} {
		w := e.call("DELETE", "/time/"+c.id, c.uid, e.roleTech, "")
		if left(c.id) == c.gone {
			t.Errorf("%s: gelöscht = %v, erwartet %v (%d)", c.what, !left(c.id), c.gone, w.Code)
		}
	}
}

func TestAPIV1AttachmentsNeedRecordRight(t *testing.T) {
	e := newAPIEnv(t)
	t.Chdir(t.TempDir()) // Dateien liegen unter ./uploads
	tech := e.user("apitech", e.roleTech, false)
	ticket := e.id(`INSERT INTO tickets (title, description, created_by) VALUES ($1, '', $2::uuid) RETURNING id::text`, "api"+e.sfx, tech)
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM attachments WHERE created_by = $1::uuid`, tech)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM record_history WHERE created_by = $1::uuid`, tech)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM tickets WHERE id = $1::uuid`, ticket)
	})
	const id = "01900000-0000-7000-8000-00000000aaaa"
	e.want("eigenes Ticket", e.upload("ticket", ticket, tech, e.roleTech), http.StatusCreated)
	e.want("unbekannte Art", e.upload("irgendwas", id, tech, e.roleTech), http.StatusBadRequest)
	e.want("Kennung ist keine UUID", e.upload("ticket", "keine-kennung", tech, e.roleTech), http.StatusNotFound)
	e.want("Pfad in der Art", e.upload("..%2F..%2Fweb", id, tech, e.roleTech), http.StatusNotFound)
	for _, kind := range []string{refPurchase, "ms_document", "business_partner", "inventory", "storage", "maint_check_item", "help", setupRef} {
		e.want(kind+" ohne Recht", e.upload(kind, id, tech, e.roleTech), http.StatusForbidden)
		e.want(kind+" Datensatzbild ohne Recht", e.call("POST", "/attachments/"+kind+"/"+id+"/"+id+"/record-image", tech, e.roleTech, ""), http.StatusForbidden)
	}
	if n := e.id(`SELECT count(*)::text FROM attachments WHERE created_by = $1::uuid`, tech); n != "1" {
		t.Errorf("%s Anhänge gespeichert, erwartet 1", n)
	}
	e.grant(tech, "maintenance.edit", "", true)
	e.warm()
	e.want("Prüfpunkt mit Recht", e.upload("maint_check_item", id, tech, e.roleTech), http.StatusCreated)
}

func TestAPIV1ShiftsNeedRight(t *testing.T) {
	e := newAPIEnv(t)
	tech := e.user("apitech", e.roleTech, false)
	const id = "01900000-0000-7000-8000-00000000aaaa"
	for _, p := range []string{"/shifts/models", "/shifts/assign", "/shifts/plans/generate", "/shifts/teams", "/shifts/teams/locksmith-assignments/1", "/shifts/absences/" + id + "/approve"} {
		e.want("POST "+p, e.call("POST", p, tech, "admin", `{}`), http.StatusForbidden) // Token behauptet admin
	}
	e.want("DELETE Team", e.call("DELETE", "/shifts/teams/"+id, tech, "admin", ""), http.StatusForbidden)
}

// Terminals (Systembenutzer) und das Token des Assistenten am Leitstand arbeiten mit der Prüfung des
// Kontos weiter; wird das Konto deaktiviert, endet auch das lang gültige Token.
func TestAPIV1AccountCheckKeepsTerminals(t *testing.T) {
	e := newAPIEnv(t)
	term := e.user("apiterm", e.roleTech, true)
	person := e.user("apiperson", e.roleTech, false)
	e.want("Systembenutzer", e.call("GET", "/time/running", term, e.roleTech, ""), http.StatusOK)

	ticket := e.id(`INSERT INTO tickets (title, description, created_by) VALUES ($1, '', $2::uuid) RETURNING id::text`, "api"+e.sfx, person)
	e.t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM tickets WHERE id = $1::uuid`, ticket) })
	tok, err := e.h.users.IssueToken(&users.User{ID: person, Role: users.Role(e.roleTech)}, time.Minute, map[string]interface{}{"scope": boardCompleteScope, "ref": "ticket:" + ticket})
	e.must(err)
	get := func(path string) int {
		r := httptest.NewRequest("GET", "/api/v1"+path, nil)
		r.Header.Set("Authorization", "Bearer "+tok)
		w := httptest.NewRecorder()
		e.root.ServeHTTP(w, r)
		return w.Code
	}
	if c := get("/tickets/" + ticket + "/pending-parts"); c == http.StatusUnauthorized || c == http.StatusForbidden {
		t.Errorf("Token des Assistenten am eigenen Vorgang: %d", c)
	}
	if c := get("/users/" + person); c == http.StatusOK {
		t.Error("Token des Assistenten liest Konten")
	}

	e.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, term)
	e.h.apiAcc = apiAccounts{} // statt apiAccountRecheck abzuwarten
	e.want("deaktivierter Systembenutzer", e.call("GET", "/time/running", term, e.roleTech, ""), http.StatusUnauthorized)
}

// Wechselt die Buchung zwischen Prüfung und Löschen in eine fremde Abteilung, bleibt sie stehen.
func TestAPIV1TimeDeleteRace(t *testing.T) {
	e := newAPIEnv(t)
	mine, other := e.dept("apimein"), e.dept("apifremd")
	worker := e.user("apiwerker", e.roleTech, false)
	u := e.user("apizeit", e.roleTech, false)
	e.grant(u, "timetracking.view_all", mine, true)
	e.warm()
	near, far := e.infra("apir1", mine, ""), e.infra("apir2", other, "")
	id := e.id(`INSERT INTO time_entries (user_id, ref_type, ref_id, infrastructure_id, target_kind, started_at, ended_at, duration_min)
		VALUES ($1::uuid, 'production', $2::uuid, $2::uuid, 'plant', NOW() - interval '1 hour', NOW(), 60) RETURNING id::text`, worker, near)
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM time_entries WHERE user_id = $1::uuid`, worker)
	})
	moved := false
	e.h.hasPermHook = func(r *http.Request, perm string) bool { // nach dem Lesen der Buchung, vor dem Löschen
		moved = true
		e.exec(`UPDATE time_entries SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, id, far)
		return e.rb.HasPermissionForUser(getUser(r).ID, string(getUser(r).Role), perm)
	}
	w := e.call("DELETE", "/time/"+id, u, e.roleTech, "")
	e.h.hasPermHook = nil
	if !moved {
		t.Fatal("Prüfung nicht durchlaufen")
	}
	if n := e.id(`SELECT count(*)::text FROM time_entries WHERE id = $1::uuid`, id); n != "1" {
		t.Errorf("inzwischen fremde Buchung wurde gelöscht (%d)", w.Code)
	}
	e.want("verschobene Buchung", w, http.StatusConflict)
	e.want("unbekannte Buchung", e.call("DELETE", "/time/01900000-0000-7000-8000-00000000aaaa", u, e.roleTech, ""), http.StatusNotFound)
}
