//go:build integration

// Schlusskorrektur Projektmodus B1 (Punkte C1–C3, W1–W15 aus final-fixes.md).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'TestConstructionFinal' ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/textmatch"
	"pdh/internal/core/users"
	"pdh/internal/modules/faults"
	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/projects"
	"pdh/internal/modules/tasks"
	"pdh/internal/modules/tickets"
)

// newFinalEnv: Halle (sichtbar) › Linie (im Bau) › Presse; ein Nicht-Mitglied mit Rechten überall.
func newFinalEnv(t *testing.T) (*b5Env, *Handler, string) {
	t.Helper()
	e := newB5Env(t)
	out := e.user("fnout", "viewer", false)
	for _, p := range []string{"infrastructure.view", "tickets.view", "faults.view", "tasks.view", "maintenance.view", "projects.view"} {
		e.grant(out, p, "", true)
	}
	e.build()
	e.warm()
	h := &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), cpSecret, 1), jwtSecret: cpSecret,
		infra:   infrastructure.NewService(infrastructure.NewRepository(e.pool)),
		tickets: tickets.NewService(tickets.NewRepository(e.pool)), tasks: tasks.NewService(tasks.NewRepository(e.pool)),
		faults: faults.NewService(faults.NewRepository(e.pool), nil), maint: maintenance.NewService(maintenance.NewRepository(e.pool))}
	h.construction = &constructionCache{load: h.loadConstructionSnapshot}
	return e, h, out
}

