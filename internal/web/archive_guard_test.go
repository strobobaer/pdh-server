package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/archive"
	"pdh/internal/core/rbac"
	"pdh/internal/core/users"
	"pdh/internal/modules/inventory"
	"pdh/internal/modules/timetracking"
	"pdh/pkg/middleware"
)

// Schreibschutz archivierter Vorgänge (0.82.102): jeder Schreibweg an einem archivierten
// Eintrag antwortet 423 mit dem Sperrtext; erledigte (nicht archivierte) bleiben bearbeitbar.

const guardBlock = "Archiviert – zuerst aus dem Archiv zurückholen."

type guardFx struct {
	*setupFx
	uid, infra string
	arch, done map[string]string // Art → ID: archiviert bzw. erledigt (nicht archiviert)
}

// newGuardFx legt je Art einen archivierten und einen erledigten Eintrag an (seit 20 Tagen
// erledigt, die archivierten seit 5 Tagen archiviert).
func newGuardFx(t *testing.T) *guardFx {
	t.Helper()
	f := newSetupFx(t)
	g := &guardFx{setupFx: f, arch: map[string]string{}, done: map[string]string{}}
	g.uid = f.user()
	g.infra = f.infra("AG")
	closed := time.Now().AddDate(0, 0, -20)
	start := closed.Add(-time.Hour)
	for _, archived := range []bool{true, false} {
		var at any
		m := g.done
		if archived {
			at, m = time.Now().AddDate(0, 0, -5), g.arch
		}
		ins := func(kind, q string) {
			var id string
			f.must(f.pool.QueryRow(f.ctx, q, g.infra, g.uid, start, closed, at).Scan(&id))
			m[kind] = id
		}
		ins("ticket", `INSERT INTO tickets (title, status, infrastructure_id, created_by, responsible_to, created_at, resolved_at, updated_at, archived_at)
			VALUES ('Guard', 'resolved', $1::uuid, $2::uuid, $2::uuid, $3, $4, $4, $5::timestamptz) RETURNING id::text`)
		ins("fault", `INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by, responsible_to, created_at, detected_at, resolved_at, updated_at, archived_at)
			VALUES ('Guard', 'x', 'medium', 'resolved', $1::uuid, $2::uuid, $2::uuid, $3, $3, $4, $4, $5::timestamptz) RETURNING id::text`)
		ins("task", `INSERT INTO tasks (title, status, infrastructure_id, created_by, responsible_to, created_at, resolved_at, updated_at, archived_at)
			VALUES ('Guard', 'resolved', $1::uuid, $2::uuid, $2::uuid, $3, $4, $4, $5::timestamptz) RETURNING id::text`)
		ins("maintenance_task", `INSERT INTO maintenance_tasks (title, type, infrastructure_id, priority, status, due_date, completed_at, created_by, responsible_to, updated_at, archived_at)
			VALUES ('Guard', 'preventive', $1::uuid, 'medium', 'done', $3::timestamptz + interval '1 hour', $4, $2::uuid, $2::uuid, $4, $5::timestamptz) RETURNING id::text`)
		ins("setup", `INSERT INTO setup_times (infrastructure_id, started_at, ended_at, reason_id, origin, status, max_minutes, grace_minutes, created_by, updated_at, archived_at)
			VALUES ($1::uuid, $3, $4, (SELECT id FROM setup_reasons ORDER BY sort LIMIT 1), 'manual', 'done', 120, 15, $2::uuid, $4, $5::timestamptz) RETURNING id::text`)
		ins("downtime", `INSERT INTO downtimes (infrastructure_id, started_at, ended_at, origin, created_by, archived_at)
			VALUES ($1::uuid, $3, $4, 'manual', $2::uuid, $5::timestamptz) RETURNING id::text`)
	}
	t.Cleanup(func() {
		c := context.Background()
		for _, m := range []map[string]string{g.arch, g.done} {
			for kind, id := range m {
				f.pool.Exec(c, `DELETE FROM time_entries WHERE ref_id = $1::uuid`, id)
				f.pool.Exec(c, `DELETE FROM attachments WHERE ref_id = $1::uuid`, id)
				f.pool.Exec(c, `DELETE FROM record_history WHERE ref_id = $1::uuid`, id)
				f.pool.Exec(c, `DELETE FROM task_assignees WHERE task_id = $1::uuid`, id)
				f.pool.Exec(c, `DELETE FROM `+archive.Kinds[kind].Table+` WHERE id = $1::uuid`, id)
			}
		}
		f.pool.Exec(c, `DELETE FROM time_entries WHERE user_id = $1::uuid`, g.uid)
	})
	return g
}

// guard schickt eine Anfrage durch ArchivedWriteGuard; reached: die Route wurde erreicht.
func (g *guardFx) guard(method, path string, hx bool) (code int, reached bool, body string) {
	g.t.Helper()
	return g.guardAs(method, path, hx, g.token(g.uid))
}

// token: gültige Anmeldung für uid (Geheimnis des Test-Handlers).
func (g *guardFx) token(uid string) string {
	g.t.Helper()
	s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": uid, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()}).
		SignedString([]byte(g.h.jwtSecret))
	g.must(err)
	return s
}

// guardAs wie guard, mit der Anmeldung tok.
func (g *guardFx) guardAs(method, path string, hx bool, tok string) (code int, reached bool, body string) {
	g.t.Helper()
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = true
		w.WriteHeader(http.StatusNoContent)
	})
	req := httptest.NewRequest(method, path, nil)
	if strings.HasPrefix(path, "/api/") {
		req.Header.Set("Authorization", "Bearer "+tok)
	} else {
		req.AddCookie(&http.Cookie{Name: "pdh_token", Value: tok})
	}
	if hx {
		req.Header.Set("HX-Request", "true")
	}
	w := httptest.NewRecorder()
	g.h.ArchivedWriteGuard(next).ServeHTTP(w, req)
	return w.Code, reached, w.Body.String()
}

