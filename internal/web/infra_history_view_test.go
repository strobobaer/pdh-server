package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/users"
)

// Anlagen-Historie: Einträge zu Vorgängen einer Art ohne Ansichtsrecht erscheinen nicht – weder
// der Vorgang noch seine Maßnahmen, Kommentare und Teile, auch nicht angeheftet (wie im Reiter
// „Vorgänge“). Die Art kommt aus der Quelle (Vorgangsspalten, ref_type), nie aus Adresse oder Titel.

// histViewEnv: eine Anlage mit Störung, Ticket, Rüstzeit, Stillstand und Kommentaren an allen Arten.
func histViewEnv(t *testing.T) (e *histEnv, root, fault string) {
	t.Helper()
	e = newHistEnv(t)
	maker := e.user("Mia", "Macher")
	root = e.infra("Wurzel", "", "")
	fault = e.fault("HF-Stoerung", "x", root, maker)
	e.faultAction(fault, "HF-Massnahme", maker, time.Now())
	ticket := e.row("tickets", `INSERT INTO tickets (title, description, infrastructure_id, created_by) VALUES ('HT-Ticket', '', $1::uuid, $2::uuid) RETURNING id::text`, root, maker.ID)
	setup := e.id(`INSERT INTO setup_times (infrastructure_id, started_at, ended_at, reason_id, origin, status, max_minutes, grace_minutes, created_by)
		VALUES ($1::uuid, now() - interval '2 hours', now() - interval '1 hour', (SELECT id FROM setup_reasons ORDER BY sort LIMIT 1), 'manual', 'done', 120, 15, $2::uuid) RETURNING id::text`, root, maker.ID)
	down := e.id(`INSERT INTO downtimes (infrastructure_id, started_at, ended_at, origin, created_by)
		VALUES ($1::uuid, now() - interval '2 hours', now() - interval '1 hour', 'manual', $2::uuid) RETURNING id::text`, root, maker.ID)
	com := func(text, refType, refID string, pinned bool) {
		e.exec(`INSERT INTO infrastructure_comments (infrastructure_id, ref_type, ref_id, text, pinned, created_by)
			VALUES ($1::uuid, NULLIF($2,''), NULLIF($3,'')::uuid, $4, $5, $6::uuid)`, root, refType, refID, text, pinned, maker.ID)
	}
	com("HK-Fault", "fault", fault, false)
	com("HK-FaultPin", "fault", fault, true)
	com("HK-Setup", "setup", setup, false)
	com("HK-SetupPin", "setup", setup, true)
	com("HK-Down", "downtime", down, false)
	com("HK-DownPin", "downtime", down, true)
	com("HK-Clean", "clean", setup, false)
	com("HK-Unbekannt", "was-anderes", ticket, false)
	com("HK-LeereArt", "", ticket, false)
	com("HK-LeerePin", "", ticket, true)
	com("HK-Frei", "", "", false)
	com("HK-FreiPin", "", "", true)
	t.Cleanup(func() {
		c := context.Background()
		_, _ = e.pool.Exec(c, `DELETE FROM infrastructure_comments WHERE infrastructure_id = $1::uuid`, root)
		_, _ = e.pool.Exec(c, `DELETE FROM fault_actions WHERE fault_id = $1::uuid`, fault)
		_, _ = e.pool.Exec(c, `DELETE FROM setup_times WHERE id = $1::uuid`, setup)
		_, _ = e.pool.Exec(c, `DELETE FROM downtimes WHERE id = $1::uuid`, down)
	})
	return e, root, fault
}

func histHas(t *testing.T, body string, want bool, labels ...string) {
	t.Helper()
	for _, s := range labels {
		if strings.Contains(body, s) != want {
			t.Errorf("%s: sichtbar=%v, erwartet %v", s, !want, want)
		}
	}
}

