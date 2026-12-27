//go:build integration

// Fälligkeiten nur an Arbeitstagen: Prüfpflichten, Messmittel, Leihen, Meilensteine, KVP, Dokumentenprüfung
// und Wiedervorlage – Verlegung, Rückfrage, Umstellung und Sicht.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run DueDate ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/duedate"
	"pdh/internal/core/users"
	"pdh/internal/modules/inventory"
)

const dueThursday = "2027-03-04"

func (e *dueEnv) date(sql, id string) string {
	e.t.Helper()
	var t *time.Time
	if err := e.pool.QueryRow(e.ctx, sql, id).Scan(&t); err != nil {
		e.t.Fatal(err)
	}
	if t == nil {
		return ""
	}
	return t.Format(dayISO)
}

func (e *dueEnv) shiftSet(refType, id string) string {
	e.t.Helper()
	return e.date(`SELECT max(set_day) FROM due_shifts WHERE ref_type = '`+refType+`' AND ref_id = $1::uuid`, id)
}

func (e *dueEnv) obligation(infra, day string) string {
	return e.row("infra_obligations", `INSERT INTO infra_obligations (infrastructure_id, kind, title, next_due, interval_months)
		VALUES ($1::uuid, 'inspection', 'Due-Pflicht', $2::date, 12) RETURNING id::text`, infra, day)
}

func (e *dueEnv) gauge(day string) string {
	e.n++
	return e.row("gauges", `INSERT INTO gauges (name, next_due) VALUES ('Due-Messmittel ' || $1, $2::date) RETURNING id::text`, e.sfx+dueTail(e.n), day)
}

func dueTail(n int) string { return string(rune('a'+n%26)) + string(rune('a'+n/26%26)) }

func (e *dueEnv) project() string {
	return e.row("projects", `INSERT INTO projects (name, created_by) VALUES ('Due-Projekt', $1::uuid) RETURNING id::text`, e.boss.ID)
}

func (e *dueEnv) milestone(project, day string) string {
	return e.row("project_milestones", `INSERT INTO project_milestones (project_id, name, planned_date)
		VALUES ($1::uuid, 'Due-Meilenstein', $2::date) RETURNING id::text`, project, day)
}

func (e *dueEnv) idea(status string) string {
	return e.row("kvp_ideas", `INSERT INTO kvp_ideas (title, status, created_by, submitter_id, responsible_to, reviewer_id)
		VALUES ('Due-KVP', $1, $2::uuid, $2::uuid, $2::uuid, $2::uuid) RETURNING id::text`, status, e.boss.ID)
}

func (e *dueEnv) document(day string) string {
	system := e.id(`SELECT id::text FROM ms_systems ORDER BY 1 LIMIT 1`)
	e.n++
	return e.row("ms_documents", `INSERT INTO ms_documents (doc_no, doc_type, system_id, title, next_review)
		VALUES ($1, 'procedure', $2::uuid, 'Due-Dokument', $3::date) RETURNING id::text`, "DUE-"+e.sfx+dueTail(e.n), system, day)
}