// blocked: archiviert → 423 mit Sperrtext, Route nicht erreicht; erledigt → Route erreicht.
func (g *guardFx) blocked(method, archPath, donePath string) {
	g.t.Helper()
	code, reached, body := g.guard(method, archPath, false)
	if code != http.StatusLocked || reached || !strings.Contains(body, guardBlock) {
		g.t.Errorf("%s %s: %d erreicht=%v %q – erwartet 423 mit Sperrtext", method, archPath, code, reached, body)
	}
	if donePath != "" {
		if code, reached, _ := g.guard(method, donePath, false); !reached {
			g.t.Errorf("%s %s (erledigt, nicht archiviert): %d nicht erreicht", method, donePath, code)
		}
	}
}

func (g *guardFx) actor() *users.User {
	return &users.User{ID: g.uid, FirstName: "Rita", LastName: "Rüst", Role: "technician", Active: true}
}

// call ruft einen Handler mit chi-Parametern, angemeldetem Benutzer und Formular auf.
func (g *guardFx) call(hf http.HandlerFunc, method, path string, params map[string]string, form url.Values, body string) *httptest.ResponseRecorder {
	g.t.Helper()
	var req *http.Request
	switch {
	case body != "":
		req = httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	case form != nil && method != http.MethodDelete:
		req = httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	default:
		if form != nil {
			path += "?" + form.Encode()
		}
		req = httptest.NewRequest(method, path, nil)
	}
	rc := chi.NewRouteContext()
	for k, v := range params {
		rc.URLParams.Add(k, v)
	}
	ctx := context.WithValue(req.Context(), chi.RouteCtxKey, rc)
	ctx = context.WithValue(ctx, "user", g.actor())
	ctx = context.WithValue(ctx, middleware.UserIDKey, g.uid)
	w := httptest.NewRecorder()
	hf(w, req.WithContext(ctx))
	return w
}

func TestGuardTicketForm(t *testing.T) {
	g := newGuardFx(t)
	a, d := g.arch["ticket"], g.done["ticket"]
	g.blocked("POST", "/tickets/"+a+"/status-web", "/tickets/"+d+"/status-web")
	g.blocked("POST", "/tickets/"+a+"/infrastructure-web", "/tickets/"+d+"/infrastructure-web")
	g.blocked("POST", "/faults/"+g.arch["fault"]+"/resolve", "/faults/"+g.done["fault"]+"/resolve")
	g.blocked("POST", "/tasks/"+g.arch["task"]+"/edit-web", "/tasks/"+g.done["task"]+"/edit-web")
	g.blocked("POST", "/maintenance/tasks/"+g.arch["maintenance_task"]+"/delete-web", "/maintenance/tasks/"+g.done["maintenance_task"]+"/delete-web")
	// htmx bekommt die Meldung als JSON
	code, _, body := g.guard("POST", "/tickets/"+a+"/status-web", true)
	var out struct{ Error string }
	if code != http.StatusLocked || json.Unmarshal([]byte(body), &out) != nil || out.Error != guardBlock {
		t.Errorf("htmx: %d %q", code, body)
	}
}

func TestGuardRecordsActions(t *testing.T) {
	g := newGuardFx(t)
	g.blocked("POST", "/records/actions/ticket/"+g.arch["ticket"], "/records/actions/ticket/"+g.done["ticket"])
	g.blocked("POST", "/records/actions/fault/"+g.arch["fault"], "")
	g.blocked("POST", "/records/actions/maintenance/"+g.arch["maintenance_task"], "/records/actions/maintenance/"+g.done["maintenance_task"])
}

func TestGuardRecordsComments(t *testing.T) {
	g := newGuardFx(t)
	g.blocked("POST", "/records/comments/fault/"+g.arch["fault"], "/records/comments/fault/"+g.done["fault"])
	g.blocked("POST", "/tickets/"+g.arch["ticket"]+"/comment", "")
}

func TestGuardFields(t *testing.T) {
	g := newGuardFx(t)
	g.blocked("POST", "/records/fields/task/"+g.arch["task"], "/records/fields/task/"+g.done["task"])
	g.blocked("POST", "/records/state/ticket/"+g.arch["ticket"], "")
}

func TestGuardCategories(t *testing.T) {
	g := newGuardFx(t)
	g.blocked("POST", "/records/categories/ticket/"+g.arch["ticket"], "/records/categories/ticket/"+g.done["ticket"])
	g.blocked("POST", "/records/categories/setup/"+g.arch["setup"], "/records/categories/setup/"+g.done["setup"])
}

func TestGuardPeopleGroup(t *testing.T) {
	g := newGuardFx(t)
	g.blocked("POST", "/records/ticket/"+g.arch["ticket"]+"/people", "/records/ticket/"+g.done["ticket"]+"/people")
	g.blocked("POST", "/records/fault/"+g.arch["fault"]+"/group", "/records/fault/"+g.done["fault"]+"/group")
	g.blocked("POST", "/records/task/"+g.arch["task"]+"/parties", "")
	g.blocked("POST", "/records/downtime/"+g.arch["downtime"]+"/people", "/records/downtime/"+g.done["downtime"]+"/people")
}