func TestInfraHistoryNeedsViewRightOfKind(t *testing.T) {
	e, root, _ := histViewEnv(t)
	u := e.recordsViewer("Nora", "tickets.view")
	body := e.getInfra(u, root, "").Body.String()
	histHas(t, body, false, "HF-Stoerung", "HF-Massnahme", "HK-Fault", "HK-FaultPin", "HK-Setup", "HK-SetupPin", "HK-Down", "HK-DownPin", "HK-Clean")
	// Bezug mit unbekannter oder leerer Art ist verborgen (verschließend), freie Kommentare bleiben
	histHas(t, body, false, "HK-Unbekannt", "HK-LeereArt", "HK-LeerePin")
	histHas(t, body, true, "HT-Ticket", "HK-Frei", "HK-FreiPin")

	// Filter-Chips verborgener Arten fehlen (kein „0“)
	req := httptest.NewRequest("GET", "/infrastructure/"+root+"/history", nil)
	req = req.WithContext(context.WithValue(req.Context(), "user", u))
	res, err := e.h.loadInfraHistory(context.Background(), req, root, parseInfraHistoryFilter(req), 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range res.Modules {
		if m.Key == "fault" || m.Key == setupRef {
			t.Errorf("Chip %s trotz fehlendem Recht", m.Key)
		}
	}

	body = e.getInfra(e.recordsViewer("Willi", "faults.view"), root, "").Body.String()
	histHas(t, body, true, "HF-Stoerung", "HF-Massnahme", "HK-Fault", "HK-FaultPin", "HK-Frei")
	histHas(t, body, false, "HT-Ticket", "HK-Setup", "HK-Down", "HK-Unbekannt")
}

func TestInfraHistoryCommentsOfSetupAndDowntime(t *testing.T) {
	e, root, _ := histViewEnv(t)
	body := e.getInfra(e.recordsViewer("Sina", "setup.view"), root, "").Body.String()
	histHas(t, body, true, "HK-Setup", "HK-SetupPin", "HK-Clean")
	histHas(t, body, false, "HK-Down", "HK-DownPin", "HK-Fault")
	body = e.getInfra(e.recordsViewer("Dora", "downtime.view"), root, "").Body.String()
	histHas(t, body, true, "HK-Down", "HK-DownPin")
	histHas(t, body, false, "HK-Setup", "HK-SetupPin", "HK-Clean", "HK-Fault")
}

// Teile: Art und Kennung des Vorgangs kommen aus der Lagerbewegung, nicht aus dem Titel.
func TestInfraHistoryPartsFollowKind(t *testing.T) {
	e, root, fault := histViewEnv(t)
	maker := e.user("Pia", "Teile")
	part := e.id(`INSERT INTO spare_parts (part_number, name, created_by) VALUES ($1, 'HP-Teil', $2::uuid) RETURNING id::text`, "HP"+e.sfx, maker.ID)
	ticket := e.row("tickets", `INSERT INTO tickets (title, description, infrastructure_id, created_by) VALUES ('HT-Zwei', '', $1::uuid, $2::uuid) RETURNING id::text`, root, maker.ID)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM stock_movements WHERE part_id = $1::uuid`, part)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM spare_parts WHERE id = $1::uuid`, part)
	})
	// Der Titel der Störung sieht wie ein Ticket aus – die Art zählt aus der Spalte
	e.exec(`UPDATE faults SET title = 'Ticket: HF-Stoerung' WHERE id = $1::uuid`, fault)
	e.exec(`INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, created_by, fault_id) VALUES ($1::uuid, 'out', 1, 5, 4, $2::uuid, $3::uuid)`, part, maker.ID, fault)

	noFault := e.recordsViewer("Tom", "tickets.view")
	body := e.getInfra(noFault, root, "").Body.String()
	histHas(t, body, false, "HP-Teil")
	if strings.Contains(body, "HP"+e.sfx) || !strings.Contains(body, "Keine Ersatzteile über") {
		t.Errorf("Ersatzteil-Auswertung ohne Recht: %s", body)
	}
	withFault := e.recordsViewer("Fia", "faults.view")
	body = e.getInfra(withFault, root, "").Body.String()
	histHas(t, body, true, "HP-Teil")
	if strings.Contains(body, "Keine Ersatzteile über") {
		t.Errorf("Ersatzteil-Auswertung fehlt trotz Recht")
	}
	before := strings.Count(e.getInfra(withFault, root, "filtered=1&children=1&module=part").Body.String(), "HP-Teil")
	// Bewegung an Störung UND Ticket: verborgen, wenn eine der Arten fehlt
	e.exec(`INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, created_by, fault_id, ticket_id) VALUES ($1::uuid, 'out', 2, 4, 2, $2::uuid, $3::uuid, $4::uuid)`, part, maker.ID, fault, ticket)
	body = e.getInfra(withFault, root, "filtered=1&children=1&module=part").Body.String()
	if n := strings.Count(body, "HP-Teil"); n != before || before == 0 {
		t.Errorf("nur die reine Störungsbuchung erwartet, gefunden: %d", n)
	}
}