// C1: Beteiligung (hier: Ersteller) hebt die Bau-Sperre in der Historie nie auf – auch nicht bei
// einer sichtbaren Elternanlage mit Unteranlagen und nicht im CSV-Export.
func TestConstructionFinalHistoryParens(t *testing.T) {
	e, h, out := newFinalEnv(t)
	title := "FinalC1 " + e.sfx
	tk := e.id(`INSERT INTO tickets (title, description, priority, status, created_by, infrastructure_id)
		VALUES ($1, '', 'medium', 'open', $2::uuid, $3::uuid) RETURNING id::text`, title, out, e.presse)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = $1`, tk)
		_, _ = e.pool.Exec(bg, `DELETE FROM tickets WHERE id = $1::uuid`, tk)
	})
	u, err := h.users.GetByID(e.ctx, out)
	e.must(err)
	req := withUser(httptest.NewRequest("GET", "/infrastructure/"+e.halle+"/history", nil), u)
	res, err := h.loadInfraHistory(e.ctx, req, e.halle, parseInfraHistoryFilter(req), 50)
	e.must(err)
	for _, en := range res.Entries {
		if strings.Contains(en.Title, title) || strings.Contains(en.DetailURL, tk) {
			t.Errorf("Historie zeigt Vorgang im Bau: %+v", en)
		}
	}
	rt := chi.NewRouter()
	rt.Get("/infrastructure/{id}/history.csv", h.InfraHistoryCSV)
	creq := withUser(httptest.NewRequest("GET", "/infrastructure/"+e.halle+"/history.csv", nil), u)
	rec := httptest.NewRecorder()
	rt.ServeHTTP(rec, creq)
	if strings.Contains(rec.Body.String(), title) {
		t.Errorf("CSV zeigt Vorgang im Bau: %s", rec.Body.String())
	}
}

// C3: Schaltet jemand den Projektmodus ein, während ein Bearbeiter die Leitung ändert, darf die Änderung
// nicht mit der Prüfung „kein Bauprojekt“ von vorher durchgehen: Prüfung und Schreiben laufen unter der
// Sperre der Anlagen im Bau (Schnittstelle und Web-Weg). Die Einschaltung hier hält die Sperre noch.
func TestConstructionFinalLeadRace(t *testing.T) {
	e := newB5Env(t)
	editor := e.user("fnedit", "viewer", false) // Projekte bearbeiten überall, kein Sonderrecht, kein Mitglied
	for _, p := range []string{"projects.view", "projects.edit"} {
		e.grant(editor, p, "", true)
	}
	e.warm()
	h := &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), cpSecret, 1), jwtSecret: cpSecret,
		projects: projects.NewService(projects.NewRepository(e.pool))}
	h.construction = &constructionCache{load: h.loadConstructionSnapshot}
	ph := projects.NewHandler(projects.NewService(projects.NewRepository(e.pool)))
	ph.PeopleAllowed = h.MayChangeProjectPeople
	ph.LockPeople = h.holdConstruction
	api := chi.NewRouter()
	api.Post("/api/v1/projects/{id}/edit", ph.Update)
	gate := h.PermissionGateMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = e.pool.Exec(r.Context(), `UPDATE projects SET responsible_to = $1::uuid WHERE id = $2::uuid`, editor, e.project)
		_, _ = w.Write([]byte("durch"))
	}))
	resp := func() string {
		return e.id(`SELECT COALESCE(responsible_to::text, '') FROM projects WHERE id = $1::uuid`, e.project)
	}
	u, err := h.users.GetByID(e.ctx, editor)
	e.must(err)
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": editor, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte(cpSecret))
	e.must(err)

	// „Einschalten“: Transaktion mit der Sperre und dem Kennzeichen, noch nicht festgeschrieben
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer func() { _ = tx.Rollback(context.Background()) }()
	e.must(lockConstruction(e.ctx, tx))
	_, err = tx.Exec(e.ctx, `UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, e.project, e.linie)
	e.must(err)

	apiDone, gateDone := make(chan *httptest.ResponseRecorder, 1), make(chan *httptest.ResponseRecorder, 1)
	go func() {
		body := `{"name":"` + e.projectName + `","description":"","status":"planning","responsible_to":"` + editor + `"}`
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, withUser(httptest.NewRequest(http.MethodPost, "/api/v1/projects/"+e.project+"/edit", strings.NewReader(body)), u))
		apiDone <- rec
	}()
	go func() {
		req := httptest.NewRequest(http.MethodPost, "/records/project/"+e.project+"/people", strings.NewReader(url.Values{"responsible_to": {editor}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "application/json")
		req.AddCookie(&http.Cookie{Name: "pdh_token", Value: tok})
		rec := httptest.NewRecorder()
		gate.ServeHTTP(rec, req)
		gateDone <- rec
	}()
	var early []string
	var apiRec, gateRec *httptest.ResponseRecorder
	timeout := time.After(500 * time.Millisecond)
collect:
	for {
		select {
		case apiRec = <-apiDone:
			early = append(early, "Schnittstelle")
		case gateRec = <-gateDone:
			early = append(early, "Web-Weg")
		case <-timeout:
			break collect
		}
	}
	for _, w := range early {
		t.Errorf("%s schreibt, obwohl das Einschalten die Sperre hält", w)
	}
	e.must(tx.Commit(e.ctx))
	h.forgetConstruction()
	if apiRec == nil {
		apiRec = <-apiDone
	}
	if gateRec == nil {
		gateRec = <-gateDone
	}
	if apiRec.Code != http.StatusForbidden {
		t.Errorf("Schnittstelle nach dem Einschalten: HTTP %d %s, erwartet 403", apiRec.Code, apiRec.Body.String())
	}
	if gateRec.Code != http.StatusForbidden {
		t.Errorf("Web-Weg nach dem Einschalten: HTTP %d %s, erwartet 403", gateRec.Code, gateRec.Body.String())
	}
	if got := resp(); got == editor {
		t.Errorf("Leitung wurde trotz Bau auf den Bearbeiter gesetzt")
	}
}

// W1: Partnerseite – Anlagen, Störungen, Zuweisungen und die Auswahl der Vorgänge nennen für ein
// Nicht-Mitglied nichts aus dem Bau; das Mitglied sieht alles.
func TestConstructionFinalPartner(t *testing.T) {
	e, h, out := newFinalEnv(t)
	mem := e.user("fnmem", "viewer", false)
	for _, p := range []string{"infrastructure.view", "tickets.view", "faults.view", "directory.view"} {
		e.grant(mem, p, "", true)
	}
	e.grant(out, "directory.view", "", true)
	e.member(mem)
	e.warm()
	h.forgetConstruction()
	partner := e.id(`INSERT INTO business_partners (name, kind) VALUES ($1, 'manufacturer') RETURNING id::text`, "FinalW1 Partner "+e.sfx)
	e.exec(`UPDATE infrastructure SET manufacturer_id = $1::uuid WHERE id = ANY($2::uuid[])`, partner, []string{e.linie, e.presse})
	ftitle, ttitle := "FinalW1 Stoerung "+e.sfx, "FinalW1 Ticket "+e.sfx
	e.exec(`INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by) VALUES ($1, '', 'low', 'detected', $2::uuid, $3::uuid)`, ftitle, e.presse, e.creator)
	tk := e.id(`INSERT INTO tickets (title, description, priority, status, created_by, infrastructure_id) VALUES ($1, '', 'medium', 'open', $2::uuid, $3::uuid) RETURNING id::text`, ttitle, e.creator, e.presse)
	e.exec(`INSERT INTO record_external_parties (ref_type, ref_id, role, kind, name, partner_id) VALUES ('ticket', $1::uuid, 'assigned', 'company', 'X', $2::uuid)`, tk, partner)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM record_external_parties WHERE partner_id = $1::uuid`, partner)
		_, _ = e.pool.Exec(bg, `UPDATE infrastructure SET manufacturer_id = NULL WHERE id = ANY($1::uuid[])`, []string{e.linie, e.presse})
		_, _ = e.pool.Exec(bg, `DELETE FROM faults WHERE title = $1`, ftitle)
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = $1`, tk)
		_, _ = e.pool.Exec(bg, `DELETE FROM tickets WHERE id = $1::uuid`, tk)
		_, _ = e.pool.Exec(bg, `DELETE FROM business_partners WHERE id = $1::uuid`, partner)
	})
	presseName := e.id(`SELECT name FROM infrastructure WHERE id = $1::uuid`, e.presse)
	linieName := e.id(`SELECT name FROM infrastructure WHERE id = $1::uuid`, e.linie)
	dump := func(uid string) string {
		u, err := h.users.GetByID(e.ctx, uid)
		e.must(err)
		r := withUser(httptest.NewRequest("GET", "/directory/"+partner, nil), u)
		ctx := r.Context()
		var sb strings.Builder
		for _, row := range h.partnerInfra(ctx, partner) {
			sb.WriteString(row.Name + "|")
		}
		for _, row := range h.partnerRecords(r, partner) {
			sb.WriteString(row.Title + "|")
		}
		for _, row := range h.partnerInfraFaults(ctx, partner) {
			sb.WriteString(row.Title + "|" + row.RoleLabel + "|")
		}
		for _, g := range h.partnerRecordOptions(r) {
			for _, o := range g.Options {
				sb.WriteString(o.Label + "|")
			}
		}
		return sb.String()
	}
	got := dump(out)
	for _, s := range []string{presseName, linieName, ftitle, ttitle} {
		if strings.Contains(got, s) {
			t.Errorf("Nicht-Mitglied sieht %q auf der Partnerseite", s)
		}
	}
	got = dump(mem)
	for _, s := range []string{presseName, linieName, ftitle, ttitle} {
		if !strings.Contains(got, s) {
			t.Errorf("Mitglied sieht %q nicht auf der Partnerseite", s)
		}
	}
}

