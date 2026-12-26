//go:build integration

// Übersicht aller Anlagen und Statistik Trockenkammern (0.82.438, Migration 494).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'PlantOverview|ChamberStats' ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/users"
)

type poEnv struct {
	*histEnv
	own, foreign string
	by           *users.User
}

func newPOEnv(t *testing.T) *poEnv {
	e := &poEnv{histEnv: newHistEnv(t)}
	e.h.infra = infrastructure.NewService(infrastructure.NewRepository(e.pool))
	e.own, e.foreign = e.dept("POown"), e.dept("POfremd")
	e.by = e.user("Po", "Melder")
	return e
}

// node: Knoten des Typs typ; dept "" = ohne eigene Abteilung.
func (e *poEnv) node(name, typ, parent, dept string) string {
	id := e.infra(name, parent, dept)
	e.exec(`UPDATE infrastructure SET type = $2::infra_type WHERE id = $1::uuid`, id, typ)
	return id
}

func (e *poEnv) ticket(infra, status, priority, title string) string {
	return e.row("tickets", `INSERT INTO tickets (title, description, infrastructure_id, status, priority, created_by)
		VALUES ($1, '', $2::uuid, $3::ticket_status, $4::ticket_priority, $5::uuid) RETURNING id::text`, title, infra, status, priority, e.by.ID)
}

// nok: Ticket eines Bauteils; done = vor so vielen Stunden gemeldet, nach hours behoben (hours 0 = offen).
func (e *poEnv) nok(chamber string, pos, ago, hours int, outcome, cause string) string {
	status := "open"
	if hours > 0 {
		status = "resolved"
	}
	id := e.ticket(chamber, status, "medium", "Motor nOK")
	e.exec(`UPDATE tickets SET created_at = NOW() - make_interval(hours => $2),
		resolved_at = CASE WHEN $3 > 0 THEN NOW() - make_interval(hours => $2 - $3) END WHERE id = $1::uuid`, id, ago, hours)
	e.exec(`INSERT INTO infra_nok_tickets (ticket_id, infrastructure_id, kind, position, created_at, done_at, outcome, cause)
		SELECT id, $2::uuid, 'motor', $3, created_at, resolved_at, $4, $5 FROM tickets WHERE id = $1::uuid`, id, chamber, pos, outcome, cause)
	return id
}

func (e *poEnv) req(u *users.User, path string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, path, nil)
	return r.WithContext(context.WithValue(r.Context(), "user", u))
}

func (e *poEnv) overview(u *users.User) plantOverview {
	e.t.Helper()
	o, err := e.h.plantOverviewFor(e.req(u, "/"))
	if err != nil {
		e.t.Fatal(err)
	}
	return o
}

func poStates(o plantOverview) map[string]string {
	out := map[string]string{}
	for _, u := range o.Units {
		out[u.ID] = u.state()
	}
	return out
}