// Ein Ansichtsrecht nur in Abteilung A: Störungen aus A erscheinen, aus B nicht.
// Der Test sichert die Abteilungsgrenze der ROLLE (sie ist hier ebenfalls auf A
// begrenzt). Die Abteilungsebene eines einzelnen Ansichtsrechts gilt für Vorgänge
// bisher nirgends (Bestand, eigenes Paket „Ansichtsrechte mit Abteilungsebene“).
func TestInfraHistoryViewRightOnlyInDepartment(t *testing.T) {
	e := newHistEnv(t)
	maker := e.user("Mia", "Macher")
	a, b := e.dept("A"), e.dept("B")
	root := e.infra("Wurzel", "", "")
	inA := e.infra("Halle A", root, a)
	inB := e.infra("Halle B", root, b)
	e.fault("HD-Fault-A", "", inA, maker)
	e.fault("HD-Fault-B", "", inB, maker)
	role := "deptview" + e.sfx
	e.exec(`INSERT INTO roles (key, label, department_id) VALUES ($1, 'Nur A', $2::uuid)`, role, a)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, role) })
	u := e.user("Dirk", "Dept")
	u.Role = users.Role(role)
	e.grant(u, "infrastructure.view", "")
	e.grant(u, "faults.view", a)
	body := e.getInfra(u, root, "").Body.String()
	histHas(t, body, true, "HD-Fault-A")
	histHas(t, body, false, "HD-Fault-B")
}

// ── 0.82.114: Bezug eines Kommentars, Filter-Haken und Projekte-Zähler nach derselben Regel ──

// histReq: Anfrage der Person an die Anlagenseite.
func histReq(u *users.User, infra string) *http.Request {
	req := httptest.NewRequest("GET", "/infrastructure/"+infra, nil)
	return req.WithContext(context.WithValue(req.Context(), "user", u))
}

// histRefLabels: Einträge im Auswahlfeld „Bezug zu einem Vorgang“ der Anlage.
func histRefLabels(e *histEnv, u *users.User, infra string) string {
	var s []string
	for _, o := range e.h.infraCommentRefOptions(histReq(u, infra), infra) {
		s = append(s, o.Label)
	}
	return strings.Join(s, "|")
}

// histPageModules: Filter-Haken der Anlagen-Historie auf der Anlagenseite (Schlüssel).
func histPageModules(e *histEnv, u *users.User, infra string) map[string]bool {
	out := map[string]bool{}
	for _, m := range e.h.infraHistoryPageModules(histReq(u, infra), infra) {
		out[m.Key] = true
	}
	return out
}