// W2: Benutzerseite – offene Zuständigkeiten einer Person an Anlagen im Bau nennt ein Nicht-Mitglied nicht.
func TestConstructionFinalUserPage(t *testing.T) {
	e, h, out := newFinalEnv(t)
	mem := e.user("fnmem2", "viewer", false)
	for _, p := range []string{"infrastructure.view", "tickets.view", "faults.view", "tasks.view"} {
		e.grant(mem, p, "", true)
	}
	e.member(mem)
	e.warm()
	h.forgetConstruction()
	ftitle, ttitle := "FinalW2 Stoerung "+e.sfx, "FinalW2 Ticket "+e.sfx
	e.exec(`INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by, assigned_to) VALUES ($1, '', 'low', 'detected', $2::uuid, $3::uuid, $3::uuid)`, ftitle, e.presse, e.creator)
	tk := e.id(`INSERT INTO tickets (title, description, priority, status, created_by, assigned_to, infrastructure_id) VALUES ($1, '', 'medium', 'open', $2::uuid, $2::uuid, $3::uuid) RETURNING id::text`, ttitle, e.creator, e.presse)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM faults WHERE title = $1`, ftitle)
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = $1`, tk)
		_, _ = e.pool.Exec(bg, `DELETE FROM tickets WHERE id = $1::uuid`, tk)
	})
	titles := func(uid string) string {
		u, err := h.users.GetByID(e.ctx, uid)
		e.must(err)
		r := withUser(httptest.NewRequest("GET", "/users/"+e.creator, nil), u)
		var sb strings.Builder
		for _, row := range h.userResponsibilities(r, e.creator) {
			sb.WriteString(row.Title + "|")
		}
		return sb.String()
	}
	if got := titles(out); strings.Contains(got, ftitle) || strings.Contains(got, ttitle) {
		t.Errorf("Nicht-Mitglied sieht Zuständigkeiten im Bau")
	}
	if got := titles(mem); !strings.Contains(got, ftitle) || !strings.Contains(got, ttitle) {
		t.Errorf("Mitglied sieht die Zuständigkeiten im Bau nicht")
	}
}

