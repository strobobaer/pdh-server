//go:build integration

// Projektmodus Teil C: Übergabe mit Prüfliste und Grund, ruhende Wartungspläne, Zuweisen an
// Nicht-Mitglieder, Gruppe „Projekt“ und Widget.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestConstructionC ./internal/web/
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

	"pdh/internal/core/users"
	"pdh/internal/modules/maintenance"
)

// cDrop räumt Vorgänge und Pläne der Testanlagen wieder ab.
func cDrop(e *b5Env) {
	e.t.Cleanup(func() {
		bg := context.Background()
		ids := []string{e.halle, e.linie, e.presse}
		for _, q := range []string{
			`DELETE FROM maintenance_visits WHERE plan_id IN (SELECT id FROM maintenance_plans WHERE infrastructure_id = ANY($1::uuid[]))`,
			`DELETE FROM maintenance_tasks WHERE infrastructure_id = ANY($1::uuid[])`,
			`DELETE FROM maintenance_plans WHERE infrastructure_id = ANY($1::uuid[])`,
			`DELETE FROM tickets WHERE infrastructure_id = ANY($1::uuid[])`,
			`DELETE FROM faults WHERE infrastructure_id = ANY($1::uuid[])`,
			`DELETE FROM record_history WHERE ref_id = ANY($1::uuid[])`,
		} {
			_, _ = e.pool.Exec(bg, q, ids)
		}
	})
}

