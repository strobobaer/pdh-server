//go:build integration

// Zeitbuchung ändern (TimeEditWeb): fremde Buchungen nur mit „Zeiten aller sehen“ in
// der Abteilung der Buchung; gleichzeitige Änderungen an Zeit, Dauer oder Tätigkeit
// gehen nicht verloren (409 statt Überschreiben).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TimeEditScope ./internal/web/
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

func TestTimeEditScopeDepartment(t *testing.T) {
	e := newATEnv(t)
	t.Chdir("../..")
	deptA, deptB := e.dept("TSA"), e.dept("TSB")
	infraA, infraB := e.infra("TS-A ", deptA, ""), e.infra("TS-B ", deptB, "")
	role := "tstest" + e.sfx // Rolle ohne eigene Rechte
	ownerA := e.user("tsoa", role, false)
	ownerB := e.user("tsob", role, false)
	e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, ownerA, deptA)
	e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, ownerB, deptB)
	lead := e.user("tsle", role, false) // Zeiten aller sehen nur in Abteilung A
	e.grant(lead, "timetracking.view_all", deptA, true)
	boss := e.user("tsbo", role, false) // Zeiten aller sehen überall
	e.grant(boss, "timetracking.view_all", "", true)
	e.warm()
	h := &Handler{db: e.pool, rbac: e.rb, time: timetracking.NewService(timetracking.NewRepository(e.pool))}
	t.Cleanup(func() { e.exec(`DELETE FROM time_entries WHERE user_id = ANY($1::uuid[])`, []string{ownerA, ownerB}) })

	slot := 0 // je Buchung eigene zwei Stunden: Zeiten derselben Person dürfen sich nicht überschneiden (Zeit 1)
	entry := func(owner, infra string) string {
		slot++
		if infra == "" { // Zeit ohne Vorgang und ohne Anlage
			return e.id(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min, target_kind)
				VALUES ($1::uuid, 'production', gen_random_uuid(), 'Sonstiges', NOW() - $2::int * interval '2 hours', NOW() - $2::int * interval '2 hours' + interval '1 hour', 60, 'other') RETURNING id::text`, owner, slot)
		}
		return e.id(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min, infrastructure_id)
			VALUES ($1::uuid, 'production', gen_random_uuid(), 'Arbeit', NOW() - $3::int * interval '2 hours', NOW() - $3::int * interval '2 hours' + interval '1 hour', 60, $2::uuid) RETURNING id::text`, owner, infra, slot)
	}
	r := chi.NewRouter()
	r.Post("/time/{id}/edit-web", h.TimeEditWeb)
	times := func(id string) (string, string) {
		var st, en time.Time
		e.must(e.pool.QueryRow(e.ctx, `SELECT started_at, ended_at FROM time_entries WHERE id = $1::uuid`, id).Scan(&st, &en))
		return st.In(time.Local).Format("2006-01-02T15:04"), en.In(time.Local).Format("2006-01-02T15:04")
	}
	edit := func(uid, id, desc string) *httptest.ResponseRecorder {
		sAt, eAt := times(id)
		form := url.Values{"description": {desc}, "started_at": {sAt}, "ended_at": {eAt}}
		req := withUser(httptest.NewRequest(http.MethodPost, "/time/"+id+"/edit-web", strings.NewReader(form.Encode())),
			&users.User{ID: uid, Role: users.Role(role)})
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	desc := func(id string) string {
		return e.id(`SELECT COALESCE(description,'') FROM time_entries WHERE id = $1::uuid`, id)
	}

	onA, onB := entry(ownerB, infraA), entry(ownerA, infraB) // Abteilung über die Anlage, nicht die Person
	freeA, freeB := entry(ownerA, ""), entry(ownerB, "")     // ohne Anlage: Abteilung der buchenden Person
	cases := []struct {
		name, uid, id string
		want          int
	}{
		{"Leitung A, Anlage in A", lead, onA, http.StatusOK},
		{"Leitung A, Anlage in B", lead, onB, http.StatusNotFound},
		{"Leitung A, ohne Anlage, Person in A", lead, freeA, http.StatusOK},
		{"Leitung A, ohne Anlage, Person in B", lead, freeB, http.StatusNotFound},
		{"überall, Anlage in B", boss, onB, http.StatusOK},
		{"überall, ohne Anlage, Person in B", boss, freeB, http.StatusOK},
		{"eigene Buchung ohne Recht", ownerB, freeB, http.StatusOK},
	}
	// die eigene ohne weiteres Recht nur im laufenden Monat – auch am Monatsersten früh
	e.exec(`UPDATE time_entries SET started_at = $2, ended_at = $3, duration_min = 1 WHERE id = $1::uuid`, freeB, monthSlot(0), monthSlot(1))
	for _, c := range cases {
		before := desc(c.id)
		rec := edit(c.uid, c.id, "geändert "+c.name)
		if rec.Code != c.want {
			t.Errorf("%s: %d %s", c.name, rec.Code, rec.Body.String())
		}
		if c.want != http.StatusOK && desc(c.id) != before {
			t.Errorf("%s: trotz Ablehnung geändert", c.name)
		}
		if c.want == http.StatusNotFound && !strings.Contains(rec.Body.String(), errTimeEntryHidden) {
			t.Errorf("%s: Antwort verrät die Art: %s", c.name, rec.Body.String())
		}
	}
}