// W3: Auswertung Rüstzeit – Anlagen und Einzelzeiten im Bau nennt die Seite einem Nicht-Mitglied nicht.
func TestConstructionFinalSetupReport(t *testing.T) {
	tmpl := loadTestTemplates(t) // vor dem Wechsel des Arbeitsverzeichnisses
	e, h, out := newFinalEnv(t)
	h.tmpl = tmpl
	t.Chdir("../..") // Vorlagen per ParseFiles wie im Betrieb
	mem := e.user("fnmem3", "viewer", false)
	for _, uid := range []string{out, mem} {
		e.grant(uid, permSetupView, "", true)
	}
	e.grant(mem, "infrastructure.view", "", true)
	e.member(mem)
	e.warm()
	h.forgetConstruction()
	st := e.id(`INSERT INTO setup_times (infrastructure_id, started_at, ended_at, reason_id, origin, status, max_minutes, grace_minutes, created_by)
		VALUES ($1::uuid, now() - interval '2 hours', now() - interval '1 hour', (SELECT id FROM setup_reasons ORDER BY sort LIMIT 1), 'manual', 'done', 120, 15, $2::uuid) RETURNING id::text`, e.presse, e.creator)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = $1`, st)
		_, _ = e.pool.Exec(bg, `DELETE FROM setup_times WHERE id = $1::uuid`, st)
	})
	presseName := e.id(`SELECT name FROM infrastructure WHERE id = $1::uuid`, e.presse)
	page := func(uid string) string {
		u, err := h.users.GetByID(e.ctx, uid)
		e.must(err)
		rec := httptest.NewRecorder()
		h.SetupReportPage(rec, withUser(httptest.NewRequest("GET", "/setup/report?days=30", nil), u))
		if rec.Code != 200 {
			t.Fatalf("HTTP %d: %.200s", rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	if b := page(out); strings.Contains(b, presseName) {
		t.Errorf("Nicht-Mitglied sieht die Anlage im Bau in der Rüstzeit-Auswertung")
	}
	if b := page(mem); !strings.Contains(b, presseName) {
		t.Errorf("Mitglied sieht die Anlage im Bau nicht in der Rüstzeit-Auswertung")
	}
}

// W4: Wartungsprotokoll-Rückmeldung und Zuweisung im Planer gehen bei einer Anlage im Bau nur an
// Personen, die den Auftrag sehen dürfen.
func TestConstructionFinalMaintNotify(t *testing.T) {
	e, h, out := newFinalEnv(t)
	mem := e.user("fnmem4", "viewer", false)
	e.member(mem)
	e.warm()
	h.forgetConstruction()
	mark := "FinalW4 " + e.sfx
	mt := e.id(`INSERT INTO maintenance_tasks (title, infrastructure_id, priority, status, due_date, created_by, responsible_to, assigned_to)
		VALUES ($1, $2::uuid, 'low', 'open', now(), $3::uuid, $4::uuid, $5::uuid) RETURNING id::text`, mark, e.presse, e.creator, out, mem)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = $1`, mt)
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_tasks WHERE id = $1::uuid`, mt)
	})
	got := func(uid string) int {
		var n int
		e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM chat_messages m JOIN chat_members c ON c.conversation_id = m.conversation_id
			WHERE c.user_id = $1::uuid AND m.body LIKE '%'||$2||'%'`, uid, mark).Scan(&n))
		return n
	}
	h.notifyMaintenanceDone(e.ctx, &maintProtocol{Title: mark, CompletedAt: time.Now()}, mt, "", "")
	if got(out) != 0 || got(mem) != 1 {
		t.Errorf("Rückmeldung Wartung: Nicht-Mitglied %d, Mitglied %d Nachrichten (erwartet 0 und 1)", got(out), got(mem))
	}
	h.notifyMaintAssigned(e.ctx, out, mark, time.Now(), mt)
	h.notifyMaintAssigned(e.ctx, mem, mark, time.Now(), mt)
	if got(out) != 0 || got(mem) != 2 {
		t.Errorf("Zuweisung im Planer: Nicht-Mitglied %d, Mitglied %d Nachrichten (erwartet 0 und 2)", got(out), got(mem))
	}
}