func TestConstructionCHandoverAndPlans(t *testing.T) {
	e := newB5Env(t)
	cDrop(e)
	tmpl := loadTestTemplates(t)
	admin := e.user("prcad", "admin", false)
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, admin)
	e.build()
	e.warm()
	h := newB6Handler(e)
	h.tmpl = tmpl
	h.constructionSwitch = true
	h.maint = maintenance.NewService(maintenance.NewRepository(e.pool))

	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	day := func(d time.Time) string { return d.Format("2006-01-02") }
	plan := func(name string, due time.Time) string {
		id, err := h.maint.CreatePlan(e.ctx, &maintenance.PlanInput{Name: name + e.sfx, InfrastructureID: e.presse,
			IntervalUnit: maintenance.UnitMonth, IntervalCount: 1, NextDueAt: day(due), Priority: maintenance.PrioMedium,
			Type: maintenance.PlanPreventive}, admin)
		e.must(err)
		return id
	}
	overdue := plan("C alt ", today.AddDate(0, -3, 0))
	later := plan("C spät ", today.AddDate(0, 6, 0))
	count := func(q string, args ...any) int {
		var n int
		e.must(e.pool.QueryRow(e.ctx, q, args...).Scan(&n))
		return n
	}
	tasksOf := func(p string) int { return count(`SELECT count(*) FROM maintenance_tasks WHERE plan_id = $1::uuid`, p) }
	due := func(p string) string {
		var at time.Time
		e.must(e.pool.QueryRow(e.ctx, `SELECT next_due_at FROM maintenance_plans WHERE id = $1::uuid`, p).Scan(&at))
		return day(at.Local())
	}

	// im Bau: kein Auftrag, weder beim Anlegen noch im Hintergrundlauf; kein Jahresplan
	if _, err := h.maint.GenerateTasks(e.ctx, admin); err != nil {
		t.Fatal(err)
	}
	if tasksOf(overdue)+tasksOf(later) != 0 {
		t.Fatalf("im Bau entstanden Aufträge: %d / %d", tasksOf(overdue), tasksOf(later))
	}
	if _, err := h.maint.GenerateYearPlan(e.ctx, overdue, admin); err != nil {
		t.Logf("Jahresplan im Bau: %v", err)
	}
	if n := count(`SELECT count(*) FROM maintenance_visits WHERE plan_id = $1::uuid AND state = 'planned'`, overdue); n != 0 {
		t.Errorf("im Bau %d geplante Termine", n)
	}
	if p, err := h.maint.Repo().PlanPaused(e.ctx, overdue); err != nil || !p {
		t.Errorf("PlanPaused = %v, %v", p, err)
	}

	// offene Störung: ohne Grund keine Übergabe
	e.exec(`INSERT INTO faults (title, infrastructure_id, created_by) VALUES ('C offen', $1::uuid, $2::uuid)`, e.presse, e.creator)
	router := chi.NewRouter()
	router.Post("/infrastructure/{id}/construction/off", h.InfraConstructionOffWeb)
	post := func(form url.Values) *httptest.ResponseRecorder {
		req := withUser(httptest.NewRequest(http.MethodPost, "/infrastructure/"+e.linie+"/construction/off", strings.NewReader(form.Encode())),
			&users.User{ID: admin, Role: "admin"})
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	mark := func() string {
		return e.id(`SELECT COALESCE(construction_project_id::text, '') FROM infrastructure WHERE id = $1::uuid`, e.linie)
	}
	loc := func(rec *httptest.ResponseRecorder) string {
		s, _ := url.QueryUnescape(rec.Header().Get("Location"))
		return s
	}
	list, err := h.handoverChecks(withUser(httptest.NewRequest(http.MethodGet, "/", nil), &users.User{ID: admin, Role: "admin", Active: true}), e.pool, "de", e.linie)
	e.must(err)
	if list.Open != 5 || len(list.Items) != 5 {
		t.Errorf("Prüfliste: %d offen von %d: %+v", list.Open, len(list.Items), list.Items)
	}
	for _, f := range []url.Values{{}, {"reason": {"   "}}} {
		if rec := post(f); !redirectErr(rec) || !strings.Contains(loc(rec), msgHandoverReason) || mark() == "" {
			t.Fatalf("ohne Grund: HTTP %d %s, Kennzeichen %q", rec.Code, loc(rec), mark())
		}
	}
	if rec := post(url.Values{"reason": {strings.Repeat("ä", handoverReasonMax+1)}}); !redirectErr(rec) || mark() == "" {
		t.Errorf("zu langer Grund: HTTP %d %s", rec.Code, loc(rec))
	}
	if rec := post(url.Values{"reason": {"Restarbeiten folgen"}, "year_plan": {"1"}}); !redirectOK(rec) || mark() != "" {
		t.Fatalf("Übergabe: HTTP %d %s, Kennzeichen %q", rec.Code, loc(rec), mark())
	}
	msg := e.id(`SELECT message FROM record_history WHERE ref_type = 'infrastructure' AND ref_id = $1::uuid
		AND message LIKE 'Projektmodus beendet%' ORDER BY created_at DESC LIMIT 1`, e.linie)
	for _, want := range []string{"in Betrieb übergeben", "Restarbeiten folgen", "Offene Punkte:", "Gefährdungsbeurteilung", "weitere Punkte"} {
		if !strings.Contains(msg, want) {
			t.Errorf("Historie ohne %q: %s", want, msg)
		}
	}
	if strings.Contains(msg, "Cybersecurity") {
		t.Errorf("Historie nennt Cybersecurity: %s", msg)
	}
	if got := e.id(`SELECT COALESCE(to_char(installed_at, 'YYYY-MM-DD'), '') FROM infrastructure WHERE id = $1::uuid`, e.linie); got != day(today) {
		t.Errorf("Inbetriebnahme %q", got)
	}

	// Rhythmus ab Übergabe: überfälliger Plan ein Intervall später, späterer Termin bleibt, keine Auftragsflut
	if got, want := due(overdue), day(maintenance.AddInterval(maintenance.UnitMonth, 1, today)); got != want {
		t.Errorf("überfälliger Plan: nächster Termin %s statt %s", got, want)
	}
	if got, want := due(later), day(today.AddDate(0, 6, 0)); got != want {
		t.Errorf("späterer Plan: Termin %s statt %s", got, want)
	}
	if n := count(`SELECT count(*) FROM maintenance_visits WHERE plan_id = ANY($1::uuid[]) AND state = 'planned' AND day < $2::date`,
		[]string{overdue, later}, day(today)); n != 0 {
		t.Errorf("%d nachgeholte Termine vor der Übergabe", n)
	}
	if n := count(`SELECT count(*) FROM maintenance_visits WHERE plan_id = $1::uuid AND state = 'planned'`, overdue); n == 0 {
		t.Error("Jahresplan nach der Übergabe fehlt")
	}
	if tasksOf(overdue) > 1 || tasksOf(later) > 1 {
		t.Errorf("Auftragsflut: %d / %d", tasksOf(overdue), tasksOf(later))
	}
}