func TestGuardCompletion(t *testing.T) {
	g := newGuardFx(t)
	g.blocked("POST", "/complete/ticket/"+g.arch["ticket"], "/complete/ticket/"+g.done["ticket"])
	g.blocked("POST", "/complete/maintenance/"+g.arch["maintenance_task"]+"/steps/"+g.arch["ticket"], "")
	// Ansehen (GET) geht auch an einem archivierten Vorgang (B2) – gesperrt wird erst das
	// Schreiben (POST, completionKind).
	w := g.call(g.h.CompletionInfoWeb, "GET", "/complete/ticket/"+g.arch["ticket"], map[string]string{"type": "ticket", "id": g.arch["ticket"]}, nil, "")
	if w.Code == http.StatusLocked {
		t.Errorf("Assistent archiviert ansehen: %d %s", w.Code, w.Body.String())
	}
	w = g.call(g.h.CompletionWeb, "POST", "/complete/ticket/"+g.arch["ticket"], map[string]string{"type": "ticket", "id": g.arch["ticket"]}, nil, `{"comment":"x"}`)
	if w.Code != http.StatusLocked || !strings.Contains(w.Body.String(), guardBlock) {
		t.Errorf("Assistent archiviert ausführen: %d %s", w.Code, w.Body.String())
	}
	if w := g.call(g.h.CompletionInfoWeb, "GET", "/complete/ticket/"+g.done["ticket"], map[string]string{"type": "ticket", "id": g.done["ticket"]}, nil, ""); w.Code == http.StatusLocked {
		t.Errorf("Assistent erledigt: %d %s", w.Code, w.Body.String())
	}
}

func TestGuardAPITicketStatus(t *testing.T) {
	g := newGuardFx(t)
	g.blocked("POST", "/api/v1/tickets/"+g.arch["ticket"]+"/status", "/api/v1/tickets/"+g.done["ticket"]+"/status")
	code, _, body := g.guard("POST", "/api/v1/tickets/"+g.arch["ticket"]+"/due-date", false)
	var out struct {
		Success bool
		Error   string
	}
	if code != http.StatusLocked || json.Unmarshal([]byte(body), &out) != nil || out.Error != guardBlock || out.Success {
		t.Errorf("Schnittstelle: %d %q – erwartet JSON mit error", code, body)
	}
}

func TestGuardAPIFaultActions(t *testing.T) {
	g := newGuardFx(t)
	a := g.arch["fault"]
	g.blocked("POST", "/api/v1/faults/"+a+"/actions", "/api/v1/faults/"+g.done["fault"]+"/actions")
	g.blocked("DELETE", "/api/v1/faults/"+a+"/actions/"+g.arch["ticket"], "")
	g.blocked("POST", "/api/v1/faults/"+a+"/pending-parts", "")
}

func TestGuardAPITaskEdit(t *testing.T) {
	g := newGuardFx(t)
	g.blocked("POST", "/api/v1/tasks/"+g.arch["task"]+"/edit", "/api/v1/tasks/"+g.done["task"]+"/edit")
	g.blocked("DELETE", "/api/v1/tasks/"+g.arch["task"], "")
}

func TestGuardAPIMaintenanceComplete(t *testing.T) {
	g := newGuardFx(t)
	a := g.arch["maintenance_task"]
	g.blocked("POST", "/api/v1/maintenance/tasks/"+a+"/complete", "/api/v1/maintenance/tasks/"+g.done["maintenance_task"]+"/complete")
	g.blocked("POST", "/api/v1/maintenance/tasks/"+a+"/steps/"+g.arch["ticket"], "")
	g.blocked("POST", "/api/v1/checklists/task/"+a+"/log", "/api/v1/checklists/task/"+g.done["maintenance_task"]+"/log")
	g.blocked("POST", "/planner/maintenance/"+a, "")
}

func TestGuardSetupEdit(t *testing.T) {
	g := newGuardFx(t)
	g.blocked("POST", "/setup/"+g.arch["setup"]+"/edit-web", "/setup/"+g.done["setup"]+"/edit-web")
	g.blocked("POST", "/setup/"+g.arch["setup"]+"/delete-web", "")
}

func TestGuardAttachmentDelete(t *testing.T) {
	g := newGuardFx(t)
	att := func(ref, id string) string {
		var a string
		g.must(g.pool.QueryRow(g.ctx, `INSERT INTO attachments (ref_type, ref_id, filename, filepath, created_by)
			VALUES ($1, $2::uuid, 'a.jpg', 'x/a.jpg', $3::uuid) RETURNING id::text`, ref, id, g.uid).Scan(&a))
		return a
	}
	g.blocked("DELETE", "/api/v1/attachments/"+att("ticket", g.arch["ticket"]), "/api/v1/attachments/"+att("ticket", g.done["ticket"]))
	g.blocked("DELETE", "/api/v1/attachments/"+att("maintenance_task", g.arch["maintenance_task"]), "")
	g.blocked("POST", "/api/v1/attachments/fault/"+g.arch["fault"], "/api/v1/attachments/fault/"+g.done["fault"])
	g.blocked("POST", "/api/v1/attachments/ticket/"+g.arch["ticket"]+"/"+g.arch["fault"]+"/record-image", "")
}