// W5: Der Outlook-Abgleich exportiert zugewiesene Vorgänge an Anlagen im Bau nur, wenn die Person sie
// sehen darf.
func TestConstructionFinalCalendarExport(t *testing.T) {
	e, h, out := newFinalEnv(t)
	mem := e.user("fnmem5", "viewer", false)
	e.member(mem)
	e.warm()
	h.forgetConstruction()
	mark := "FinalW5 " + e.sfx
	insert := func(uid string) {
		e.exec(`INSERT INTO tasks (title, status, infrastructure_id, created_by, due_date) VALUES ($1, 'open', $2::uuid, $3::uuid, now() + interval '2 days')`, mark+" T", e.presse, e.creator)
		tid := e.id(`SELECT id::text FROM tasks WHERE title = $1 ORDER BY created_at DESC LIMIT 1`, mark+" T")
		e.exec(`INSERT INTO task_assignees (task_id, user_id) VALUES ($1::uuid, $2::uuid)`, tid, uid)
		e.exec(`INSERT INTO maintenance_tasks (title, infrastructure_id, priority, status, due_date, created_by, assigned_to) VALUES ($1, $2::uuid, 'low', 'open', now() + interval '2 days', $3::uuid, $4::uuid)`, mark+" M", e.presse, e.creator, uid)
		e.exec(`INSERT INTO tickets (title, description, priority, status, created_by, infrastructure_id, due_date, assigned_to) VALUES ($1, '', 'medium', 'open', $2::uuid, $3::uuid, now() + interval '2 days', $4::uuid)`, mark+" K", e.creator, e.presse, uid)
		e.exec(`INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by, due_date, assigned_to) VALUES ($1, '', 'low', 'detected', $2::uuid, $3::uuid, now() + interval '2 days', $4::uuid)`, mark+" S", e.presse, e.creator, uid)
	}
	insert(out)
	insert(mem)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM task_assignees WHERE task_id IN (SELECT id FROM tasks WHERE title LIKE $1)`, mark+"%")
		_, _ = e.pool.Exec(bg, `DELETE FROM tasks WHERE title LIKE $1`, mark+"%")
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_tasks WHERE title LIKE $1`, mark+"%")
		_, _ = e.pool.Exec(bg, `DELETE FROM tickets WHERE title LIKE $1`, mark+"%")
		_, _ = e.pool.Exec(bg, `DELETE FROM faults WHERE title LIKE $1`, mark+"%")
	})
	prefs := microsoftCalendarPreferences{Tasks: true, Maintenance: true, TicketsFaults: true}
	count := func(uid string) int {
		src, err := h.microsoftCalendarSources(e.ctx, uid, prefs)
		e.must(err)
		n := 0
		for _, s := range src {
			if strings.Contains(s.Title, mark) {
				n++
			}
		}
		return n
	}
	if n := count(out); n != 0 {
		t.Errorf("Nicht-Mitglied: %d Vorgänge im Bau exportiert (erwartet 0)", n)
	}
	if n := count(mem); n != 4 {
		t.Errorf("Mitglied: %d Vorgänge im Bau exportiert (erwartet 4)", n)
	}
}

