//go:build integration

// Rechte am einzelnen Datensatz und Pfad-Sperren an Anlagen im Bau (Projektmodus B1, Aufgabe 4):
// Vorgänge an einer Anlage im Bau sehen und bearbeiten nur Projektmitglieder (auch bisher
// Zugewiesene nicht mehr), Mitglieder mit „Investitionen“ ohne Abteilungsgrenze, das Sonderrecht
// und Admins wie bisher; IT-Geräte bleiben beim Fachrecht. Fremde Zeitbuchungen an solchen
// Vorgängen ändert und löscht nur, wer Mitglied ist oder selbst gebucht hat.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'TestConstruction(RecordAccess|TimeEntryAccess)' ./internal/web/
package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/timetracking"
	"pdh/pkg/middleware"
)

const cpSecret = "test-secret-cp-0123456789abcdef0123"

func TestConstructionRecordAccess(t *testing.T) {
	e := newATEnv(t)
	deptA, deptB := e.dept("CPA"), e.dept("CPB")
	roleX := "cpx" + e.sfx // Rolle ohne Abteilung
	roleB := "cpb" + e.sfx // Rolle der Abteilung B
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, roleB) })
	e.exec(`INSERT INTO roles (key, label, level, department_id) VALUES ($1, 'CPB', 10, $2::uuid)`, roleB, deptB)
	creator := e.user("cpcr", roleX, false)
	x := e.user("cpxx", roleX, false) // zugewiesen, kein Mitglied, faults.edit überall
	e.grant(x, "faults.edit", "", true)
	e.grant(x, "it.view", "", true)
	e.grant(x, "maintenance.view", "", true)
	m1 := e.user("cpm1", roleB, false) // Mitglied, faults.edit in B, Investitionen überall
	e.grant(m1, "faults.edit", deptB, true)
	e.grant(m1, permInvest, "", true)
	m2 := e.user("cpm2", roleB, false) // Mitglied, faults.edit in B, ohne Investitionen
	e.grant(m2, "faults.edit", deptB, true)
	special := e.user("cpsp", roleX, false) // Sonderrecht, kein Mitglied
	e.grant(special, permConstruction, "", true)
	e.grant(special, "faults.edit", "", true)
	admin := e.user("cpad", "admin", false)
	project := e.id(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "CP P "+e.sfx, creator)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM project_members WHERE project_id = $1::uuid`, project)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, project)
	})
	linie := e.infra("CP Linie ", deptA, "")
	presse := e.infra("CP Presse ", "", linie)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, linie)
	})
	s := e.id(`INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by, assigned_to)
		VALUES ($1, '', 'low', 'detected', $2::uuid, $3::uuid, $4::uuid) RETURNING id::text`, "CP Störung "+e.sfx, presse, creator, x)
	tk := e.id(`INSERT INTO tickets (title, description, priority, status, created_by, infrastructure_id, assigned_to)
		VALUES ($1, '', 'medium', 'open', $2::uuid, $3::uuid, $4::uuid) RETURNING id::text`, "CP Ticket "+e.sfx, creator, presse, x)
	g := e.id(`INSERT INTO it_assets (name, type, status, created_by, infrastructure_id) VALUES ($1, 'server', 'active', $2::uuid, $3::uuid) RETURNING id::text`,
		"CP IT "+e.sfx, creator, presse)
	mt := e.id(`INSERT INTO maintenance_tasks (title, infrastructure_id, priority, status, due_date, created_by)
		VALUES ($1, $2::uuid, 'low', 'open', now() + interval '1 day', $3::uuid) RETURNING id::text`, "CP Wartung "+e.sfx, presse, creator)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM it_assets WHERE id = $1::uuid`, g)
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_tasks WHERE id = $1::uuid`, mt)
		_, _ = e.pool.Exec(bg, `DELETE FROM faults WHERE id = $1::uuid`, s)
		_, _ = e.pool.Exec(bg, `DELETE FROM tickets WHERE id = $1::uuid`, tk)
	})
	e.exec(`INSERT INTO project_members (project_id, user_id) VALUES ($1::uuid, $2::uuid), ($1::uuid, $3::uuid)`, project, m1, m2)
	e.warm()

	newH := func() *Handler {
		h := &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), cpSecret, 1), jwtSecret: cpSecret}
		h.construction = &constructionCache{load: h.loadConstructionSnapshot}
		return h
	}
	h := newH()
	// wie im Betrieb: Sperre im Wurzel-Router, dahinter /api/v1 mit APIDepartmentScope, die Seiten
	// mit Anmeldung (Benutzer im Kontext) und DepartmentScopeMiddleware
	router := func(h *Handler) http.Handler {
		inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/status-web") {
				_, _ = e.pool.Exec(r.Context(), `UPDATE tickets SET status = 'in_progress' WHERE id = $1::uuid`, tk)
			}
			_, _ = w.Write([]byte("durch"))
		})
		api, web := h.APIDepartmentScope(inner), h.DepartmentScopeMiddleware(inner)
		return h.PermissionGateMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/api/v1/") {
				api.ServeHTTP(w, r)
				return
			}
			uid, _ := h.requestCredentials(r)
			u, err := h.users.GetByID(r.Context(), uid)
			if err != nil || u == nil {
				http.Error(w, "nicht angemeldet", http.StatusUnauthorized)
				return
			}
			web.ServeHTTP(w, withUser(r, u))
		}))
	}
	do := func(h *Handler, uid, method, path string) *httptest.ResponseRecorder {
		t.Helper()
		tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": uid, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte(cpSecret))
		e.must(err)
		req := httptest.NewRequest(method, path, nil)
		req.AddCookie(&http.Cookie{Name: "pdh_token", Value: tok})
		if strings.HasPrefix(path, "/api/") {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		if method != http.MethodGet {
			req.Header.Set("Accept", "application/json")
		}
		rec := httptest.NewRecorder()
		router(h).ServeHTTP(rec, req)
		return rec
	}
	expect := func(name string, rec *httptest.ResponseRecorder, code int, text string) {
		t.Helper()
		if rec.Code != code || (text != "" && !strings.Contains(rec.Body.String(), text)) {
			t.Errorf("%s: HTTP %d %q, erwartet %d mit %q", name, rec.Code, strings.TrimSpace(rec.Body.String()), code, text)
		}
	}
	status := func() string { return e.id(`SELECT status::text FROM tickets WHERE id = $1::uuid`, tk) }

	// vorher (Anlage nicht im Bau): die Zuweisung genügt – die Sperre unten kommt von der Anlage im Bau
	expect("vorher X Störung", do(h, x, http.MethodGet, "/faults/"+s), http.StatusOK, "durch")
	expect("vorher X Ticket-Status (zugewiesen)", do(h, x, http.MethodPost, "/tickets/"+tk+"/status-web"), http.StatusOK, "durch")
	if got := status(); got != "in_progress" {
		t.Fatalf("vorher: Status %q", got)
	}
	e.exec(`UPDATE tickets SET status = 'open' WHERE id = $1::uuid`, tk)

	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, project, linie)
	h.forgetConstruction()

	// X: zugewiesen, faults.edit überall, aber kein Mitglied
	expect("X Störung", do(h, x, http.MethodGet, "/faults/"+s), http.StatusForbidden, msgConstructionLocked)
	expect("X Ticket-Status", do(h, x, http.MethodPost, "/tickets/"+tk+"/status-web"), http.StatusForbidden, msgConstructionLocked)
	if got := status(); got != "open" {
		t.Errorf("X Ticket-Status: Status %q statt unverändert", got)
	}
	expect("X Schnittstelle Störung", do(h, x, http.MethodGet, "/api/v1/faults/"+s), http.StatusForbidden, msgConstructionLocked)
	expect("X analysieren", do(h, x, http.MethodPost, "/faults/"+s+"/analyze"), http.StatusForbidden, msgConstructionLocked)
	expect("X Checkliste Schnittstelle", do(h, x, http.MethodGet, "/api/v1/checklists/task/"+mt), http.StatusForbidden, msgConstructionLocked)
	expect("X Wartung", do(h, x, http.MethodGet, "/maintenance/tasks/"+mt), http.StatusForbidden, msgConstructionLocked)

	// Mitglieder
	expect("M1 analysieren (Investitionen)", do(h, m1, http.MethodPost, "/faults/"+s+"/analyze"), http.StatusOK, "durch")
	expect("M2 analysieren (ohne Investitionen)", do(h, m2, http.MethodPost, "/faults/"+s+"/analyze"), http.StatusForbidden, "Recht faults.edit fehlt")
	expect("M2 Störung", do(h, m2, http.MethodGet, "/faults/"+s), http.StatusOK, "durch")
	expect("M2 Schnittstelle Störung", do(h, m2, http.MethodGet, "/api/v1/faults/"+s), http.StatusOK, "durch")

	// Sonderrecht und Admin wie bisher
	expect("Sonderrecht analysieren", do(h, special, http.MethodPost, "/faults/"+s+"/analyze"), http.StatusOK, "durch")
	expect("Sonderrecht Störung", do(h, special, http.MethodGet, "/faults/"+s), http.StatusOK, "durch")
	expect("Admin analysieren", do(h, admin, http.MethodPost, "/faults/"+s+"/analyze"), http.StatusOK, "durch")
	expect("Admin Störung", do(h, admin, http.MethodGet, "/faults/"+s), http.StatusOK, "durch")

	// IT-Gerät an der Anlage im Bau: Fachrecht genügt (constructionExempt)
	expect("X IT-Gerät", do(h, x, http.MethodGet, "/it/"+g), http.StatusOK, "durch")
	expect("X IT-Gerät Schnittstelle", do(h, x, http.MethodGet, "/api/v1/it/"+g), http.StatusOK, "durch")

	// Funktionen hinter dem Datensatz-Recht
	ctx := e.ctx
	if h.recordPermFor(ctx, x, roleX, "faults.edit", "fault", s) {
		t.Error("recordPermFor: X darf die Störung bearbeiten")
	}
	if !h.recordPermFor(ctx, m1, roleB, "faults.edit", "fault", s) {
		t.Error("recordPermFor: M1 darf die Störung nicht bearbeiten")
	}
	if h.recordInvolved(ctx, x, "fault", s) {
		t.Error("recordInvolved: X gilt an der Anlage im Bau noch als beteiligt")
	}
	if !h.recordLocked(ctx, x, roleX, "fault", s) || h.recordLocked(ctx, m2, roleB, "fault", s) || h.recordLocked(ctx, x, roleX, "it_asset", g) {
		t.Error("recordLocked: falsche Sperre")
	}
	xu := &users.User{ID: x, Role: users.Role(roleX)}
	if h.canViewRec(withUser(httptest.NewRequest(http.MethodGet, "/", nil), xu), "fault", s) {
		t.Error("canViewRec: X sieht die Störung")
	}
	if !h.canViewRec(withUser(httptest.NewRequest(http.MethodGet, "/", nil), &users.User{ID: m2, Role: users.Role(roleB)}), "fault", s) {
		t.Error("canViewRec: M2 sieht die Störung nicht")
	}
	if ok, err := h.completionInvolvedErr(withUser(httptest.NewRequest(http.MethodGet, "/", nil), xu), completionKinds["fault"], s); ok || err != nil {
		t.Errorf("completionInvolvedErr: X = %v, %v", ok, err)
	}

	// Mitgliedschaft endet: sofort gesperrt
	e.exec(`DELETE FROM project_members WHERE project_id = $1::uuid AND user_id = $2::uuid`, project, m1)
	h.forgetConstruction()
	expect("M1 nach Austritt", do(h, m1, http.MethodGet, "/faults/"+s), http.StatusForbidden, msgConstructionLocked)
	expect("M1 nach Austritt analysieren", do(h, m1, http.MethodPost, "/faults/"+s+"/analyze"), http.StatusForbidden, msgConstructionLocked)

	// Stand nicht ladbar: alles an Anlagen gesperrt, auch für Admins
	hb := newH()
	hb.construction = &constructionCache{load: func(context.Context) (*constructionSnapshot, error) { return nil, errors.New("kaputt") }}
	expect("Ladefehler Admin Störung", do(hb, admin, http.MethodGet, "/faults/"+s), http.StatusForbidden, msgConstructionLocked)
	expect("Ladefehler Admin Schnittstelle", do(hb, admin, http.MethodGet, "/api/v1/faults/"+s), http.StatusForbidden, msgConstructionLocked)
	expect("Ladefehler M2 analysieren", do(hb, m2, http.MethodPost, "/faults/"+s+"/analyze"), http.StatusForbidden, msgConstructionLocked)
	if !hb.recordLocked(ctx, admin, "admin", "fault", s) || hb.recordPermFor(ctx, admin, "admin", "faults.edit", "fault", s) {
		t.Error("Ladefehler: Recht am Vorgang trotz nicht ladbarem Stand")
	}
	expect("Ladefehler X IT-Gerät", do(hb, x, http.MethodGet, "/it/"+g), http.StatusOK, "durch")
}

// Bedingung (a): Bearbeiten, Löschen (Seite und Schnittstelle), Bestätigen, Stoppen und die
// Arbeitszeit-Seite prüfen bei einer fremden Zeitbuchung die Anlage der Buchung und die Anlage
// ihres Vorgangs. Abgelehnt wird wie bei einer unbekannten Kennung; die Buchung bleibt.
func TestConstructionTimeEntryAccess(t *testing.T) {
	e := newATEnv(t)
	deptA := e.dept("CTA")
	role := "cttest" + e.sfx
	owner := e.user("ctow", role, false)
	e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, owner, deptA)
	lead := e.user("ctle", role, false) // Teamleitung: Zeiten aller in A, kein Mitglied
	e.grant(lead, "timetracking.view_all", deptA, true)
	e.grant(lead, permAttendanceEdit, deptA, true)
	e.grant(lead, "faults.edit", deptA, true)
	boss := e.user("ctbo", role, false) // Zeiten aller überall, kein Mitglied
	e.grant(boss, "timetracking.view_all", "", true)
	member := e.user("ctme", role, false) // wie die Teamleitung, aber Mitglied
	e.grant(member, "timetracking.view_all", deptA, true)
	e.grant(member, permAttendanceEdit, deptA, true)
	e.grant(member, "faults.edit", deptA, true)
	project := e.id(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "CT P "+e.sfx, owner)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM project_members WHERE project_id = $1::uuid`, project)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, project)
	})
	linie := e.infra("CT Linie ", deptA, "")
	presse := e.infra("CT Presse ", "", linie)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, linie)
	})
	fault := func(archived bool) string {
		id := e.id(`INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by, archived_at)
			VALUES ($1, '', 'low', (CASE WHEN $4 THEN 'resolved' ELSE 'detected' END)::fault_status, $2::uuid, $3::uuid, CASE WHEN $4 THEN NOW() END) RETURNING id::text`,
			"CT Störung "+e.sfx, presse, owner, archived)
		t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM faults WHERE id = $1::uuid`, id) })
		return id
	}
	s, sArch := fault(false), fault(true)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM work_sessions WHERE user_id = $1::uuid`, owner)
		_, _ = e.pool.Exec(bg, `DELETE FROM time_entries WHERE user_id = $1::uuid`, owner)
	})
	e.exec(`INSERT INTO project_members (project_id, user_id) VALUES ($1::uuid, $2::uuid)`, project, member)
	e.warm()

	// Buchung aus dem Fertigstellen-Assistenten: Vorgang, keine eigene Anlage
	// Jede Buchung bekommt ihr eigenes Fenster: die Datenbank lehnt Überschneidungen derselben Person ab (257).
	slot := 0
	next := func() int { slot++; return slot * 100 }
	viaRec := func(rec string, running, pending bool) string {
		o := next()
		return e.id(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min, pending)
			VALUES ($1::uuid, 'fault', $2::uuid, 'Assistent', CASE WHEN $3 THEN NOW() - interval '1 minute' ELSE NOW() - ($5 || ' hours')::interval - interval '2 hours' END,
			        CASE WHEN $3 THEN NULL ELSE NOW() - ($5 || ' hours')::interval - interval '1 hour' END, CASE WHEN $3 THEN NULL ELSE 60 END, $4) RETURNING id::text`, owner, rec, running, pending, strconv.Itoa(o))
	}
	// Buchung auf die Anlage selbst (ohne Vorgang)
	onPlant := func() string {
		o := next()
		return e.id(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min, infrastructure_id, target_kind)
			VALUES ($1::uuid, 'production', gen_random_uuid(), 'Anlage', NOW() - ($3 || ' hours')::interval - interval '2 hours', NOW() - ($3 || ' hours')::interval - interval '1 hour', 60, $2::uuid, 'plant') RETURNING id::text`, owner, presse, strconv.Itoa(o))
	}
	session := func(rec string) string {
		return e.id(`INSERT INTO work_sessions (user_id, ref_type, ref_id, title, started_at, ended_at)
			VALUES ($1::uuid, 'fault', $2::uuid, 'CT Arbeit', NOW() - interval '3 hours', NOW() - interval '150 minutes') RETURNING id::text`, owner, rec)
	}

	newH := func() *Handler {
		return &Handler{db: e.pool, rbac: e.rb, time: timetracking.NewService(timetracking.NewRepository(e.pool)),
			users: users.NewService(users.NewRepository(e.pool), cpSecret, 1)}
	}
	t.Chdir("../..")
	routes := func(h *Handler) http.Handler {
		r := chi.NewRouter()
		r.Post("/time/{id}/edit-web", h.TimeEditWeb)
		r.Delete("/time/{id}/delete-web", h.TimeDeleteWeb)
		r.Post("/time/{id}/confirm", h.TimeConfirmWeb)
		r.Post("/time/{id}/stop-web", h.TimeStopWeb)
		r.Post("/attendance/work/{id}/delete", h.AttendanceWorkDelete)
		return r
	}
	u := func(uid string) *users.User { return &users.User{ID: uid, Role: users.Role(role)} }
	times := func(id string) (string, string) {
		var st, en time.Time
		e.must(e.pool.QueryRow(e.ctx, `SELECT started_at, ended_at FROM time_entries WHERE id = $1::uuid`, id).Scan(&st, &en))
		return st.In(time.Local).Format("2006-01-02T15:04"), en.In(time.Local).Format("2006-01-02T15:04")
	}
	desc := func(id string) string {
		return e.id(`SELECT COALESCE(description,'') FROM time_entries WHERE id = $1::uuid`, id)
	}
	exists := func(table, id string) bool {
		var n int
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM `+table+` WHERE id = $1::uuid`, id).Scan(&n))
		return n == 1
	}
	edit := func(h *Handler, uid, id, text string) *httptest.ResponseRecorder {
		t.Helper()
		sAt, eAt := times(id)
		form := url.Values{"description": {text}, "started_at": {sAt}, "ended_at": {eAt}, "reason": {"Prüfung"}}
		req := withUser(httptest.NewRequest(http.MethodPost, "/time/"+id+"/edit-web", strings.NewReader(form.Encode())), u(uid))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		routes(h).ServeHTTP(rec, req)
		return rec
	}
	call := func(h *Handler, uid, method, path string, form url.Values) *httptest.ResponseRecorder {
		t.Helper()
		req := withUser(httptest.NewRequest(method, path, strings.NewReader(form.Encode())), u(uid))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		routes(h).ServeHTTP(rec, req)
		return rec
	}
	// inMonth: Buchung in den laufenden Monat holen – eigene ohne Verwaltungsrecht ändert die Person nur dort. back legt sie
	// zurück, damit sie der laufenden Zeit weiter unten nicht im Weg ist.
	inMonth := func(id string) (back func()) {
		t.Helper()
		var st, en time.Time
		e.must(e.pool.QueryRow(e.ctx, `SELECT started_at, ended_at FROM time_entries WHERE id = $1::uuid`, id).Scan(&st, &en))
		set := func(from, to time.Time) {
			e.exec(`UPDATE time_entries SET started_at = $2, ended_at = $3 WHERE id = $1::uuid`, id, from, to)
		}
		b := monthSlot(0)
		set(b, b.Add(time.Minute))
		return func() { set(st, en) }
	}
	hidden := func(name string, rec *httptest.ResponseRecorder) {
		t.Helper()
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), errTimeEntryHidden) {
			t.Errorf("%s: HTTP %d %q, erwartet 404 wie unbekannt", name, rec.Code, strings.TrimSpace(rec.Body.String()))
		}
	}
	h := newH()

	e1, e2 := viaRec(s, false, false), onPlant()
	// vorher: die Teamleitung darf (Abteilung A) – die Ablehnung unten kommt von der Anlage im Bau
	if rec := edit(h, lead, e1, "vorher"); rec.Code != http.StatusOK {
		t.Fatalf("vorher Teamleitung: HTTP %d %s", rec.Code, rec.Body.String())
	}

	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, project, linie)

	// Bearbeiten
	for _, c := range []struct{ name, uid, id string }{
		{"Teamleitung, Buchung am Vorgang", lead, e1},
		{"Teamleitung, Buchung auf die Anlage", lead, e2},
		{"überall, Buchung am Vorgang", boss, e1},
	} {
		before := desc(c.id)
		hidden("Bearbeiten "+c.name, edit(h, c.uid, c.id, "fremd geändert"))
		if desc(c.id) != before {
			t.Errorf("Bearbeiten %s: trotz Ablehnung geändert", c.name)
		}
	}
	// archivierter Vorgang: 404 wie unbekannt, nicht „archiviert“ (423 verriete den Vorgang)
	eArch := viaRec(sArch, false, false)
	hidden("Bearbeiten Teamleitung, archivierter Vorgang", edit(h, lead, eArch, "fremd"))
	if rec := edit(h, member, e1, "Mitglied"); rec.Code != http.StatusOK || desc(e1) != "Mitglied" {
		t.Errorf("Bearbeiten Mitglied: HTTP %d %s", rec.Code, rec.Body.String())
	}
	back := inMonth(e2)
	if rec := edit(h, owner, e2, "selbst"); rec.Code != http.StatusOK || desc(e2) != "selbst" {
		t.Errorf("Bearbeiten Person selbst: HTTP %d %s", rec.Code, rec.Body.String())
	}
	back()

	// Löschen auf der Seite
	d1, d2 := viaRec(s, false, false), viaRec(s, false, false)
	hidden("Löschen Teamleitung", call(h, lead, http.MethodDelete, "/time/"+d1+"/delete-web", nil))
	hidden("Löschen Teamleitung, archivierter Vorgang", call(h, lead, http.MethodDelete, "/time/"+eArch+"/delete-web", nil))
	if !exists("time_entries", d1) || !exists("time_entries", eArch) {
		t.Error("Löschen Teamleitung: Buchung trotz Ablehnung weg")
	}
	if rec := call(h, member, http.MethodDelete, "/time/"+d2+"/delete-web", nil); rec.Code != http.StatusNoContent || exists("time_entries", d2) {
		t.Errorf("Löschen Mitglied: HTTP %d %s", rec.Code, rec.Body.String())
	}

	// Löschen über die Schnittstelle (timetracking DeleteOther → apiTimeDeleteOther)
	apiDel := func(uid, id string) int {
		req := httptest.NewRequest(http.MethodDelete, "/api/v1/time/"+id, nil)
		req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, uid))
		code, _ := h.apiTimeDeleteOther(req, id)
		return code
	}
	a1, a2 := viaRec(s, false, false), viaRec(s, false, false)
	if code := apiDel(lead, a1); code != http.StatusNotFound || !exists("time_entries", a1) {
		t.Errorf("Schnittstelle Löschen Teamleitung: %d", code)
	}
	if code := apiDel(member, a2); code != 0 || exists("time_entries", a2) {
		t.Errorf("Schnittstelle Löschen Mitglied: %d", code)
	}

	// Bestätigen und Stoppen wirken nur auf eigene Buchungen
	pend, run := viaRec(s, false, true), viaRec(s, true, false)
	call(h, lead, http.MethodPost, "/time/"+pend+"/confirm", nil)
	call(h, lead, http.MethodPost, "/time/"+run+"/stop-web", nil)
	var pending, running bool
	e.must(e.pool.QueryRow(e.ctx, `SELECT pending FROM time_entries WHERE id = $1::uuid`, pend).Scan(&pending))
	e.must(e.pool.QueryRow(e.ctx, `SELECT ended_at IS NULL FROM time_entries WHERE id = $1::uuid`, run).Scan(&running))
	if !pending || !running {
		t.Errorf("fremd bestätigt (%v) oder gestoppt (%v)", !pending, !running)
	}

	// Arbeitszeit-Seite: fremde Arbeit am Vorgang an der Anlage im Bau
	w1, w2 := session(s), session(s)
	why := url.Values{"reason": {"Prüfung"}}
	if rec := call(h, lead, http.MethodPost, "/attendance/work/"+w1+"/delete", why); rec.Code != http.StatusForbidden || !exists("work_sessions", w1) {
		t.Errorf("Arbeitszeit löschen Teamleitung: HTTP %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(h, member, http.MethodPost, "/attendance/work/"+w2+"/delete", why); rec.Code != http.StatusSeeOther || exists("work_sessions", w2) {
		t.Errorf("Arbeitszeit löschen Mitglied: HTTP %d %s %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}

	// Stand nicht ladbar: fremde Buchungen an Anlagen gesperrt, eigene bleiben änderbar
	hb := newH()
	hb.construction = &constructionCache{load: func(context.Context) (*constructionSnapshot, error) { return nil, errors.New("kaputt") }}
	hidden("Ladefehler, überall", edit(hb, boss, e1, "fremd"))
	e.exec(`DELETE FROM time_entries WHERE id = $1::uuid`, run) // läuft noch und belegte den Platz
	inMonth(e1)
	if rec := edit(hb, owner, e1, "selbst trotz Ladefehler"); rec.Code != http.StatusOK {
		t.Errorf("Ladefehler, Person selbst: HTTP %d %s", rec.Code, rec.Body.String())
	}
}

// Korrekturrunde 1 (W1): Menüband (Detail und Kurzansicht), Board-Ziehen und „Zurückholen“ im
// Reiter „Vorgänge“ entscheiden wie der Server (recordPermCheck/recordPermBatch). Ein Mitglied mit
// „Investitionen“ bekommt an einem Vorgang einer Anlage im Bau außerhalb seiner Abteilung die
// Tasten; Mitglieder ohne Investitionen und Nicht-Mitglieder wie bisher nicht.
func TestConstructionDisplayMatchesServer(t *testing.T) {
	e := newATEnv(t)
	deptA, deptB := e.dept("CDA"), e.dept("CDB")
	roleB := "cdb" + e.sfx
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, roleB) })
	e.exec(`INSERT INTO roles (key, label, level, department_id) VALUES ($1, 'CDB', 10, $2::uuid)`, roleB, deptB)
	creator := e.user("cdcr", roleB, false)
	inB := func(uid string) {
		for _, p := range []string{"faults.edit", permWorkBoardMove, "faults.reopen"} {
			e.grant(uid, p, deptB, true)
		}
	}
	m1 := e.user("cdm1", roleB, false) // Mitglied mit Investitionen
	inB(m1)
	e.grant(m1, permInvest, "", true)
	m2 := e.user("cdm2", roleB, false) // Mitglied ohne Investitionen
	inB(m2)
	n := e.user("cdnn", roleB, false) // kein Mitglied, Investitionen überall
	inB(n)
	e.grant(n, permInvest, "", true)
	project := e.id(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "CD P "+e.sfx, creator)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM project_members WHERE project_id = $1::uuid`, project)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, project)
	})
	linie := e.infra("CD Linie ", deptA, "")
	presse := e.infra("CD Presse ", "", linie)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, linie)
	})
	fault := func(archived bool) string {
		// zugewiesen an den Ersteller: sonst gälte jeder als beteiligt (Fertigstellen ohne Recht)
		id := e.id(`INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by, assigned_to, archived_at)
			VALUES ($1, '', 'low', (CASE WHEN $4 THEN 'resolved' ELSE 'detected' END)::fault_status, $2::uuid, $3::uuid, $3::uuid, CASE WHEN $4 THEN NOW() END) RETURNING id::text`,
			"CD Störung "+e.sfx, presse, creator, archived)
		t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM faults WHERE id = $1::uuid`, id) })
		return id
	}
	s, sArch := fault(false), fault(true)
	e.exec(`INSERT INTO project_members (project_id, user_id) VALUES ($1::uuid, $2::uuid), ($1::uuid, $3::uuid)`, project, m1, m2)
	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, project, linie)
	e.warm()

	h := &Handler{db: e.pool, rbac: e.rb}
	h.construction = &constructionCache{load: h.loadConstructionSnapshot}
	k := workKinds["fault"]
	ctx := e.ctx
	req := func(uid string) *http.Request {
		return withUser(httptest.NewRequest(http.MethodGet, "/faults", nil), &users.User{ID: uid, Role: users.Role(roleB)})
	}
	for _, c := range []struct {
		name, uid string
		want      bool
	}{
		{"Mitglied mit Investitionen", m1, true},
		{"Mitglied ohne Investitionen", m2, false},
		{"kein Mitglied", n, false},
	} {
		// der Server
		server := h.recordPermFor(ctx, c.uid, roleB, "faults.edit", "fault", s) &&
			h.recordPermFor(ctx, c.uid, roleB, permWorkBoardMove, "fault", s)
		if server != c.want {
			t.Fatalf("%s: Server %v, erwartet %v", c.name, server, c.want)
		}
		if got := h.recordPermFor(ctx, c.uid, roleB, "faults.reopen", "fault", sArch); got != c.want {
			t.Fatalf("%s: Server Zurückholen %v, erwartet %v", c.name, got, c.want)
		}
		// Sammelentscheidung = Einzelentscheidung
		check, ok := h.recordPermBatch(ctx, c.uid, roleB, "fault", []string{s, sArch})
		if !ok {
			t.Fatalf("%s: recordPermBatch nicht möglich", c.name)
		}
		for _, id := range []string{s, sArch} {
			for _, p := range []string{"faults.edit", permWorkBoardMove, "faults.reopen", "tickets.edit"} {
				if got, want := check(id, p), h.recordPermFor(ctx, c.uid, roleB, p, "fault", id); got != want {
					t.Errorf("%s: recordPermBatch %s an %s = %v, recordPermFor %v", c.name, p, id, got, want)
				}
			}
		}

		// Menüband der Detailseite
		rec := h.workRecActs(req(c.uid), &BaseData{Lang: "de"}, k, workSel{ID: s, InfraID: presse, Open: true})
		if rec.Edit.OK != c.want || rec.Complete.OK != c.want || rec.Assign.OK != c.want {
			t.Errorf("%s: Detail Bearbeiten %v (%q), Fertigstellen %v, Zuweisen %v – erwartet %v",
				c.name, rec.Edit.OK, rec.Edit.Why, rec.Complete.OK, rec.Assign.OK, c.want)
		}

		// Menüband der Kurzansicht
		groups := h.workBriefRibbon(req(c.uid), &BaseData{Lang: "de"}, k, workPeekData{Kind: k, ID: s, Status: "detected"})
		found := false
		for _, g := range groups {
			for _, it := range g.Items {
				if it.Key == "rec-edit" {
					found = true
					if (it.Why == "") != c.want {
						t.Errorf("%s: Kurzansicht Bearbeiten Why=%q, erwartet frei=%v", c.name, it.Why, c.want)
					}
				}
			}
		}
		if !found {
			t.Errorf("%s: Kurzansicht ohne Taste Bearbeiten", c.name)
		}

		// Board-Ziehen
		area := &workArea{Kind: k, Board: []workCol{{Cards: []workCard{{ID: s}}}}}
		h.workBoardMoveFlags(req(c.uid), area)
		if card := area.Board[0].Cards[0]; card.MoveDirect != c.want || card.Movable != c.want {
			t.Errorf("%s: Board MoveDirect %v, Movable %v – erwartet %v", c.name, card.MoveDirect, card.Movable, c.want)
		}

		// „Zurückholen“ im Reiter „Vorgänge“
		rows := []InfraRecordRow{{Kind: "fault", ID: sArch, State: "archiviert"}}
		h.fillInfraReopen(req(c.uid), rows)
		if (rows[0].Reopen != "") != c.want {
			t.Errorf("%s: Zurückholen angeboten %v, erwartet %v", c.name, rows[0].Reopen != "", c.want)
		}
	}
}
