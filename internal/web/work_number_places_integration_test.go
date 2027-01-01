//go:build integration

// Vorgangsnummer, Logo des Fremdsystems und Spaltenkopf-Sortierung gegen eine echte Datenbank (0.82.540).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run WorkNumberPlaces ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/users"
	"pdh/internal/modules/faults"
	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/projects"
	"pdh/internal/modules/tickets"
)

func TestWorkNumberPlaces(t *testing.T) {
	e := newKVPEnv(t)
	e.h.infra = infrastructure.NewService(infrastructure.NewRepository(e.pool))
	e.h.tickets = tickets.NewService(tickets.NewRepository(e.pool))
	e.h.faults = faults.NewService(faults.NewRepository(e.pool), nil)
	e.h.maint = maintenance.NewService(maintenance.NewRepository(e.pool))
	e.h.projects = projects.NewService(projects.NewRepository(e.pool))
	all := map[string]string{"tickets.view": "", "faults.view": "", "maintenance.view": "", "projects.view": "", "downtime.view": "", "infrastructure.view": "", "lab.view": ""}
	u := e.person("vf_nr1", e.role("vf_nrr", all))
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, u.ID)

	row := func(q string, args ...any) (id, nr string) {
		t.Helper()
		e.must(e.pool.QueryRow(t.Context(), q, args...).Scan(&id, &nr))
		return id, nr
	}
	tA, nrA := row(`INSERT INTO tickets (title, description, infrastructure_id, created_by, assigned_to, origin, due_date, priority)
		VALUES ($1, '', $2::uuid, $3::uuid, $3::uuid, 'sync', now() + interval '1 day', 'high') RETURNING id::text, 'TK-' || lpad(number::text, 4, '0')`, "NRTICKET"+e.sfx, e.infraA, u.ID)
	tB, _ := row(`INSERT INTO tickets (title, description, infrastructure_id, created_by, due_date)
		VALUES ($1, '', $2::uuid, $3::uuid, now() - interval '1 day') RETURNING id::text, ''`, "NRZWEI"+e.sfx, e.infraA, u.ID)
	prj, nrP := row(`INSERT INTO projects (name, infrastructure_id, created_by, start_date, end_date) VALUES ($1, $2::uuid, $3::uuid, current_date, current_date + 5)
		RETURNING id::text, 'PR-' || lpad(number::text, 4, '0')`, "NRPROJEKT"+e.sfx, e.infraA, u.ID)
	task, nrT := row(`INSERT INTO tasks (title, infrastructure_id, created_by, project_id, due_date, stop_from, stop_to)
		VALUES ($1, $2::uuid, $3::uuid, $4::uuid, now() + interval '1 day', now() + interval '1 day', now() + interval '2 days') RETURNING id::text, 'AU-' || lpad(number::text, 4, '0')`,
		"NRAUFGABE"+e.sfx, e.infraA, u.ID, prj)
	lab, nrL := row(`INSERT INTO lab_orders (title, infrastructure_id, status) VALUES ($1, $2::uuid, 'in_test') RETURNING id::text, number::text`, "NRLABOR"+e.sfx, e.infraA)
	dt := e.id(`INSERT INTO downtimes (infrastructure_id, reason_name, started_at, origin) VALUES ($1::uuid, $2, now() - interval '1 hour', 'sync') RETURNING id::text`, e.infraA, "NRSTILL"+e.sfx)
	conn := e.id(`INSERT INTO import_export_connections (direction, kind, name) VALUES ('import', 'mssql', $1) RETURNING id::text`, "NRC"+e.sfx)
	prof := e.id(`INSERT INTO sync_profiles (name, connection_id, target_type, source_schema, source_table, key_columns, logo, logo_sum)
		VALUES ($1, $2::uuid, 'ticket', 's', 't', '{id}', decode('89504e47','hex'), 'abc') RETURNING id::text`, "NRGEHEIM"+e.sfx, conn)
	e.exec(`INSERT INTO sync_links (profile_id, foreign_key, ref_type, ref_id) VALUES ($1::uuid, '["1"]', 'ticket', $2::uuid), ($1::uuid, '["2"]', 'downtime', $3::uuid)`, prof, tA, dt)
	t.Cleanup(func() {
		bg := context.Background()
		for _, x := range [][2]string{{"sync_profiles", prof}, {"import_export_connections", conn}, {"downtimes", dt}, {"lab_orders", lab}, {"tasks", task}, {"projects", prj}, {"tickets", tA}, {"tickets", tB}} {
			_, _ = e.pool.Exec(bg, `DELETE FROM `+x[0]+` WHERE id = $1::uuid`, x[1])
		}
	})
	has := func(where, body string, want ...string) {
		t.Helper()
		for _, s := range want {
			if !strings.Contains(body, s) {
				t.Errorf("%s: fehlt %q", where, s)
			}
		}
	}
	logo := `src="/sync/logo/` + prof + `?v=abc"`

	// Spaltenkopf: true = Ticket A (später fällig, hoch, zugewiesen) vor Ticket B
	order := func(target string) bool {
		t.Helper()
		w := e.do(e.h.Tickets, "GET", target, u, nil, nil)
		b := w.Body.String()
		a, z := strings.Index(b, `data-wa-row="`+tA+`"`), strings.Index(b, `data-wa-row="`+tB+`"`)
		if w.Code != 200 || a < 0 || z < 0 {
			t.Fatalf("%s: %d, Zeilen %d/%d", target, w.Code, a, z)
		}
		has(target, b, "wa-sort")
		return a < z
	}
	for s, want := range map[string]bool{"": true, "&sort=due": false, "&sort=-due": true, "&sort=nr": true, "&sort=-nr": false, "&sort=who": true, "&sort=-who": true, "&group=infra&sort=due": false} {
		if got := order("/tickets?tab=items&chip=open" + s); got != want {
			t.Errorf("%q: A vor B = %v", s, got)
		}
	}
	e.exec(`UPDATE tickets SET status = 'closed', resolved_at = now() - interval '3 days' WHERE id = $1::uuid`, tB)
	for _, s := range []string{"", "nr", "-who", "status", "prio", "-closed", "closed"} {
		w := e.do(e.h.Tickets, "GET", "/tickets?tab=items&chip=done&sort="+s, u, nil, nil)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "NRZWEI"+e.sfx) {
			t.Errorf("Erledigt sort=%q: %d", s, w.Code)
		}
	}

	// Anlagen-Historie, Vorgänge der Anlage, CSV, Suche nach der Nummer
	id := map[string]string{"id": e.infraA}
	hist := e.do(e.h.InfraHistoryWeb, "GET", "/infrastructure/"+e.infraA+"/history", u, id, nil).Body.String()
	has("Historie", hist, `<span class="rec-nr">`+nrA+`</span> NRTICKET`, `<span class="rec-nr">`+nrP+`</span> NRPROJEKT`, "Projekt: "+nrP+" · NRPROJEKT", `<span class="rec-nr">`+nrL+`</span> NRLABOR`)
	hist = e.do(e.h.InfraHistoryWeb, "GET", "/infrastructure/"+e.infraA+"/history?q="+nrA, u, id, nil).Body.String()
	has("Historie, Suche", hist, "NRTICKET"+e.sfx)
	if strings.Contains(hist, "NRPROJEKT"+e.sfx) {
		t.Error("Suche nach der Nummer findet zu viel")
	}
	has("CSV", e.do(e.h.InfraHistoryCSV, "GET", "/infrastructure/"+e.infraA+"/history.csv", u, id, nil).Body.String(), "Nummer", nrA, nrL)
	has("Vorgänge", e.do(e.h.InfraRecordsWeb, "GET", "/infrastructure/"+e.infraA+"/records", u, id, nil).Body.String(), nrA+" · NRTICKET", nrT+" · NRAUFGABE")

	// Kurzansicht, Lesebereich, Stillstände: Logo ja, Profilname nein (kein Recht auf den Abgleich)
	wp := map[string]string{"kind": "ticket", "id": tA}
	for where, b := range map[string]string{
		"Kurzansicht":            e.do(e.h.WorkBrief, "GET", "/work/ticket/"+tA+"/brief", u, wp, nil).Body.String(),
		"Lesebereich":            e.do(e.h.WorkFeed, "GET", "/work/ticket/"+tA+"/feed", u, wp, nil).Body.String(),
		"Stillstände":            e.do(e.h.DowntimePage, "GET", "/downtime", u, nil, nil).Body.String(),
		"Stillstand kurz":        e.do(e.h.DowntimeBriefWeb, "GET", "/downtime/"+dt+"/brief", u, map[string]string{"id": dt}, nil).Body.String(),
		"Stillstand Lesebereich": e.do(e.h.WorkFeed, "GET", "/work/downtime/"+dt+"/feed", u, map[string]string{"kind": "downtime", "id": dt}, nil).Body.String(),
	} {
		has(where, b, logo)
		if strings.Contains(b, "NRGEHEIM") {
			t.Errorf("%s verrät den Namen des Profils", where)
		}
	}

	// Kacheln, Kalender-Widget, Projektbaum, Zeitplan
	can := func(string) bool { return true }
	req := httptest.NewRequest("GET", "/", nil)
	req = req.WithContext(context.WithValue(req.Context(), "user", u))
	ctx := req.Context()
	st, err := loadStatTickets(e.h, ctx, u.ID, WidgetInstance{}, can)
	e.must(err)
	if ps := st.(statData).Origins; len(ps) == 0 || len(ps[0].Logos) == 0 || strings.Contains(ps[0].Text, "NRGEHEIM") {
		t.Errorf("Kennzahl: %+v", ps)
	}
	if _, err := loadListMaintenance(e.h, ctx, u.ID, WidgetInstance{}, can); err != nil {
		t.Error(err)
	}
	if _, err := loadMyCalendar(e.h, ctx, u.ID, WidgetInstance{}, can); err != nil {
		t.Error(err)
	}
	stops, err := e.h.plannedStops(ctx, []string{e.infraA}, time.Now(), time.Now().AddDate(0, 0, 5))
	e.must(err)
	if len(stops) != 1 || stops[0].Title != nrT+" · NRAUFGABE"+e.sfx {
		t.Errorf("Geplanter Stillstand: %+v", stops)
	}
	plan, err := projectTasksFor(ctx, e.pool, e.h.constructionSight(req), prj, "de")
	e.must(err)
	if len(plan) != 1 || plan[0].Nr != nrT || plan[0].Title != "NRAUFGABE"+e.sfx {
		t.Errorf("Zeitplan: %+v", plan)
	}
	has("Projektbaum", e.do(e.h.ProjectsPage, "GET", "/projects", u, nil, nil).Body.String(), nrP+" · ")
	names := ""
	for _, p := range e.h.buildCalendar(req, nil).ProjectRows {
		names += p.Name + "\n"
	}
	has("Kalender", names, nrP+" · NRPROJEKT"+e.sfx)

	// Leitstand-Daten
	// (angemeldet mit, als Gast ohne Vorgangsnummer – auch im Zeitstrahl und im Kalender)
	for _, c := range []struct {
		who  *users.User
		want string
	}{{u, nrA}, {nil, ""}} {
		rec, rq := httptest.NewRecorder(), httptest.NewRequest("GET", "/global/data", nil)
		rq.RemoteAddr = "10.10.20.5:4000"
		if c.who != nil {
			rq.AddCookie(&http.Cookie{Name: "pdh_token", Value: adminGateToken(e.h, c.who.ID, string(c.who.Role))})
		}
		e.h.GlobalDashboardData(rec, rq)
		var d GlobalDashboardData
		e.must(json.Unmarshal(rec.Body.Bytes(), &d))
		items, bars := 0, 0
		for _, it := range d.Items {
			if it.ID == tA {
				items++
				if it.Number != c.want || it.Title != "NRTICKET"+e.sfx {
					t.Errorf("Leitstand, Gast %v: %q %q", d.Guest, it.Number, it.Title)
				}
			}
			if d.Guest && it.Number != "" {
				t.Errorf("Gast sieht die Nummer %q", it.Number)
			}
		}
		for _, g := range d.GanttItems {
			if g.ID == tA {
				bars++
				if g.Number != c.want {
					t.Errorf("Zeitstrahl, Gast %v: %q", d.Guest, g.Number)
				}
			}
			if d.Guest && g.Number != "" {
				t.Errorf("Gast sieht die Nummer %q im Zeitstrahl", g.Number)
			}
		}
		if d.Guest != (c.who == nil) || items != 1 || bars != 1 {
			t.Errorf("Leitstand: Gast %v, %d Zeilen, %d Balken", d.Guest, items, bars)
		}
	}
	gq := httptest.NewRequest("GET", "/global/calendar?days=14", nil)
	gq.RemoteAddr = "10.10.20.5:4000"
	cal, err := json.Marshal(e.h.buildCalendar(gq, &leitstand{Types: []string{"ticket", "project"}}))
	e.must(err)
	has("Kalender als Gast", string(cal), "NRPROJEKT"+e.sfx, "NRTICKET"+e.sfx)
	for _, nr := range []string{nrA, nrP} {
		if strings.Contains(string(cal), nr) {
			t.Errorf("Kalender als Gast nennt %s", nr)
		}
	}

	// Prüfliste der Mails: Nummer nur mit Sicht auf den Vorgang
	nobody := e.person("vf_nr2", e.role("vf_nrn", nil))
	for _, c := range []struct {
		who  *users.User
		want string
	}{{u, nrA}, {nobody, ""}} {
		rows := []mailinRow{{RefType: "ticket", RefID: tA}, {RefType: "fault"}}
		e.h.mailinNumbers(httptest.NewRequest("GET", "/mailin", nil).WithContext(context.WithValue(t.Context(), "user", c.who)), rows)
		if rows[0].RefNr != c.want {
			t.Errorf("Prüfliste: %q, erwartet %q", rows[0].RefNr, c.want)
		}
	}
}