// W6: GET /api/v1/maintenance/tasks/due liefert einer Person ohne Sicht keinen Auftrag an einer Anlage im Bau.
func TestConstructionFinalDueAPI(t *testing.T) {
	e, h, out := newFinalEnv(t)
	mem := e.user("fnmem6", "viewer", false)
	e.member(mem)
	e.warm()
	h.forgetConstruction()
	mt := e.id(`INSERT INTO maintenance_tasks (title, infrastructure_id, priority, status, due_date, created_by) VALUES ($1, $2::uuid, 'low', 'open', now(), $3::uuid) RETURNING id::text`,
		"FinalW6 "+e.sfx, e.presse, e.creator)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = $1`, mt)
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_tasks WHERE id = $1::uuid`, mt)
	})
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"data":[{"id":"` + mt + `","title":"FinalW6"}]}`))
	})
	api := h.APIDepartmentScope(inner)
	call := func(uid string) string {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/maintenance/tasks/due", nil)
		req.Header.Set("Authorization", "Bearer "+e.token(uid))
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, req)
		return rec.Body.String()
	}
	if b := call(out); strings.Contains(b, mt) {
		t.Errorf("Nicht-Mitglied: fälliger Auftrag im Bau geliefert: %s", b)
	}
	if b := call(mem); !strings.Contains(b, mt) {
		t.Errorf("Mitglied: fälliger Auftrag im Bau fehlt: %s", b)
	}
}

func TestConstructionFinalLinksSuggest(t *testing.T) {
	e, h, out := newFinalEnv(t)
	mem := e.user("fnmem7", "viewer", false)
	e.member(mem)
	e.warm()
	h.forgetConstruction()
	mark := "FinalW7" + strings.ReplaceAll(e.sfx, "-", "")
	ta := e.id(`INSERT INTO tasks (title, status, infrastructure_id, project_id, created_by, due_date) VALUES ($1, 'open', $2::uuid, $3::uuid, $4::uuid, now() + interval '2 days') RETURNING id::text`,
		mark+" Aufgabe", e.presse, e.project, e.creator)
	tk := e.id(`INSERT INTO tickets (title, description, priority, status, created_by, infrastructure_id, tags) VALUES ($1, '', 'medium', 'open', $2::uuid, $3::uuid, to_jsonb(ARRAY[$4::text])) RETURNING id::text`,
		mark+" Ticket", e.creator, e.presse, mark+"tag")
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id IN ($1, $2)`, ta, tk)
		_, _ = e.pool.Exec(bg, `DELETE FROM tasks WHERE id = $1::uuid`, ta)
		_, _ = e.pool.Exec(bg, `DELETE FROM tickets WHERE id = $1::uuid`, tk)
	})
	ctx := context.Background()
	has := func(g linkGroup) bool {
		for _, li := range g.Items {
			if strings.Contains(li.Label, mark) {
				return true
			}
		}
		return false
	}
	if has(h.linkRecordsScoped(ctx, h.scopeForUserID(ctx, out), "project", e.project)) {
		t.Errorf("Nicht-Mitglied: Aufgabe im Bau unter „Aufgaben im Projekt“")
	}
	if !has(h.linkRecordsScoped(ctx, h.scopeForUserID(ctx, mem), "project", e.project)) {
		t.Errorf("Mitglied: Aufgabe im Bau fehlt unter „Aufgaben im Projekt“")
	}
	suggestions.mu.Lock()
	suggestions.idx, suggestions.built = map[string]*textmatch.Suggester{}, map[string]time.Time{}
	suggestions.mu.Unlock()
	if s := h.suggester(ctx, "title"); s != nil {
		suggestions.mu.Lock()
		res := s.Suggest(mark, 6)
		suggestions.mu.Unlock()
		if len(res.Items) > 0 {
			t.Errorf("Textvorschläge enthalten Titel aus dem Bau: %v", res.Items)
		}
	}
	for _, tag := range h.thresholdTags(ctx) {
		if strings.Contains(tag, mark) {
			t.Errorf("Schlagwort eines Tickets im Bau in den Vorschlägen: %s", tag)
		}
	}
}