func TestGuardAssignmentBoard(t *testing.T) {
	g := newGuardFx(t)
	g.blocked("POST", "/assignments/ticket/"+g.arch["ticket"], "/assignments/ticket/"+g.done["ticket"])
	// auch direkt am Handler (ohne Middleware)
	g.h.hasPermHook = func(*http.Request, string) bool { return true }
	w := g.call(g.h.AssignmentBoardAssign, "POST", "/assignments/ticket/x", map[string]string{"ref": "ticket", "id": g.arch["ticket"]}, url.Values{"target": {"me"}}, "")
	if !strings.Contains(w.Body.String(), guardBlock) {
		t.Errorf("Zuweisen archiviert: %d %s", w.Code, w.Body.String())
	}
	var assigned string
	g.must(g.pool.QueryRow(g.ctx, `SELECT COALESCE(assigned_to::text, '') FROM tickets WHERE id = $1::uuid`, g.arch["ticket"]).Scan(&assigned))
	if assigned != "" {
		t.Errorf("archiviertes Ticket trotzdem zugewiesen")
	}
	w = g.call(g.h.AssignmentBoardAssign, "POST", "/assignments/ticket/x", map[string]string{"ref": "ticket", "id": g.done["ticket"]}, url.Values{"target": {"me"}}, "")
	if strings.Contains(w.Body.String(), guardBlock) {
		t.Errorf("Zuweisen erledigt gesperrt: %s", w.Body.String())
	}
}

func TestGuardCalendarMove(t *testing.T) {
	g := newGuardFx(t)
	due := func(table, id string) string {
		var s string
		g.must(g.pool.QueryRow(g.ctx, `SELECT COALESCE(due_date::text, '') FROM `+table+` WHERE id = $1::uuid`, id).Scan(&s))
		return s
	}
	for _, c := range []struct{ kind, key, table string }{{"ticket", "ticket", "tickets"}, {"task", "task", "tasks"}, {"maintenance", "maintenance_task", "maintenance_tasks"}} {
		id := g.arch[c.key]
		before := due(c.table, id)
		w := g.call(g.h.CalendarMoveWeb, "POST", "/calendar/move", nil, nil, `{"kind":"`+c.kind+`","id":"`+id+`","to_date":"2027-01-15"}`)
		if w.Code != http.StatusLocked || !strings.Contains(w.Body.String(), guardBlock) {
			t.Errorf("Kalender %s archiviert: %d %s", c.kind, w.Code, w.Body.String())
		}
		if due(c.table, id) != before {
			t.Errorf("Fälligkeit %s archiviert geändert", c.kind)
		}
	}
	// erledigte Aufgabe (nicht archiviert): verschiebbar
	w := g.call(g.h.CalendarMoveWeb, "POST", "/calendar/move", nil, nil, `{"kind":"task","id":"`+g.done["task"]+`","to_date":"2027-01-15"}`)
	if w.Code != http.StatusOK || !strings.HasPrefix(due("tasks", g.done["task"]), "2027-01-15") {
		t.Errorf("Kalender erledigt: %d %s %s", w.Code, w.Body.String(), due("tasks", g.done["task"]))
	}
}

func TestGuardTimeStart(t *testing.T) {
	g := newGuardFx(t)
	svc := timetracking.NewService(timetracking.NewRepository(g.pool))
	svc.SetRecordGuard(g.h.recordWritable)
	g.h.time = svc
	count := func(id string) int {
		var n int
		g.must(g.pool.QueryRow(g.ctx, `SELECT count(*) FROM time_entries WHERE ref_id = $1::uuid`, id).Scan(&n))
		return n
	}
	// Web: Zeit starten und manuell erfassen
	w := g.call(g.h.TimeStartWeb, "POST", "/time/start-web", nil, url.Values{"ref_type": {"ticket"}, "ref_id": {g.arch["ticket"]}}, "")
	if w.Code != http.StatusLocked || !strings.Contains(w.Body.String(), guardBlock) || count(g.arch["ticket"]) != 0 {
		t.Errorf("Zeit starten archiviert: %d %s", w.Code, w.Body.String())
	}
	w = g.call(g.h.TimeManualWeb, "POST", "/time/manual-web", nil, url.Values{"ref_type": {"maintenance"}, "ref_id": {g.arch["maintenance_task"]},
		"started_at": {"2026-11-01T08:00"}, "ended_at": {"2026-11-01T09:00"}}, "")
	if w.Code != http.StatusLocked || count(g.arch["maintenance_task"]) != 0 {
		t.Errorf("manuell erfassen archiviert: %d %s", w.Code, w.Body.String())
	}
	g.blocked("POST", "/tickets/"+g.arch["ticket"]+"/time/start", "/tickets/"+g.done["ticket"]+"/time/start")
	// Schnittstelle: POST /api/v1/time
	api := timetracking.NewHandler(svc)
	w = g.call(api.Start, "POST", "/api/v1/time", nil, nil, `{"ref_type":"fault","ref_id":"`+g.arch["fault"]+`"}`)
	if w.Code != http.StatusLocked || !strings.Contains(w.Body.String(), guardBlock) || count(g.arch["fault"]) != 0 {
		t.Errorf("Schnittstelle archiviert: %d %s", w.Code, w.Body.String())
	}
	w = g.call(api.Start, "POST", "/api/v1/time", nil, nil, `{"ref_type":"fault","ref_id":"`+g.done["fault"]+`"}`)
	if w.Code >= 300 || count(g.done["fault"]) != 1 {
		t.Errorf("Schnittstelle erledigt: %d %s", w.Code, w.Body.String())
	}
	// Löschen einer Buchung über die Schnittstelle (ohne Grund) ist gesperrt; die Buchung liegt vor
	// der eben gestarteten Zeit (Zeiten derselben Person dürfen sich nicht überschneiden, Zeit 1)
	var entry string
	g.must(g.pool.QueryRow(g.ctx, `INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, ended_at, duration_min)
		VALUES ($1::uuid, 'ticket', $2::uuid, now() - interval '3 hours', now() - interval '2 hours', 60) RETURNING id::text`, g.uid, g.arch["ticket"]).Scan(&entry))
	g.blocked("DELETE", "/api/v1/time/"+entry, "")
}

