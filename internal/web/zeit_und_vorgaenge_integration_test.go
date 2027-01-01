//go:build integration

// Anlage eines Vorgangs (Ticket/Störung) und einer Zeitbuchung ändern: Abteilung der
// neuen Anlage, Historie mit altem Wert, Zeitbuchung auf eine Anlage.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run ZeitVorgaenge ./internal/web/
package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/timetracking"
)

func TestZeitVorgaengeInfraDepartment(t *testing.T) {
	e := newATEnv(t)
	deptA, deptB := e.dept("ZVA"), e.dept("ZVB")
	infraA, infraA2, infraB := e.infra("ZV-A ", deptA, ""), e.infra("ZV-A2 ", deptA, ""), e.infra("ZV-B ", deptB, "")
	role := "zvtest" + e.sfx // Rolle ohne eigene Rechte
	editor := e.user("zved", role, false)
	e.grant(editor, "tickets.edit", deptA, true)
	global := e.user("zvgl", role, false)
	e.grant(global, "tickets.edit", "", true)
	involved := e.user("zvin", role, false)
	e.grant(involved, "infrastructure.view", deptA, true)
	ticket := e.id(`INSERT INTO tickets (title, status, infrastructure_id, created_by) VALUES ('ZV-Ticket', 'open'::ticket_status, $1::uuid, $2::uuid) RETURNING id::text`, infraA, editor)
	t.Cleanup(func() {
		e.exec(`DELETE FROM record_history WHERE ref_id = $1::uuid`, ticket)
		e.exec(`DELETE FROM tickets WHERE id = $1::uuid`, ticket)
	})
	e.warm()
	h := &Handler{db: e.pool, rbac: e.rb}
	r := chi.NewRouter()
	r.Post("/tickets/{id}/infrastructure-web", h.TicketInfrastructureWeb)
	move := func(uid, infra string) *httptest.ResponseRecorder {
		form := url.Values{"infrastructure_id": {infra}}
		req := withUser(httptest.NewRequest(http.MethodPost, "/tickets/"+ticket+"/infrastructure-web", strings.NewReader(form.Encode())),
			&users.User{ID: uid, Role: users.Role(role)})
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	current := func() string {
		return e.id(`SELECT COALESCE(infrastructure_id::text,'') FROM tickets WHERE id = $1::uuid`, ticket)
	}
	if rec := move(editor, infraB); rec.Code != http.StatusForbidden || current() != infraA {
		t.Errorf("fremde Abteilung: %d, Anlage %s", rec.Code, current())
	}
	if rec := move(editor, "kein-uuid"); rec.Code != http.StatusBadRequest {
		t.Errorf("ungültige Anlage: %d", rec.Code)
	}
	if rec := move(editor, infraA2); rec.Code != http.StatusOK || current() != infraA2 {
		t.Errorf("eigene Abteilung: %d %s", rec.Code, rec.Body.String())
	}
	var oldV, newV string
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(old_value,''), COALESCE(new_value,'') FROM record_history
		WHERE ref_id = $1::uuid AND field_name = 'infrastructure_id' ORDER BY created_at DESC LIMIT 1`, ticket).Scan(&oldV, &newV))
	if !strings.HasPrefix(oldV, "ZV-A ") || !strings.HasPrefix(newV, "ZV-A2 ") {
		t.Errorf("Historie: alt %q, neu %q", oldV, newV)
	}
	if rec := move(involved, infraB); rec.Code != http.StatusForbidden {
		t.Errorf("Beteiligter, fremde Anlage: %d", rec.Code)
	}
	if rec := move(involved, infraA); rec.Code != http.StatusOK || current() != infraA {
		t.Errorf("Beteiligter, sichtbare Anlage: %d %s", rec.Code, rec.Body.String())
	}
	if rec := move(global, infraB); rec.Code != http.StatusOK || current() != infraB {
		t.Errorf("Recht überall: %d %s", rec.Code, rec.Body.String())
	}
	if rec := move(global, ""); rec.Code != http.StatusOK || current() != "" {
		t.Errorf("Anlage entfernen: %d", rec.Code)
	}
}

func TestZeitVorgaengeTimeEditInfra(t *testing.T) {
	e := newATEnv(t)
	t.Chdir("../..")
	infraA, infraB := e.infra("ZT-A ", "", ""), e.infra("ZT-B ", "", "")
	uid := e.user("zt", "worker", false)
	e.warm()
	h := &Handler{db: e.pool, rbac: e.rb, time: timetracking.NewService(timetracking.NewRepository(e.pool))}
	pathA := h.infraPath(e.ctx, infraA)
	// je eine Minute im laufenden Monat: eigene Zeiten ändert die Person ohne weiteres Recht nur dort (auch am Ersten früh)
	first := monthSlot(0)
	plant := e.id(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min, infrastructure_id, target_kind)
		VALUES ($1::uuid, 'production', $2::uuid, $3, $4, $5, 1, $2::uuid, 'plant') RETURNING id::text`,
		uid, infraA, "Anlage: "+pathA+" – Werkzeug", first, first.Add(time.Minute))
	vorgang := e.id(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min)
		VALUES ($1::uuid, 'ticket', gen_random_uuid(), 'Ticket', $2, $3, 1) RETURNING id::text`, uid, first.Add(time.Minute), first.Add(2*time.Minute)) // nach der Anlagen-Buchung: keine Überschneidung (Zeit 1)
	t.Cleanup(func() { e.exec(`DELETE FROM time_entries WHERE user_id = $1::uuid`, uid) })
	r := chi.NewRouter()
	r.Post("/time/{id}/edit-web", h.TimeEditWeb)
	edit := func(id string, form url.Values) *httptest.ResponseRecorder {
		req := withUser(httptest.NewRequest(http.MethodPost, "/time/"+id+"/edit-web", strings.NewReader(form.Encode())),
			&users.User{ID: uid, Role: users.Role("worker")})
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	// Start/Ende im Format des Formulars (Ortszeit des Programms)
	var st, en time.Time
	e.must(e.pool.QueryRow(e.ctx, `SELECT started_at, ended_at FROM time_entries WHERE id = $1::uuid`, plant).Scan(&st, &en))
	sAt, eAt := st.In(time.Local).Format("2006-01-02T15:04"), en.In(time.Local).Format("2006-01-02T15:04")

	// Anlage leeren ist bei einer Buchung auf eine Anlage nicht erlaubt
	if rec := edit(plant, url.Values{"description": {"x"}, "started_at": {sAt}, "ended_at": {eAt}, "infrastructure_id": {""}}); rec.Code != http.StatusBadRequest {
		t.Errorf("Anlage leer: %d %s", rec.Code, rec.Body.String())
	}
	// Anlage wechseln: Anlage, Bezug und Anfang der Beschreibung folgen
	if rec := edit(plant, url.Values{"description": {"Anlage: " + pathA + " – Werkzeug"}, "started_at": {sAt}, "ended_at": {eAt}, "infrastructure_id": {infraB}}); rec.Code != http.StatusOK {
		t.Fatalf("Anlage wechseln: %d %s", rec.Code, rec.Body.String())
	}
	var gotInfra, gotRef, gotDesc string
	e.must(e.pool.QueryRow(e.ctx, `SELECT infrastructure_id::text, ref_id::text, description FROM time_entries WHERE id = $1::uuid`, plant).Scan(&gotInfra, &gotRef, &gotDesc))
	if gotInfra != infraB || gotRef != infraB || gotDesc != "Anlage: "+h.infraPath(e.ctx, infraB)+" – Werkzeug" {
		t.Errorf("nach Wechsel: Anlage %s, Bezug %s, Text %q", gotInfra, gotRef, gotDesc)
	}
	// Buchung auf einen Vorgang: Kostenstelle setzen, Bezug bleibt
	refBefore := e.id(`SELECT ref_id::text FROM time_entries WHERE id = $1::uuid`, vorgang)
	e.must(e.pool.QueryRow(e.ctx, `SELECT started_at, ended_at FROM time_entries WHERE id = $1::uuid`, vorgang).Scan(&st, &en))
	sAt, eAt = st.In(time.Local).Format("2006-01-02T15:04"), en.In(time.Local).Format("2006-01-02T15:04") // eigene Zeiten der Buchung
	if rec := edit(vorgang, url.Values{"description": {"Ticket"}, "started_at": {sAt}, "ended_at": {eAt}, "infrastructure_id": {infraA}}); rec.Code != http.StatusOK {
		t.Fatalf("Kostenstelle: %d %s", rec.Code, rec.Body.String())
	}
	e.must(e.pool.QueryRow(e.ctx, `SELECT infrastructure_id::text, ref_id::text FROM time_entries WHERE id = $1::uuid`, vorgang).Scan(&gotInfra, &gotRef))
	if gotInfra != infraA || gotRef != refBefore {
		t.Errorf("Vorgang: Anlage %s, Bezug %s (vorher %s)", gotInfra, gotRef, refBefore)
	}
	// fremder Eintrag: nichts ändern
	other := e.user("zt2", "worker", false)
	e.warm()
	req := withUser(httptest.NewRequest(http.MethodPost, "/time/"+vorgang+"/edit-web", strings.NewReader(url.Values{"started_at": {sAt}, "ended_at": {eAt}, "infrastructure_id": {infraB}}.Encode())),
		&users.User{ID: other, Role: users.Role("worker")})
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code == http.StatusOK || e.id(`SELECT infrastructure_id::text FROM time_entries WHERE id = $1::uuid`, vorgang) != infraA {
		t.Errorf("fremder Eintrag geändert: %d", rec.Code)
	}
}