func TestConstructionFinalEasy(t *testing.T) {
	e, h, _ := newFinalEnv(t)
	mark := "FinalW8" + strings.ReplaceAll(e.sfx, "-", "")
	ft := e.id(`INSERT INTO faults (title, description, severity, status, created_by, infrastructure_id) VALUES ($1, '', 'low', 'detected', $2::uuid, $3::uuid) RETURNING id::text`,
		mark, e.creator, e.presse)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = $1`, ft)
		_, _ = e.pool.Exec(bg, `DELETE FROM faults WHERE id = $1::uuid`, ft)
	})
	ctx := context.Background()
	call := func(method, path string, hdr map[string]string, fn http.HandlerFunc) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(`{}`))
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		rc := chi.NewRouteContext()
		rc.URLParams.Add("id", e.presse)
		req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rc))
		rec := httptest.NewRecorder()
		fn(rec, req)
		return rec
	}
	rec := call(http.MethodGet, "/e/"+e.presse, nil, h.EasyPage)
	if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "Presse") || strings.Contains(rec.Body.String(), "Linie") {
		t.Errorf("Anlage im Bau: neutrale Hinweisseite erwartet, bekam %d %q", rec.Code, rec.Body.String())
	}
	rec = call(http.MethodPost, "/e/"+e.presse+"/report", map[string]string{"X-PDH-Easy": "1", "Content-Type": "application/json"}, h.EasyReportWeb)
	if !strings.Contains(rec.Body.String(), "not available") {
		t.Errorf("Melden an eine Anlage im Bau muss abgelehnt werden: %d %s", rec.Code, rec.Body.String())
	}
	for _, r := range h.easyRecent(ctx, "de", h.easyOpenIDs(ctx, h.infraSubtreeIDs(ctx, e.halle))) {
		if strings.Contains(r.Title, mark) {
			t.Errorf("letzte Meldungen zeigen eine Störung im Bau: %v", r)
		}
	}
}

// Eine unbekannte Anlage legt keinen Zähler an (erfundene Kennungen füllen die Bremse nicht).
func TestEasyReportUnknownAssetCreatesNoKey(t *testing.T) {
	_, h, _ := newFinalEnv(t)
	const ghost = "0f0f0f0f-0f0f-4f0f-8f0f-0f0f0f0f0f0f"
	body := `{"type":"fault","text":"abc","kind":"electrical","state":"stopped"}`
	req := httptest.NewRequest(http.MethodPost, "/e/"+ghost+"/report", strings.NewReader(body))
	req.Header.Set("X-PDH-Easy", "1")
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "[2001:db8:77:88::5]:1234"
	rc := chi.NewRouteContext()
	rc.URLParams.Add("id", ghost)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rc))
	rec := httptest.NewRecorder()
	h.EasyReportWeb(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("unbekannte Anlage: %d %s", rec.Code, rec.Body.String())
	}
	easyLimit.mu.Lock()
	defer easyLimit.mu.Unlock()
	if _, ok := easyLimit.hits["asset:"+ghost]; ok {
		t.Error("Zähler der unbekannten Anlage angelegt")
	}
	if _, ok := easyLimit.hits["ip:2001:db8:77:88::/64"]; ok {
		t.Error("Zähler der Adresse für unbekannte Anlage angelegt")
	}
}

func TestConstructionFinalWatch(t *testing.T) {
	e, h, out := newFinalEnv(t)
	mem := e.user("fnmem11", "viewer", false)
	e.member(mem)
	e.warm()
	h.forgetConstruction()
	ctx := context.Background()
	board := e.id(`INSERT INTO plant_watch_boards (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "FinalW11 "+e.sfx, e.creator)
	e.exec(`INSERT INTO plant_watch_items (board_id, infrastructure_id) VALUES ($1::uuid, $2::uuid)`, board, e.presse)
	e.exec(`INSERT INTO plant_watch_items (board_id, infrastructure_id) VALUES ($1::uuid, $2::uuid)`, board, e.halle)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM plant_watch_boards WHERE id = $1::uuid`, board)
	})
	b := watchBoard{ID: board}
	h.loadWatchContent(ctx, &b)
	has := func(uid, infra string) bool {
		for _, c := range h.watchBody(ctx, &b, false, "de", h.constructionSightForUID(ctx, uid)).Cards {
			if c.ID == infra {
				return true
			}
		}
		return false
	}
	if has(out, e.presse) {
		t.Errorf("Nicht-Mitglied: Anlage im Bau in der Schnellübersicht")
	}
	if !has(out, e.halle) {
		t.Errorf("Nicht-Mitglied: sichtbare Halle fehlt")
	}
	if !has(mem, e.presse) {
		t.Errorf("Mitglied: Anlage im Bau fehlt")
	}
}

func TestConstructionFinalHistoryComments(t *testing.T) {
	e, h, out := newFinalEnv(t)
	mem := e.user("fnmem9", "viewer", false)
	e.member(mem)
	e.warm()
	h.forgetConstruction()
	text := "FinalW9 " + e.sfx
	cid := e.id(`INSERT INTO infrastructure_comments (infrastructure_id, text, created_by) VALUES ($1::uuid, $2, $3::uuid) RETURNING id::text`, e.presse, text, e.creator)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM infrastructure_comments WHERE id = $1::uuid`, cid)
	})
	seen := func(uid string) bool {
		u, err := h.users.GetByID(e.ctx, uid)
		e.must(err)
		req := withUser(httptest.NewRequest("GET", "/infrastructure/"+e.halle+"/history", nil), u)
		res, err := h.loadInfraHistory(e.ctx, req, e.halle, parseInfraHistoryFilter(req), 50)
		e.must(err)
		for _, en := range res.Entries {
			if strings.Contains(en.Title, text) || strings.Contains(en.Body, text) {
				return true
			}
		}
		return false
	}
	if seen(out) {
		t.Errorf("Nicht-Mitglied: freier Kommentar einer Unteranlage im Bau in der Historie")
	}
	if !seen(mem) {
		t.Errorf("Mitglied: freier Kommentar einer Unteranlage im Bau fehlt")
	}
}