// histDetailPage: die Anlagenseite mit den Daten, die InfraDetail für Kommentar und Filter setzt.
func histDetailPage(e *histEnv, u *users.User, infra string) string {
	e.t.Helper()
	req := histReq(u, infra)
	return renderPage(e.t, e.h.tmpl, "infra_detail", InfraDetailData{
		Node:           InfraNodeView{ID: infra, Name: "Anlage"},
		HistoryModules: e.h.infraHistoryPageModules(req, infra),
		CommentRefs:    e.h.infraCommentRefOptions(req, infra),
	})
}

// histPostComment: Kommentar mit Bezug speichern; liefert die Antwort und ob er angelegt wurde.
func histPostComment(e *histEnv, u *users.User, infra, ref string) (string, bool) {
	e.t.Helper()
	e.n++
	text := "HK-Neu-" + e.sfx + "-" + strconv.Itoa(e.n)
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM infrastructure_comments WHERE text = $1`, text)
	})
	r := chi.NewRouter()
	r.Post("/infrastructure/{id}/comments", e.h.InfraCommentAddWeb)
	form := url.Values{"text": {text}, "ref": {ref}}
	req := httptest.NewRequest("POST", "/infrastructure/"+infra+"/comments", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = req.WithContext(context.WithValue(req.Context(), "user", u))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	var n int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM infrastructure_comments WHERE text = $1`, text).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return w.Body.String(), n == 1
}

func TestInfraCommentRefsNeedViewRight(t *testing.T) {
	e, root, fault := histViewEnv(t)
	maker := e.user("Wim", "Wart")
	e.row("tasks", `INSERT INTO tasks (title, status, infrastructure_id, created_by) VALUES ('HA-Aufgabe', 'open', $1::uuid, $2::uuid) RETURNING id::text`, root, maker.ID)
	e.row("maintenance_tasks", `INSERT INTO maintenance_tasks (title, type, infrastructure_id, priority, status, due_date, created_by)
		VALUES ('HW-Wartung', 'inspection', $1::uuid, 'medium', 'open', CURRENT_DATE + 7, $2::uuid) RETURNING id::text`, root, maker.ID)

	ticketU := e.recordsViewer("Nora", "tickets.view")
	got := histRefLabels(e, ticketU, root)
	histHas(t, got, true, "HT-Ticket")
	histHas(t, got, false, "HF-Stoerung", "HA-Aufgabe", "HW-Wartung")
	page := histDetailPage(e, ticketU, root)
	histHas(t, page, true, "Ticket: HT-Ticket")
	histHas(t, page, false, "HF-Stoerung", "HA-Aufgabe", "HW-Wartung")

	faultU := e.recordsViewer("Willi", "faults.view")
	got = histRefLabels(e, faultU, root)
	histHas(t, got, true, "HF-Stoerung")
	histHas(t, got, false, "HT-Ticket", "HA-Aufgabe", "HW-Wartung")

	// Speichern: Bezug auf die Störung ohne faults.view wird abgelehnt, mit Recht gespeichert.
	body, saved := histPostComment(e, ticketU, root, "fault:"+fault)
	if saved || !strings.Contains(body, "nicht ansehen") {
		t.Errorf("Bezug ohne Recht: gespeichert=%v, Antwort %q", saved, body)
	}
	if body, saved = histPostComment(e, faultU, root, "fault:"+fault); !saved {
		t.Errorf("Bezug mit Recht nicht gespeichert: %q", body)
	}
}