// timeEntry legt eine beendete Buchung der Person an den Vorgang.
func (g *guardFx) timeEntry(refType, refID string) string {
	g.t.Helper()
	var id string
	g.must(g.pool.QueryRow(g.ctx, `INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, ended_at, duration_min)
		VALUES ($1::uuid, $2, $3::uuid, '2026-11-02 08:00+01', '2026-11-02 09:00+01', 60) RETURNING id::text`, g.uid, refType, refID).Scan(&id))
	return id
}

func (g *guardFx) historyCount(refType, refID, msg string) int {
	g.t.Helper()
	var n int
	g.must(g.pool.QueryRow(g.ctx, `SELECT count(*) FROM record_history WHERE ref_type = $1 AND ref_id = $2::uuid AND message = $3`, refType, refID, msg).Scan(&n))
	return n
}

func TestTimeEditArchivedNeedsReason(t *testing.T) {
	g := newGuardFx(t)
	viewAll := false
	g.h.hasPermHook = func(_ *http.Request, p string) bool { return p != "timetracking.view_all" || viewAll }
	a := g.arch["ticket"]
	entry := g.timeEntry("ticket", a)
	edit := func(reason string) *httptest.ResponseRecorder {
		f := url.Values{"started_at": {"2026-11-02T08:00"}, "ended_at": {"2026-11-02T09:30"}}
		if reason != "" {
			f.Set("reason", reason)
		}
		return g.call(g.h.TimeEditWeb, "POST", "/time/"+entry+"/edit-web", map[string]string{"id": entry}, f, "")
	}
	dur := func(id string) int {
		var n int
		if g.pool.QueryRow(g.ctx, `SELECT COALESCE(duration_min, 0) FROM time_entries WHERE id = $1::uuid`, id).Scan(&n) != nil {
			return -1
		}
		return n
	}
	// eigene Buchung, ohne „Zeiten aller sehen“: gesperrt
	if w := edit("Korrektur"); w.Code != http.StatusLocked || dur(entry) != 60 {
		t.Fatalf("ohne Recht: %d %s, Dauer %d", w.Code, w.Body.String(), dur(entry))
	}
	viewAll = true
	if w := edit(""); w.Code != http.StatusBadRequest || dur(entry) != 60 {
		t.Fatalf("ohne Grund: %d %s, Dauer %d", w.Code, w.Body.String(), dur(entry))
	}
	if w := edit(strings.Repeat("x", 1001)); w.Code != http.StatusBadRequest {
		t.Fatalf("Grund zu lang: %d", w.Code)
	}
	if w := edit("Stempeluhr falsch"); w.Code != http.StatusOK || dur(entry) != 90 {
		t.Fatalf("mit Grund: %d %s, Dauer %d", w.Code, w.Body.String(), dur(entry))
	}
	if g.historyCount("ticket", a, "Zeitbuchung geändert: Stempeluhr falsch") != 1 {
		t.Errorf("Verlauf „Zeitbuchung geändert“ fehlt")
	}
	// Löschen: ohne Grund nicht, mit Grund ja, Verlauf am Vorgang
	del := func(reason string) *httptest.ResponseRecorder {
		var f url.Values
		if reason != "" {
			f = url.Values{"reason": {reason}}
		}
		return g.call(g.h.TimeDeleteWeb, "DELETE", "/time/"+entry+"/delete-web", map[string]string{"id": entry}, f, "")
	}
	if w := del(""); w.Code != http.StatusBadRequest || dur(entry) < 0 {
		t.Fatalf("löschen ohne Grund: %d %s", w.Code, w.Body.String())
	}
	if w := del("doppelt gebucht"); w.Code != http.StatusNoContent || dur(entry) != -1 {
		t.Fatalf("löschen mit Grund: %d %s", w.Code, w.Body.String())
	}
	if g.historyCount("ticket", a, "Zeitbuchung gelöscht: doppelt gebucht") != 1 {
		t.Errorf("Verlauf „Zeitbuchung gelöscht“ fehlt")
	}
	// Wartung: Verlauf unter maintenance_task
	me := g.timeEntry("maintenance", g.arch["maintenance_task"])
	w := g.call(g.h.TimeDeleteWeb, "DELETE", "/time/"+me+"/delete-web", map[string]string{"id": me}, url.Values{"reason": {"falscher Auftrag"}}, "")
	if w.Code != http.StatusNoContent || g.historyCount("maintenance_task", g.arch["maintenance_task"], "Zeitbuchung gelöscht: falscher Auftrag") != 1 {
		t.Errorf("Wartung löschen: %d %s", w.Code, w.Body.String())
	}
}

func TestErledigtStillEditable(t *testing.T) {
	g := newGuardFx(t)
	for kind, id := range g.done {
		if err := g.h.recordWritable(g.ctx, kind, id); err != nil {
			t.Errorf("%s erledigt: %v", kind, err)
		}
		if err := g.h.recordWritable(g.ctx, kind, g.arch[kind]); err != archive.ErrArchived {
			t.Errorf("%s archiviert: %v", kind, err)
		}
	}
	// Zeitbuchung an einem erledigten Vorgang: eigene ohne Grund und ohne „Zeiten aller sehen“
	g.h.hasPermHook = func(_ *http.Request, p string) bool { return p != "timetracking.view_all" }
	entry := g.timeEntry("ticket", g.done["ticket"])
	// im laufenden Monat: ältere eigene Zeiten ändert nur die vorgesetzte Person oder die Verwaltung
	start := time.Now().In(workLocation).Add(-2 * time.Hour).Truncate(time.Minute)
	if start.Before(correctMonthStart()) {
		start = correctMonthStart()
	}
	_, err := g.pool.Exec(g.ctx, `UPDATE time_entries SET started_at = $2, ended_at = $3 WHERE id = $1::uuid`, entry, start, start.Add(time.Hour))
	g.must(err)
	local := func(t time.Time) string { return t.In(workLocation).Format("2006-01-02T15:04") }
	w := g.call(g.h.TimeEditWeb, "POST", "/time/"+entry+"/edit-web", map[string]string{"id": entry},
		url.Values{"started_at": {local(start)}, "ended_at": {local(start.Add(45 * time.Minute))}}, "")
	if w.Code != http.StatusOK {
		t.Errorf("Zeit an erledigtem Vorgang ändern: %d %s", w.Code, w.Body.String())
	}
	// Menüband an einem erledigten Vorgang: Bearbeiten bleibt frei
	acts := buildWorkRecActs(workRecInput{Kind: workKinds["ticket"], ID: g.done["ticket"], Can: func(string) bool { return true }})
	if !acts.Edit.OK {
		t.Errorf("Bearbeiten an erledigtem Ticket: %+v", acts.Edit)
	}
}