// C2: die öffentliche Tafel (ohne Anmeldung) zeigt keinen Vorgang an einer Anlage im Bau – weder in
// der Liste noch im Zeitstrahl.
func TestConstructionFinalPublicBoard(t *testing.T) {
	e, h, _ := newFinalEnv(t)
	title := "FinalC2 " + e.sfx
	tk := e.id(`INSERT INTO tickets (title, description, priority, status, created_by, infrastructure_id, due_date)
		VALUES ($1, '', 'medium', 'open', $2::uuid, $3::uuid, now() + interval '1 day') RETURNING id::text`, title, e.creator, e.presse)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = $1`, tk)
		_, _ = e.pool.Exec(bg, `DELETE FROM tickets WHERE id = $1::uuid`, tk)
	})
	rec := httptest.NewRecorder()
	preq := httptest.NewRequest("GET", "/global/data", nil)
	preq.RemoteAddr = "10.10.20.5:4000" // Firmennetz: nur dort sieht ein Gast überhaupt etwas
	h.GlobalDashboardData(rec, preq)
	if rec.Code != 200 {
		t.Fatalf("HTTP %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), title) || strings.Contains(rec.Body.String(), tk) {
		t.Errorf("öffentliche Tafel zeigt Vorgang im Bau")
	}
}