func TestTimeEditScopeConcurrent(t *testing.T) {
	e := newATEnv(t)
	t.Chdir("../..")
	role := "tctest" + e.sfx
	owner := e.user("tcow", role, false)
	e.warm()
	h := &Handler{db: e.pool, rbac: e.rb, time: timetracking.NewService(timetracking.NewRepository(e.pool))}
	t.Cleanup(func() {
		timeEditBeforeLock = nil
		e.exec(`DELETE FROM time_entries WHERE user_id = $1::uuid`, owner)
	})
	r := chi.NewRouter()
	r.Post("/time/{id}/edit-web", h.TimeEditWeb)

	// Jede gleichzeitige Änderung eines Felds, das das Formular bearbeitet, führt zu 409.
	changes := map[string]string{
		"Beginn":    `UPDATE time_entries SET started_at = started_at - interval '7 minutes' WHERE id = $1::uuid`,
		"Ende":      `UPDATE time_entries SET ended_at = ended_at + interval '7 minutes' WHERE id = $1::uuid`,
		"Dauer":     `UPDATE time_entries SET duration_min = 61 WHERE id = $1::uuid`,
		"Text":      `UPDATE time_entries SET description = 'parallel' WHERE id = $1::uuid`,
		"Tätigkeit": `UPDATE time_entries SET activity_id = (SELECT id FROM cost_activities LIMIT 1) WHERE id = $1::uuid`,
	}
	slot := 0 // je Durchlauf eigene drei Stunden: Zeiten derselben Person dürfen sich nicht überschneiden (Zeit 1)
	for name, change := range changes {
		slot++
		if name == "Tätigkeit" {
			var n int
			e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM cost_activities`).Scan(&n))
			if n == 0 {
				continue // keine Tätigkeit im Labor
			}
		}
		id := e.id(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min, target_kind)
			VALUES ($1::uuid, 'production', gen_random_uuid(), 'Start', NOW() - $2::int * interval '3 hours', NOW() - $2::int * interval '3 hours' + interval '1 hour', 60, 'other') RETURNING id::text`, owner, slot)
		var st, en time.Time
		e.must(e.pool.QueryRow(e.ctx, `SELECT started_at, ended_at FROM time_entries WHERE id = $1::uuid`, id).Scan(&st, &en))
		var after string
		timeEditBeforeLock = func() {
			e.exec(change, id)
			after = e.id(`SELECT started_at::text || '|' || COALESCE(ended_at::text,'') || '|' || COALESCE(duration_min::text,'') || '|' ||
				COALESCE(description,'') || '|' || COALESCE(activity_id::text,'') FROM time_entries WHERE id = $1::uuid`, id)
		}
		form := url.Values{"description": {"Formular"}, "started_at": {st.Add(-30 * time.Minute).In(time.Local).Format("2006-01-02T15:04")},
			"ended_at": {en.In(time.Local).Format("2006-01-02T15:04")}}
		req := withUser(httptest.NewRequest(http.MethodPost, "/time/"+id+"/edit-web", strings.NewReader(form.Encode())),
			&users.User{ID: owner, Role: users.Role(role)})
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		timeEditBeforeLock = nil
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "inzwischen geändert") {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
		now := e.id(`SELECT started_at::text || '|' || COALESCE(ended_at::text,'') || '|' || COALESCE(duration_min::text,'') || '|' ||
			COALESCE(description,'') || '|' || COALESCE(activity_id::text,'') FROM time_entries WHERE id = $1::uuid`, id)
		if now != after {
			t.Errorf("%s: gleichzeitige Änderung überschrieben: %s statt %s", name, now, after)
		}
	}
}