func TestGuardAllowsReopenRoute(t *testing.T) {
	g := newGuardFx(t)
	for _, c := range []struct{ art, kind string }{{"ticket", "ticket"}, {"fault", "fault"}, {"maintenance", "maintenance_task"}, {"setup", "setup"}, {"downtime", "downtime"}} {
		if code, reached, _ := g.guard("POST", "/records/"+c.art+"/"+g.arch[c.kind]+"/reopen", false); !reached {
			t.Errorf("Zurückholen %s gesperrt: %d", c.art, code)
		}
	}
	// nur das Zurückholen – eine ähnliche Route bleibt gesperrt
	g.blocked("POST", "/records/ticket/"+g.arch["ticket"]+"/archive", "")
}

func TestGuardAllowsRead(t *testing.T) {
	g := newGuardFx(t)
	for _, p := range []string{"/tickets/" + g.arch["ticket"], "/api/v1/tickets/" + g.arch["ticket"], "/records/history/ticket/" + g.arch["ticket"],
		"/complete/ticket/" + g.arch["ticket"], "/setup/" + g.arch["setup"]} {
		for _, m := range []string{"GET", "HEAD"} {
			if code, reached, _ := g.guard(m, p, false); !reached {
				t.Errorf("%s %s: %d", m, p, code)
			}
		}
	}
	// ohne Anmeldedaten entscheidet die Route selbst (verrät nichts über das Archiv)
	req := httptest.NewRequest("POST", "/tickets/"+g.arch["ticket"]+"/status-web", nil)
	reached := false
	w := httptest.NewRecorder()
	g.h.ArchivedWriteGuard(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true })).ServeHTTP(w, req)
	if !reached {
		t.Errorf("ohne Anmeldung: %d", w.Code)
	}
	// Wege ohne archivierbaren Vorgang bleiben unberührt
	if _, reached, _ := g.guard("POST", "/projects/"+g.arch["ticket"]+"/infrastructure", false); !reached {
		t.Errorf("Projekt: gesperrt")
	}
}

func TestMaterialReturnAfterArchive(t *testing.T) {
	g := newGuardFx(t)
	a := g.arch["ticket"]
	// Rückgabe: bis 90 Tage nach dem Abschluss auch am archivierten Vorgang
	if _, err := g.h.bookRefLabel(g.ctx, "ticket", a, true); err != nil {
		t.Errorf("Rückgabe an archiviertem Ticket (vor 20 Tagen erledigt): %v", err)
	}
	// Entnahme: nur an offenen Vorgängen
	if _, err := g.h.bookRefLabel(g.ctx, "ticket", a, false); err == nil {
		t.Errorf("Entnahme an archiviertem Ticket angenommen")
	}
	// nach 90 Tagen auch keine Rückgabe mehr
	g.must(func() error {
		_, err := g.pool.Exec(g.ctx, `UPDATE tickets SET resolved_at = now() - interval '100 days' WHERE id = $1::uuid`, a)
		return err
	}())
	if _, err := g.h.bookRefLabel(g.ctx, "ticket", a, true); err == nil {
		t.Errorf("Rückgabe nach 100 Tagen angenommen")
	}
	// /inventory/book nennt keinen Vorgang im Pfad: die Middleware lässt durch, der Handler entscheidet
	if _, reached, _ := g.guard("POST", "/inventory/book", false); !reached {
		t.Errorf("/inventory/book gesperrt")
	}
}

// Menüband: alles grau mit dem Sperrtext, nur Drucken bleibt (ohne Datenbank).
func TestRibbonArchivedGrey(t *testing.T) {
	all := func(string) bool { return true }
	for _, key := range []string{"ticket", "fault", "task", "maintenance", setupRef} {
		k := workKinds[key]
		acts := buildWorkRecActs(workRecInput{Kind: k, ID: "00000000-0000-4000-8000-000000000001", Open: key == setupRef,
			Archived: true, Can: all, Anywhere: all, InvolvedGate: true, InvolvedDone: true, BookOK: true})
		for name, a := range map[string]workAct{"Bearbeiten": acts.Edit, "Fertigstellen": acts.Complete, "Beenden": acts.Finish,
			"Zuweisen": acts.Assign, "Status": acts.Status, "Zeit": acts.Time, "Material": acts.Material, "Löschen": acts.Delete} {
			if a.OK {
				t.Errorf("%s/%s: frei an archiviertem Vorgang", key, name)
			}
			if a.Why != "" && a.Why != guardBlock {
				t.Errorf("%s/%s: Grund %q", key, name, a.Why)
			}
		}
		if acts.Edit.Why != guardBlock {
			t.Errorf("%s: Bearbeiten ohne Sperrtext: %+v", key, acts.Edit)
		}
		if !acts.Print.OK {
			t.Errorf("%s: Drucken gesperrt", key)
		}
	}
	// Wartung und Rüstzeit: Löschen grau mit Sperrtext
	for _, key := range []string{"maintenance", setupRef} {
		acts := buildWorkRecActs(workRecInput{Kind: workKinds[key], ID: "x", Archived: true, Can: all})
		if acts.Delete.OK || acts.Delete.Why != guardBlock {
			t.Errorf("%s: Löschen %+v", key, acts.Delete)
		}
	}
}