func TestConstructionCAssign(t *testing.T) {
	e := newB5Env(t)
	cDrop(e)
	tmpl := loadTestTemplates(t)
	admin := e.user("prcaa", "admin", false)
	role := "prc" + e.sfx
	m := e.user("prcm", role, false) // Mitglied, darf keine Mitglieder pflegen
	y := e.user("prcy", role, false) // nicht im Projekt
	for _, u := range []string{m, y} {
		e.grant(u, "infrastructure.view", "", true)
		e.grant(u, "tickets.view", "", true)
	}
	e.member(m)
	e.build()
	ticket := e.id(`INSERT INTO tickets (title, infrastructure_id, created_by) VALUES ('C Ticket', $1::uuid, $2::uuid) RETURNING id::text`, e.presse, e.creator)
	e.warm()
	h := newB6Handler(e)
	h.tmpl = tmpl
	passed := false
	guard := h.ConstructionWriteGuard(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		passed = true
		if to := r.PostFormValue("assigned_to"); r.PostFormValue("add_project_members") == "1" { // wie der Handler: speichern
			e.exec(`UPDATE tickets SET assigned_to = $2::uuid WHERE title = 'C Ticket' AND infrastructure_id = $1::uuid`, e.presse, to)
		}
	}))
	post := func(uid, urole, path string, form url.Values) *httptest.ResponseRecorder {
		passed = false
		req := withUser(httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode())), &users.User{ID: uid, Role: users.Role(urole)})
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(&http.Cookie{Name: "pdh_token", Value: e.token(uid)})
		rec := httptest.NewRecorder()
		guard.ServeHTTP(rec, req)
		return rec
	}
	isMember := func(uid string) bool {
		var ok bool
		e.must(e.pool.QueryRow(e.ctx, `SELECT EXISTS (SELECT 1 FROM project_members WHERE project_id = $1::uuid AND user_id = $2::uuid)`, e.project, uid).Scan(&ok))
		return ok
	}
	path := "/tickets/" + ticket + "/edit"
	to := func(uid string) url.Values { return url.Values{"assigned_to": {uid}} }

	// Baustein im Block „Personen“: zuweisbar ist das Mitglied, nicht y; den Haken hat nur, wer pflegen darf
	router := chi.NewRouter()
	router.Get("/records/{refType}/{id}/construction-assign", h.RecordConstructionAssignWeb)
	fragment := func(uid, urole string) string {
		req := withUser(httptest.NewRequest(http.MethodGet, "/records/ticket/"+ticket+"/construction-assign", nil), &users.User{ID: uid, Role: users.Role(urole)})
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec.Body.String()
	}
	if got := fragment(m, role); !strings.Contains(got, "data-cm-assign") || !strings.Contains(got, m) || strings.Contains(got, y) || strings.Contains(got, "data-cm-add") {
		t.Errorf("Baustein für das Mitglied: %s", got)
	}
	if got := fragment(admin, "admin"); !strings.Contains(got, "data-cm-add") {
		t.Errorf("Baustein für den Admin: %s", got)
	}
	if got := fragment(y, role); strings.TrimSpace(got) != "" {
		t.Errorf("Baustein für das Nicht-Mitglied: %s", got)
	}

	// Mitglied ohne Pflegerecht: Nicht-Mitglied wird nicht zugewiesen, auch nicht mit Haken
	for _, f := range []url.Values{to(y), {"assigned_to": {y}, "add_project_members": {"1"}}} {
		rec := post(m, role, path, f)
		if rec.Code != http.StatusConflict || passed || isMember(y) || !strings.Contains(rec.Body.String(), "Kein Projektmitglied") {
			t.Errorf("Mitglied weist Nicht-Mitglied zu (%v): HTTP %d %q, durch %v, Mitglied %v", f, rec.Code, rec.Body.String(), passed, isMember(y))
		}
	}
	// Anlegen mit Anlage im Formular
	if rec := post(m, role, "/tickets", url.Values{"infrastructure_id": {e.presse}, "assigned_to": {y}}); rec.Code != http.StatusConflict || passed {
		t.Errorf("Anlegen mit Nicht-Mitglied: HTTP %d, durch %v", rec.Code, passed)
	}
	// Mitglied geht immer
	if rec := post(m, role, path, to(m)); !passed {
		t.Errorf("Mitglied zuweisen: HTTP %d %q", rec.Code, rec.Body.String())
	}
	// wer schon am Vorgang steht, bleibt beim Speichern unbehelligt
	e.exec(`UPDATE tickets SET assigned_to = $2::uuid WHERE id = $1::uuid`, ticket, y)
	if rec := post(m, role, path, to(y)); !passed {
		t.Errorf("bisher zugewiesene Person: HTTP %d %q", rec.Code, rec.Body.String())
	}
	e.exec(`UPDATE tickets SET assigned_to = NULL WHERE id = $1::uuid`, ticket)
	// Admin mit Haken nimmt ins Projekt auf
	if rec := post(admin, "admin", path, to(y)); rec.Code != http.StatusConflict || passed {
		t.Errorf("Admin ohne Haken: HTTP %d, durch %v", rec.Code, passed)
	}
	if rec := post(admin, "admin", path, url.Values{"assigned_to": {y}, "add_project_members": {"1"}}); !passed || !isMember(y) {
		t.Errorf("Admin mit Haken: HTTP %d %q, Mitglied %v", rec.Code, rec.Body.String(), isMember(y))
	}
}