// Löschen (TimeDeleteWeb): dieselbe Abteilungsgrenze wie beim Ändern.
func TestTimeDeleteScopeDepartment(t *testing.T) {
	e := newATEnv(t)
	t.Chdir("../..")
	deptA, deptB := e.dept("TDA"), e.dept("TDB")
	infraA, infraB := e.infra("TD-A ", deptA, ""), e.infra("TD-B ", deptB, "")
	role := "tdtest" + e.sfx // Rolle ohne eigene Rechte
	ownerA := e.user("tdoa", role, false)
	ownerB := e.user("tdob", role, false)
	e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, ownerA, deptA)
	e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, ownerB, deptB)
	lead := e.user("tdle", role, false) // Zeiten aller sehen nur in Abteilung A
	e.grant(lead, "timetracking.view_all", deptA, true)
	boss := e.user("tdbo", role, false) // Zeiten aller sehen überall
	e.grant(boss, "timetracking.view_all", "", true)
	e.warm()
	h := &Handler{db: e.pool, rbac: e.rb, time: timetracking.NewService(timetracking.NewRepository(e.pool))}
	t.Cleanup(func() { e.exec(`DELETE FROM time_entries WHERE user_id = ANY($1::uuid[])`, []string{ownerA, ownerB}) })

	slot := 0 // je Buchung eigene zwei Stunden: Zeiten derselben Person dürfen sich nicht überschneiden (Zeit 1)
	entry := func(owner, infra string) string {
		slot++
		if infra == "" {
			return e.id(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min, target_kind)
				VALUES ($1::uuid, 'production', gen_random_uuid(), 'Sonstiges', NOW() - $2::int * interval '2 hours', NOW() - $2::int * interval '2 hours' + interval '1 hour', 60, 'other') RETURNING id::text`, owner, slot)
		}
		return e.id(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min, infrastructure_id)
			VALUES ($1::uuid, 'production', gen_random_uuid(), 'Arbeit', NOW() - $3::int * interval '2 hours', NOW() - $3::int * interval '2 hours' + interval '1 hour', 60, $2::uuid) RETURNING id::text`, owner, infra, slot)
	}
	r := chi.NewRouter()
	r.Delete("/time/{id}/delete-web", h.TimeDeleteWeb)
	del := func(uid, id string) *httptest.ResponseRecorder {
		req := withUser(httptest.NewRequest(http.MethodDelete, "/time/"+id+"/delete-web", nil),
			&users.User{ID: uid, Role: users.Role(role)})
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	exists := func(id string) bool {
		return e.id(`SELECT COUNT(*)::text FROM time_entries WHERE id = $1::uuid`, id) == "1"
	}

	const missing = "00000000-0000-0000-0000-000000000000"
	// die eigene ohne weiteres Recht nur im laufenden Monat – auch am Monatsersten früh
	ownB := entry(ownerB, infraB)
	e.exec(`UPDATE time_entries SET started_at = $2, ended_at = $3, duration_min = 1 WHERE id = $1::uuid`, ownB, monthSlot(0), monthSlot(1))
	cases := []struct {
		name, uid, id string
		want          int
	}{
		{"Leitung A, Anlage in A", lead, entry(ownerB, infraA), http.StatusNoContent},
		{"Leitung A, Anlage in B", lead, entry(ownerA, infraB), http.StatusNotFound},
		{"Leitung A, ohne Anlage, Person in A", lead, entry(ownerA, ""), http.StatusNoContent},
		{"Leitung A, ohne Anlage, Person in B", lead, entry(ownerB, ""), http.StatusNotFound},
		{"überall, Anlage in B", boss, entry(ownerA, infraB), http.StatusNoContent},
		{"überall, ohne Anlage, Person in B", boss, entry(ownerB, ""), http.StatusNoContent},
		{"eigene Buchung ohne Recht", ownerB, ownB, http.StatusNoContent},
		{"fremde Buchung ohne Recht", ownerA, entry(ownerB, ""), http.StatusNotFound},
		{"nicht vorhanden", boss, missing, http.StatusNotFound},
	}
	for _, c := range cases {
		rec := del(c.uid, c.id)
		if rec.Code != c.want {
			t.Errorf("%s: %d %s", c.name, rec.Code, rec.Body.String())
		}
		if c.want == http.StatusNotFound {
			if c.id != missing && !exists(c.id) {
				t.Errorf("%s: trotz Ablehnung gelöscht", c.name)
			}
			if !strings.Contains(rec.Body.String(), errTimeEntryHidden) {
				t.Errorf("%s: Antwort verrät die Art: %s", c.name, rec.Body.String())
			}
		}
		if c.want == http.StatusNoContent && exists(c.id) {
			t.Errorf("%s: nicht gelöscht", c.name)
		}
	}
}