// Eine Reservierung an einem archivierten Vorgang verbrauchen (= Entnahme) oder zurückbuchen ist
// gesperrt (seit 0.82.106, record_material.go: an archivierten Vorgängen kein Material). Beides
// prüft der Handler, nicht die Middleware.
func TestGuardReservationConsume(t *testing.T) {
	g := newGuardFx(t)
	rb := rbac.NewService(rbac.NewRepository(g.pool))
	g.must(rb.Warm(g.ctx))
	g.h.rbac = rb
	g.h.inv = inventory.NewService(inventory.NewRepository(g.pool))
	g.h.hasPermHook = nil
	call := func(hf http.HandlerFunc, action, ref string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/reservations/ticket/"+ref+"/"+g.arch["fault"]+"/"+action, strings.NewReader("{}"))
		rc := chi.NewRouteContext()
		rc.URLParams.Add("kind", "ticket")
		rc.URLParams.Add("ref", ref)
		rc.URLParams.Add("id", g.arch["fault"]) // keine Reservierung dieser Kennung
		ctx := context.WithValue(req.Context(), chi.RouteCtxKey, rc)
		u := g.actor()
		u.Role = "admin"
		ctx = context.WithValue(ctx, "user", u)
		w := httptest.NewRecorder()
		hf(w, req.WithContext(ctx))
		return w
	}
	if !rb.HasPermissionForUser(g.uid, "admin", "tickets.edit") {
		t.Skip("Rolle admin ohne tickets.edit in der Labor-Datenbank")
	}
	if w := call(g.h.ReservationConsumeWeb, "consume", g.arch["ticket"]); w.Code != http.StatusLocked || !strings.Contains(w.Body.String(), guardBlock) {
		t.Errorf("Verbrauchen archiviert: %d %s", w.Code, w.Body.String())
	}
	// erledigt (nicht archiviert): die Prüfung lässt durch (die Reservierung gibt es nicht)
	if w := call(g.h.ReservationConsumeWeb, "consume", g.done["ticket"]); w.Code == http.StatusLocked {
		t.Errorf("Verbrauchen erledigt gesperrt: %s", w.Body.String())
	}
	if w := call(g.h.ReservationReturnWeb, "return", g.arch["ticket"]); w.Code != http.StatusLocked || !strings.Contains(w.Body.String(), guardBlock) {
		t.Errorf("Zurückbuchen archiviert: %d %s", w.Code, w.Body.String())
	}
	if w := call(g.h.ReservationReturnWeb, "return", g.done["ticket"]); w.Code == http.StatusLocked || w.Code == http.StatusConflict {
		t.Errorf("Zurückbuchen erledigt gesperrt: %d %s", w.Code, w.Body.String())
	}
	if _, reached, _ := g.guard("POST", "/reservations/ticket/"+g.arch["ticket"]+"/"+g.arch["fault"]+"/return", false); !reached {
		t.Errorf("Middleware sperrt die Rückgabe")
	}
}

