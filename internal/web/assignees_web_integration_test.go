//go:build integration

// Mehrere Zuständige (assignees_web.go, internal/core/assignees) gegen die Labor-Datenbank:
// Rechte beim Speichern, Abteilungsgrenze, „meine“, Sicht und Mitwirkende.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Assignees ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/assignees"
	"pdh/internal/core/users"
)

type asgEnv struct {
	*atEnv
	h                              *Handler
	srv                            http.Handler
	other, resp, anna, bert, clara string
}

func newAsgEnv(t *testing.T) *asgEnv {
	e := &asgEnv{atEnv: newATEnv(t)}
	e.other = e.user("asgo", "viewer", false)
	e.resp = e.user("asgr", "viewer", false)
	e.anna = e.user("asga", "viewer", false)
	e.bert = e.user("asgb", "viewer", false)
	e.clara = e.user("asgc", "viewer", false)
	e.warm()
	e.h = &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), matSecret, 1), jwtSecret: matSecret}
	r := chi.NewRouter()
	r.Post("/records/{refType}/{id}/people", e.h.RecordPeopleWeb)
	e.srv = e.h.PermissionGateMiddleware(r)
	// läuft vor dem Aufräumen der Benutzer (LIFO): erst die Vorgänge samt Zuständigen
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM tasks WHERE title LIKE '%'||$1`, e.sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM tickets WHERE title LIKE '%'||$1`, e.sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM faults WHERE title LIKE '%'||$1`, e.sfx)
		for _, uid := range []string{e.other, e.resp, e.anna, e.bert, e.clara} {
			_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE created_by = $1::uuid`, uid)
			_, _ = e.pool.Exec(bg, `DELETE FROM user_permissions WHERE user_id = $1::uuid`, uid)
		}
	})
	return e
}

func (e *asgEnv) ticket(assigned, responsible, infra string) string {
	return e.id(`INSERT INTO tickets (title, priority, status, assigned_to, responsible_to, infrastructure_id, created_by)
		VALUES ($1, 'medium', 'open', NULLIF($2,'')::uuid, NULLIF($3,'')::uuid, NULLIF($4,'')::uuid, $5::uuid) RETURNING id::text`,
		"Zuständige "+e.sfx, assigned, responsible, infra, e.other)
}