func TestPlantOverviewSight(t *testing.T) {
	e := newPOEnv(t)
	hall := e.node("PO-Halle ", "building", "", e.own)
	line := e.node("PO-Linie ", "line", hall, "")
	press := e.node("PO-Presse ", "plant", line, "")
	motor := e.node("PO-Motor ", "device", press, "")
	calm := e.node("PO-Ruhig ", "plant", line, "")
	kiln := e.node("PO-Kammer ", "drying_chamber", press, "")
	alien := e.node("PO-Fremd ", "plant", "", e.foreign)
	bau := e.node("PO-Bau ", "plant", "", e.own)
	proj := e.row("projects", `INSERT INTO projects (name, status, created_by) VALUES ($1, 'active', $2::uuid) RETURNING id::text`, "POBau "+e.sfx, e.by.ID)
	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, proj, bau)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, bau)
	})
	e.ticket(motor, "open", "critical", "kritisch am Motor")
	e.ticket(hall, "open", "medium", "Dach")
	e.ticket(alien, "open", "critical", "fremd")
	e.ticket(bau, "open", "critical", "Baustelle")
	e.exec(`INSERT INTO infra_components (infrastructure_id, kind, position, nok) VALUES ($1::uuid, 'motor', 1, true)`, kiln)

	full := e.user("Po", "Voll")
	e.grant(full, "infrastructure.view", e.own)
	e.grant(full, "tickets.view", "")
	e.grant(full, "bereich.anlagen", "")
	o := e.overview(full)
	got := poStates(o)
	want := map[string]string{press: "red", calm: "green", kiln: "red", hall: "amber"}
	for id, state := range want {
		if got[id] != state {
			t.Errorf("Anlage %s: %q statt %q", id, got[id], state)
		}
	}
	for name, id := range map[string]string{"Linie ohne eigenen Befund": line, "Unteranlage": motor, "fremde Abteilung": alien, "im Bau": bau} {
		if s, ok := got[id]; ok {
			t.Errorf("%s zählt mit (%s)", name, s)
		}
	}
	if ids, ok := o.idsIn("rot"); !ok || !ids[press] || !ids[kiln] || ids[calm] {
		t.Errorf("Filter rot: %v %v", ok, ids)
	}
	if _, ok := o.idsIn("unsinn"); ok {
		t.Error("unbekannter Filter angenommen")
	}
	if o.Total != o.Red+o.Amber+o.Green || o.Total != len(o.Units) {
		t.Errorf("Summen: %+v", o)
	}

	// ohne Recht auf Tickets färben sie nicht; das Bauteil (Anlagendaten) schon
	plain := e.user("Po", "OhneTickets")
	e.grant(plain, "infrastructure.view", e.own)
	got = poStates(e.overview(plain))
	if got[press] != "green" || got[kiln] != "red" {
		t.Errorf("ohne Ticketrecht: Presse %q, Kammer %q", got[press], got[kiln])
	}
	// Ticketrecht nur in fremder Abteilung: die eigenen Tickets zählen nicht
	other := e.user("Po", "FremdeTickets")
	e.grant(other, "infrastructure.view", e.own)
	e.grant(other, "tickets.view", e.foreign)
	if got = poStates(e.overview(other)); got[press] != "green" {
		t.Errorf("Ticketrecht nur fremd: Presse %q", got[press])
	}
	// globales Recht: auch die fremde Abteilung, der Bau bleibt gesperrt
	global := e.user("Po", "Global")
	e.grant(global, "infrastructure.view", "")
	e.grant(global, "tickets.view", "")
	got = poStates(e.overview(global))
	if got[alien] != "red" || got[bau] != "" {
		t.Errorf("global: fremd %q, Bau %q", got[alien], got[bau])
	}
	admin := e.user("Po", "Admin")
	e.exec(`UPDATE users SET role = 'admin' WHERE id = $1::uuid`, admin.ID)
	admin.Role = users.RoleAdmin
	got = poStates(e.overview(admin))
	if got[press] != "red" || got[alien] != "red" {
		t.Errorf("Administrator: %q %q", got[press], got[alien])
	}
	none := e.user("Po", "Ohne")
	if o := e.overview(none); o.Total != 0 {
		t.Errorf("ohne Recht: %+v", o)
	}
	for _, typ := range []string{"stat_plant_state", "list_plant_hot", "list_chamber_failures"} {
		d, ok := widgetDef(typ)
		if !ok {
			t.Fatalf("%s fehlt", typ)
		}
		for _, u := range []*users.User{full, admin, none} {
			ctx := context.WithValue(e.ctx, "user", u)
			if _, err := d.load(e.h, ctx, u.ID, WidgetInstance{Type: typ}, e.h.canFn(e.req(u, "/"))); err != nil {
				t.Errorf("%s (%s): %v", typ, u.LastName, err)
			}
		}
	}

	// Seite, gefilterte Liste und CSV zeigen dieselben Anlagen
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, full.ID)
	wd, _ := os.Getwd()
	if err := os.Chdir("../.."); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
	router := chi.NewRouter()
	router.Get("/infrastructure", e.h.Infrastructure)
	router.Get("/uebersicht/{area}", e.h.AreaOverviewPage)
	get := func(path string) string {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, e.req(full, path))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	page := get("/uebersicht/anlagen")
	for _, want := range []string{"Anlagen nach Zustand", "Auffälligste Anlagen", "PO-Presse", `href="/uebersicht/anlagen"`} {
		if !strings.Contains(page, want) {
			t.Errorf("Übersicht: %q fehlt", want)
		}
	}
	list := get("/infrastructure?zustand=rot&export=csv")
	if !strings.Contains(list, "PO-Presse") || !strings.Contains(list, "PO-Kammer") || strings.Contains(list, "PO-Ruhig") || strings.Contains(list, "PO-Fremd") {
		t.Errorf("CSV rot: %s", list)
	}
	if html := get("/infrastructure?zustand=rot"); !strings.Contains(html, "Anlagen auf Rot") {
		t.Error("Filterhinweis fehlt")
	}
}