// B1: Die Sperre verrät nichts – ohne gültige Anmeldung und an Vorgängen, die man nicht
// sehen darf (fremde Abteilung, nicht beteiligt), geht die Anfrage an die Route (die dann
// selbst 401/403/404 antwortet), nicht 423.
func TestGuardNoLeak(t *testing.T) {
	g := newGuardFx(t)
	a := g.arch["ticket"]
	if code, reached, _ := g.guardAs("POST", "/tickets/"+a+"/status-web", false, "x"); !reached || code == http.StatusLocked {
		t.Errorf("ungültige Anmeldung: %d erreicht=%v", code, reached)
	}
	if code, reached, _ := g.guardAs("POST", "/api/v1/tickets/"+a+"/status", false, "x"); !reached || code == http.StatusLocked {
		t.Errorf("ungültige Anmeldung (Schnittstelle): %d erreicht=%v", code, reached)
	}
	// Anlage in Abteilung B, Benutzer in Abteilung A und nicht beteiligt
	var depA, depB string
	g.must(g.pool.QueryRow(g.ctx, `INSERT INTO departments (name) VALUES ('Archiv A '||$1::text) RETURNING id::text`, g.sfx).Scan(&depA))
	g.must(g.pool.QueryRow(g.ctx, `INSERT INTO departments (name) VALUES ('Archiv B '||$1::text) RETURNING id::text`, g.sfx).Scan(&depB))
	role := "archa" + g.sfx
	_, err := g.pool.Exec(g.ctx, `INSERT INTO roles (key, label, department_id) VALUES ($1, 'Archiv A', $2::uuid)`, role, depA)
	g.must(err)
	other := g.user()
	var oldRole string
	g.must(g.pool.QueryRow(g.ctx, `SELECT role::text FROM users WHERE id = $1::uuid`, other).Scan(&oldRole))
	_, err = g.pool.Exec(g.ctx, `UPDATE users SET role = $2 WHERE id = $1::uuid`, other, role)
	g.must(err)
	_, err = g.pool.Exec(g.ctx, `UPDATE infrastructure SET department_id = $2::uuid WHERE id = $1::uuid`, g.infra, depB)
	g.must(err)
	t.Cleanup(func() {
		c := context.Background()
		g.pool.Exec(c, `UPDATE infrastructure SET department_id = NULL WHERE id = $1::uuid`, g.infra)
		g.pool.Exec(c, `UPDATE users SET role = $2 WHERE id = $1::uuid`, other, oldRole)
		g.pool.Exec(c, `DELETE FROM roles WHERE key = $1`, role)
		g.pool.Exec(c, `DELETE FROM departments WHERE id IN ($1::uuid, $2::uuid)`, depA, depB)
	})
	tok := g.token(other)
	// diese Wege weist danach die Abteilungsprüfung ab (403, TestDeptWaysAPI) – archiviert wie offen
	mt := g.arch["maintenance_task"]
	for _, p := range []string{"/tickets/" + a + "/status-web", "/api/v1/tickets/" + a + "/status", "/records/actions/fault/" + g.arch["fault"],
		"/api/v1/checklists/task/" + mt + "/log", "/api/v1/checklists/task/" + g.done["maintenance_task"] + "/log"} {
		if code, reached, _ := g.guardAs("POST", p, false, tok); !reached || code == http.StatusLocked {
			t.Errorf("fremde Abteilung %s: %d erreicht=%v – erwartet: an die Route", p, code, reached)
		}
	}
	// Anhang über die eigene Kennung (Schnittstelle): ebenso
	var att string
	g.must(g.pool.QueryRow(g.ctx, `INSERT INTO attachments (ref_type, ref_id, filename, filepath, created_by)
		VALUES ('ticket', $1::uuid, 'a.jpg', 'x/a.jpg', $2::uuid) RETURNING id::text`, a, g.uid).Scan(&att))
	// … aber ohne eigene Abteilungsprüfung im Handler: gesperrt, ohne „archiviert“ zu verraten
	// (Zusatzrunde): Anhang/Zeitbuchung per eigener Kennung 404, übrige Wege 403.
	if code, reached, _ := g.guardAs("DELETE", "/api/v1/attachments/"+att, false, tok); reached || code != http.StatusNotFound {
		t.Errorf("fremder Anhang am archivierten Vorgang: %d erreicht=%v – erwartet 404", code, reached)
	}
	var foreignEntry string
	g.must(g.pool.QueryRow(g.ctx, `INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, ended_at, duration_min)
		VALUES ($1::uuid, 'ticket', $2::uuid, now() - interval '1 hour', now(), 60) RETURNING id::text`, other, a).Scan(&foreignEntry))
	t.Cleanup(func() { g.pool.Exec(context.Background(), `DELETE FROM time_entries WHERE id = $1::uuid`, foreignEntry) })
	if code, reached, _ := g.guardAs("DELETE", "/api/v1/time/"+foreignEntry, false, tok); reached || code != http.StatusNotFound {
		t.Errorf("eigene Buchung am fremden archivierten Vorgang löschen: %d erreicht=%v – erwartet 404", code, reached)
	}
	for _, p := range []string{"/planner/maintenance/" + mt, "/assignments/ticket/" + a} {
		code, reached, body := g.guardAs("POST", p, false, tok)
		if reached || code != http.StatusForbidden || strings.Contains(body, guardBlock) {
			t.Errorf("fremde Abteilung %s: %d erreicht=%v %q – erwartet 403 ohne Sperrtext", p, code, reached, body)
		}
	}
	// Zusatzrunde 2: auch nicht archiviert 403 – sonst verriete der Unterschied zum
	// archivierten den Archivstatus (diese Handler prüfen die Abteilung nicht selbst)
	for _, p := range []string{"/assignments/ticket/" + g.done["ticket"]} {
		if code, reached, _ := g.guardAs("POST", p, false, tok); reached || code != http.StatusForbidden {
			t.Errorf("fremde Abteilung, offen %s: %d erreicht=%v – erwartet 403", p, code, reached)
		}
	}
	// beteiligt (zugewiesen) trotz fremder Abteilung: darf weiter
	_, err = g.pool.Exec(g.ctx, `UPDATE tickets SET assigned_to = $2::uuid WHERE id = $1::uuid`, g.done["ticket"], other)
	g.must(err)
	if code, reached, _ := g.guardAs("POST", "/assignments/ticket/"+g.done["ticket"], false, tok); !reached {
		t.Errorf("zugewiesen, fremde Abteilung: %d nicht erreicht", code)
	}
	// eigene Sicht, offen: durch
	for _, p := range []string{"/api/v1/checklists/task/" + g.done["maintenance_task"] + "/log", "/assignments/ticket/" + g.done["ticket"]} {
		if code, reached, _ := g.guard("POST", p, false); !reached {
			t.Errorf("eigene Sicht, offen %s: %d nicht erreicht", p, code)
		}
	}
	// dieselben Wege für den beteiligten Benutzer: 423
	if code, _, _ := g.guard("DELETE", "/api/v1/attachments/"+att, false); code != http.StatusLocked {
		t.Errorf("eigener Anhang am archivierten Vorgang: %d, erwartet 423", code)
	}
	if code, _, _ := g.guard("POST", "/tickets/"+a+"/status-web", false); code != http.StatusLocked {
		t.Errorf("beteiligt: %d, erwartet 423", code)
	}
	if code, _, _ := g.guard("POST", "/api/v1/checklists/task/"+mt+"/log", false); code != http.StatusLocked {
		t.Errorf("beteiligt, Checkliste: %d, erwartet 423", code)
	}
	if code, _, _ := g.guard("DELETE", "/api/v1/time/"+foreignEntry, false); code != http.StatusLocked {
		t.Errorf("beteiligt, Zeitbuchung: %d, erwartet 423", code)
	}
}