// Abteilungsgrenze wie in der Historie: Vorgang aus Abteilung B fehlt für die auf A begrenzte Rolle.
func TestInfraCommentRefsDepartment(t *testing.T) {
	e := newHistEnv(t)
	maker := e.user("Mia", "Macher")
	a, b := e.dept("A"), e.dept("B")
	root := e.infra("Wurzel", "", "")
	inA := e.infra("Halle A", root, a)
	inB := e.infra("Halle B", root, b)
	e.fault("HD-Fault-A", "", inA, maker)
	faultB := e.fault("HD-Fault-B", "", inB, maker)
	role := "deptref" + e.sfx
	e.exec(`INSERT INTO roles (key, label, department_id) VALUES ($1, 'Nur A', $2::uuid)`, role, a)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, role) })
	u := e.user("Dirk", "Dept")
	u.Role = users.Role(role)
	e.grant(u, "infrastructure.view", "")
	e.grant(u, "faults.view", a)
	histHas(t, histRefLabels(e, u, inA), true, "HD-Fault-A")
	histHas(t, histRefLabels(e, u, inB), false, "HD-Fault-B")
	histHas(t, histDetailPage(e, u, inB), false, "HD-Fault-B")
	if body, saved := histPostComment(e, u, inB, "fault:"+faultB); saved {
		t.Errorf("Bezug auf Vorgang der Abteilung B gespeichert: %q", body)
	}
}

// Die 100er-Grenze zählt nur, was die Person sehen darf.
func TestInfraCommentRefsLimitSkipsHidden(t *testing.T) {
	e := newHistEnv(t)
	maker := e.user("Lea", "Limit")
	root := e.infra("Grenze", "", "")
	e.row("tickets", `INSERT INTO tickets (title, description, infrastructure_id, created_by, created_at) VALUES ('HL-Ticket-alt', '', $1::uuid, $2::uuid, now() - interval '1 day') RETURNING id::text`, root, maker.ID)
	t.Cleanup(func() {
		c := context.Background()
		_, _ = e.pool.Exec(c, `DELETE FROM record_history WHERE ref_id IN (SELECT id FROM faults WHERE infrastructure_id = $1::uuid)`, root)
		_, _ = e.pool.Exec(c, `DELETE FROM faults WHERE infrastructure_id = $1::uuid`, root)
	})
	e.exec(`INSERT INTO faults (title, description, infrastructure_id, created_by) SELECT 'HL-F' || i, '', $1::uuid, $2::uuid FROM generate_series(1, 101) i`, root, maker.ID)
	got := histRefLabels(e, e.recordsViewer("Toni", "tickets.view"), root)
	histHas(t, got, true, "HL-Ticket-alt")
	histHas(t, got, false, "HL-F1")
}

func TestInfraHistoryFilterBoxesNeedViewRight(t *testing.T) {
	e, root, _ := histViewEnv(t)
	ticketU := e.recordsViewer("Nora", "tickets.view")
	mods := histPageModules(e, ticketU, root)
	for _, k := range []string{"ticket", "action", "part", "comment"} {
		if !mods[k] {
			t.Errorf("Haken %s fehlt trotz Recht", k)
		}
	}
	for _, k := range []string{"fault", "task", "maintenance", setupRef, "project"} {
		if mods[k] {
			t.Errorf("Haken %s ohne Ansichtsrecht", k)
		}
	}
	page := histDetailPage(e, ticketU, root)
	if !strings.Contains(page, `name="module" value="ticket"`) {
		t.Error("Haken Tickets fehlt auf der Seite")
	}
	for _, k := range []string{"fault", "task", "maintenance", setupRef, "project"} {
		if strings.Contains(page, `name="module" value="`+k+`"`) {
			t.Errorf("Haken %s auf der Seite ohne Ansichtsrecht", k)
		}
	}
	// Ohne jede Art: Maßnahmen und Teile entfallen, freie Kommentare bleiben.
	none := histPageModules(e, e.infraSight("Olaf", "Ohne"), root)
	if none["action"] || none["part"] || !none["comment"] || len(none) != 1 {
		t.Errorf("ohne Arten: %v", none)
	}
	// Von Hand gesetzter Filter auf eine verborgene Art zeigt nichts.
	body := e.getInfra(ticketU, root, "filtered=1&children=1&module=fault").Body.String()
	histHas(t, body, false, "HF-Stoerung", "HF-Massnahme", "HK-Fault")
	req := httptest.NewRequest("GET", "/infrastructure/"+root+"/history?filtered=1&children=1&module=fault", nil)
	req = req.WithContext(context.WithValue(req.Context(), "user", ticketU))
	res, err := e.h.loadInfraHistory(context.Background(), req, root, parseInfraHistoryFilter(req), 50)
	if err != nil {
		t.Fatal(err)
	}
	if res.Total != 0 || len(res.Entries) != 0 {
		t.Errorf("module=fault ohne Recht: %d Einträge, Zähler %d", len(res.Entries), res.Total)
	}
	// Wer alles sehen darf, bekommt alle Haken.
	admin := e.infraViewer("Ada", "Alle")
	e.grant(admin, permProjectsView, "")
	if got := histPageModules(e, admin, root); len(got) != len(infraHistoryModules) {
		t.Errorf("alle Rechte: %d von %d Haken", len(got), len(infraHistoryModules))
	}
}

