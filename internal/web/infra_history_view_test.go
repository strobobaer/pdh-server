package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"pdh/pkg/testdb"
	"regexp"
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
		_ = testdb.PurgeStock(context.Background(), e.pool, testdb.Scope{Parts: []string{part}})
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
	for _, o := range e.h.infraCommentRefOptions(histReq(u, infra), infra, e.h.infraHistorySightOf(histReq(u, infra), infra)) {
		s = append(s, o.Label)
	}
	return strings.Join(s, "|")
}

// histPageModules: Filter-Haken der Anlagen-Historie auf der Anlagenseite (Schlüssel).
func histPageModules(e *histEnv, u *users.User, infra string) map[string]bool {
	out := map[string]bool{}
	for _, m := range e.h.infraHistoryPageModules(histReq(u, infra), infra, e.h.infraHistorySightOf(histReq(u, infra), infra)) {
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
		HistoryModules: e.h.infraHistoryPageModules(req, infra, e.h.infraHistorySightOf(req, infra)),
		CommentRefs:    e.h.infraCommentRefOptions(req, infra, e.h.infraHistorySightOf(req, infra)),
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
	if !regexp.MustCompile(`Ticket: TK-\d+ · HT-Ticket`).MatchString(page) {
		t.Error("Bezugsauswahl ohne „Ticket: Nummer · Titel“")
	}
	histHas(t, page, false, "HF-Stoerung", "HA-Aufgabe", "HW-Wartung")

	faultU := e.recordsViewer("Willi", "faults.view")
	got = histRefLabels(e, faultU, root)
	histHas(t, got, true, "HF-Stoerung")
	histHas(t, got, false, "HT-Ticket", "HA-Aufgabe", "HW-Wartung")

	// Speichern: Bezug auf die Störung ohne faults.view wird abgelehnt, mit Recht gespeichert –
	// canViewRec und die Regel der Historie sagen dasselbe.
	if e.h.canViewRec(histReq(ticketU, root), "fault", fault) {
		t.Fatal("ohne faults.view sieht die Person die Störung nicht")
	}
	body, saved := histPostComment(e, ticketU, root, "fault:"+fault)
	if saved || !strings.Contains(body, msgInfraRefRejected) {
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
	faultA := e.fault("HD-Fault-A", "", inA, maker)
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
	body, saved := histPostComment(e, u, inB, "fault:"+faultB)
	if saved || !strings.Contains(body, msgInfraRefRejected) {
		t.Errorf("Bezug auf Vorgang der Abteilung B: gespeichert=%v, Antwort %q", saved, body)
	}
	// Gegenprobe: der Vorgang aus A wird gespeichert, mit der Meldung „Kommentar gespeichert“.
	if body, saved = histPostComment(e, u, inA, "fault:"+faultA); !saved || !strings.Contains(body, "Kommentar gespeichert") {
		t.Errorf("Bezug auf Vorgang der Abteilung A: gespeichert=%v, Antwort %q", saved, body)
	}
}

// Beteiligt ohne Ansichtsrecht der Art: die Historie zeigt den eigenen Vorgang (view_scope.go), also
// ist er auch als Bezug wählbar; ein fremder Vorgang derselben Art bleibt abgelehnt.
func TestInfraCommentRefInvolvedWithoutKindRight(t *testing.T) {
	e, root, fault := histViewEnv(t)
	u := e.recordsViewer("Bea", "tickets.view")
	e.exec(`UPDATE faults SET responsible_to = $2::uuid WHERE id = $1::uuid`, fault, u.ID)
	if !e.h.canViewRec(histReq(u, root), "fault", fault) {
		t.Fatal("Voraussetzung: beteiligt darf die Störung ansehen (canViewRec)")
	}
	body, saved := histPostComment(e, u, root, "fault:"+fault)
	if !saved {
		t.Errorf("beteiligt ohne faults.view: eigener Bezug abgelehnt: %q", body)
	}
	other := e.recordsViewer("Carl", "tickets.view")
	if body, saved = histPostComment(e, other, root, "fault:"+fault); saved || !strings.Contains(body, msgInfraRefRejected) {
		t.Errorf("unbeteiligt ohne faults.view: gespeichert=%v, Antwort %q", saved, body)
	}
	var ticket string
	if err := e.pool.QueryRow(e.ctx, `SELECT id::text FROM tickets WHERE infrastructure_id = $1::uuid AND title = 'HT-Ticket'`, root).Scan(&ticket); err != nil {
		t.Fatal(err)
	}
	if body, saved = histPostComment(e, u, root, "ticket:"+ticket); !saved {
		t.Errorf("sichtbares Ticket nicht gespeichert: %q", body)
	}
}

// Jeder gültig geschriebene, aber abgelehnte Bezug bekommt dieselbe Antwort (Status und Text):
// fremde Abteilung, unbekannte Kennung, an einer anderen Anlage. Groß geschriebene Kennungen
// werden vorher vereinheitlicht und wie klein geschriebene behandelt.
func TestInfraCommentRefRejectionUniform(t *testing.T) {
	e := newHistEnv(t)
	maker := e.user("Mia", "Macher")
	a, b := e.dept("A"), e.dept("B")
	root := e.infra("Wurzel", "", "")
	inA := e.infra("Halle A", root, a)
	inB := e.infra("Halle B", root, b)
	other := e.infra("Andere", "", a)
	faultA := e.fault("HU-Fault-A", "", inA, maker)
	faultB := e.fault("HU-Fault-B", "", inB, maker)
	faultOther := e.fault("HU-Fault-Andere", "", other, maker)
	role := "deptuni" + e.sfx
	e.exec(`INSERT INTO roles (key, label, department_id) VALUES ($1, 'Nur A', $2::uuid)`, role, a)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, role) })
	u := e.user("Dirk", "Dept")
	u.Role = users.Role(role)
	e.grant(u, "infrastructure.view", "")
	e.grant(u, "faults.view", a)
	post := func(ref string) (int, string) {
		e.n++
		form := url.Values{"text": {"HU-" + e.sfx + "-" + strconv.Itoa(e.n)}, "ref": {ref}}
		t.Cleanup(func() {
			_, _ = e.pool.Exec(context.Background(), `DELETE FROM infrastructure_comments WHERE text = $1`, form.Get("text"))
		})
		r := chi.NewRouter()
		r.Post("/infrastructure/{id}/comments", e.h.InfraCommentAddWeb)
		req := httptest.NewRequest("POST", "/infrastructure/"+root+"/comments", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req = req.WithContext(context.WithValue(req.Context(), "user", u))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	code, want := post("fault:" + faultB)
	if !strings.Contains(want, msgInfraRefRejected) {
		t.Fatalf("fremde Abteilung: %d %q", code, want)
	}
	for name, ref := range map[string]string{
		"unbekannt":       "fault:01a2479f-0000-7000-8000-000000000000",
		"andere Anlage":   "fault:" + faultOther,
		"groß, Abteilung": "fault:" + strings.ToUpper(faultB),
	} {
		if c, body := post(ref); c != code || body != want {
			t.Errorf("%s: %d %q, erwartet %d %q", name, c, body, code, want)
		}
	}
	// Groß geschrieben und sichtbar: gespeichert, mit der einheitlichen (kleinen) Kennung.
	if _, body := post("fault:" + strings.ToUpper(faultA)); !strings.Contains(body, "Kommentar gespeichert") {
		t.Errorf("groß geschriebene sichtbare Kennung: %q", body)
	}
	var n int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM infrastructure_comments WHERE ref_id = $1::uuid AND infrastructure_id = $2::uuid`, faultA, root).Scan(&n); err != nil || n != 1 {
		t.Errorf("gespeicherter Bezug: %d %v", n, err)
	}
}

// K6: Platzhalter und Werte der Bezugsauswahl entstehen zusammen; ohne erlaubte Art keine Abfrage.
func TestInfraCommentRefSQLBuilder(t *testing.T) {
	if _, _, ok := infraCommentRefSQL("x", infraHistorySight{allowed: []string{"clean", "downtime"}}); ok {
		t.Error("ohne Art mit Bezugsauswahl darf keine Abfrage entstehen (FROM ())")
	}
	cases := []struct {
		sight infraHistorySight
		args  int
	}{
		{infraHistorySight{allowed: []string{"ticket"}}, 1},
		{infraHistorySight{allowed: []string{"project"}, hidden: []string{}}, 2},
		{infraHistorySight{allowed: []string{"ticket"}, scope: &deptScope{UserID: "u"}}, 4}, // plus Bau-Sperre (W9)
		{infraHistorySight{allowed: []string{"fault", "project", "ticket"}, scope: &deptScope{UserID: "u"}}, 5},
	}
	for _, c := range cases {
		q, args, ok := infraCommentRefSQL("x", c.sight)
		if !ok || len(args) != c.args {
			t.Errorf("%v: ok=%v, %d Werte, erwartet %d", c.sight.allowed, ok, len(args), c.args)
			continue
		}
		for i := 1; i <= len(args); i++ {
			if !strings.Contains(q, "$"+strconv.Itoa(i)) {
				t.Errorf("%v: $%d fehlt in der Abfrage", c.sight.allowed, i)
			}
		}
		if strings.Contains(q, "$"+strconv.Itoa(len(args)+1)) {
			t.Errorf("%v: Platzhalter ohne Wert: %s", c.sight.allowed, q)
		}
		for _, a := range args[1:] {
			if s, isList := a.([]string); isList && s == nil {
				t.Errorf("%v: Liste nil (pgx schickt NULL)", c.sight.allowed)
			}
		}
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
	if got := histPageModules(e, admin, root); len(got) != len(infraHistoryModules)-1 { // „Laborprüfungen“ gibt es nur im neuen Rahmen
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

// ── Korrekturrunde 1 (0.82.114): Abteilungsgrenze der Rolle in der Abfrage ──

// histDeptEnv: Wurzel mit Halle A (Abteilung A) und Halle B (Abteilung B). In B eine Störung
// „…-B-Geheim“ mit Maßnahme, Kommentar mit Bezug, angeheftetem Kommentar und einer Ersatzteil-
// Entnahme, dazu ein freier Kommentar. u: Rolle auf A begrenzt, faults.view in A.
func histDeptEnv(t *testing.T) (e *histEnv, root string, u *users.User) {
	t.Helper()
	e = newHistEnv(t)
	maker := e.user("Mia", "Macher")
	a, b := e.dept("A"), e.dept("B")
	root = e.infra("Wurzel", "", "")
	inA := e.infra("Halle A", root, a)
	inB := e.infra("Halle B", root, b)
	e.fault("HG-Fault-A", "", inA, maker)
	fb := e.fault("HG-Fault-B-Geheim", "", inB, maker)
	e.fault("HG-Fault-B2", "", inB, maker)
	e.faultAction(fb, "HG-Massnahme-B", maker, time.Now())
	part := e.id(`INSERT INTO spare_parts (part_number, name, created_by) VALUES ($1, 'HG-Teil-B', $2::uuid) RETURNING id::text`, "HG"+e.sfx, maker.ID)
	t.Cleanup(func() {
		c := context.Background()
		_, _ = e.pool.Exec(c, `DELETE FROM infrastructure_comments WHERE infrastructure_id IN ($1::uuid, $2::uuid, $3::uuid)`, inA, inB, root)
		_, _ = e.pool.Exec(c, `DELETE FROM fault_actions WHERE fault_id = $1::uuid`, fb)
		_ = testdb.PurgeStock(c, e.pool, testdb.Scope{Parts: []string{part}})
		_, _ = e.pool.Exec(c, `DELETE FROM spare_parts WHERE id = $1::uuid`, part)
	})
	e.exec(`INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, created_by, fault_id) VALUES ($1::uuid, 'out', 1, 5, 4, $2::uuid, $3::uuid)`, part, maker.ID, fb)
	com := func(at, text, refID string, pinned bool) {
		e.exec(`INSERT INTO infrastructure_comments (infrastructure_id, ref_type, ref_id, text, pinned, created_by)
			VALUES ($1::uuid, CASE WHEN $2 = '' THEN NULL ELSE 'fault' END, NULLIF($2,'')::uuid, $3, $4, $5::uuid)`, at, refID, text, pinned, maker.ID)
	}
	com(inB, "HG-Kommentar-B", fb, false)
	com(inB, "HG-Pin-B", fb, true)
	com(inB, "HG-Frei-B", "", false)
	// angeheftet direkt an der aufgerufenen Anlage (eigene Abfrage der angehefteten Hinweise)
	com(root, "HG-PinWurzel-B", fb, true)
	role := "deptgeh" + e.sfx
	e.exec(`INSERT INTO roles (key, label, department_id) VALUES ($1, 'Nur A', $2::uuid)`, role, a)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, role) })
	u = e.user("Dirk", "Dept")
	u.Role = users.Role(role)
	e.grant(u, "infrastructure.view", "")
	e.grant(u, "faults.view", a)
	return e, root, u
}

// histDeptSecrets: alles, was aus Abteilung B nicht erscheinen darf.
var histDeptSecrets = []string{"HG-Fault-B-Geheim", "HG-Fault-B2", "HG-Massnahme-B", "HG-Kommentar-B", "HG-Pin-B", "HG-PinWurzel-B", "HG-Teil-B"}

// histFaultCount: Zähler „Störungen“ und Ersatzteil-Auswertung der Historie für die Abfrage q.
func histFaultCount(t *testing.T, e *histEnv, u *users.User, root, q string) (int, []InfraPartUsage) {
	t.Helper()
	req := httptest.NewRequest("GET", "/infrastructure/"+root+"/history?"+q, nil)
	req = req.WithContext(context.WithValue(req.Context(), "user", u))
	res, err := e.h.loadInfraHistory(context.Background(), req, root, parseInfraHistoryFilter(req), infraHistoryPageLimit)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range res.Modules {
		if m.Key == "fault" {
			return m.Count, res.Parts
		}
	}
	return -1, res.Parts
}

// histCSV: CSV-Export der Anlagen-Historie.
func histCSV(t *testing.T, e *histEnv, u *users.User, root, q string) string {
	t.Helper()
	e.h.infra = infrastructure.NewService(infrastructure.NewRepository(e.pool))
	r := chi.NewRouter()
	r.Get("/infrastructure/{id}/history.csv", e.h.InfraHistoryCSV)
	req := httptest.NewRequest("GET", "/infrastructure/"+root+"/history.csv?"+q, nil)
	req = req.WithContext(context.WithValue(req.Context(), "user", u))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("CSV: %d %s", w.Code, w.Body.String())
	}
	return w.Body.String()
}

var histDeptQueries = []string{"", "filtered=1&children=1&module=part", "filtered=1&children=1&module=action",
	"filtered=1&children=1&module=comment", "q=Geheim", "q=HG-", "filtered=1&children=1&module=fault&module=part&module=action&module=comment"}

// Rolle mit Abteilung A: nichts aus Abteilung B – weder Titel noch Nummer, auch nicht über Maßnahme,
// Kommentar mit Bezug, angehefteten Kommentar, gebuchtes Ersatzteil, Suche, Zähler oder CSV.
func TestInfraHistoryDeptBoundaryInQuery(t *testing.T) {
	e, root, u := histDeptEnv(t)
	for _, q := range histDeptQueries {
		body := e.getInfra(u, root, q).Body.String()
		for _, s := range histDeptSecrets {
			if strings.Contains(body, s) {
				t.Errorf("Fragment %q zeigt %s aus Abteilung B", q, s)
			}
		}
		csv := histCSV(t, e, u, root, q)
		for _, s := range histDeptSecrets {
			if strings.Contains(csv, s) {
				t.Errorf("CSV %q zeigt %s aus Abteilung B", q, s)
			}
		}
		want := 1
		if q == "q=Geheim" {
			want = 0
		}
		n, parts := histFaultCount(t, e, u, root, q)
		if n != want {
			t.Errorf("Zähler Störungen bei %q: %d, erwartet %d", q, n, want)
		}
		for _, p := range parts {
			if p.Name == "HG-Teil-B" {
				t.Errorf("Ersatzteil-Auswertung bei %q zeigt das Teil aus Abteilung B", q)
			}
		}
	}
	// Freie Kommentare bleiben sichtbar, die Störung aus A auch.
	histHas(t, e.getInfra(u, root, "").Body.String(), true, "HG-Fault-A", "HG-Frei-B")
}

// Gegenprobe: ohne Abteilungsgrenze der Rolle erscheint alles wie bisher.
func TestInfraHistoryDeptBoundaryUnscopedSeesAll(t *testing.T) {
	e, root, _ := histDeptEnv(t)
	all := e.recordsViewer("Ulla", "faults.view")
	body := e.getInfra(all, root, "").Body.String()
	histHas(t, body, true, "HG-Fault-A", "HG-Fault-B-Geheim", "HG-Fault-B2", "HG-Massnahme-B", "HG-Kommentar-B", "HG-Pin-B", "HG-PinWurzel-B", "HG-Teil-B", "HG-Frei-B")
	histHas(t, histCSV(t, e, all, root, ""), true, "HG-Fault-B-Geheim", "HG-Massnahme-B", "HG-Kommentar-B", "HG-Teil-B")
	if n, parts := histFaultCount(t, e, all, root, ""); n != 3 || len(parts) != 1 {
		t.Errorf("ohne Grenze: Zähler %d (erwartet 3), Teile %d (erwartet 1)", n, len(parts))
	}
	if !strings.Contains(histPinned(t, e, all, root), "HG-PinWurzel-B") {
		t.Error("ohne Grenze: angehefteter Hinweis an der Wurzel fehlt im Bereich „Angeheftete Hinweise“")
	}
}

// histPinned: die Texte im Bereich „Angeheftete Hinweise“ der Historie.
func histPinned(t *testing.T, e *histEnv, u *users.User, root string) string {
	t.Helper()
	res, err := e.h.loadInfraHistory(context.Background(), histReq(u, root), root, parseInfraHistoryFilter(histReq(u, root)), infraHistoryPageLimit)
	if err != nil {
		t.Fatal(err)
	}
	var s []string
	for _, p := range res.Pinned {
		s = append(s, p.Body)
	}
	return strings.Join(s, "|")
}

// K-c: Ein angehefteter Hinweis direkt an der aufgerufenen Anlage mit Bezug auf die Störung aus B
// erscheint für die auf A begrenzte Rolle nicht (eigene Abfrage der angehefteten Hinweise).
func TestInfraHistoryPinnedDeptBoundary(t *testing.T) {
	e, root, u := histDeptEnv(t)
	if got := histPinned(t, e, u, root); strings.Contains(got, "HG-PinWurzel-B") {
		t.Errorf("begrenzte Rolle sieht den angehefteten Hinweis aus B: %q", got)
	}
}

// histInfraDetail: die echte Anlagenseite über InfraDetail (Vorlagen aus web/templates, daher im
// Wurzelordner des Repositorys).
func histInfraDetail(e *histEnv, u *users.User, infra string) string {
	e.t.Helper()
	e.h.infra = infrastructure.NewService(infrastructure.NewRepository(e.pool))
	wd, err := os.Getwd()
	if err != nil {
		e.t.Fatal(err)
	}
	oldI18n := i18nDir
	if i18nDir, err = filepath.Abs(i18nDir); err != nil {
		e.t.Fatal(err)
	}
	if err := os.Chdir(filepath.Join(wd, "..", "..")); err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = os.Chdir(wd); i18nDir = oldI18n }()
	r := chi.NewRouter()
	r.Get("/infrastructure/{id}", e.h.InfraDetail)
	req := httptest.NewRequest("GET", "/infrastructure/"+infra, nil)
	req = req.WithContext(context.WithValue(req.Context(), "user", u))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != 200 {
		e.t.Fatalf("Anlagenseite: %d %s", w.Code, w.Body.String())
	}
	return w.Body.String()
}

var histModuleBoxRe = regexp.MustCompile(`name="module" value="([a-z_]+)"`)

// W2: die Haken der echten Anlagenseite folgen dem Ansichtsrecht; der erste Aufruf des Fragments
// (ohne Parameter und mit den Werten des Formulars) zeigt alle sichtbaren Arten aktiv und alle
// sichtbaren Einträge.
func TestInfraDetailFilterBoxesFollowViewRight(t *testing.T) {
	e, root, _ := histViewEnv(t)
	ticketU := e.recordsViewer("Nora", "tickets.view")
	page := histInfraDetail(e, ticketU, root)
	if strings.Contains(page, `name="module" value="fault"`) || !strings.Contains(page, `name="module" value="ticket"`) {
		t.Error("Anlagenseite ohne faults.view: Haken Störungen da oder Tickets fehlt")
	}
	faultU := e.recordsViewer("Willi", "faults.view")
	page = histInfraDetail(e, faultU, root)
	if !strings.Contains(page, `name="module" value="fault"`) {
		t.Error("Anlagenseite mit faults.view: Haken Störungen fehlt")
	}
	// Erster Aufruf wie das Formular beim Laden: filtered=1, children=1 und die Haken der Seite.
	form := url.Values{"filtered": {"1"}, "children": {"1"}}
	for _, m := range histModuleBoxRe.FindAllStringSubmatch(page, -1) {
		form.Add("module", m[1])
	}
	visible := []string{"HF-Stoerung", "HF-Massnahme", "HK-Fault", "HK-FaultPin", "HK-Frei", "HK-FreiPin"}
	for _, q := range []string{"", form.Encode()} {
		histHas(t, e.getInfra(faultU, root, q).Body.String(), true, visible...)
		req := httptest.NewRequest("GET", "/infrastructure/"+root+"/history?"+q, nil)
		req = req.WithContext(context.WithValue(req.Context(), "user", faultU))
		res, err := e.h.loadInfraHistory(context.Background(), req, root, parseInfraHistoryFilter(req), infraHistoryPageLimit)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range res.Modules {
			if !m.Active {
				t.Errorf("erster Aufruf %q: Art %s nicht aktiv", q, m.Key)
			}
		}
		if len(res.Modules) != len(histModuleBoxRe.FindAllString(page, -1)) {
			t.Errorf("erster Aufruf %q: %d Zähler, %d Haken auf der Seite", q, len(res.Modules), len(histModuleBoxRe.FindAllString(page, -1)))
		}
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