// Frist und Termin: die Frist bleibt stehen, nur der Termin davor liegt am Arbeitstag.
func TestDueDateDerivedKinds(t *testing.T) {
	e := newDueEnv(t)
	ob := e.obligation(e.asset, dueSaturday)
	if _, changed := duedate.Apply(e.ctx, e.pool, duedate.Obligation, ob, false); !changed {
		t.Error("Prüfpflicht nicht verlegt")
	}
	const nextSQL = `SELECT next_due FROM infra_obligations WHERE id = $1::uuid`
	if got := e.date(nextSQL, ob); got != dueSaturday {
		t.Errorf("Frist verändert: %s", got)
	}
	if got := e.shiftSet(duedate.Obligation, ob); got != dueFriday {
		t.Errorf("Prüftermin: %s", got)
	}
	if _, changed := duedate.Apply(e.ctx, e.pool, duedate.Obligation, ob, false); changed {
		t.Error("zweiter Lauf hat geändert")
	}
	// Rhythmus: am verlegten Tag erledigt rechnet ab der Frist, vorher erledigt ab dem Erledigtag
	for done, want := range map[string]string{dueFriday: dueSaturday, dueThursday: dueThursday} {
		day, _ := time.ParseInLocation(dayISO, done, duedate.Location)
		got, err := duedate.RhythmBase(e.ctx, e.pool, duedate.Obligation, ob, day)
		if err != nil || got.Format(dayISO) != want {
			t.Errorf("Rhythmus nach %s: %s %v, erwartet %s", done, got.Format(dayISO), err, want)
		}
	}

	g := e.gauge(dueSaturday)
	task := e.task(dueSaturday)
	e.exec(`UPDATE gauges SET calib_task_id = $1::uuid WHERE id = $2::uuid`, task, g)
	duedate.Apply(e.ctx, e.pool, duedate.Gauge, g, false)
	if got := e.date(`SELECT next_due FROM gauges WHERE id = $1::uuid`, g); got != dueSaturday {
		t.Errorf("Messmittel: Frist verändert: %s", got)
	}
	if got := e.due("tasks", task); got != dueFriday {
		t.Errorf("Kalibrieraufgabe: %s", got)
	}
	day, err := duedate.EffectiveDay(e.ctx, e.pool, duedate.Gauge, g)
	if err != nil || day.Format(dayISO) != dueFriday {
		t.Errorf("Prüftermin Messmittel: %v %v", day, err)
	}
}

func TestDueDateComputedKinds(t *testing.T) {
	e := newDueEnv(t)
	doc := e.document(dueSaturday)
	duedate.Apply(e.ctx, e.pool, duedate.Document, doc, false)
	if got := e.date(`SELECT next_review FROM ms_documents WHERE id = $1::uuid`, doc); got != dueFriday {
		t.Errorf("Dokumentenprüfung: %s", got)
	}
	idea := e.idea("submitted")
	e.exec(`UPDATE kvp_ideas SET feedback_due = $2::date WHERE id = $1::uuid`, idea, dueSaturday)
	duedate.Apply(e.ctx, e.pool, duedate.KVPFeedback, idea, false)
	if got := e.date(`SELECT feedback_due FROM kvp_ideas WHERE id = $1::uuid`, idea); got != dueFriday {
		t.Errorf("KVP-Rückmeldung: %s", got)
	}
	// Handtermine werden nie von selbst verschoben
	ms := e.milestone(e.project(), dueSaturday)
	duedate.Apply(e.ctx, e.pool, duedate.Milestone, ms, false)
	if got := e.date(`SELECT planned_date FROM project_milestones WHERE id = $1::uuid`, ms); got != dueSaturday {
		t.Errorf("Meilenstein von Hand verschoben: %s", got)
	}
}