func TestConstructionCRibbonAndWidget(t *testing.T) {
	e := newB5Env(t)
	cDrop(e)
	admin := e.user("prcaw", "admin", false)
	e.build()
	e.warm()
	h := newB6Handler(e)
	h.constructionSwitch = true
	r := withUser(httptest.NewRequest(http.MethodGet, "/infrastructure/"+e.linie, nil), &users.User{ID: admin, Role: "admin"})
	on := h.infraProjectBandFor(r, e.linie, constructionCard{Show: true, CanSwitch: true, On: true})
	if on == nil || !on.Own || on.ProjectID != e.project {
		t.Fatalf("Band an der Linie: %+v", on)
	}
	if sub := h.infraProjectBandFor(r, e.presse, constructionCard{}); sub == nil || sub.Own || sub.ProjectID != e.project {
		t.Errorf("Band an der Presse: %+v", sub)
	}
	def, ok := widgetDef("list_handover")
	if !ok {
		t.Fatal("Widget fehlt")
	}
	ctx := context.WithValue(e.ctx, "user", &users.User{ID: admin, Role: "admin", Active: true}) //nolint:staticcheck // Schlüssel wie getUser
	v, err := def.load(h, ctx, admin, WidgetInstance{Type: "list_handover"}, func(string) bool { return true })
	e.must(err)
	found := false
	for _, it := range v.([]listItem) {
		if strings.Contains(it.URL, e.linie) {
			found = true
			if !strings.HasSuffix(it.URL, "#handover") || it.Sub == "" {
				t.Errorf("Widget-Zeile: %+v", it)
			}
		}
	}
	if !found {
		t.Errorf("Linie fehlt im Widget: %+v", v)
	}
}