func TestChamberStats(t *testing.T) {
	e := newPOEnv(t)
	kiln := e.node("CS-Kammer ", "drying_chamber", "", e.own)
	sub := e.node("CS-Antrieb ", "device", kiln, "")
	alien := e.node("CS-Fremd ", "drying_chamber", "", e.foreign)
	e.nok(kiln, 1, 100, 10, "replaced", "=Lager heiß")
	e.nok(kiln, 1, 50, 30, "repaired", "")
	e.nok(kiln, 2, 20, 0, "", "")
	e.nok(kiln, 3, 30, 1, "discarded", "")
	e.nok(alien, 1, 40, 2, "repaired", "")
	e.row("faults", `INSERT INTO faults (title, description, infrastructure_id, created_by) VALUES ('CS-Störung', '', $1::uuid, $2::uuid) RETURNING id::text`, sub, e.by.ID)
	e.ticket(sub, "open", "medium", "=1+1")
	e.exec(`INSERT INTO infra_components (infrastructure_id, kind, position, last_change) VALUES ($1::uuid, 'motor', 1, CURRENT_DATE)`, kiln)

	u := e.user("Cs", "Voll")
	e.grant(u, "infrastructure.view", e.own)
	e.grant(u, "infrastructure.statistics", e.own)
	e.grant(u, "tickets.view", "")
	e.grant(u, "faults.view", "")
	load := func(u *users.User) (chamberData, chamberReport) {
		t.Helper()
		now := time.Now()
		p := chamberPeriodOf(nil, now)
		d, err := e.h.chamberLoad(e.req(u, "/"), p)
		if err != nil {
			t.Fatal(err)
		}
		return d, chamberEvaluate(d, p, now, "de")
	}
	data, rep := load(u)
	if len(data.Chambers) != 1 || data.Chambers[0].ID != kiln {
		t.Fatalf("Kammern: %+v", data.Chambers)
	}
	if rep.Failures != 3 || rep.Running != 1 || rep.Faults != 1 || rep.Tickets != 4 || rep.Discarded != 1 {
		t.Errorf("Zahlen: Ausfälle %d, laufend %d, Störungen %d, Tickets %d, verworfen %d", rep.Failures, rep.Running, rep.Faults, rep.Tickets, rep.Discarded)
	}
	if len(rep.Repeat) != 1 || rep.Repeat[0].N != 2 || len(rep.Motors) != 2 {
		t.Errorf("wiederkehrend %+v, Motoren %+v", rep.Repeat, rep.Motors)
	}
	if rep.Repaired != 1 || rep.Replaced != 1 || rep.NoCause != 2 {
		t.Errorf("repariert %d, getauscht %d, ohne Ursache %d", rep.Repaired, rep.Replaced, rep.NoCause)
	}
	if d := rep.Durations[0]; d.Done != 2 || d.Running != 1 || d.Mean != "20,0 h" || d.Median != "20,0 h" {
		t.Errorf("Dauer: %+v", d)
	}
	if len(data.Changes) != 1 || len(rep.Months) != 12 {
		t.Errorf("Wechsel %d, Monate %d", len(data.Changes), len(rep.Months))
	}
	head, rows := chamberExportRows(data, "de")
	kinds := map[string]int{}
	for _, row := range rows {
		kinds[row[1]]++
	}
	if len(head) != 10 || kinds["Bauteil-Ausfall"] != 4 || kinds["Ticket"] != 1 || kinds["Störung"] != 1 {
		t.Errorf("Export: %v", kinds)
	}

	noTickets := e.user("Cs", "OhneTickets")
	e.grant(noTickets, "infrastructure.view", e.own)
	e.grant(noTickets, "infrastructure.statistics", e.own)
	if d, r := load(noTickets); r.Failures != 0 || r.Tickets != 0 || r.Faults != 0 || d.Tickets {
		t.Errorf("ohne Ticketrecht: %+v", r)
	}
	foreignStat := e.user("Cs", "StatFremd")
	e.grant(foreignStat, "infrastructure.view", e.own)
	e.grant(foreignStat, "infrastructure.statistics", e.foreign)
	if d, _ := load(foreignStat); len(d.Chambers) != 0 {
		t.Errorf("Statistikrecht fremd: %+v", d.Chambers)
	}
	admin := e.user("Cs", "Admin")
	e.exec(`UPDATE users SET role = 'admin' WHERE id = $1::uuid`, admin.ID)
	admin.Role = users.RoleAdmin
	if d, _ := load(admin); len(d.Chambers) < 2 {
		t.Errorf("Administrator sieht %d Kammern", len(d.Chambers))
	}

	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, u.ID)
	wd, _ := os.Getwd()
	if err := os.Chdir("../.."); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
	serve := func(who *users.User, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		e.h.ChamberStatsWeb(w, e.req(who, path))
		return w
	}
	page := serve(u, "/trockenkammern")
	for _, want := range []string{"Vergleich der Kammern", "Immer wieder ausgefallen", "CS-Kammer", "datei=csv"} {
		if page.Code != 200 || !strings.Contains(page.Body.String(), want) {
			t.Errorf("Seite (%d): %q fehlt", page.Code, want)
		}
	}
	if strings.Contains(page.Body.String(), "CS-Fremd") {
		t.Error("fremde Kammer auf der Seite")
	}
	csv := serve(u, "/trockenkammern?datei=csv").Body.String()
	if !strings.Contains(csv, "'=1+1") || !strings.Contains(csv, "'=Lager") {
		t.Errorf("CSV ohne Formelschutz: %s", csv)
	}
	if w := serve(u, "/trockenkammern?datei=excel"); w.Code != 200 || w.Body.Len() < 1000 {
		t.Errorf("Excel: %d", w.Code)
	}
	viewer := e.user("Cs", "NurAnsehen")
	e.grant(viewer, "infrastructure.view", "")
	if w := serve(viewer, "/trockenkammern"); w.Code != http.StatusForbidden {
		t.Errorf("ohne Statistikrecht: %d", w.Code)
	}
}