func TestDueDateKindsHandWays(t *testing.T) {
	e := newDueEnv(t)
	const form = "application/x-www-form-urlencoded"
	post := func(pattern, path string, v url.Values, h http.HandlerFunc, header ...string) *httptest.ResponseRecorder {
		return e.call(e.boss, pattern, "POST", path, form, v.Encode(), h, header...)
	}

	// Meilenstein
	project := e.project()
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM project_milestones WHERE project_id = $1::uuid`, project)
	})
	msv := url.Values{"name": {"Abnahme"}, "planned_date": {dueSaturday}}
	create := func(header ...string) *httptest.ResponseRecorder {
		return post("/projects/{id}/milestones", "/projects/"+project+"/milestones", msv, e.h.MilestoneCreateWeb, header...)
	}
	msSQL := `SELECT max(planned_date) FROM project_milestones WHERE project_id = $1::uuid`
	wantAsk(t, "Meilenstein anlegen", create())
	if got := e.date(msSQL, project); got != "" {
		t.Errorf("Rückfrage hat gespeichert: %s", got)
	}
	create(duedate.HeaderAnswer, "use="+dueFriday)
	if got := e.date(msSQL, project); got != dueFriday {
		t.Errorf("Meilenstein, Vorschlag: %s", got)
	}
	// Prognose und Stammdaten (Zeilensperre): gefragt wird davor, ohne Antwort bleibt alles stehen
	mid := e.id(`SELECT id::text FROM project_milestones WHERE project_id = $1::uuid`, project)
	base := "/projects/" + project + "/milestones/" + mid
	forecast := url.Values{"act": {"forecast"}, "forecast_date": {dueSaturday}}
	status := func(header ...string) *httptest.ResponseRecorder {
		return post("/projects/{id}/milestones/{mid}/status", base+"/status", forecast, e.h.MilestoneStatusWeb, header...)
	}
	const fcSQL = `SELECT forecast_date FROM project_milestones WHERE id = $1::uuid`
	const confirmedSQL = `SELECT COUNT(*)::text FROM due_shifts WHERE ref_type = 'milestone' AND ref_id = $1::uuid AND confirmed_at IS NOT NULL`
	wantAsk(t, "Meilenstein-Prognose", status())
	if got := e.date(fcSQL, mid); got != "" {
		t.Errorf("Rückfrage hat gespeichert: %s", got)
	}
	status(duedate.HeaderAnswer, "use="+dueFriday)
	if got := e.date(fcSQL, mid); got != dueFriday {
		t.Errorf("Prognose, Vorschlag: %s", got)
	}
	status(duedate.HeaderAnswer, "keep")
	if got, n := e.date(fcSQL, mid), e.id(confirmedSQL, mid); got != dueSaturday || n != "1" {
		t.Errorf("Prognose behalten: %s, bestätigt %s", got, n)
	}
	// anderer freier Tag: der unveränderte Termin würde nicht fragen
	sat, _ := time.Parse(dayISO, dueSaturday)
	sunday := sat.AddDate(0, 0, 1).Format(dayISO)
	edit := url.Values{"name": {"Abnahme"}, "planned_date": {sunday}}
	wantAsk(t, "Meilenstein ändern", post("/projects/{id}/milestones/{mid}", base, edit, e.h.MilestoneUpdateWeb))
	post("/projects/{id}/milestones/{mid}", base, edit, e.h.MilestoneUpdateWeb, duedate.HeaderAnswer, "keep")
	if got, n := e.date(`SELECT planned_date FROM project_milestones WHERE id = $1::uuid`, mid), e.id(confirmedSQL, mid); got != sunday || n != "1" {
		t.Errorf("Stammdaten behalten: %s, bestätigt %s", got, n)
	}

	// KVP
	idea := e.idea("plan")
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM kvp_actions WHERE idea_id = $1::uuid`, idea)
	})
	plan := url.Values{"due_date": {dueSaturday}}
	wantAsk(t, "KVP planen", post("/kvp/{id}/plan", "/kvp/"+idea+"/plan", plan, e.h.KVPPlanWeb))
	post("/kvp/{id}/plan", "/kvp/"+idea+"/plan", plan, e.h.KVPPlanWeb, duedate.HeaderAnswer, "keep")
	if got := e.date(`SELECT due_date FROM kvp_ideas WHERE id = $1::uuid`, idea); got != dueSaturday {
		t.Errorf("KVP-Termin behalten: %s", got)
	}
	action := url.Values{"description": {"Tun"}, "responsible_id": {e.boss.ID}, "due_date": {dueSaturday}}
	wantAsk(t, "KVP-Maßnahme", post("/kvp/{id}/actions", "/kvp/"+idea+"/actions", action, e.h.KVPActionAddWeb))

	// Prüfpflicht: Frist von Hand auf einen freien Tag
	obv := url.Values{"kind": {"inspection"}, "title": {"Due-Hand"}, "next_due": {dueSaturday}, "interval_months": {"12"}, "remind_days": {"30"}}
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM infra_obligations WHERE infrastructure_id = $1::uuid`, e.asset)
	})
	if w := post("/infrastructure/{id}/obligations", "/infrastructure/"+e.asset+"/obligations", obv, e.h.InfraObligationSaveWeb); w.Code != http.StatusConflict {
		t.Log(w.Header().Get("Location"))
	}
	wantAsk(t, "Prüfpflicht", post("/infrastructure/{id}/obligations", "/infrastructure/"+e.asset+"/obligations", obv, e.h.InfraObligationSaveWeb))

	// Wiedervorlage
	ticket := e.ticket(e.asset, time.Now().AddDate(0, 0, 40).Format(dayISO))
	wait := url.Values{"wait_until": {dueSaturday}, "wait_reason": {"Teil fehlt"}}
	wantAsk(t, "Wiedervorlage", post("/work/{kind}/{id}/wait", "/work/ticket/"+ticket+"/wait", wait, e.h.WorkWaitWeb))
	const waitSQL = `SELECT wait_until FROM tickets WHERE id = $1::uuid`
	if got := e.date(waitSQL, ticket); got != "" {
		t.Errorf("Rückfrage hat gespeichert: %s", got)
	}
	w := post("/work/{kind}/{id}/wait", "/work/ticket/"+ticket+"/wait", wait, e.h.WorkWaitWeb, duedate.HeaderAnswer, "keep")
	if got := e.date(waitSQL, ticket); got != dueSaturday {
		t.Errorf("Wiedervorlage behalten: %s (%d %s)", got, w.Code, w.Body.String())
	}
	if got := e.shiftSet(duedate.WaitTicket, ticket); got != dueSaturday {
		t.Errorf("Wiedervorlage nicht als bestätigt gemerkt: %q", got)
	}
}

func TestDueDateLoanHandWays(t *testing.T) {
	k := newBMKEnv(t)
	f := k.issueForm(k.pointA, k.partRet, "1")
	f.Set("due_"+k.partRet, dueSaturday)
	issue := k.h.BMBookWeb(inventory.BMIssue)
	wantAsk(t, "Leihe ausgeben", k.post(k.issuer, "/bm/issue", issue, f))
	if q := k.open(k.person, k.partRet); q != 0 {
		t.Errorf("Rückfrage hat gebucht: %v", q)
	}
	f.Set("confirm_due", "1")
	f.Del("once")
	if _, er := redirectMsg(t, k.post(k.issuer, "/bm/issue", issue, f)); er != "" {
		t.Fatalf("Ausgabe: %q", er)
	}
	var movement, due string
	if err := k.e.pool.QueryRow(k.e.ctx, `SELECT l.movement_id::text, to_char(l.due_on, 'YYYY-MM-DD') FROM bm_loans l JOIN bm_issues i ON i.movement_id = l.movement_id
		WHERE i.person_id = $1::uuid AND i.part_id = $2::uuid AND i.kind = 'issue'`, k.person, k.partRet).Scan(&movement, &due); err != nil {
		t.Fatal(err)
	}
	if due != dueSaturday {
		t.Errorf("bestätigtes Rückgabedatum: %s", due)
	}
	duedate.Apply(k.e.ctx, k.e.pool, duedate.Loan, movement, false)
	var confirmed bool
	if err := k.e.pool.QueryRow(k.e.ctx, `SELECT EXISTS (SELECT 1 FROM due_shifts WHERE ref_type = 'bm_loan' AND ref_id = $1::uuid AND confirmed_at IS NOT NULL)`, movement).Scan(&confirmed); err != nil || !confirmed {
		t.Errorf("Leihe nicht als bestätigt gemerkt: %v", err)
	}
	ext := url.Values{"movement": {movement}, "due": {"2027-03-13"}}
	wantAsk(t, "Leihe verlängern", k.post(k.approver, "/bm/loan/extend", k.h.BMLoanExtendWeb, ext))
}

// Umstellung: gerechnete Termine rücken vor, Handtermine an freien Tagen kommen unter „Bitte bestätigen“,
// ein zweiter Lauf ändert nichts.
func TestDueDateKindsInitialRun(t *testing.T) {
	e := newDueEnv(t)
	doc, ms := e.document(dueSaturday), e.milestone(e.project(), dueSaturday)
	ob := e.obligation(e.asset, dueSaturday)
	e.exec(`DELETE FROM app_settings WHERE key = 'duedate.initial2_done'`)
	if _, ran, err := duedate.Run(e.ctx, e.pool, time.Now(), 0); err != nil || !ran {
		t.Fatalf("Umstellung: %v %v", ran, err)
	}
	if got := e.date(`SELECT next_review FROM ms_documents WHERE id = $1::uuid`, doc); got != dueFriday {
		t.Errorf("Dokument: %s", got)
	}
	if got := e.shiftSet(duedate.Obligation, ob); got != dueFriday {
		t.Errorf("Prüfpflicht: %s", got)
	}
	if got := e.date(`SELECT planned_date FROM project_milestones WHERE id = $1::uuid`, ms); got != dueSaturday {
		t.Errorf("Meilenstein verschoben: %s", got)
	}
	var open bool
	if err := e.pool.QueryRow(e.ctx, `SELECT EXISTS (SELECT 1 FROM due_shifts WHERE ref_type = 'milestone' AND ref_id = $1::uuid AND confirm_open)`, ms).Scan(&open); err != nil || !open {
		t.Errorf("Meilenstein nicht unter „Bitte bestätigen“: %v", err)
	}
	if n, _, err := duedate.Run(e.ctx, e.pool, time.Now(), 0); err != nil || n != 0 {
		t.Errorf("zweiter Lauf: %d %v", n, err)
	}
}

// Liste und Widget: Sicht und Abteilungsgrenze wie beim Datensatz.
func TestDueDateKindsSight(t *testing.T) {
	e := newDueEnv(t)
	far := e.infra("Due-Fremd ", "", e.foreign)
	mine, other := e.obligation(e.asset, dueSaturday), e.obligation(far, dueSaturday)
	g, doc := e.gauge(dueSaturday), e.document(dueSaturday)
	ms := e.milestone(e.project(), dueSaturday)
	idea := e.idea("submitted")
	e.exec(`UPDATE kvp_ideas SET feedback_due = $2::date WHERE id = $1::uuid`, idea, dueSaturday)
	ticket := e.ticket(far, time.Now().AddDate(0, 0, 40).Format(dayISO))
	e.exec(`UPDATE tickets SET status = 'pending', wait_until = $2::date WHERE id = $1::uuid`, ticket, dueSaturday)
	all := map[string]string{mine: duedate.Obligation, other: duedate.Obligation, g: duedate.Gauge, doc: duedate.Document,
		ms: duedate.Milestone, idea: duedate.KVPFeedback, ticket: duedate.WaitTicket}
	for id, refType := range all {
		e.exec(`INSERT INTO due_shifts (ref_type, ref_id, planned_day, set_day, reason) VALUES ($1, $2::uuid, $3::date, $4::date, 'weekend')
			ON CONFLICT (ref_type, ref_id) DO UPDATE SET planned_day = excluded.planned_day, set_day = excluded.set_day, confirmed_at = NULL`,
			refType, id, dueSaturday, dueFriday)
		if !duedate.Derived(refType) { // der gesetzte Tag steht auch im Datensatz
			day, _ := time.ParseInLocation(dayISO, dueFriday, duedate.Location)
			if err := duedate.SetDue(e.ctx, e.pool, refType, id, nil, day); err != nil {
				t.Fatalf("%s: %v", refType, err)
			}
		}
	}
	rows := func(u *users.User) map[string]bool {
		t.Helper()
		req := httptest.NewRequest("GET", "/faelligkeiten", nil)
		req = req.WithContext(context.WithValue(req.Context(), "user", u))
		l, err := e.h.dueShiftLists(req, "", "")
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, row := range append(l.Shifted, l.Ask...) {
			if _, ok := all[row.ID]; ok {
				out[row.ID] = true
			}
		}
		return out
	}
	boss := rows(e.boss)
	for id, refType := range all {
		if !boss[id] {
			t.Errorf("Admin sieht %s nicht", refType)
		}
	}
	nobody := e.user("Due", "Ohne")
	e.grant(nobody, "due.view", "")
	for id := range rows(nobody) {
		if refType := all[id]; refType != duedate.KVPFeedback { // KVP-Sicht ist eigene Regel
			t.Errorf("ohne Recht sichtbar: %s", refType)
		}
	}
	seer := e.user("Due", "Seher")
	e.grant(seer, "due.view", e.own)
	e.grant(seer, "infrastructure.view", e.own)
	got := rows(seer)
	if !got[mine] {
		t.Error("eigene Prüfpflicht fehlt")
	}
	if got[other] || got[ticket] {
		t.Error("fremde Abteilung sichtbar")
	}
}

// Am Terminal wählt niemand ein Datum: die Wiedervorlage liegt ohne Nachfrage an einem Arbeitstag.
func TestDueDateTerminalWaitDefault(t *testing.T) {
	e := newDueEnv(t)
	id := e.ticket(e.asset, time.Now().AddDate(0, 0, 40).Format(dayISO))
	e.exec(`UPDATE tickets SET status = 'in_progress' WHERE id = $1::uuid`, id)
	until, _ := time.ParseInLocation(dayISO, dueSaturday, duedate.Location)
	changed, err := e.h.vorgSetWaiting(e.ctx, vorgMustKind("ticket"), id, until, "Wiedervorlage "+until.Format("02.01.2006"), e.boss.ID, "terminal", "", nil)
	if err != nil || !changed {
		t.Fatalf("warten: %v %v", changed, err)
	}
	if got := e.date(`SELECT wait_until FROM tickets WHERE id = $1::uuid`, id); got != dueFriday {
		t.Errorf("Wiedervorlage: %s", got)
	}
	if n := e.id(`SELECT count(*)::text FROM record_history WHERE ref_id = $1::uuid AND message = 'Wiedervorlage 05.03.2027'`, id); n != "1" {
		t.Errorf("Verlauf nennt nicht den gesetzten Tag: %s", n)
	}
}

// Sammel-Verschieben auf „wartet“: ist die zuständige Person an dem Tag nicht da, scheitert nur dieser Vorgang;
// die Wiedervorlage wird später nie verlegt. „Trotzdem setzen“ gilt auch hier.
func TestDueDateBulkWaitAbsence(t *testing.T) {
	e := newWorkMoveEnv(t)
	day := dueWorkday(t, e.pool, time.Now().AddDate(0, 0, 40)).Format(dayISO)
	away, free := e.ticket("Urlaub", "open", e.worker), e.ticket("Da", "open", "")
	e.exec(`INSERT INTO absences (user_id, type, status, start_date, end_date, days) VALUES ($1::uuid, 'vacation', 'approved', $2::date, $2::date, 1)`, e.worker, day)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM absences WHERE user_id = $1::uuid`, e.worker)
	})
	move := func(header string, ids ...string) string {
		t.Helper()
		body := `{"ids":["` + strings.Join(ids, `","`) + `"],"status":"pending","wait_until":"` + day + `","wait_reason":"Teil"}`
		req := httptest.NewRequest("POST", "/work/ticket/move", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if header != "" {
			req.Header.Set(duedate.HeaderAnswer, header)
		}
		rec := httptest.NewRecorder()
		e.router.ServeHTTP(rec, withUser(req, e.bossU))
		return rec.Body.String()
	}
	out := move("", away, free)
	if s := e.status("tickets", away); s != "open" {
		t.Errorf("abwesend: Status %s (%s)", s, out)
	}
	if s := e.status("tickets", free); s != "pending" {
		t.Errorf("ohne Abwesenheit: Status %s (%s)", s, out)
	}
	if !strings.Contains(out, "nicht da") || !strings.Contains(out, "einzeln verschieben") {
		t.Errorf("Hinweis fehlt: %s", out)
	}
	out = move("keep", away)
	if got := e.id(`SELECT COALESCE(to_char(wait_until, 'YYYY-MM-DD'), '') FROM tickets WHERE id = $1::uuid`, away); got != day {
		t.Errorf("Trotzdem setzen: %q (%s)", got, out)
	}
}