// Projekte: Haken und Zähler nur mit projects.view oder einem sichtbaren Projekt an der Anlage.
func TestInfraHistoryProjectChipNeedsSight(t *testing.T) {
	e := newHistEnv(t)
	maker := e.user("Mia", "Macher")
	root := e.infra("Projektanlage", "", "")
	pid := e.row("projects", `INSERT INTO projects (name, infrastructure_id, created_by) VALUES ('HP-Projekt', $1::uuid, $2::uuid) RETURNING id::text`, root, maker.ID)
	chip := func(u *users.User) (shown bool, n int) {
		req := histReq(u, root)
		res, err := e.h.loadInfraHistory(context.Background(), req, root, parseInfraHistoryFilter(req), 50)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range res.Modules {
			if m.Key == "project" {
				return true, m.Count
			}
		}
		return false, 0
	}
	stranger := e.recordsViewer("Otto", "tickets.view")
	if shown, _ := chip(stranger); shown || histPageModules(e, stranger, root)["project"] {
		t.Error("Projekte ohne Recht und ohne Beteiligung sichtbar")
	}
	viewer := e.recordsViewer("Paul", "tickets.view", permProjectsView)
	if shown, n := chip(viewer); !shown || n != 1 || !histPageModules(e, viewer, root)["project"] {
		t.Errorf("mit projects.view: gezeigt=%v Zähler=%d", shown, n)
	}
	involved := e.recordsViewer("Ines", "tickets.view")
	e.exec(`UPDATE projects SET responsible_to = $2::uuid WHERE id = $1::uuid`, pid, involved.ID)
	if shown, n := chip(involved); !shown || n != 1 || !histPageModules(e, involved, root)["project"] {
		t.Errorf("beteiligt: gezeigt=%v Zähler=%d", shown, n)
	}
}

// CSV-Export: gleiche Regel wie die Liste.
func TestInfraHistoryCSVNeedsViewRight(t *testing.T) {
	e, root, _ := histViewEnv(t)
	e.h.infra = infrastructure.NewService(infrastructure.NewRepository(e.pool))
	get := func(u *users.User) string {
		r := chi.NewRouter()
		r.Get("/infrastructure/{id}/history.csv", e.h.InfraHistoryCSV)
		req := httptest.NewRequest("GET", "/infrastructure/"+root+"/history.csv", nil)
		req = req.WithContext(context.WithValue(req.Context(), "user", u))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("CSV: %d %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	body := get(e.recordsViewer("Cora", "tickets.view"))
	histHas(t, body, false, "HF-Stoerung", "HF-Massnahme", "HK-Fault", "HK-Setup", "HK-Down", "HK-Unbekannt")
	histHas(t, body, true, "HT-Ticket", "HK-Frei")
	body = get(e.recordsViewer("Cleo", "faults.view", "setup.view", "downtime.view"))
	histHas(t, body, true, "HF-Stoerung", "HK-Fault", "HK-Setup", "HK-Down")
}