func (e *asgEnv) save(uid, ticket string, form url.Values) *httptest.ResponseRecorder {
	e.t.Helper()
	u, err := e.h.users.GetByID(e.ctx, uid)
	e.must(err)
	r := httptest.NewRequest("POST", "/records/ticket/"+ticket+"/people", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.AddCookie(&http.Cookie{Name: "pdh_token", Value: matSign(e.t, matSecret, jwt.MapClaims{"sub": uid})})
	w := httptest.NewRecorder()
	e.srv.ServeHTTP(w, withUser(r, u))
	return w
}

func people(ids ...string) url.Values {
	return url.Values{"assignees_sent": {"1"}, "assignees": ids}
}

func (e *asgEnv) list(ticket string) string {
	e.t.Helper()
	ids, err := assignees.List(e.ctx, e.pool, "ticket", ticket)
	e.must(err)
	return strings.Join(ids, ",")
}

func (e *asgEnv) column(ticket string) string {
	return e.id(`SELECT COALESCE(assigned_to::text,'') FROM tickets WHERE id = $1::uuid`, ticket)
}

func TestAssigneesSaveRights(t *testing.T) {
	e := newAsgEnv(t)
	tid := e.ticket("", e.resp, "")

	// ohne Recht und unbeteiligt: abgelehnt
	if w := e.save(e.clara, tid, people(e.clara)); w.Code != http.StatusForbidden {
		t.Fatalf("unbeteiligt: %d %s", w.Code, w.Body)
	}
	if got := e.list(tid); got != "" {
		t.Fatalf("trotz Ablehnung geschrieben: %q", got)
	}
	// der Verantwortliche darf, auch ohne Recht
	if w := e.save(e.resp, tid, people(e.anna, e.bert)); w.Code != http.StatusOK {
		t.Fatalf("verantwortlich: %d %s", w.Code, w.Body)
	}
	if got := e.list(tid); got != e.anna+","+e.bert {
		t.Fatalf("Liste %q", got)
	}
	if got := e.column(tid); got != e.anna {
		t.Fatalf("Spalte %q, erwartet erste Person", got)
	}
	// das Feld Verantwortlich fehlte im Formular: bleibt
	if got := e.id(`SELECT COALESCE(responsible_to::text,'') FROM tickets WHERE id = $1::uuid`, tid); got != e.resp {
		t.Fatalf("Verantwortlich %q", got)
	}
	var old, neu string
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(old_value,''), COALESCE(new_value,'') FROM record_history
		WHERE ref_type = 'ticket' AND ref_id = $1::uuid AND field_name = 'assignees' ORDER BY created_at DESC LIMIT 1`, tid).Scan(&old, &neu))
	if neu == "" {
		t.Errorf("Historie ohne Namen: %q -> %q", old, neu)
	}
	// Reihenfolge ändern: neue Hauptperson in der Spalte
	if w := e.save(e.resp, tid, people(e.bert, e.anna)); w.Code != http.StatusOK || e.column(tid) != e.bert {
		t.Fatalf("Reihenfolge: %d %q", w.Code, e.column(tid))
	}
	// unbekannte Person: 400, nichts geändert
	if w := e.save(e.resp, tid, people("00000000-0000-7000-8000-000000000001")); w.Code != http.StatusBadRequest {
		t.Fatalf("unbekannte Person: %d %s", w.Code, w.Body)
	}
	if got := e.list(tid); got != e.bert+","+e.anna {
		t.Fatalf("Liste nach Fehler %q", got)
	}
	// ein Formular ohne Zuständige leert nichts
	if w := e.save(e.resp, tid, url.Values{"responsible_to": {e.resp}}); w.Code != http.StatusOK || e.list(tid) != e.bert+","+e.anna {
		t.Fatalf("ohne Feld: %d %q", w.Code, e.list(tid))
	}
	// leere Liste leert
	if w := e.save(e.resp, tid, people()); w.Code != http.StatusOK || e.list(tid) != "" || e.column(tid) != "" {
		t.Fatalf("leeren: %d %q %q", w.Code, e.list(tid), e.column(tid))
	}
	// fremde Datensatz-Kennung
	if w := e.save(e.resp, "00000000-0000-7000-8000-000000000002", people(e.anna)); w.Code == http.StatusOK {
		t.Fatalf("unbekannter Vorgang angenommen: %d", w.Code)
	}
}

func TestAssigneesSaveDepartmentBoundary(t *testing.T) {
	e := newAsgEnv(t)
	depA, depB := e.dept("AsgA "), e.dept("AsgB ")
	ia, ib := e.infra("AsgAnlA ", depA, ""), e.infra("AsgAnlB ", depB, "")
	e.grant(e.clara, "tickets.edit", depA, true)
	e.warm()
	own, foreign := e.ticket("", "", ia), e.ticket("", "", ib)
	if w := e.save(e.clara, own, people(e.anna)); w.Code != http.StatusOK {
		t.Fatalf("eigene Abteilung: %d %s", w.Code, w.Body)
	}
	if w := e.save(e.clara, foreign, people(e.anna)); w.Code != http.StatusForbidden {
		t.Fatalf("fremde Abteilung: %d %s", w.Code, w.Body)
	}
	if got := e.list(foreign); got != "" {
		t.Fatalf("fremd geschrieben: %q", got)
	}
}

// Weitere Zuständige zählen überall wie die erste Person.
func TestAssigneesCoPersonIsInvolved(t *testing.T) {
	e := newAsgEnv(t)
	tid := e.ticket(e.anna, "", "")
	_, err := assignees.Save(e.ctx, e.pool, "ticket", tid, []string{e.anna, e.bert}, e.other)
	e.must(err)
	for _, uid := range []string{e.anna, e.bert} {
		if !e.h.recordInvolved(e.ctx, uid, "ticket", tid) {
			t.Errorf("%s nicht beteiligt", uid)
		}
	}
	if e.h.recordInvolved(e.ctx, e.clara, "ticket", tid) {
		t.Error("Unbeteiligte gilt als beteiligt")
	}
	// Board „meine“ und Zuständig-Anzeige „+1“
	k := workKinds["ticket"]
	var mine bool
	var who string
	rows, err := e.pool.Query(e.ctx, e.h.workBaseSQL(k)+` WHERE r.id = $2::uuid`, e.bert, tid)
	e.must(err)
	defer rows.Close()
	for rows.Next() {
		v, err := rows.Values()
		e.must(err)
		// Spalten: … Anlage (7), who (8), mine (9) – siehe workBaseSQL
		who, _ = v[8].(string)
		mine, _ = v[9].(bool)
	}
	e.must(rows.Err())
	if !mine {
		t.Error("weitere Person findet den Vorgang nicht unter „meine“")
	}
	if !strings.HasSuffix(who, " +1") {
		t.Errorf("Anzeige %q, erwartet „ +1“", who)
	}
	// Fertigstellen: die anderen Zuständigen sind als Mitwirkende vorbelegt
	// (Betrachter schließen nie ab: Techniker ohne Bearbeiten-Recht, nur beteiligt)
	e.exec(`UPDATE users SET role = 'worker' WHERE id = $1::uuid`, e.bert)
	e.grant(e.bert, "tickets.edit", "", false)
	e.warm()
	u, err := e.h.users.GetByID(e.ctx, e.bert)
	e.must(err)
	cr := chi.NewRouter()
	cr.Get("/complete/{type}/{id}", e.h.CompletionInfoWeb)
	w := httptest.NewRecorder()
	cr.ServeHTTP(w, withUser(httptest.NewRequest("GET", "/complete/ticket/"+tid, nil), u))
	var res struct {
		Data struct {
			Assigned []string `json:"assigned"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil || w.Code != http.StatusOK {
		t.Fatalf("Assistent: %d %s", w.Code, w.Body)
	}
	if len(res.Data.Assigned) != 1 || res.Data.Assigned[0] != e.anna {
		t.Errorf("Vorbelegung %v, erwartet nur die andere Person", res.Data.Assigned)
	}
}

// Sicht: die Beteiligung weiterer Zuständiger lockert die Abteilungsgrenze wie die erste Person.
func TestAssigneesSightAcrossDepartments(t *testing.T) {
	e := newAsgEnv(t)
	own, foreign := e.dept("AsgSA "), e.dept("AsgSB ")
	tid := e.ticket(e.anna, "", e.infra("AsgSAnl ", foreign, ""))
	_, err := assignees.Save(e.ctx, e.pool, "ticket", tid, []string{e.anna, e.bert}, e.other)
	e.must(err)
	sees := func(uid string) bool {
		return e.h.recordInScope(e.ctx, &deptScope{UserID: uid, Departments: []string{own}}, "ticket", tid)
	}
	if !sees(e.bert) {
		t.Error("weitere zuständige Person sieht den Vorgang der fremden Abteilung nicht")
	}
	if sees(e.clara) {
		t.Error("Unbeteiligte sieht den Vorgang der fremden Abteilung")
	}
}