// Migration 494: wer Anlagen und Auswertungen sieht, bekommt das neue Recht – sonst niemand.
func TestChamberStatsMigration(t *testing.T) {
	e := newHistEnv(t)
	sql, err := os.ReadFile("../../migrations/494_chamber_statistics_right.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	dept := e.dept("Mig")
	role := func(key string, perms ...string) string {
		id := e.row("roles", `INSERT INTO roles (key, label) VALUES ($1, $1) RETURNING id::text`, key+e.sfx)
		for _, p := range perms {
			name, d, _ := strings.Cut(p, "@")
			if d != "" {
				d = dept
			}
			e.exec(`INSERT INTO role_permissions (role_id, permission_id, department_id)
				SELECT $1::uuid, id, NULLIF($3,'')::uuid FROM permissions WHERE key = $2`, id, name, d)
		}
		return id
	}
	both := role("cs-both", "infrastructure.view@d", "statistics.view")
	viewOnly := role("cs-view", "infrastructure.view")
	statOnly := role("cs-stat", "statistics.view")
	for range 2 { // wiederholbar
		e.exec(string(sql))
	}
	count := func(role string, withDept bool) string {
		return e.id(`SELECT COUNT(*)::text FROM role_permissions rp JOIN permissions p ON p.id = rp.permission_id
			WHERE rp.role_id = $1::uuid AND p.key = 'infrastructure.statistics' AND (rp.department_id IS NOT NULL) = $2`, role, withDept)
	}
	if count(both, true) != "1" || count(both, false) != "0" {
		t.Errorf("Rolle mit beiden: %s/%s", count(both, true), count(both, false))
	}
	if count(viewOnly, false) != "0" || count(statOnly, false) != "0" {
		t.Error("Rolle mit nur einem Recht bekam das neue")
	}
}
